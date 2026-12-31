# Public research routing

Inspect one user instruction before opening a browser or calling a public index.
A local decision can answer a question about prior searches even when there is no provider key. The host should use recorded queries and receipts from this thread for that answer.

```go
req := intent.Request{
    Text: prompt,
    HasEvidence: len(previousSources) > 0,
    Document: wantsDocument,
}
decision, err := intent.Resolve(ctx, req, classifyWithoutTools)
```

The host implements `Classify` with an isolated model request. It must never attach
file contents, inbox history, credentials, tool declarations or previous tool
results. Only the user's current instruction and an evidence-presence flag go into
the classifier prompt. Pass `nil` to skip model inference. Set `LocalOnly` for
trusted local operations. Reserve `Literal` and `Subject` for host-parsed commands.
Apply privacy checks and user authorization separately before running a search.

| Route | Host action |
|---|---|
| `History` | Report only what actually happened in the current conversation. |
| `Help` | Explain the available capabilities locally. |
| `Direct` | Work from the prompt or supplied context. Prevent indirect lookups when `RestrictsSearch` is true. |
| `Reuse` | Take a snapshot of the completed preceding turn's evidence. |
| `Refresh` | Retrieve a prior authorized public topic from the same conversation. Ask for a topic if none exists. |
| `Search` | Check the query against host privacy rules and permissions before retrieving public pages. |
| `Clarify` | Request missing details without opening a browser. |

`Inspect` returns `Decide` when the local rules do not suffice. `Resolve` accepts
only the allowed proposals. For a required factual lookup it retries one malformed
proposal with trusted corrective instructions. An invalid proposal cannot authorize
network access. Free-form model text never becomes a public query.

`ResearchFocus` identifies some cases where matching the topic is not sufficient.
Its `Covered` method is a retrieval heuristic for event outlines and market figures.
Preserve the original subject, check dates and verify the final output against the actual
sources. Use `workflow.RunGraph` for ordered dependencies and `workflow.Gate` for
exclusive browser or device resources. Keep the application responsible for the
lifetime, permissions and cancellation of each task.

Run `go test -race ./pkg/intent ./pkg/workflow ./pkg/agent` from the module root.
