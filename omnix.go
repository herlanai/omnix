// Package omnix runs a bounded, tool-using agent in the calling Go process.
// Each Agent owns one conversation. Independent agents can share a model and
// concurrency-safe tools. Neither a background driver nor a database is needed.
package omnix

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Limits are per task, except for HistoryTurns (previous successful turns),
// ResultBytes (per call) and HistoryBytes (combined model-facing tool text).
// Zero uses bounded defaults. Tokens is an optional reported-usage ceiling,
// checked after each request. A provider may overshoot it on the last step.
type Limits struct {
	Steps, Calls, Batch, Parallel           int
	HistoryTurns, ResultBytes, HistoryBytes int
	Tokens, OutputTokens                    int
	Repairs                                 int
	Timeout                                 time.Duration
}

// Config is immutable after New. Only register tools the host trusts.
type Config struct {
	Model     Model
	ModelName string
	System    string
	Tools     []Tool
	Limits    Limits
	// Retry is opt-in and applies to transient failures before any output.
	Retries    int
	RetryDelay time.Duration
	// AllowStep may further restrict a step. Nil inherits, []string{} denies all.
	AllowStep func(step int) []string
	// Authorize runs serially for each valid, in-scope call. Errors become
	// denials. A tool implementation remains trusted Go code.
	Authorize func(context.Context, Call) error
	// Check can reject a final answer. Its error becomes corrective feedback.
	Check func(context.Context, Result) error
	// Observe is synchronous. Text deltas may belong to a rejected draft.
	Observe func(Event)
	// Steering accepts new user instructions at model and tool boundaries.
	// It never interrupts an already running tool. Use context for cancellation.
	Steering <-chan string
	// Store optionally checkpoints one trusted, private conversation.
	Store Store
}

// Task pins requirements and permissions for the lifetime of one turn.
// Allow and the incoming WithAllowedTools scope are intersected.
// Require lists tools that must succeed. Deliver lists required artifact kinds.
type Task struct {
	Prompt  string   `json:"prompt"`
	Allow   []string `json:"allow"`
	Require []string `json:"require,omitempty"`
	Deliver []string `json:"deliver,omitempty"`
	// Review requires host approval before these tools run. "*" selects all.
	Review []string `json:"review,omitempty"`
	// ForceOnRepair asks a compatible model for a tool call immediately
	// after a rejected answer if exactly one required tool remains and
	// that tool has never been attempted. Authorization is unchanged.
	ForceOnRepair bool `json:"force_on_repair,omitempty"`
}

// Artifact is a host tool's receipt. A location can be a local relative path
// or a remote URL. Remote locations can be sensitive or short-lived.
type Artifact struct {
	Kind      string `json:"kind"`
	Location  string `json:"location"`
	MediaType string `json:"media_type,omitempty"`
	Bytes     int64  `json:"bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// Delivery is returned by a trusted tool after writing or obtaining output.
// Only typed deliveries count for Task.Deliver. Model text never does.
type Delivery struct {
	Artifacts []Artifact `json:"artifacts"`
	Value     any        `json:"value,omitempty"`
}

type Receipt struct {
	ID     string `json:"id"`
	Tool   string `json:"tool"`
	Error  string `json:"error,omitempty"`
	Reused bool   `json:"reused,omitempty"`
}

type Result struct {
	Answer    string     `json:"answer,omitempty"`
	Steps     int        `json:"steps"`
	Retries   int        `json:"retries"`
	Repairs   int        `json:"repairs"`
	Usage     Usage      `json:"usage"`
	Calls     []Receipt  `json:"calls,omitempty"`
	Artifacts []Artifact `json:"artifacts,omitempty"`
}

// Event omits prompts, reasoning, call arguments and tool contents. Only
// delta events contain model text. Tool completion follows request order.
type Event struct {
	Kind   string `json:"kind"`
	Step   int    `json:"step"`
	Tool   string `json:"tool,omitempty"`
	ID     string `json:"id,omitempty"`
	Text   string `json:"text,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

var (
	ErrLimit     = errors.New("omnix: budget exhausted")
	ErrRejected  = errors.New("omnix: completion rejected")
	ErrReview    = errors.New("omnix: tool review required before execution")
	ErrPending   = errors.New("omnix: unfinished task, resume or discard it first")
	ErrIdle      = errors.New("omnix: no unfinished task")
	ErrUncertain = errors.New("omnix: interrupted tool batch, reconcile it before resuming")
	ErrConflict  = errors.New("omnix: checkpoint has changed")
	validName    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

// Agent serializes access to its conversation. Configure once and call Run
// repeatedly. Use separate agents for independent concurrent conversations.
type Agent struct {
	cfg      Config
	gate     chan struct{}
	schemas  []Spec
	registry map[string]Tool
	state    snapshot
}

func New(cfg Config) (*Agent, error) {
	if cfg.Model == nil {
		return nil, errors.New("omnix: model is required")
	}
	if err := cfg.Limits.defaults(); err != nil {
		return nil, err
	}
	if cfg.Retries < 0 || cfg.RetryDelay < 0 {
		return nil, errors.New("omnix: invalid retry settings")
	}
	if cfg.RetryDelay == 0 {
		cfg.RetryDelay = 250 * time.Millisecond
	}
	a := &Agent{cfg: cfg, gate: make(chan struct{}, 1), registry: make(map[string]Tool, len(cfg.Tools))}
	for _, t := range cfg.Tools {
		if t.err != nil {
			return nil, fmt.Errorf("omnix: define %q: %w", t.spec.Name, t.err)
		}
		if !validName.MatchString(t.spec.Name) || t.prepare == nil || t.timeout < 0 {
			return nil, fmt.Errorf("omnix: invalid tool %q", t.spec.Name)
		}
		if _, found := a.registry[t.spec.Name]; found {
			return nil, fmt.Errorf("omnix: duplicate tool %q", t.spec.Name)
		}
		a.registry[t.spec.Name] = t
		a.schemas = append(a.schemas, t.spec)
	}
	return a, nil
}

func (l *Limits) defaults() error {
	for _, v := range []int{l.Steps, l.Calls, l.Batch, l.Parallel, l.HistoryTurns, l.ResultBytes, l.HistoryBytes, l.Tokens, l.OutputTokens, l.Repairs} {
		if v < 0 {
			return errors.New("omnix: negative limit")
		}
	}
	if l.Timeout < 0 {
		return errors.New("omnix: negative timeout")
	}
	if l.Steps == 0 {
		l.Steps = 24
	}
	if l.Calls == 0 {
		l.Calls = 48
	}
	if l.Batch == 0 {
		l.Batch = 8
	}
	if l.Parallel == 0 {
		l.Parallel = 4
	}
	if l.HistoryTurns == 0 {
		l.HistoryTurns = 8
	}
	if l.ResultBytes == 0 {
		l.ResultBytes = 32 << 10
	}
	if l.HistoryBytes == 0 {
		l.HistoryBytes = 128 << 10
	}
	if l.Repairs == 0 {
		l.Repairs = 2
	}
	if l.Timeout == 0 {
		l.Timeout = 10 * time.Minute
	}
	return nil
}

func (a *Agent) event(e Event) {
	if a.cfg.Observe != nil {
		a.cfg.Observe(e)
	}
}

func (a *Agent) enter(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case a.gate <- struct{}{}:
	}
	if err := ctx.Err(); err != nil {
		a.leave()
		return err
	}
	if a.cfg.Store != nil {
		if err := a.load(ctx); err != nil {
			a.leave()
			return err
		}
	}
	return nil
}
func (a *Agent) leave() { <-a.gate }

// Run submits one prompt, retaining prior successful turns.
func (a *Agent) Run(ctx context.Context, prompt string) (Result, error) {
	return a.Do(ctx, Task{Prompt: prompt})
}

func (a *Agent) Do(ctx context.Context, task Task) (Result, error) {
	if strings.TrimSpace(task.Prompt) == "" {
		return Result{}, errors.New("omnix: empty prompt")
	}
	if err := a.enter(ctx); err != nil {
		return Result{}, err
	}
	defer a.leave()
	if a.state.Work != nil {
		return Result{}, ErrPending
	}
	scope := WithAllowedTools(ctx, task.Allow)
	task.Allow = make([]string, 0, len(a.schemas))
	for _, s := range a.schemas {
		if allowed(scope, s.Name) {
			task.Allow = append(task.Allow, s.Name)
		}
	}
	task.Require = slices.Clone(task.Require)
	task.Deliver = slices.Clone(task.Deliver)
	task.Review = slices.Clone(task.Review)
	for _, name := range task.Review {
		if name != "*" && !slices.Contains(task.Allow, name) {
			return Result{}, fmt.Errorf("omnix: reviewed tool %q unavailable", name)
		}
	}
	for _, name := range task.Require {
		if !slices.Contains(task.Allow, name) {
			return Result{}, fmt.Errorf("omnix: required tool %q unavailable", name)
		}
	}
	for _, kind := range task.Deliver {
		if strings.TrimSpace(kind) == "" || len(task.Allow) == 0 {
			return Result{}, errors.New("omnix: invalid artifact requirement or no tools available")
		}
	}
	a.state.Work = &work{Task: task, Messages: []Message{{Role: "user", Text: task.Prompt}}}
	if err := a.commit(ctx); err != nil {
		a.state.Work = nil
		return Result{}, err
	}
	return a.drive(ctx)
}

// Resume continues an unfinished turn with its original permissions and the
// current caller's restrictions. It never retries a possibly issued call.
func (a *Agent) Resume(ctx context.Context) (Result, error) {
	if err := a.enter(ctx); err != nil {
		return Result{}, err
	}
	defer a.leave()
	if a.state.Work == nil {
		return Result{}, ErrIdle
	}
	return a.drive(ctx)
}

// Discard abandons the pending turn. It cannot undo external effects.
func (a *Agent) Discard(ctx context.Context) error {
	if err := a.enter(ctx); err != nil {
		return err
	}
	defer a.leave()
	if a.state.Work == nil {
		return ErrIdle
	}
	a.state.Work = nil
	return a.commit(ctx)
}

func (r Result) clone() Result {
	r.Calls = slices.Clone(r.Calls)
	r.Artifacts = slices.Clone(r.Artifacts)
	return r
}

// Run is a one-shot entry point. Use New for persistent conversations.
func Run(ctx context.Context, model Model, prompt string, tools ...Tool) (Result, error) {
	a, err := New(Config{Model: model, Tools: tools})
	if err != nil {
		return Result{}, err
	}
	return a.Run(ctx, prompt)
}
