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
	"slices"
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
	stop      stopPolicy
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
	onceCtx      context.Context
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
	o.DeferredTools = slices.Clone(o.DeferredTools)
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
		history:   requestHistory{maxResultRunes: opts.MaxToolResultRunes, maxHistoryRunes: opts.MaxToolHistoryRunes, maxTurns: opts.MaxHistoryTurns},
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
	return a.compact(ctx, false)
}

func (a *Agent) compact(ctx context.Context, overflow bool) bool {
	a.mu.Lock()
	compactor := a.compactor
	a.mu.Unlock()
	if compactor == nil {
		return false
	}
	a.history.update(a.log)
	if !overflow && !compactor.OverBudget(a.history.tokens) {
		return false
	}
	events := a.log.EventsAfter(a.history.series)
	var res compaction.Result
	var err error
	if overflow || a.history.maxHistoryRunes > 0 {
		// Measure savings against the actual model-facing previews. A
		// summarizer should not reintroduce content dropped by the budget.
		a.history.limitResults(events)
	}
	if overflow {
		res, err = compactor.CompactOverflow(ctx, events)
	} else {
		res, err = compactor.Compact(ctx, events)
	}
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
		a.onceCtx = nil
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
		ctx, cancel := turnContext(a.runContext(), a.onceCtx, timeout)
		a.onceCtx = nil
		a.activeCancel = cancel
		input := a.claimLocked(session.InboxNextTurn, turn)
		stop := a.stop
		a.mu.Unlock()
		reason, err := a.runTurn(ctx, turn, input, stop)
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
	a.onceCtx = nil
	_, _ = a.log.Append(session.AgentStatusData{Status: string(StatusIdle)})
	close(a.idleCh)
}

func (a *Agent) claimLocked(target session.InboxTarget, turn uint64) []UserMessage {
	a.wakeStep = false
	return a.inbox.Claim(a.log, target, turn)
}

func (a *Agent) runTurn(ctx context.Context, turn uint64, input []UserMessage, stop stopPolicy) (reason session.TurnEndReason, err error) {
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
	var feedback string
	var continuations int
	var state turnTools
	discovery, err := newDiscovery(a.pipeline, a.options.DeferredTools)
	if err != nil {
		return "", err
	}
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
			if len(input) != 0 {
				state.failures = failureGuard{}
			}
			// Keep feedback local to this turn. Cancellation, refusal or a
			// step limit must never queue it for an unrelated follow-up.
			if feedback != "" {
				input = append([]UserMessage{{Source: "before_stop", Content: feedback}}, input...)
				feedback = ""
			}
		}
		route, adapter, hook := a.captureStep()
		stepCtx := ctx
		if hook != nil {
			decision, err := hook(ctx, turn, step, input)
			if err != nil {
				return "", err
			}
			if decision.Kind != "enter" {
				_, _ = a.log.Append(session.AgentPreStepData{Blocked: true})
				if decision.Kind == "reject" {
					return session.ReasonBlocked, nil
				}
				return "", fmt.Errorf("agent: invalid pre-step decision %q", decision.Kind)
			}
			for _, name := range decision.AllowedTools {
				if name == SearchToolsName && discovery != nil {
					continue
				}
				if a.pipeline == nil || a.pipeline.Lookup(name) == nil {
					_, _ = a.log.Append(session.AgentPreStepData{Blocked: true})
					return "", fmt.Errorf("agent: unregistered tool %q in step allowlist", name)
				}
			}
			if decision.StartsRequestSeries {
				discovery, err = newDiscovery(a.pipeline, a.options.DeferredTools)
				if err != nil {
					return "", err
				}
			}
			_, _ = a.log.Append(session.AgentPreStepData{
				StartsRequestSeries: decision.StartsRequestSeries,
				AllowedTools:        slices.Clone(decision.AllowedTools),
			})
			input = decision.Messages
			stepCtx = tools.WithAllowedTools(ctx, decision.AllowedTools)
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
		outcome, err := a.runStep(stepCtx, route, adapter, discovery, &state)
		_, endErr := a.log.Append(session.StepEndData{Turn: turn, Step: step})
		if err != nil {
			return "", err
		}
		if endErr != nil {
			return "", endErr
		}
		_, steering := a.inbox.counts()
		if !outcome.calledTools && steering == 0 {
			feedback, err = stop.review(stepCtx, StopAttempt{
				Turn: turn, Step: step, Answer: outcome.answer, Continuations: continuations,
			})
			if err != nil {
				return "", err
			}
			if feedback == "" {
				if _, waiting := a.inbox.counts(); waiting == 0 {
					return session.ReasonFinished, nil
				}
			} else {
				continuations++
			}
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

type stepOutcome struct {
	calledTools bool
	answer      string
}

type turnTools struct {
	failures failureGuard
	calls    int
}

// runStep uses one captured provider and request for the full retry series.
func (a *Agent) runStep(ctx context.Context, route ModelSelection, adapter llm.LLMAdapter, discovery *discovery, state *turnTools) (stepOutcome, error) {
	if err := ctx.Err(); err != nil {
		return stepOutcome{}, err
	}
	if adapter == nil {
		return stepOutcome{}, fmt.Errorf("agent: LLM adapter missing for provider %q", route.Provider)
	}
	_, _ = a.log.Append(session.AgentRequestData{Provider: route.Provider, Model: route.Model})
	system := ""
	if a.sys != nil {
		system = a.sys.Assemble()
	}
	turnLimit := a.options.MaxToolCallsPerTurn
	atLimit := turnLimit > 0 && state.calls >= turnLimit
	if atLimit {
		system += "\n\nThe tool budget is exhausted. Give the best supported final answer, noting any incomplete work. Do not call tools."
	} else if hint := state.failures.feedback(); hint != "" {
		system += "\n\n" + hint
	}
	if state.failures.exhausted() || atLimit {
		ctx = tools.WithAllowedTools(ctx, []string{})
	}
	ctx, search := discovery.step(ctx)
	ro, ok := adapter.(llm.ReadOnlyAdapter)
	share := ok && ro.ReadOnlyRequests()
	schemas, err := a.requestSchemas(ctx, share, search)
	if err != nil {
		return stepOutcome{}, err
	}
	req := llm.ChatRequest{
		Model: route.Model, System: system, Messages: a.history.read(a.log, share), Tools: schemas,
		MaxTokens: a.options.MaxTokens, ReasoningEffort: route.ReasoningEffort,
	}
	var calls []*llm.ToolCall
	oversized := false
	var text, reasoning strings.Builder
	usage, err := a.chat(ctx, adapter, req, search, func(chunk llm.StreamChunk) {
		switch chunk.Kind {
		case llm.ChunkText:
			text.WriteString(chunk.Text)
			_, _ = a.log.Append(session.AssistantChunkData{Text: chunk.Text})
		case llm.ChunkReasoning:
			reasoning.WriteString(chunk.Reasoning)
			_, _ = a.log.Append(session.AssistantReasoningData{Text: chunk.Reasoning})
		case llm.ChunkToolCall:
			if turnLimit > 0 && len(calls) >= turnLimit-state.calls {
				oversized = true
				return
			}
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
		if turnLimit > 0 && len(calls) >= turnLimit-state.calls {
			err = fmt.Errorf("agent: turn tool call limit exceeded (%d)", turnLimit)
		}
	}
	if err == nil && len(calls) > 0 && state.failures.exhausted() {
		err = errors.New("agent: tool call after consecutive tool failure limit")
	}
	if err == nil && len(calls) > 0 {
		batch, ids, err = a.prepareCalls(calls)
	}
	if text.Len() > 0 || reasoning.Len() > 0 || len(ids) > 0 {
		if _, appendErr := a.log.Append(session.AssistantMessageData{Content: text.String(), Reasoning: reasoning.String(), ToolCallIDs: ids}); appendErr != nil {
			return stepOutcome{}, appendErr
		}
	}
	if err != nil {
		return stepOutcome{}, fmt.Errorf("llm step failed: %w", err)
	}
	if len(batch) == 0 {
		return stepOutcome{answer: text.String()}, nil
	}
	if search != nil {
		for i := range batch {
			if batch[i].data.Tool == SearchToolsName {
				batch[i].resolved, batch[i].tool = true, search
			}
		}
	}
	if err := a.executeBatch(ctx, batch); err != nil {
		return stepOutcome{}, err
	}
	discovery.observe(batch)
	state.calls += len(batch)
	state.failures.observe(batch, a.options.MaxConsecutiveToolFailures)
	return stepOutcome{calledTools: true}, nil
}

func (a *Agent) requestSchemas(ctx context.Context, share bool, search *tools.Tool) ([]llm.ToolSchema, error) {
	schemas, err := a.stepSchemas(ctx, share)
	if err != nil || search == nil {
		return schemas, err
	}
	schema, err := describeTool(search)
	if err != nil {
		return nil, err
	}
	return append(slices.Clip(schemas), schema), nil
}

func describeTool(tool *tools.Tool) (llm.ToolSchema, error) {
	params := map[string]any{"type": "object", "properties": map[string]any{}}
	if tool.Schema != nil {
		data, err := json.Marshal(tool.Schema)
		if err != nil {
			return llm.ToolSchema{}, fmt.Errorf("agent: tool %q schema: %w", tool.Name, err)
		}
		if err := json.Unmarshal(data, &params); err != nil {
			return llm.ToolSchema{}, err
		}
	}
	return llm.ToolSchema{Name: tool.Name, Description: tool.Description, Parameters: params}, nil
}

// Cache only the complete registry. Never mutate a previously shared slice.
func (a *Agent) stepSchemas(ctx context.Context, share bool) ([]llm.ToolSchema, error) {
	if a.pipeline == nil {
		return nil, nil
	}
	scoped := tools.HasToolScope(ctx)
	if share && a.schemaVersion == a.pipeline.ToolVersion() {
		if !scoped {
			return a.schemas, nil
		}
		return slices.DeleteFunc(slices.Clone(a.schemas), func(s llm.ToolSchema) bool {
			return !tools.ToolAllowed(ctx, s.Name)
		}), nil
	}
	var out []llm.ToolSchema
	for _, tool := range a.pipeline.Tools() {
		if scoped && !tools.ToolAllowed(ctx, tool.Name) {
			continue
		}
		schema, err := describeTool(tool)
		if err != nil {
			return nil, err
		}
		out = append(out, schema)
	}
	if share && !scoped {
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
