# Run a coding agent in a workspace

[Guide index](README.md) · [简体中文](../zh-CN/coding.md) · [Agent options](agent.md) · [100 projects and evaluation notes in Chinese](../agent-harness-100.md)

## Try it offline

```sh
go run ./examples/coding
```

The [demo](../../examples/coding/demo.go) drives real tools with a scripted adapter in a temporary Go project. It locates declarations and references in parallel, reads two files and adds a regression test. Expect the first `go test` to fail with `HelloGo` and `ByeGo`. The agent patches both files and tries to stop. The host requests verification of the edits and accepts the answer after a second, passing test. The demo removes its working directory on exit. With no arguments it makes no model requests, even with an API key configured.

## Use a real project

Set `DEEPSEEK_API_KEY` and optionally `DEEPSEEK_MODEL`. Run from the omnix repository root, substituting a project path and task.

```sh
go run ./examples/coding -root /path/to/project 'Find the request timeout setting. Cite files and lines.'
go run ./examples/coding -root /path/to/project -skills 'Use the review skill to check the API changes.'
go run ./examples/coding -root /path/to/project -instructions . -write -go-test 'Fix the missing space in Greet, add a regression test and verify it.'
```

Live requests contact DeepSeek and may incur charges. They can include the task, files, check output and any project guidance you enable. Hidden files are accessible. Search exclusions provide no protection for secrets. Use a separate working copy with credentials removed.

| Flag | Granted capability |
| --- | --- |
| Only `-root` and a task | Read-only file tools. Project execution is disabled. |
| `-instructions pkg/web` | Load trusted guidance from the workspace root down to `pkg/web`. Each directory contributes its first nonempty `AGENTS.override.md` or `AGENTS.md`. The total must fit within 32 KiB including path headings. File permissions stay unchanged. |
| `-skills` | Advertise [trusted project skills](skill-orders.md) and allow on-demand loading through `skill`. File tools can still read these files when the catalog is disabled. |
| `-write` | Enable file creation and edits from step two. Changes go directly to disk without per-call confirmation or automatic rollback. |
| `-go-test` | Authorize the fixed check `test` to run `go test -count=1 ./...` from step two and require it to pass. This is independent of `-write`. |

**Checks run with the host user's permissions.** Even without `-write`, a test can write files, reach the network and access host resources. With writes enabled, a model can author code that runs during checks. Only grant execution in a trusted project or an isolated worker. Fixed arguments and a limited environment provide no OS isolation. The `os.Root` boundary of the file tools does not apply to subprocesses.

## Submit a task from Go

Use [RunTask](../../pkg/coding/task.go) for a single assignment. The example assumes a host function returning `error`, an existing context, project directory, task, `llm.LLMAdapter` and permission to execute tests in an isolated worker. For read-only inspection, use `coding.TaskOptions{}`.

```go
result, err := coding.RunTask(ctx, dir, prompt, adapter, coding.TaskOptions{
    AllowWrite: true,
    Checks: &coding.CheckOptions{
        Commands: map[string][]string{"test": {"go", "test", "-count=1", "./..."}},
        MaxRuns:  4,
    },
})
if err != nil {
    return fmt.Errorf("written %q, pending %q: %w", result.Files, result.PendingChecks, err)
}
fmt.Println(result.Answer, result.PassedChecks)
```

- Each task uses a fresh workspace and log. Step one exposes the four inspection tools and optional skills. Later steps inherit host permissions. Defaults are 24 steps, 8 tool calls per step, 4 concurrent safe calls and 5 minutes total. Override `MaxSteps` and `Timeout` as needed. [Transient retries and overflow recovery](agent.md) are enabled. Tool results are capped at 32,768 Unicode code points each and 65,536 combined per request.
- With `Checks`, reserve one step for inspection, one per eight checks rounded up and one for the answer. Impossible step or check budgets are rejected before contacting the model. Every named check must pass after the latest successful workspace tool write. Previews and failures that publish nothing leave prior passes intact. A failed rerun clears the previous pass for that check. Other processes and checks themselves can modify files outside this tracking. Use independent tests that the model cannot modify for high-assurance evaluation.
- Missing verification or a blank answer can trigger up to two requests to continue. Insufficient attempts, exhausted steps and cancellation return an error. `Answer` holds only an accepted final response. `Files` lists published paths, including changes later reversed. `PassedChecks` and `PendingChecks` are both empty when no checks are configured. Inspect progress and `Log` even on execution errors. The log can contain private data and rejected responses.
- Each check defaults to a two-minute timeout. All commands share four attempts by default. Only path, home, temporary directory, Go cache and related settings are inherited. The host can add or remove variables with `CheckOptions.Env`. Combined stdout and stderr retain the first and last 8 KiB of raw output and are sanitized for control characters.

## Tool contracts

File tools accept workspace-relative paths with `/` separators. They reject absolute paths, `..` components and symlinks. Reads and writes require regular UTF-8 files up to 1 MiB without NUL bytes.

| Tool | Contract |
| --- | --- |
| `list_files` | Recursively list regular files. Optional directory `path`, filename `glob`, `limit` and `offset`. |
| `search_files` | Same scope plus required `query`. Matches case-sensitive literals within a line by default. Use `regex` for Go regular expressions and `ignore_case` for case folding. |
| `symbols` | Find Go declarations in the same scope. Returns paths, line numbers, kinds and names. Optional name substring `query`, such as `Cache.Get`, and `ignore_case`. Skips syntax errors. Does not resolve types or build tags. |
| `read_file` | Required `path`, optional one-based line `offset` and `limit`. Defaults to 200 lines, capped at 500 lines and 32 KiB. Long lines may be truncated. |
| `edit_file` | After reading, supply `path`, a nonempty unique `old_string` and `new_string`. Re-read on `FS_STALE_VERSION`. |
| `write_file` | Use `path` and `content` to create a file in an existing directory. Requires hard link support to prevent overwrites. |
| `apply_patch` | Supply 1–64 `changes` across up to 16 files, each using the edit or creation format. Replacements within a file must match the same observed original without overlap. Optional `preview: true` validates and shows excerpts without writing. |
| `run_check` | Only accepts an approved `name`. No additional arguments, directory or shell text. Failures reach the model as tool errors with diagnostics. |

The first three tools return 50 matches by default, up to 200 results and 16 KiB. Continue with the suggested one-based result `offset` and the same filters. Each request rescans, so changes may shift results. Narrow `path` or `glob` on reaching the 20,000-entry or 32 MiB read limits. Scans start at `.` by default and skip symlinks and directories such as `.git`, `vendor` and `node_modules`. Only `read_file` creates the initial observation needed to edit.

Patches validate all files before publishing each file in first appearance order. An error during publication lists paths already written. There is no cross-file rollback. Edits recheck content and permission bits before rename. External writes can still race the final check and rename.

## Assemble your own agent

Open a separate `coding.Open(dir)` per agent and close it after the driver stops. The original `w.ReadOnlyPipeline()` registers listing, search and read only. Add `.WithTool(w.SymbolsTool())` for declaration lookup. Register `w.ApplyPatchTool()` only with permission to both create and edit. For interactive approval, add middleware to the [tool pipeline](tools.md).

Freeze a check configuration with `w.NewChecks(opts)`, then register `checks.Tool()`. The host can use `checks.Passed(name)` and `checks.Remaining()` in [SetBeforeStop](agent.md). Registering the tool alone leaves verification optional. Load guidance with `w.ProjectInstructions(ctx, dir)` and `sys.Register`.
