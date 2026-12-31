# OmniX

[简体中文](README.zh-CN.md) · [Survey of 100 open-source projects](docs/research/README.md) · [CLI guide](docs/guide.md) · [Runtime](docs/runtime.md) · [Validation](docs/validation.md)

OmniX is a Go agent loop for applications that need tools, recoverable tasks and verifiable files. Import the standard-library-only core, add the packages you need, or build the full CLI as one binary.

This branch contains a clean rewrite. The former `pkg/...` interfaces, Agent Lab, services, configuration and session formats have been retired. Build from this checkout to try the new API. Earlier versions use a different package layout.

## Run a complete task offline

Build with Go 1.26 or later. The first build of the CLI may download Go modules. Running the binary requires no browser, external encoder, database or Office installation.

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/omnix ./cmd/omnix
./bin/omnix demo -out out/research
```

The demo uses a deterministic planner and the [pinned survey](docs/research/agents.csv) embedded in the binary. It retrieves six examples, computes two aggregations across all 100 projects, then writes a cited Markdown report, an editable spreadsheet, a five-slide PowerPoint with native charts, a PNG and a silent H.264 MP4. The evidence, two analysis files and five finished outputs each have a verified SHA-256 receipt.

The sample report and slides are in Chinese. By default the image and video use English license labels in the bundled Go font. Pass `-font /path/to/font.ttf` with a compatible Chinese font to visualize the eight categories instead.

## Analyze your own file offline

```sh
./bin/omnix analyze -group license -formats xlsx,pptx,png,mp4 -out out/licenses docs/research/agents.csv
./bin/omnix analyze -group region -op sum -column revenue -out out/sales sales.xlsx
```

The `analyze` command accepts CSV, TSV, JSON, JSONL and XLSX. It writes the aggregation, an editable workbook and a slide deck by default. Ask for PNG and MP4 to add local charts. The [same workflow](studio/brief.go) is available from Go as `Studio.Brief`. Visuals include at most ten groups and disclose the number omitted.

## Use the Go API

```sh
go run ./examples/quickstart
```

[The full example](examples/quickstart/main.go) works with a local fixture and optionally a real model. In an application, implement `omnix.Model` or use [a chat adapter](model/model.go). Register existing Go functions as tools.

```go
type Office struct {
    City string `json:"city" enum:"Shanghai,Shenzhen"`
}

lookup := omnix.Define("lookup", "Find an office.", func(ctx context.Context, in Office) (string, error) {
    return directory.Find(ctx, in.City) // your business function
}).Parallel()

result, err := omnix.Run(ctx, chatModel, "Find the Shanghai office.", lookup)
```

For multi-turn use, create one agent per conversation. Set acceptance criteria when a text answer alone would leave the job unfinished.

```go
a, err := omnix.New(omnix.Config{
    Model: chatModel,
    Tools: []omnix.Tool{lookup},
    Limits: omnix.Limits{Steps: 6, Calls: 4},
    Store: omnix.FileStore("private/session.json"), // existing private directory
})
if err != nil { return err }
result, err := a.Do(ctx, omnix.Task{
    Prompt: "Find the Shanghai office.",
    Require: []string{"lookup"},
})
```

The host controls authorization, final checks, delivery requirements, approvals and streaming events. A tool is serial unless explicitly marked parallel. The loop waits for a complete model response before dispatching any call, even when draft text is streamed. An unresolved external effect blocks automatic replay.

## Use a model from the CLI

Choose an account-supported tool-calling model with `-model` or `OMNIX_MODEL`. Set the corresponding provider key in the environment.

```sh
./bin/omnix run -provider deepseek -model "$OMNIX_MODEL" \
  -catalog -session .omnix/slides.json -out out/deck \
  -require analyze_data -deliver pptx \
  "Analyze category and license in agents. Make an editable PowerPoint with charts."

./bin/omnix chat -provider openai -model "$OMNIX_MODEL" -workspace ./examples
```

| Provider | Credentials |
|---|---|
| `openai` (Chat Completions) | `OPENAI_API_KEY` |
| `responses` (OpenAI Responses, client-managed history) | `OPENAI_API_KEY` |
| `deepseek` | `DEEPSEEK_API_KEY` |
| `anthropic` (Messages) | `ANTHROPIC_API_KEY` |
| Custom compatible API prefix via `-base-url` | Only `OMNIX_API_KEY`, optional for local servers |

Use `-json-model` for non-streaming providers. Use `-json` for final results, `-events` for JSON lines on stderr or `-stream` to preview draft text. Model input can include data from every tool made available to the agent.

### Tool access

The default studio offers time, Markdown, PowerPoint and saved evidence tools. All external services are opt-in. You can call a tool directly without a chat model.

```sh
./bin/omnix tools -catalog -search catalog
./bin/omnix call -catalog analyze_data '{"table":"agents","query":{"op":"count","group":"license"}}'
./bin/omnix call -search github search '{"queries":["agent harness language:go"]}'
./bin/omnix call -workspace ./examples search_files '{"query":"func main"}'
```

| Opt in with | Capability |
|---|---|
| `-search catalog`, `github`, `wikipedia` or `deepseek` | Search local projects, public repositories, Wikipedia or the web and store deduplicated evidence |
| `-data sales=sales.csv` (repeatable) | Project, sort and aggregate XLSX, CSV, TSV, JSON and JSONL. Export Excel, PNG and MP4 |
| `-images openai` or `-images ark`, plus `-image-model` | Paid prompt-based image generation |
| `-video -video-model ID` | Paid Ark video jobs, polling and download. First-frame uploads require `-upload-frames` |
| `-workspace DIR` | List, read and search selected files. Add `-write` for creation and version-checked edits |
| `-mcp URL -mcp-tool local=remote` | Bind selected MCP tools over Streamable HTTP |

Add `-allow` to narrow the list, `-review` to pause for human decisions and `-session` to persist state. Checkpoints and output files may contain private data. Use a separate trusted directory for each user. Review the [recovery and data handling guide](docs/guide.md) before enabling paid or write-capable tools.

## Components

| Package | Purpose |
|---|---|
| [omnix](omnix.go) | Model and tool contracts, task loop, budgets, approval and recovery |
| [model](model) · [mcp](mcp) | Streaming chat adapters and explicit MCP bindings |
| [studio](studio) · [artifact](artifact) | Compose tools and reuse verified local results by reference |
| [flow](flow) | Bounded dependency graphs for independent agents and deterministic work. See [team example](examples/team/main.go) |
| [research](research) · [data](data) | Search, source-bound reports and tabular statistics |
| [deck](deck) · [chart](chart) · [media](media) | Editable presentations, local visuals and remote generation |
| [workspace](workspace) | Rooted project operations with exact-match edits |

## Verify

```sh
go test -race -count=1 ./...
go vet ./...
go mod verify
```

Tests use local fixtures and loopback HTTP servers. The [validation notes](docs/validation.md) separate real public search, file rendering, simulated provider traffic and a reproducible CLI comparison against Pi. The comparison measures process overhead for specific tasks. It provides no general multiplier for model quality or usability.

[MIT license](LICENSE)
