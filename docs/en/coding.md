# Run a coding agent in a workspace

[Guide index](README.md) · [简体中文](../zh-CN/coding.md) · [Agent options](agent.md)

## Try it offline

```sh
go run ./examples/coding
```

The [example](../../examples/coding) creates a temporary Go project and drives real tools with a scripted adapter. The agent lists and searches files in parallel, reads a function, fixes a missing space, creates a regression test and reads the change back. The host runs a fixed `go test greet.go greet_test.go` only on this scripted fixture, then removes the directory. Running without arguments stays offline even with an API key configured.

## Use a real project

Set `DEEPSEEK_API_KEY` and optionally `DEEPSEEK_MODEL`. Run from the omnix repository root, substituting a project path and task.

```sh
go run ./examples/coding -root /path/to/project 'Find where the request timeout is set. Cite files and lines.'
go run ./examples/coding -root /path/to/project -skills 'Use the review skill to check the API changes.'
go run ./examples/coding -root /path/to/project -instructions . -write 'Fix the missing space in Greet and add a regression test.'
```

Supplying a root and task contacts DeepSeek and may incur charges. Choose a directory whose contents the model may read. Requests can include the task, file contents, tool results and any project guidance you enable. Hidden files are accessible. Search exclusions provide no protection for secrets. Consider a separate working copy with credentials removed.

Use `-skills` only with [trusted project skills](skill-orders.md). It advertises a catalog and lets the model request instructions with the `skill` tool. Loading instructions leaves file permissions unchanged. Disabling the catalog still lets file tools read files in the workspace.

Live mode starts read-only. With `-write`, the model can edit and create files from the second step onward. Changes go directly to disk without per-call confirmation or automatic rollback. Live mode exposes no command execution tool and never runs project tests automatically. For interactive approval, add middleware to the host's [tool pipeline](tools.md).

## Embed the tools

Open a separate [Workspace](../../pkg/coding) per agent so read observations stay private. This fragment assumes a host function returning `error` and an existing ID, log, prompt and adapter.

```go
w, err := coding.Open(dir)
if err != nil {
    return err
}
defer w.Close()
p := w.ReadOnlyPipeline()
if allowEdits {
    p.WithTool(w.EditFileTool()).WithTool(w.WriteFileTool())
}
a := agent.NewAgent(id, log, sys, p, adapter, agent.AgentOptions{
    MaxParallelToolCalls: 4, MaxToolCallsPerStep: 8, MaxSteps: 24,
    RecoverContextOverflow: true,
})
defer a.Dispose()
```

Use workspace-relative paths separated by `/`. Operations use Go's `os.Root` and reject absolute paths, `..` components and symlinks. File reads and writes accept regular UTF-8 text files up to 1 MiB without NUL bytes.

| Tool | Contract |
| --- | --- |
| `list_files` | Recursively list regular files. Optional `path` directory, `glob` filename pattern and `limit` count. |
| `search_files` | Same scope options plus a required `query`. Returns paths, line numbers and snippets for case-sensitive literal matches within a line. |
| `read_file` | Required `path`, optional one-based line `offset` and `limit`. Defaults to 200 lines, capped at 500 lines and 32 KiB. Long lines may be truncated. |
| `edit_file` | After `read_file`, supply `path`, a nonempty, unique `old_string` and a replacement `new_string`. Re-read on `FS_STALE_VERSION` if contents have changed. |
| `write_file` | Use `path` and `content` to create a new file in an existing directory. Creation uses a hard link to prevent overwriting existing names and requires filesystem support. |

The first three tools support parallel execution. Traversal starts at `.` by default, skipping symlinks and directories such as `.git`, `vendor` and `node_modules`. Scans visit at most 20,000 entries, with a 32 MiB search budget. They return 50 results by default, up to 200 results and 16 KiB. Narrow the directory or filename pattern when results are truncated. Search and project guidance do not establish read observations. Edits preserve ordinary permission bits and recheck content before renaming. An external writer can still race the final check and rename.

## Project guidance and step permissions

With `-instructions pkg/web`, guidance is read from the workspace root down to `pkg/web`. Each directory contributes its first nonempty `AGENTS.override.md` or `AGENTS.md`. The combined guidance with path headings must fit within 32 KiB or loading fails. Enable only for trusted projects. In the SDK, call `w.ProjectInstructions(ctx, "pkg/web")` and add the result to your prompt with `sys.Register`. Selecting an instruction directory leaves the workspace boundary at `-root`.

Use `PreStepDecision.AllowedTools` in `SetPreStep` to control each step. The example exposes only the three inspection tools on step one. Later steps inherit the host's registrations. See the [agent guide](agent.md).

The design draws on [Pi's coding tools](https://github.com/earendil-works/pi/tree/main/packages/coding-agent/src/core/tools), [Codex project guidance](https://developers.openai.com/codex/guides/agents-md/) and [DeepSeek Harness step-scoped tools](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/core/agent-loop/src/agent.ts). It runs in Go without installing any of those CLIs.
