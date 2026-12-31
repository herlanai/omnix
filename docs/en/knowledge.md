# Knowledge retrieval and citations

[Documentation](README.md) · [简体中文](../zh-CN/knowledge.md) · [Go SDK](../../pkg/knowledge) · [Evaluation guide](agent-eval.md)

Run these commands from the repository root. Inspect retrieval results in the terminal before trying answers with citations in Agent Lab.

## Search without a language model

```sh
go run ./examples/knowledge
go run ./examples/knowledge -query '借阅' -full
go run ./examples/knowledge -dir ./docs/en -query 'Computer Use'
```

The [CLI](../../examples/knowledge/main.go) searches two sample documents by default. It asks when the library opens on weekends and prints a reference such as `[K1]`, a title and a preview. Use `-full` to read the remainder of each matching passage. The CLI uses 40-character previews and 256-character pages. Reading more of a passage reuses the original result without another retrieval request.

Use either `-dir` for a local directory or `-ragflow` for a remote service. The directory loader recursively indexes regular UTF-8 `.md` and `.txt` files at startup. It skips symlink entries and dot-prefixed files and directories inside the selected directory. Supply a trusted, static directory with 1 to 256 nonempty documents, up to 1 MiB per file and 8 MiB in total. Restart to pick up edits. Relative paths appear as document titles.

Local retrieval splits documents at Markdown headings and text boundaries into passages of up to 512 Unicode code points. Ranking uses lexical matches, adjacent Han character pairs and titles. Try a distinctive term from the document. Relevance scores rank results within a search. They do not measure answer accuracy.

## Connect an existing RAGFlow dataset

Start with a parsed, indexed dataset and a RAGFlow API key with access to it. Set these variables in the environment that launches the example.

| Variable | Value |
| --- | --- |
| `RAGFLOW_BASE_URL` | Server root or URL ending in `/api/v1`. Use HTTPS. HTTP is allowed only on loopback |
| `RAGFLOW_API_KEY` | RAGFlow key without the `Bearer` prefix. Configure separately from the DeepSeek `app_key` |
| `RAGFLOW_DATASET_IDS` | One or more dataset IDs separated by commas |
| `RAGFLOW_DOCUMENT_IDS` | Optional comma-separated document IDs to narrow the scope further |

In Bash or zsh, replace the example address and ID. After running `read`, paste the key and press Enter. The terminal hides your input.

```sh
export RAGFLOW_BASE_URL='https://ragflow.example.org'
export RAGFLOW_DATASET_IDS='your-dataset-id'
read -rs RAGFLOW_API_KEY
export RAGFLOW_API_KEY
go run ./examples/knowledge -ragflow -query 'return policy' -full
```

The [adapter](../../pkg/knowledge/ragflow/client.go) only calls the [RAGFlow retrieval endpoint](https://github.com/infiniflow/ragflow/blob/7b54155add26e3f94b0d1ea71fb36d436e8455d0/docs/references/http_api_reference.md#retrieve-chunks) at `POST /api/v1/retrieval`. It requests source passages, rejects redirects and checks the returned dataset and document IDs. The default timeout is 15 seconds. Responses are limited to 4 MiB after decompression. Direct calls to `Client.Search` accept limits from 1 to 64. Use `ragflow.New(ragflow.Config{...})` to set `Timeout`, `SimilarityThreshold` and `VectorSimilarityWeight`. The last two are optional `*float64` values from 0 to 1. Leave them nil to keep the server defaults.

## Try Agent Lab

```sh
go run ./examples/agent_eval -chat
```

Open [knowledge chat](http://127.0.0.1:7820/?tool=knowledge). See the [evaluation guide](agent-eval.md) for the first frontend build and live model configuration.

1. The default source is **示例文档** (sample documents) in **离线演示** (offline mode). Send “设备借用期限是多少天？” (How long can I borrow a device?). Expand **参考资料** and confirm the 14-day limit in the equipment policy. The three web samples cover travel, equipment and annual leave.
2. To use a local directory, start with `go run ./examples/agent_eval -chat -knowledge-dir ./docs/en`. For remote retrieval, set the RAGFlow environment variables before startup and select **RAGFlow** under the message box. Changing the source opens a new offline conversation.
3. To generate an answer, configure DeepSeek and select a live model in the upper right. Each question starts a fresh retrieval session. Reference numbers apply only to that answer. Review **工具调用记录** (tool calls) and **参考资料** (sources) to check the search terms, excerpts and citations.

**Data visibility** depends on the source and model. Offline mode displays retrieval results directly. A local search stays on the machine. Selecting RAGFlow sends the query to that server even in offline mode. Live answers send your question, relevant live conversation history, instructions and retrieved tool results to DeepSeek and incur usage charges. RAGFlow receives the search terms submitted by the model. The Go server sets the endpoint, credentials and allowed scope. Neither the browser nor the model can change them. Titles, excerpts and inputs can appear in the UI and tool logs. Keep sensitive information out of the corpus and prompts.

## Connect the Go SDK

Register the knowledge tools on a pipeline before passing it to `agent.NewAgent`. This helper accepts either a local index or a RAGFlow client.

```go
import (
    "github.com/herlanai/omnix/pkg/knowledge"
    "github.com/herlanai/omnix/pkg/tools"
)

func attachKnowledge(p *tools.Pipeline, r knowledge.Retriever) (*knowledge.Session, error) {
    s, err := knowledge.NewSession(r, knowledge.Options{})
    if err != nil {
        return nil, err
    }
    s.Register(p)
    return s, nil
}
```

- Use `knowledge.LoadDirectory(dir)`, `knowledge.NewLocal([]knowledge.Document{...})` or `ragflow.FromEnv()` to create a retriever and handle any errors. Custom [`knowledge.Retriever`](../../pkg/knowledge/retriever.go) implementations must enforce the host's scope and support cancellation and concurrent use. Reuse the retriever within that scope. Start a new session and pipeline when the user, corpus or permissions change.
- Call `search_knowledge` with `{"query":"return policy"}`. Queries accept 1 to 4096 Unicode code points. Defaults return up to five hits with 400-character previews. When `truncated` is true, use the returned `ref` and `next_offset` to call `read_knowledge`, for example `{"ref":"K1","offset":400}`. Offsets count Unicode code points from zero. Pages default to 1600 characters. An absent `next_offset` marks the end. If you use a tool allowlist, permit both tools on the reading step.
- The `knowledge.Options` limits for `TopK`, `PreviewRunes` and `PageRunes` are 10, 2000 and 8000 respectively. A session holds up to 64 distinct passages, each up to 256 KiB of text. A repeat hit for the same source and content keeps its number. Changed content gets a new reference. Use `s.Sources()` for previews and `s.Resolve("K1")` for the original passage and source IDs.
- **Citation checks establish that the reference exists.** `s.CheckCitations(answer, true)` requires a citation and rejects unknown numbers. Pass `false` to allow an answer without citations when evidence is missing. Check separately whether the text supports the claim. Treat document titles and content as untrusted data. The [Agent Lab review hook](../../examples/agent_eval/knowledge.go) checks for retrieval and citations before displaying an answer and allows one correction.
