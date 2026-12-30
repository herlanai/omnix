# Running an agent

[Documentation](README.md) · [简体中文](../zh-CN/agent.md) · [Tools](tools.md)

An `Agent` runs model requests and tool calls inside your Go process. Its constructor takes a session log, an adapter, and optional prompt/tool components. The log is in memory; attaching storage is a separate host responsibility.

## Start with an offline adapter

Use the Go version in [`go.mod`](../../go.mod). Save this complete program as `/tmp/omnix-agent-guide.go`, then run `go run /tmp/omnix-agent-guide.go` from the repository root. It needs no credentials or network connection.

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
)

type offlineAdapter struct{}

func (offlineAdapter) Name() string { return "offline" }

func (offlineAdapter) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if err := ctx.Err(); err != nil {
		return llm.Usage{}, err
	}
	emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "Hello from the offline adapter."})
	emit(llm.StreamChunk{Kind: llm.ChunkDone})
	return llm.Usage{}, nil
}

func main() {
	id := brand.NewSessionID("offline-guide")
	log := session.NewSessionLog(id)
	a := agent.NewAgent(id, log, nil, nil, offlineAdapter{}, agent.AgentOptions{
		DefaultTimeout: 5 * time.Second,
	})
	defer a.Dispose()

	if err := a.Run("Hello"); err != nil {
		panic(err)
	}
	waitCtx, stopWaiting := context.WithTimeout(context.Background(), 10*time.Second)
	defer stopWaiting()
	if err := a.WhenIdle(waitCtx); err != nil {
		a.Cancel(agent.CancelUser)
		panic(err)
	}

	// Idle is a lifecycle state, not a successful execution result.
	for _, event := range log.Events() {
		switch data := event.Data.(type) {
		case session.AssistantMessageData:
			fmt.Println(data.Content)
		case session.AgentErrorData:
			fmt.Printf("execution error: %s\n", data.Message)
		case session.TurnEndData:
			fmt.Printf("turn %d: %s\n", data.Turn, data.Reason)
		}
	}
}
```

The output is `Hello from the offline adapter.` followed by `turn 0: finished`. The current loop uses `ReasonFinished`, whose value is `finished`; the separately defined `ReasonCompleted` has a different value.

## Build the application boundary

[`NewAgent`](../../pkg/agent/agent.go) receives `(id, log, prompt, pipeline, adapter, options...)`. Pass a valid log and the same session ID used to create it. The prompt assembler and pipeline may be nil. A nil adapter is accepted at construction but fails when a step executes.

The [`LLMAdapter`](../../pkg/llm/llm.go) interface has two methods: `Name` and `Chat`. `Chat` receives a request, emits ordered chunks through a callback, and returns usage or an error. Deliver callbacks sequentially and stop calling them before returning. Implement cancellation using the supplied context.

The built-in network adapter is [`provider_deepseek`](../../pkg/llm/provider_deepseek/deepseek.go). [`examples/chat`](../../examples/chat/main.go) demonstrates credentials and direct provider requests. Use `RegisterProvider(name, adapter)` for additional services. A nonempty `AgentOptions.Provider` must match a registered name or the constructor adapter’s `Name()`. Unknown routes interrupt the step.

`Model`, `MaxTokens`, and `ReasoningEffort` populate requests; an empty model currently defaults to `deepseek-chat`. A [tool pipeline](tools.md) supplies model-visible tool schemas and execution lookup. Finish configuration before submitting work; do not mutate the pipeline or tool definitions during execution.

## Submit and wait

`Run` starts the worker lazily and queues one turn. `Followup` queues another turn; it does not inject input into an active model stream. The worker processes turns serially, and each turn may contain multiple model/tool steps.

A successful submission means accepted, not completed. Handle `agent.ErrTurnQueueFull` and `agent.ErrDisposed` with `errors.Is`. The queue is bounded, but concurrent draining means callers should not rely on a fixed number of accepted submissions.

Call `WhenIdle(ctx)` after successful submission. It waits for accepted work in the current busy period; later submissions can start a new busy period. Its return value only describes waiting, not whether the model or tools succeeded.

## Control execution lifetime

| Method | Behavior |
|---|---|
| `SetRunContext(parent, timeout)` | Supplies the parent and timeout used when a turn starts. Nonpositive timeout falls back to `DefaultTimeout`; with both zero, only parent cancellation applies. |
| `Cancel(cause)` | Cancels the active execution and discards queued requests. |
| `CancelWithOptions(cause, agent.CancelOptions{KeepInbox: true})` | Cancels active execution while preserving queued requests. |
| `Dispose()` | Closes the agent permanently, cancels work, and waits for the worker. Repeated and concurrent calls are supported. |

A timeout of the context passed to **WhenIdle** only stops waiting. To stop execution, call `Cancel` or cancel the parent supplied through `SetRunContext`. A canceled parent also affects later turns using that same parent.

Cancellation is cooperative. A tool or adapter that ignores its context can delay `Dispose` indefinitely. Do not call `Dispose` synchronously from the agent's own tool callback: it waits for the worker that is currently executing that callback.

## Read results and failures

Read `log.Events()` after waiting, and inspect concrete event payloads:

- `AssistantMessageData` contains accumulated assistant text and reasoning; partial text received before cancellation is retained.
- `ToolResultData` contains `IsError` and output text. Tool failure normally becomes input for another model step rather than immediately failing the whole turn.
- `AgentErrorData` records execution failures. `TurnEndData.Reason` is currently `finished` for normal completion, `aborted` for cancellation/deadline errors, and `interrupted` for other execution errors.

When calling an adapter directly, `Chat` returns its error. Use `errors.As` to inspect `*llm.LlmFailure` and `errors.Is` for wrapped context errors. The agent's persisted error event is text, not the original Go error object.

Reusing the same log lets a new driver see prior conversation events, including tool calls and results. Do not run two drivers concurrently against one log. A loaded event slice is not automatically a runnable `SessionLog`; storage, restoration, checkpoints, and restart orchestration belong to the host. Treat returned event payloads as read-only.

## Step control and budgets

The [offline example](../../examples/harness/main.go) combines two providers in one turn. The queue and step design follows the [DeepSeek Harness agent loop](https://github.com/deepseek-ai/deepseek-harness/blob/741a7ae1a55f760398cf93ae3fd9dbd97cb07e90/packages/core/agent-loop/src/agent.ts).

- `Steer(text)` adds input at the next step boundary and wakes an idle agent. `Inject(text)` only queues input. A new turn claims all step inputs followed by one turn input. Queue changes are logged. `Resume()` wakes unclaimed work on a restored log. The host owns storage and repair of incomplete turns.
- `SetPreStep` can rewrite input or reject a step. Rejection ends the turn as `blocked`. Empty initial input ends it as `completed`. Set `StartsRequestSeries` to start model history at the admitted input while retaining the audit log. Redact before submission because the queue records input before this hook runs.
- `SelectModel(&agent.ModelSelection{Provider: "report", Model: "summary"})` selects future steps. Nil restores constructor settings. The route is captured before the hook and retained across retries. Configure routes again on a new agent.
- `MaxParallelToolCalls` defaults to serial execution. Above one, consecutive `ParallelSafe` calls may overlap. Other tools run alone. Results are logged in request order. All middleware and marked tools must support concurrency. Keep dependent operations serial.
- `MaxSteps` caps model steps per turn. `MaxToolCallsPerStep` rejects oversized batches before execution. Exceeding either interrupts the turn. `MaxToolResultRunes` limits each model-facing result in Unicode code points and preserves the full log. Zero disables each limit.
- Pass a pointer to an `llm.DefaultRetryConfig()` value via `AgentOptions.Retry` to retry overload or rate limits before any stream output. Retries are disabled by default. Inspect `llm/retry`, `llm/error` and `llm/done` for attempts, failure kinds and usage. Tools are never automatically retried.
- Enable offline summaries with `SetCompactor(compaction.New(cfg, nil))`. Passing `&compaction.LLMEngine{Adapter: adapter, Model: model}` explicitly sends prior conversation and tool inputs and outputs to that model and may incur charges. Summary usage is separate from main request telemetry. Failures keep the original context. The estimated threshold protects the latest user instruction and paired tool calls.

### Bound tool history

After per-result limits, `AgentOptions.MaxToolHistoryRunes` caps the combined tool result text per request in Unicode code points. Zero leaves it unlimited. Recent results take priority. Older contents may shrink to an ellipsis or, for tiny budgets, an empty string. Call IDs, error flags and original events remain intact. The limit also applies to retries and history sent for summarization. It excludes prompts, tool arguments and other conversation text. See the [offline measurement](../../pkg/agent/history_budget_test.go).

### Review a proposed finish

Install a host check with [SetBeforeStop](../../pkg/agent/stop.go). Each turn captures the callback and continuation limit at its start. When the model requests no tools and no steering input awaits processing, the hook receives a `StopAttempt` with the turn, step, proposed answer and number of prior continuations.

- Return `("", nil)` to accept. Nonblank feedback and a nil error request another step in the same turn. The original deadline, `MaxSteps`, step permissions and pre-step hook still apply. Feedback is recorded as a user-role message with source `before_stop`. Send only trusted instructions here. Keep untrusted diagnostics in tool results.
- An error or a veto beyond the continuation limit interrupts the turn. A zero limit interrupts on the first veto. Set the hook to nil to remove it.
- Rejected answers remain in the log. Check the accepted result before showing a final answer, as in the [coding task runner](coding.md).

## Choose tools per step

Set `PreStepDecision.AllowedTools` in `SetPreStep`. For example, use `[]string{"list_files", "search_files", "read_file"}` for the first step of a [coding agent](coding.md) to inspect a workspace before editing. Use registered names only. Unknown entries interrupt the turn before a request is sent. An empty slice `[]string{}` disables all tools. Nil inherits normal access. Decide afresh for each step. The `agent/pre-step` event records the selection.

The allowlist covers model-visible schemas, pipeline execution and nested calls through `run_code`. Disallowed calls return paired error results so the model can adjust. Use `tools.WithAllowedTools(ctx, names)` on a parent context to set an upper bound. Child scopes can only narrow it. The policy controls names. Hosts still control the operations each tool can perform.

## Recover from a context rejection

Inspired by [Pi's overflow handling](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/src/core/agent-session.ts), `AgentOptions.RecoverContextOverflow = true` permits one extra, shorter request per step. This option defaults to off. The attempt is independent of rate-limit and overload backoff, appears as `llm/retry` and may incur additional charges.

1. Recovery requires an explicit `llm.FailContextOverflow`, no emitted chunks and a live context.
2. A compactor installed with `SetCompactor` can summarize older history below its normal threshold. It still protects the latest instruction, `KeepTail` and paired tool calls. The summary must lower estimated usage.
3. Without a usable summary, the retry copy caps each long tool result at 1,024 Unicode code points, preserving both ends and call IDs. If nothing shrinks, the original failure stands. The retry preserves the model, system prompt and tool scope. Previously executed tools are never replayed.

The DeepSeek adapter delivers tool calls only after receiving `[DONE]` and validating the full batch. Premature EOF, malformed frames and length stops fail the request. Unclassified HTTP 400/422 responses map to `unknown` and do not trigger compaction.

## Verify the contract

See the [agent implementation](../../pkg/agent/agent.go), [lifecycle and replay tests](../../pkg/agent/agent_test.go), and [offline tool-loop example](../../examples/agent_loop/main.go).

```sh
go test ./pkg/agent
go run ./examples/agent_loop
```
