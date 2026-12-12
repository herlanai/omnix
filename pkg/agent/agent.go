// Package agent provides the agent registry and the Turn/Step execution loop.
//
// It follows upstream packages/core/agent and agent-loop. Input enters the
// Inbox turn queue; a background worker processes one turn at a time:
// turn/start, claim, pre-step, one or more steps, turn-stopping, and turn/end.
// Each step derives state, emits agent/request, consumes llm/stream and
// assistant/chunk events, runs tools through the M23 pipeline, and closes.
// Step or tool errors emit agent/error and interrupt the turn. A full pending
// turn queue rejects Run and Followup with ErrTurnQueueFull.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/compaction"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
	"github.com/herlanai/omnix/pkg/sysprompt"
	"github.com/herlanai/omnix/pkg/tools"
)

// ErrDisposed indicates permanent shutdown.
var ErrDisposed = errors.New("agent: disposed")

// ErrTurnQueueFull indicates that the pending turn queue cannot accept Run or Followup.
var ErrTurnQueueFull = errors.New("agent: turn queue full, reject pending turn")

// CancelCause identifies one of the five cancellation categories (M18).
type CancelCause string

// Cancellation causes match the five upstream Agent.Cancel categories.
const (
	// CancelUser indicates an explicit user cancellation.
	CancelUser CancelCause = "user"
	// CancelParent indicates cancellation by a parent agent.
	CancelParent CancelCause = "parent"
	// CancelHook indicates cancellation after a hook rejects an operation.
	CancelHook CancelCause = "hook"
	// CancelDisposed indicates cancellation when the agent is disposed.
	CancelDisposed CancelCause = "disposed"
	// CancelLegacy identifies the legacy compatibility cancellation path.
	CancelLegacy CancelCause = "legacy"
)

// Agent executes agent turns and steps.
type Agent struct {
	// ID is the session ID shared with SessionLog.
	ID brand.SessionID
	// log is the event-sourced session log (M04).
	log *session.SessionLog
	// sys assembles system prompts (M09).
	sys *sysprompt.Assembler
	// pipeline is the four-stage tool pipeline (M23).
	pipeline *tools.Pipeline
	// adapter is the LLM adapter (M07).
	adapter llm.LLMAdapter
	// options configures the provider, model, reasoning effort, and token limit.
	options AgentOptions
	// inbox owns the next-turn and next-step pending input queues.
	inbox *Inbox

	// mu serializes driver reservation, cancellation and configuration.
	mu        sync.Mutex
	wg        sync.WaitGroup
	status    AgentStatus
	idleCh    chan struct{}
	wakeStep  bool
	selection ModelSelectionRef
	providers map[string]llm.LLMAdapter
	preStep   PreStepFunc
	// Only the serialized driver accesses the request history.
	history       requestHistory
	schemaVersion uint64
	schemas       []llm.ToolSchema
	// toolProvider resolves tools by name; tests may inject mocks and the harness supplies production tools.
	toolProvider func(name string) *tools.Tool
	// compactor transparently compacts long conversations before a step (S01).
	compactor *compaction.Compactor
	// runCtx carries parent cancellation, deadlines, and tracing (H01); the default is Background.
	runCtx       context.Context
	runTimeout   time.Duration
	activeCancel context.CancelFunc
	disposed     bool
}

// PreStepFunc may reject a proposed step or rewrite its admitted user messages.
// The model route is captured before this callback runs.
type PreStepFunc func(ctx context.Context, turn, step uint64, messages []UserMessage) (PreStepDecision, error)

// SetPreStep installs a step admission hook. Nil restores normal admission.
func (a *Agent) SetPreStep(fn PreStepFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.preStep = fn
}

// RegisterProvider adds a named route for future steps. A nil adapter removes it.
func (a *Agent) RegisterProvider(name string, adapter llm.LLMAdapter) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if adapter == nil {
		delete(a.providers, name)
		return
	}
	a.providers[name] = adapter
}

// SelectModel sets the next step's route, or restores constructor options with nil.
func (a *Agent) SelectModel(selection *ModelSelection) { a.selection.Select(selection) }

func (o AgentOptions) clone() AgentOptions {
	if o.Retry != nil {
		cfg := *o.Retry
		o.Retry = &cfg
	}
	return o
}

// NewAgent creates an agent. Named providers may be registered before Run.
// Nil options select the defaults.
func NewAgent(id brand.SessionID, log *session.SessionLog, sys *sysprompt.Assembler, pipeline *tools.Pipeline, adapter llm.LLMAdapter, options ...AgentOptions) *Agent {
	opts := AgentOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	a := &Agent{
		ID:        id,
		log:       log,
		sys:       sys,
		pipeline:  pipeline,
		adapter:   adapter,
		options:   opts.clone(),
		history:   requestHistory{maxResultRunes: opts.MaxToolResultRunes},
		providers: make(map[string]llm.LLMAdapter),
		status:    StatusIdle,
		idleCh:    make(chan struct{}),
	}
	// Start idle and close idleCh so WhenIdle returns immediately.
	close(a.idleCh)
	// Initialize the inbox by replaying the session log.
	a.inbox = NewInbox(log, InboxNotifications{})
	return a
}

// Inbox returns the agent's pending next-turn and next-step input queues.
func (a *Agent) Inbox() *Inbox {
	return a.inbox
}

// Options returns the agent configuration for read-only use.
func (a *Agent) Options() AgentOptions {
	return a.options.clone()
}

// Status returns the current lifecycle state: idle or running.
func (a *Agent) Status() AgentStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

// WhenIdle waits until agent activity settles; it returns immediately if already idle.
func (a *Agent) WhenIdle(ctx context.Context) error {
	a.mu.Lock()
	idleCh := a.idleCh
	a.mu.Unlock()

	select {
	case <-idleCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetToolProvider installs the tool resolver.
func (a *Agent) SetToolProvider(fn func(name string) *tools.Tool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.toolProvider = fn
}

// SetCompactor installs a transparent auto-compactor (S01). Before each step
// the agent checks the estimated token budget; when exceeded, the oldest
// history is summarized into a replacement event with a SurfaceOp. Source
// events stay immutable and compaction failures degrade to no-op with an
// agent/error record, matching the upstream compaction-engine contract.
func (a *Agent) SetCompactor(c *compaction.Compactor) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.compactor = c
}

// maybeCompact runs one compaction pass when the log exceeds the token
// threshold. It returns whether a replacement was appended; failures are
// recorded but never block the turn.
func (a *Agent) maybeCompact(ctx context.Context) bool {
	a.mu.Lock()
	compactor := a.compactor
	a.mu.Unlock()
	if compactor == nil {
		return false
	}
	a.history.update(a.log)
	if !compactor.OverBudget(a.history.tokens) {
		return false
	}
	res, err := compactor.Compact(ctx, a.log.EventsAfter(a.history.series))
	if errors.Is(err, compaction.ErrNoPrefix) {
		return false
	}
	if err != nil {
		_, _ = a.log.Append(session.AgentErrorData{Message: err.Error(), Pkg: "pkg/agent"})
		return false
	}
	// Reuse the replacement's SurfaceOp; SessionLog assigns the final sequence.
	_, err = a.log.AppendWithSurface(
		session.AssistantMessageData{Content: res.Summary},
		res.Replacement.SurfaceOp,
	)
	if err != nil {
		_, _ = a.log.Append(session.AgentErrorData{Message: err.Error(), Pkg: "pkg/agent"})
		return false
	}
	return true
}

// SetRunContext binds the parent context and an optional timeout budget (H01).
// A nonpositive timeout uses DefaultTimeout, or parent cancellation alone if both are zero.
func (a *Agent) SetRunContext(parent context.Context, timeout time.Duration) {
	if parent == nil {
		parent = context.Background()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.runCtx = parent
	a.runTimeout = timeout
}

// runContext returns the effective run context, falling back to Background rather than nil.
func (a *Agent) runContext() context.Context {
	if a.runCtx == nil {
		return context.Background()
	}
	return a.runCtx
}

// Log returns the event-sourced log for tests and higher-level projections.
func (a *Agent) Log() *session.SessionLog {
	return a.log
}

// Run and Followup queue separate turns. Only waiting turns count against capacity.
func (a *Agent) Run(input string) error { return a.submit(input, "run", session.InboxNextTurn, true) }
func (a *Agent) Followup(input string) error {
	return a.submit(input, "followup", session.InboxNextTurn, true)
}

// Steer adds input at the nearest step boundary, waking an idle driver.
func (a *Agent) Steer(input string) error {
	return a.submit(input, "steer", session.InboxNextStep, true)
}

// Inject queues context without waking an idle driver.
func (a *Agent) Inject(input string) error {
	return a.submit(input, "inject", session.InboxNextStep, false)
}

func (a *Agent) submit(input, source string, target session.InboxTarget, wake bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.disposed {
		return ErrDisposed
	}
	if n, _ := a.inbox.counts(); target == session.InboxNextTurn && n >= 2 {
		return ErrTurnQueueFull
	}
	a.inbox.Push(a.log, target, UserMessage{Content: input, Source: source})
	if wake {
		a.wakeLocked(target == session.InboxNextStep)
	}
	return nil
}

// Resume wakes pending inbox work recovered from a log without adding input.
func (a *Agent) Resume() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.disposed {
		return ErrDisposed
	}
	if a.inbox.HasPending() {
		a.wakeLocked(true)
	}
	return nil
}

func (a *Agent) wakeLocked(step bool) {
	a.wakeStep = a.wakeStep || step
	if a.status == StatusRunning {
		return
	}
	a.status = StatusRunning
	a.idleCh = make(chan struct{})
	_, _ = a.log.Append(session.AgentStatusData{Status: string(StatusRunning)})
	a.wg.Add(1)
	go a.loop()
}

// Dispose permanently closes the agent and joins the active driver.
func (a *Agent) Dispose() {
	a.mu.Lock()
	if !a.disposed {
		a.disposed = true
		a.cancelLocked(CancelDisposed, CancelOptions{})
	}
	a.mu.Unlock()
	a.wg.Wait()
}

// Cancel aborts active execution and clears queued inputs.
func (a *Agent) Cancel(cause CancelCause) { a.CancelWithOptions(cause, CancelOptions{}) }
func (a *Agent) CancelWithOptions(cause CancelCause, opts CancelOptions) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cancelLocked(cause, opts)
}
func (a *Agent) cancelLocked(cause CancelCause, opts CancelOptions) {
	if _, open := a.log.OpenTurn(); open {
		_ = RecordCancel(a.log, cause)
	}
	if a.activeCancel != nil {
		a.activeCancel()
	}
	if !opts.KeepInbox {
		a.inbox.Clear(a.log)
		a.wakeStep = false
	}
}

// Checking the queues and releasing the driver under the same lock as
// submission prevents lost wakeups when steering races the final step.
func (a *Agent) loop() {
	defer a.wg.Done()
	a.mu.Lock()
	defer a.mu.Unlock()
	for !a.disposed {
		turns, steps := a.inbox.counts()
		if turns == 0 && (!a.wakeStep || steps == 0) {
			break
		}
		turn := a.log.NextTurn()
		if _, err := a.log.Append(session.TurnStartData{Turn: turn}); err != nil {
			_, _ = a.log.Append(session.AgentErrorData{Message: err.Error(), Pkg: "pkg/agent"})
			break
		}
		timeout := a.runTimeout
		if timeout <= 0 {
			timeout = a.options.DefaultTimeout
		}
		var ctx context.Context
		var cancel context.CancelFunc
		if timeout > 0 {
			ctx, cancel = context.WithTimeout(a.runContext(), timeout)
		} else {
			ctx, cancel = context.WithCancel(a.runContext())
		}
		a.activeCancel = cancel
		input := a.claimLocked(session.InboxNextTurn, turn)
		a.mu.Unlock()
		reason, err := a.runTurn(ctx, turn, input)
		a.mu.Lock()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		cancel()
		a.activeCancel = nil
		if err != nil {
			reason = endReason(err)
			_, _ = a.log.Append(session.AgentErrorData{Message: err.Error(), Pkg: "pkg/agent"})
		} else if reason == session.ReasonFinished {
			_, _ = a.log.Append(session.TurnStoppingData{Reason: "finished"})
		}
		_, _ = a.log.Append(session.TurnEndData{Turn: turn, Reason: reason})
	}
	a.status = StatusIdle
	_, _ = a.log.Append(session.AgentStatusData{Status: string(StatusIdle)})
	close(a.idleCh)
}

func (a *Agent) claimLocked(target session.InboxTarget, turn uint64) []UserMessage {
	a.wakeStep = false
	return a.inbox.Claim(a.log, target, turn)
}

func (a *Agent) runTurn(ctx context.Context, turn uint64, input []UserMessage) (reason session.TurnEndReason, err error) {
	// User-supplied hooks, adapters and resolvers execute on the driver.
	// Close any open step when one panics so later turns can still run.
	defer func() {
		if recovered := recover(); recovered != nil {
			if step, open := a.log.OpenStep(); open {
				_, _ = a.log.Append(session.StepEndData{Turn: turn, Step: step})
			}
			err = fmt.Errorf("agent: step panicked: %v", recovered)
		}
	}()
	for step := uint64(1); ; step++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if step > 1 {
			a.mu.Lock()
			if ctx.Err() != nil {
				a.mu.Unlock()
				return "", ctx.Err()
			}
			input = a.claimLocked(session.InboxNextStep, turn)
			a.mu.Unlock()
		}
		route, adapter, hook := a.captureStep()
		if hook != nil {
			decision, err := hook(ctx, turn, step, input)
			if err != nil {
				return "", err
			}
			_, _ = a.log.Append(session.AgentPreStepData{Blocked: decision.Kind != "enter", StartsRequestSeries: decision.Kind == "enter" && decision.StartsRequestSeries})
			switch decision.Kind {
			case "reject":
				return session.ReasonBlocked, nil
			case "enter":
				input = decision.Messages
			default:
				return "", fmt.Errorf("agent: invalid pre-step decision %q", decision.Kind)
			}
		}
		if step == 1 && len(input) == 0 {
			return session.ReasonCompleted, nil
		}
		for _, msg := range input {
			if _, err := a.log.Append(session.UserMessageData{Content: msg.Content, Source: msg.Source}); err != nil {
				return "", err
			}
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		a.maybeCompact(ctx)
		if _, err := a.log.Append(session.StepStartData{Turn: turn, Step: step}); err != nil {
			return "", err
		}
		more, err := a.runStep(ctx, route, adapter)
		_, endErr := a.log.Append(session.StepEndData{Turn: turn, Step: step})
		if err != nil {
			return "", err
		}
		if endErr != nil {
			return "", endErr
		}
		_, steering := a.inbox.counts()
		if !more && steering == 0 {
			return session.ReasonFinished, nil
		}
		if limit := a.options.MaxSteps; limit > 0 && step >= uint64(limit) {
			return "", fmt.Errorf("agent: step limit reached (%d)", limit)
		}
	}
}

func (a *Agent) captureStep() (ModelSelection, llm.LLMAdapter, PreStepFunc) {
	route := ModelSelection{Provider: a.options.Provider, Model: a.options.Model, ReasoningEffort: a.options.ReasoningEffort}
	selection := a.selection.Capture()
	if selection != nil {
		route = *selection
	}
	a.mu.Lock()
	adapter, hook := a.adapter, a.preStep
	registered, ok := a.providers[route.Provider]
	a.mu.Unlock()
	if route.Provider != "" {
		if ok {
			adapter = registered
		} else if adapter == nil || route.Provider != adapter.Name() {
			adapter = nil
		}
	}
	if route.Provider == "" && adapter != nil {
		route.Provider = adapter.Name()
	}
	if route.Model == "" {
		route.Model = "deepseek-chat"
	}
	return route, adapter, hook
}

// runStep uses one captured provider and request for the full retry series.
func (a *Agent) runStep(ctx context.Context, route ModelSelection, adapter llm.LLMAdapter) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if adapter == nil {
		return false, fmt.Errorf("agent: LLM adapter missing for provider %q", route.Provider)
	}
	_, _ = a.log.Append(session.AgentRequestData{Provider: route.Provider, Model: route.Model})
	system := ""
	if a.sys != nil {
		system = a.sys.Assemble()
	}
	ro, ok := adapter.(llm.ReadOnlyAdapter)
	share := ok && ro.ReadOnlyRequests()
	schemas, err := a.toolSchemas(share)
	if err != nil {
		return false, err
	}
	messages := a.history.read(a.log, share)
	if cfg := a.options.Retry; cfg != nil {
		adapter = llm.NewRetryMiddleware(adapter, *cfg, func(d session.LLMRetryData) { _, _ = a.log.Append(d) })
	}
	var calls []*llm.ToolCall
	oversized := false
	var text, reasoning strings.Builder
	usage, err := adapter.Chat(ctx, llm.ChatRequest{
		Model: route.Model, System: system, Messages: messages, Tools: schemas,
		MaxTokens: a.options.MaxTokens, ReasoningEffort: route.ReasoningEffort,
	}, func(chunk llm.StreamChunk) {
		switch chunk.Kind {
		case llm.ChunkText:
			text.WriteString(chunk.Text)
			_, _ = a.log.Append(session.AssistantChunkData{Text: chunk.Text})
		case llm.ChunkReasoning:
			reasoning.WriteString(chunk.Reasoning)
			_, _ = a.log.Append(session.AssistantReasoningData{Text: chunk.Reasoning})
		case llm.ChunkToolCall:
			if limit := a.options.MaxToolCallsPerStep; limit > 0 && len(calls) >= limit {
				oversized = true
				return
			}
			if chunk.ToolCall != nil {
				calls = append(calls, chunk.ToolCall)
			}
		}
	})
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		_, _ = a.log.Append(session.LLMDoneData{
			PromptTokens:          usage.PromptTokens,
			CompletionTokens:      usage.CompletionTokens,
			PromptCacheHitTokens:  usage.PromptCacheHitTokens,
			PromptCacheMissTokens: usage.PromptCacheMissTokens,
		})
	} else {
		_, _ = a.log.Append(session.LLMErrorData{Kind: string(llm.ClassifyLlmError(err).Kind), Error: err.Error()})
	}
	var batch []invocation
	var ids []string
	if err == nil && oversized {
		err = fmt.Errorf("agent: tool call limit exceeded (%d)", a.options.MaxToolCallsPerStep)
	}
	if err == nil && len(calls) > 0 {
		batch, ids, err = a.prepareCalls(calls)
	}
	if text.Len() > 0 || reasoning.Len() > 0 || len(ids) > 0 {
		if _, appendErr := a.log.Append(session.AssistantMessageData{Content: text.String(), Reasoning: reasoning.String(), ToolCallIDs: ids}); appendErr != nil {
			return false, appendErr
		}
	}
	if err != nil {
		return false, fmt.Errorf("llm step failed: %w", err)
	}
	if len(batch) == 0 {
		return false, nil
	}
	return true, a.executeBatch(ctx, batch)
}

// toolSchemas exports the registered tool definitions in deterministic order.
func (a *Agent) toolSchemas(share bool) ([]llm.ToolSchema, error) {
	if a.pipeline == nil {
		return nil, nil
	}
	if share && a.schemaVersion == a.pipeline.ToolVersion() {
		return a.schemas, nil
	}
	var out []llm.ToolSchema
	for _, tool := range a.pipeline.Tools() {
		params := map[string]any{"type": "object", "properties": map[string]any{}}
		if tool.Schema != nil {
			data, err := json.Marshal(tool.Schema)
			if err != nil {
				return nil, fmt.Errorf("agent: tool %q schema: %w", tool.Name, err)
			}
			if err := json.Unmarshal(data, &params); err != nil {
				return nil, err
			}
		}
		out = append(out, llm.ToolSchema{Name: tool.Name, Description: tool.Description, Parameters: params})
	}
	if share {
		a.schemaVersion = a.pipeline.ToolVersion()
		a.schemas = out
	}
	return out, nil
}

// findTool resolves a tool through the injected resolver, or returns nil if none is installed.
func (a *Agent) findTool(name string) *tools.Tool {
	a.mu.Lock()
	provider := a.toolProvider
	a.mu.Unlock()
	if provider != nil {
		return provider(name)
	}
	if a.pipeline != nil {
		return a.pipeline.Lookup(name)
	}
	return nil
}

func endReason(err error) session.TurnEndReason {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return session.ReasonAborted
	}
	return session.ReasonInterrupted
}
