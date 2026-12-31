# omnix guides

[简体中文](../zh-CN/README.md) · [Project overview](../../README.md)

omnix is an in-process Go SDK for running agents around an event log. Your application supplies the model adapter, tools, persistence, and execution policy. Start with an offline example to understand the lifecycle before connecting a provider.

## Get started

Use Go 1.26.6 or newer, as declared in [go.mod](../../go.mod). To add the SDK to an existing Go module:

```sh
go get github.com/herlanai/omnix
```

For local development, run commands from the repository root:

```sh
go run ./examples/agent_loop
```

This offline demo reads the clock once and uses that result to answer a follow-up. No API key is required. See [multi-turn conversations](agent-runtime.md) for the synchronous `harness.New(a)` interface or [running an agent](agent.md) for asynchronous execution and the event log.

For an interactive test, run `go run ./examples/agent_eval -chat` and open [Agent Lab](http://127.0.0.1:7820/). Try [knowledge search](http://127.0.0.1:7820/?tool=knowledge) or [3D modeling](http://127.0.0.1:7820/?tool=model3d) with the included offline samples.

## Guides

| Guide | What you will learn |
| --- | --- |
| [Runtime architecture](architecture.md) | Turn/step execution, events, projections, and component ownership. |
| [Running an agent](agent.md) | Construction, submissions, result handling, cancellation, and shutdown. |
| [Multi-turn conversations and tool limits](agent-runtime.md) | Reuse a conversation, discover tools and limit prior turns, calls and consecutive failures. |
| [Evaluating agent behavior](agent-eval.md) | Run 27 cases offline or with DeepSeek, inspect failures and compare prompts. |
| [Knowledge retrieval and citations](knowledge.md) | Search local files or RAGFlow, page through passages and verify sources. |
| [3D modeling](model3d.md) | Build meshes, inspect dimensions, render PNG previews and export GLB, STL or OBJ. |
| [Computer Use](computer-use.md) | Drive a local Chromium page or an authorized macOS window from an agent. |
| [Workspace coding agent](coding.md) | Declaration lookup, multi-file edits and verification. See the [100-project survey in Chinese](../agent-harness-100.md). |
| [Project skills and multi-stage orders](skill-orders.md) | On-demand instructions, planning, parallel workers, verification and retries. |
| [Tools and execution policy](tools.md) | Schemas, registries, pipelines, context, approval, and sandbox boundaries. |
| [Persisting sessions](persistence.md) | JSONL checkpoints and recovery, SQLite writes/search, and loading projections. |
| [Usage and performance](observability.md) | Adapter usage capture, cache counters, telemetry wiring, and benchmarks. |
| [Development](development.md) | Repository layout, validation commands, regression tests, and contribution practices. |

[DeepSeek web tools](web-tools.md): enable model-directed search and page fetching.

[Ark image generation](image-tools.md): configure a separate key and let the Agent generate images.

## Read alongside the code

[Examples](../../examples) demonstrate integrations; [package source](../../pkg) defines public behavior; [tests](../../tests) exercise cross-package scenarios. Each guide links to the implementations it describes. Components such as compaction, approval, persistence, and telemetry need explicit host wiring; their presence in the repository does not automatically enable them in every agent.

Both language directories use matching filenames. Each page links directly to its counterpart. Update both versions when a public API or documented behavior changes, and validate runnable examples against the same revision.
