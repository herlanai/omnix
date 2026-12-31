# omnix

**An embeddable Go runtime for stateful, tool-using AI agents.**

[English](README.md) · [简体中文](README.zh-CN.md)

omnix brings the agent loop, tool execution, and replayable session state into your Go process. It combines an append-only event log with derived projections, a four-stage tool pipeline, and a streaming DeepSeek adapter. Planning, persistence, subagents, and workflows are available as separate packages.

The project is under active development. Start with the local examples, then assemble the components your application needs.

## What you can build

- **Agents with inspectable history.** Record turns, model responses, tool calls, and results as session events; derive current state or replay a stored conversation.
- **Tools with execution policies.** Validate arguments and apply approval decisions, restrictions, timeouts, and result processing through middleware.
- **Stateful planning.** Track goals, todos, and plan mode alongside the conversation; expose selected planning tools to the model.
- **Go application integrations.** Supply an LLM adapter, register tools, choose persistence, and compose subagents or workflows within your application.

## Quick start

Requires **Go 1.26.6 or later**. SQLite support uses `github.com/liustack/sqlite`.

```bash
git clone https://github.com/herlanai/omnix.git
cd omnix
go run ./examples/agent_loop
go run ./examples/tutorial
```

Both examples run without a model API key. Try `go run ./examples/agent_loop -timezone Asia/Shanghai`. The first turn calls the [clock](docs/en/tools.md#get-the-current-time). The second reuses that reading to calculate the time 90 minutes later. Add `-single` for the first turn's event trace. The tutorial covers sessions and projections. Its goal-tool section currently prints `GOAL_NOT_FOUND` because no goal has been created.

To add omnix to an existing Go module:

```bash
go get github.com/herlanai/omnix
```

### Create a session

Session events are the source of truth. Enable incremental projections when reading state repeatedly as new events arrive.

```go
package main

import (
	"fmt"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/session"
)

func main() {
	log := session.NewSessionLog(brand.NewSessionID("hello"))
	log.EnableIncrementalProjection()

	if _, err := log.Append(session.UserMessageData{Content: "Hello, omnix!"}); err != nil {
		panic(err)
	}

	for _, message := range log.Projection().Messages {
		fmt.Printf("%s: %s\n", message.Role, message.Content)
	}
}
```

Output:

```text
user: Hello, omnix!
```

### Run an agent

The [agent-loop example](examples/agent_loop/main.go) passes a `SessionLog`, system prompt, tool `Pipeline`, and `llm.LLMAdapter` to `agent.NewAgent`. For a [multi-turn conversation](docs/en/agent-runtime.md), create `chat := harness.New(a)` once and reuse `chat.Run(ctx, prompt)`. Each call waits for one turn and returns its answer, tool counts, usage and events. The caller owns `a.Dispose()`.

For direct control of asynchronous execution, use the Agent methods below.

1. Configure the adapter, tools, and middleware before starting the agent.
2. Set the execution context with `SetRunContext`.
3. Submit input with `Run` or `Followup`; their return value reports whether the input was accepted.
4. Use `WhenIdle(ctx)` to wait for accepted work to finish. Inspect session events for model/tool errors and turn completion reasons.
5. Call `Cancel` to stop active work, and `Dispose` when the agent is no longer needed.

A timeout on `WhenIdle` stops waiting. Execution cancellation is controlled by the run context or `Cancel`. Tool implementations must honor their context.

### Try the coding agent

```sh
go run ./examples/coding
```

The [coding task runner](pkg/coding/task.go) locates Go declarations, validates multi-file patches and checks the final edits with host-approved commands. The offline demo reproduces a failing regression test, fixes two files and reruns the test before accepting an answer.

Supply `-root` and a task to use DeepSeek. Live mode defaults to read-only. Use `-write` to enable edits and `-go-test` separately to authorize and require project tests. Tests can run model-generated code. Review [workspace and execution permissions](docs/en/coding.md) first. See the [100-project survey and measurements in Chinese](docs/agent-harness-100.md) for design references.

### Coordinate agents with project skills

```sh
go run ./examples/skill_order
```

Two agents read client and server code in parallel. The host verifies their citations before a reviewer compares the routes without file access. This demo runs offline. See [project skills and multi-stage orders](docs/en/skill-orders.md) for model planning, tool permissions and retrying failed stages.

### Evaluate agent behavior

Run `go run ./examples/agent_eval -chat` and open [Agent Lab](http://127.0.0.1:7820/). Ask a follow-up or run one of **27 cases** to inspect tool calls and grading checks. The first build uses Node.js 24 and pnpm 10. Select the offline demo to try it without model charges.

- [Knowledge search](http://127.0.0.1:7820/?tool=knowledge) starts with local sample documents. Expand a reference to check the passage. The [retrieval guide](docs/en/knowledge.md) covers local files and RAGFlow. Selecting RAGFlow sends queries to that server even in offline mode.
- [3D modeling](http://127.0.0.1:7820/?tool=model3d) lets you build a rocket, vase or flange locally, inspect the mesh, edit the parameters and download GLB, STL, OBJ or JSON. See the [modeling guide](docs/en/model3d.md).
- [Computer Use](http://127.0.0.1:7820/?tool=computer_use) runs in isolated Chrome or Playwright Chromium. Select **离线试跑** to review actions and screenshots. For a [native macOS window](docs/en/computer-use.md), first run `go run ./examples/computer_use` to check permissions.

For a batch run, list the cases and check the suite offline.

```sh
go run ./examples/agent_eval -list
go run ./examples/agent_eval
```

Set `app_key` in `examples/agent_eval/config.local.json` to use DeepSeek in the chat page or run `go run ./examples/agent_eval -live -suite smoke`. Both use paid API calls. The [evaluation guide](docs/en/agent-eval.md) covers setup, full runs, failure analysis and comparisons against an earlier report.

### Try the DeepSeek adapter

The chat example makes live API requests and requires your own credentials:

```bash
export DEEPSEEK_API_KEY="your-api-key"
export DEEPSEEK_MODEL="deepseek-chat"
go run ./examples/chat
```

`DEEPSEEK_MODEL` defaults to `deepseek-chat`. The initial response demonstrates direct streaming. Interactive follow-ups use an Agent with `get_current_time`. Try asking “What day is it in Tokyo?” or “How many hours until midnight in New York?”

## How it fits together

```text
Application input
       |
       v
Agent turn / step loop <----> LLM adapter
       |                         |
       |                    Tool requests
       |                         v
       |        pre -> execute -> post -> result
       |                         |
       +------ session events ---+
                    |
                    v
             Append-only log
              /           \
       Projections     Persistence
```

A turn can contain several model/tool steps. Events preserve what happened, projections expose the current view, and persistence stores history for later loading and replay. Surface replacements let compaction change the visible history while retaining source events.

## Packages

| Area | Packages | Purpose |
| --- | --- | --- |
| Runtime | [`agent`](pkg/agent), [`harness`](pkg/harness), [`session`](pkg/session), [`eventbus`](pkg/eventbus) | Multi-turn execution, event history, projections, notifications |
| Coding | [`coding`](pkg/coding) | Coding tasks, declaration lookup, batch edits, version checks and test feedback |
| Model access | [`llm`](pkg/llm), [`provider_deepseek`](pkg/llm/provider_deepseek) | Adapter contract, streaming, usage, failure classification |
| Tools | [`tools`](pkg/tools), [`approval`](pkg/approval), [`sandbox`](pkg/sandbox) | Schemas, middleware, access decisions, execution confinement |
| Computer Use | [`computeruse`](pkg/computeruse), [`browser`](pkg/computeruse/browser) | Screenshots, mouse and keyboard input, and authorization for macOS windows and isolated Chromium |
| Knowledge | [`knowledge`](pkg/knowledge), [`ragflow`](pkg/knowledge/ragflow) | Local or remote retrieval, paged passages and citations |
| 3D modeling | [`model3d`](pkg/model3d) | Pure Go mesh construction, inspection, PNG previews and export |
| Planning | [`goal`](pkg/goal), [`todo`](pkg/todo), [`plan`](pkg/plan), [`skills`](pkg/skills) | Goal state, task lists, plan mode, skill discovery |
| Storage | [`persistence`](pkg/persistence), [`sqlite`](pkg/persistence/sqlite), [`storage`](pkg/storage) | JSONL, SQLite/FTS5, scoped storage |
| Composition | [`subagent`](pkg/subagent), [`workflow`](pkg/workflow), [`mcp`](pkg/mcp) | Child-agent interfaces, orchestration, MCP tool bridging |
| Local execution | [`fs`](pkg/fs), [`shell`](pkg/shell), [`subprocess`](pkg/subprocess), [`jobs`](pkg/jobs) | Files, commands, processes, background work |
| Observability | [`telemetry`](pkg/telemetry), [`tokenmeter`](pkg/tokenmeter) | Session metrics, token estimates, budgets |

## Examples

Run each command from the repository root.

| Command | Demonstrates |
| --- | --- |
| `go run ./examples/tutorial` | Events, projections, and goal-tool validation |
| `go run ./examples/coding` | [Coding example](examples/coding) with a failing test, a two-file repair and a passing rerun |
| `go run ./examples/harness` | [Two offline turns](examples/harness/main.go) with a rate-limit retry, parallel lookups, a provider switch and a follow-up using prior results |
| `go run ./examples/agent_loop` | Query the clock and calculate the time 90 minutes later from the same reading |
| `go run ./examples/agent_eval` | [Agent evaluation](docs/en/agent-eval.md) with HTML and JSON reports. Use `-live` for DeepSeek |
| `go run ./examples/agent_eval -chat` | [Agent Lab](http://127.0.0.1:7820/) for conversations, individual cases and interactive tool demos |
| `go run ./examples/knowledge -full` | [Search sample documents](docs/en/knowledge.md) and read matching passages in full |
| `go run ./examples/model3d` | [Generate a rocket](docs/en/model3d.md) in a temporary directory. Use `-sample flange` for a part with holes |
| `go run ./examples/computer_use` | [Check Mac permissions](docs/en/computer-use.md). Add `-test-textedit` for a local Unicode typing trial in a blank document |
| `go run ./examples/usage` | SDK components and JSONL persistence |
| `go run ./examples/todo` | Todo writes and derived state |
| `go run ./examples/workflow` | Sequential and parallel orchestration |
| `go run ./examples/skill_order` | [Project skills](examples/skill_order) with parallel inspection and verified handoffs |
| `go run ./examples/subagent` | Child-agent backends and lifecycle |
| `go run ./examples/sandbox_approval` | Sandbox-mode and approval-policy resolution |
| `go run ./examples/mcp` | MCP tool bridging with an in-memory transport |
| `go run ./examples/chat` | Live DeepSeek streaming; requires an API key |

## Performance

### Local agent turns in a growing session

The [benchmark](pkg/agent/benchmark_test.go) seeds a streamed history in groups of one user message, 98 text chunks and one assistant message. After one warmup turn, it measures 1,000 successive turns from `Run` through `WhenIdle`. Values are medians of five runs on Apple M2 Max, macOS arm64, Go 1.26.6. To reproduce the baseline, copy the same benchmark file into commit `54763b1`.

The read-only offline adapter measures scheduling, history construction and event writes. Initial replay, payload encoding, network latency, model inference and external tools are excluded. Log growth and garbage collection affect timings across sizes.

| Initial events | Baseline/turn | Current/turn | Speedup | Bytes allocated/turn |
| ---: | ---: | ---: | ---: | ---: |
| 1,000 | 346.960 µs | 7.531 µs | 46× | 1,452,866 → 9,958 |
| 10,000 | 969.614 µs | 7.866 µs | 123× | 3,213,077 → 10,722 |
| 100,000 | 4,722.720 µs | 5.650 µs | 836× | 20,901,355 → 16,088 |

```sh
go test ./pkg/agent -run '^$' -bench '^BenchmarkAgentLongSession$' -benchtime=1000x -benchmem -count=5
```

### Events and projections

Recent work reduces allocation in event dispatch, uses merged intervals for visible-history filtering, and removes reflection from incremental preset comparison. Local measurements below are medians of three runs on an Apple M5, macOS arm64, with Go 1.26.2.

| Microbenchmark | Before | After |
| --- | ---: | ---: |
| Dispatch to 16 listeners | 34.17 ns/op; 1 alloc/op | 13.28 ns/op; 0 allocs/op |
| Filter 10,000 events with a replacement range | 215.73 μs/op | 99.27 μs/op |
| Incrementally process 10,000 events | 1.010 ms/op; 21,683 allocs/op | 0.493 ms/op; 1,683 allocs/op |

Results vary with hardware and workload. Event-bus dispatch avoids allocation by copying the listener list during registration and removal, favoring workloads with frequent dispatch and infrequent listener changes.

Reproduce the current benchmarks:

```bash
go test ./pkg/eventbus ./pkg/session -run '^$' \
  -bench 'BenchmarkEmit|BenchmarkEffectiveEvents' -benchmem -count=3
go test ./tests -run '^$' \
  -bench '^BenchmarkIncrementalH04IncrementalPath$' -benchmem -count=3
go test ./tests -run '^$' -bench '^BenchmarkSQLiteSearch$' -benchmem
```

## Development

```bash
gofmt -w examples internal pkg tests
go vet ./...
go test ./...
go test -race ./...
```

Tests include local HTTP/SSE mock servers; the test environment must allow loopback listeners. Keep code comments in English and add regression tests for behavior changes. Measure performance changes with benchmarks separately from functional assertions.

## Implementation scope

The built-in model adapter targets DeepSeek. Register additional `llm.LLMAdapter` implementations with `RegisterProvider` and switch future steps with `SelectModel`. See the [agent guide](docs/en/agent.md).

The host supplies MCP network transports and opts into retries, compaction and concurrent tools. Sandbox enforcement varies by backend, and the Windows implementation contains incomplete enforcement paths. Review the relevant package before relying on it in a deployment.

See [SDK execution behavior and integration boundaries](docs/en/agent.md) for details.

## Documentation

Start with the [English guides](docs/en/README.md) or [简体中文文档](docs/zh-CN/README.md).

- [Runtime architecture](docs/en/architecture.md)
- [Running an agent](docs/en/agent.md)
- [Multi-turn conversations and tool limits](docs/en/agent-runtime.md)
- [Knowledge retrieval and citations](docs/en/knowledge.md)
- [3D modeling](docs/en/model3d.md)
- [Tools and execution policy](docs/en/tools.md)
- [Persisting sessions](docs/en/persistence.md)
- [Usage and performance](docs/en/observability.md)
- [DeepSeek web search and fetch](docs/en/web-tools.md)
- [Ark image generation](docs/en/image-tools.md)
- [Development](docs/en/development.md)

## Origins and license

omnix started from `dsh-go` and draws on the DeepSeek Harness design. This repository develops its own Go implementation and does not claim complete upstream feature parity.

Released under the [MIT License](LICENSE). The original copyright notice is preserved.
