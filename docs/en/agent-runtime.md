# Multi-turn conversations and tool limits

[Guide index](README.md) · [简体中文](../zh-CN/agent-runtime.md) · [Events and hooks](agent.md) · [Runnable example](../../examples/harness/main.go)

Run `go run ./examples/harness` to simulate a rate limit, retry and query two status tools in parallel. The second turn counts successes using the previous results. Run `go run ./examples/agent_loop -timezone Asia/Shanghai` to read the clock once and compute the time 90 minutes later. Both run offline. With credentials configured, use `go run ./examples/chat` for interactive chat.

## Reuse one session

Keep one Agent, SessionLog and [Harness](../../pkg/harness) per conversation. This example assumes the session, prompt, pipeline and adapter from the [Agent guide](agent.md) and a registered clock tool.

```go
a := agent.NewAgent(id, log, sys, pipeline, adapter, agent.AgentOptions{
    MaxSteps: 8, MaxHistoryTurns: 12, MaxToolCallsPerTurn: 12,
    MaxToolCallsPerStep: 4, MaxConsecutiveToolFailures: 3,
    StopBatchOnDenial: true, DefaultTimeout: 30 * time.Second,
})
defer a.Dispose()
chat := harness.New(a)
for _, prompt := range []string{"What time is it in Tokyo?", "What is 90 minutes after that reading?"} {
    result, err := chat.Run(ctx, prompt)
    if err != nil {
        return err
    }
    fmt.Println(result.Answer, result.ToolCalls, result.Usage)
}
```

- `Run` serializes requests. Canceling while queued submits nothing. Once a turn starts, cancellation reaches the adapter and tools. The harness waits for them to exit, so they must honor context cancellation.
- `Answer` contains only a successful final answer. Inspect `Reason`, `Steps`, `ToolFailures` and `Retries` on failure. Use `errors.Is` for deadlines and cancellation. Diagnostic `Events` may contain drafts, arguments and sensitive data. Keep them out of user-facing responses.
- For asynchronous use, pair `a.RunContext(ctx, prompt)` with `a.WhenIdle`. The former returns `agent.ErrBusy` while running, with pending input or with an unfinished turn in the log. Host and caller tool scopes intersect. The request deadline applies to this turn alone. When using a Harness, submit all inputs through the same instance.

## Control history and execution

The following settings are opt-in. Request windows and truncation leave the original log intact.

| Option | Behavior |
|---|---|
| `MaxHistoryTurns` | Keep the last N ended turns plus the current one. Drop whole turns to preserve tool pairs. Combine with `MaxToolResultRunes` and `MaxToolHistoryRunes` for individual and aggregate result text limits. |
| `DeferredTools` | Reveal registered tools on the step following a successful `search_tools` match. Discovery resets on a new turn or request series. Each step still enforces its own permissions. |
| `MaxToolCallsPerTurn` | Count model-issued calls including discovery across steps. Reject an oversized batch before dispatch. Exhausting the budget allows a final response if `MaxSteps` permits it. |
| `MaxConsecutiveToolFailures` | Count consecutive steps in which every call failed. Repeated arguments prompt a correction. The limit permits only a summary. Any success or user steering resets the counter. |
| `StopBatchOnDenial` | Skip pending calls in a batch on explicit middleware denial. In-flight parallel calls may still complete. |

Try `go run ./examples/agent_eval -only tools-discovery`. When deferring `knowledge.SearchName` and `knowledge.ReadName`, include both target names and `agent.SearchToolsName` in explicit allowlists. Leave that search name unregistered in the pipeline. Search returns up to three candidates by default, adjustable from one to five. Invoke a match on a later step.

In [Agent Lab](agent-eval.md), modeling and knowledge chat review proposed answers before stopping. They check for a successful current build or citations from the current retrieval session, respectively. A failed review permits one correction. Unverified drafts stay hidden. Evaluation grades the original responses.

## Design references

Discovery and failure feedback draw on [ADK Go tool search](https://github.com/google/adk-go/blob/a1febbfa2147edb91f0ac581960d9911c74f602e/tool/toolsearch/toolsearch.go), its [retry plugin](https://github.com/google/adk-go/blob/a1febbfa2147edb91f0ac581960d9911c74f602e/plugin/retryandreflect/plugin.go) and the [Noodle loop](https://github.com/poteto/noodle/blob/82d2921c52370f23f29086de81ccfb600939c037/loop/loop_cycle_pipeline.go). Batch denial handling draws on [OpenCode](https://github.com/opencode-ai/opencode/blob/73ee493265acf15fcd8caab2bc8cd3bd375b63cb/internal/llm/agent/agent.go). On-demand access to original content and retrieval limits draw on [Caveman](https://github.com/JuliusBrussee/caveman/blob/95227c7c981aa64e97c2398cb3d704e2612fe4b7/proxy/internal/middleware/recovery.go) and [RAGFlow](https://github.com/infiniflow/ragflow/blob/7b54155add26e3f94b0d1ea71fb36d436e8455d0/internal/handler/mcp_retrieval_budget.go). The options above describe OmniX behavior.
