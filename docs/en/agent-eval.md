# Evaluating agent behavior

[Guide index](README.md) · [简体中文](../zh-CN/agent-eval.md) · [Evaluation program](../../examples/agent_eval)

Run the commands from the repository root. Try a conversation first, or follow the numbered steps to check the suite offline, run six live smoke cases and evaluate all 27 cases in v2.

## Test a conversation or a single case

```sh
go run ./examples/agent_eval -chat
```

Open [the local chat page](http://127.0.0.1:7820/). Use `-port 7821` if the default port is busy. The Go server listens on loopback only. If the server detects a key, the page defaults to a live model. Select **离线演示** in the upper right to switch to the offline demo. Opening the page, switching models and previewing cases make no model requests.

- **Free chat** supports follow-up questions and the real clock tool. In the offline demo, try “现在北京时间是几点？” (What time is it in Beijing?). Offline chat only demonstrates the clock.
- **Single case** uses the same 27 cases as the batch runner. Select a case to preview the prompts, then click **运行用例** to run it in a fresh temporary environment. Inspect the replies, tool calls and grading checks. Offline runs use the original prompts and scripted replies. Live runs allow prompt edits and still apply the original checks.
- **Live testing** uses the key and model from step 2, including `-config` and `-model` overrides. The key stays on the Go server. Refresh the page after editing the JSON file. You can append system instructions in the UI. **Sending a message or running a case with DeepSeek incurs usage charges.** The `-live` flag is for batch runs only.

With `-chat`, `-timeout` and `-max-requests` apply separately to each message you send or case you run. Follow-ups after a case use free chat. The case's temporary files and tools are released when it finishes. Live requests include up to 50 recent complete live exchanges from the current conversation and exclude offline messages. Conversations stay in page memory and disappear on refresh. Use the batch runner below to save reports.

Use Node.js 24 and pnpm 10. If the [TanStack Start and shadcn/ui frontend](../../examples/agent_eval/web) has no build yet, startup runs `pnpm install --frozen-lockfile` and `pnpm build` in its directory. After editing the frontend, test the chat logic with `pnpm --dir examples/agent_eval/web test` and rebuild with `pnpm --dir examples/agent_eval/web build`.

## Modeling and follow-up edits

Open [3D modeling](http://127.0.0.1:7820/?tool=model3d), choose **青瓷花瓶**, open the image and select **交互预览**. See [3D modeling](model3d.md) for edits, formats and precision limits.

Run `go run ./examples/agent_eval -only model3d` to check two scenarios. The first halves the height on the second turn while preserving position, color and other dimensions. It checks the tool inputs and both measured volumes. The second checks the topology and approximate volume of a plate with one through hole. Offline scripts exercise the real geometry kernel. Add `-live` to evaluate the provider's choice of parameters.

Live free chat and modeling can recall the most recent successful clock reading or model specification and report. The server caches at most 64 records in memory with a 30-minute validity window. A handle is bound to the model, key, instructions, mode and text history. After a restart, expiry or mismatch, only text carries over. Old results never count as a fresh build. After a failed edit, reopen the previous card. Knowledge, computer use and standalone evaluations do not share these records.

## Knowledge retrieval and tool discovery

Open [knowledge chat](http://127.0.0.1:7820/?tool=knowledge), send “设备借用期限是多少天？” (How long can I borrow a device?) and expand **参考资料** to inspect the passage. Knowledge chat starts in offline mode. To use your own documents, start with `go run ./examples/agent_eval -chat -knowledge-dir ./docs/en`. Selecting RAGFlow sends queries to that service even in offline mode. Switching to a live model sends the question and retrieved material to the model and incurs usage charges. See the [knowledge guide](knowledge.md).

The four retrieval and discovery cases in v2 use fixed local documents independent of the chat source. Run just these cases with the following command.

```sh
go run ./examples/agent_eval -only knowledge,tools-discovery
```

[`knowledge-evidence`, `knowledge-read` and `knowledge-absent`](../../examples/agent_eval/cases_knowledge.go) check the answer and its citation, continued reading of truncated passages and abstention when no evidence matches. In `tools-discovery`, the agent must find `search_knowledge` via `search_tools` before using it in a later step and citing the result. Add `-live` to evaluate DeepSeek on the same tasks.

## Computer Use

On [the local chat page](http://127.0.0.1:7820/), choose **Computer Use** in the sidebar or the **工具** menu under the message box. Click **离线试跑** to try `添加并完成「测试 OmniX」` (add and complete “测试 OmniX”). A script drives real clicks and typing in an isolated browser without calling a model. Review the screenshots and check that the new task is complete.

The offline script and the live grader both recognize `查看清单`, `添加「标题」`, `完成「标题」`, `删除「标题」` and `添加并完成「标题」`. Replace `标题` with a task name and keep the brackets. For other instructions, such as filtering completed tasks, use a live model. This exercise is separate from the 27 CLI cases.

Each turn allows up to 16 actions on the built-in task list. The tool has no access to your desktop, local files or external sites. Only the task list carries over between browser sessions in the same conversation and mode. Offline and live lists stay separate. Refreshing clears them.

**Live requests incur usage charges.** Use test data without personal details. The model receives your instructions, visible text and control coordinates. For `deepseek-flash`, each successful action also supplies the latest JPEG screenshot to the next request. See DeepSeek’s [Computer Use](https://api-docs.deepseek.com/guides/computer_use/) and [vision](https://api-docs.deepseek.com/guides/vision/) guides.

Use Node.js 24, pnpm 10 and a local installation of Google Chrome or Playwright Chromium. After the first build, run `pnpm --dir examples/agent_eval/web test:computer` to check the built-in browser driver. The chat page has no desktop access. See [Computer Use](computer-use.md) for native macOS trials and SDK integration.

## 1. Check the setup without a key

```sh
go run ./examples/agent_eval -list
go run ./examples/agent_eval
```

The offline batch run uses scripted model replies and runs the actual agent, tools, graders and report generation. It skips model configuration and network requests even if a key is available. A perfect offline score verifies the evaluation pipeline only. Use `-list` to print case IDs, categories and titles without running them.

## 2. Configure DeepSeek and run live

Edit `examples/agent_eval/config.local.json` if it exists. Otherwise copy the [template](../../examples/agent_eval/config.example.json). The `-n` flag preserves an existing file.

```sh
cp -n examples/agent_eval/config.example.json examples/agent_eval/config.local.json
```

Enter your key in the local file's `app_key` field. Git ignores this file. Alternatively, use environment variables. The first nonempty value wins.

| Setting | Highest priority first |
| --- | --- |
| Key | `DEEPSEEK_API_KEY` → `APP_KEY` → `app_key` → JSON `app_key` |
| Model | `-model` → `DEEPSEEK_MODEL` → JSON `model` → `deepseek-flash` |

Use `-config path` to select another JSON file. **Live runs send tasks, instructions and relevant tool results to DeepSeek and incur usage charges.** See the [official models and pricing](https://api-docs.deepseek.com/quick_start/pricing/). Keep keys out of CLI arguments, tasks and prompts.

```sh
go run ./examples/agent_eval -live -suite smoke
go run ./examples/agent_eval -live -suite full -label baseline
```

The default `full` suite covers reasoning and formatting, conversation memory and longer context, time zones, tool discovery and orchestration, knowledge retrieval and citations, error recovery, instruction boundaries, coding, skill routing and multi-agent handoffs. Defaults allow 160 live model requests per run, including planning, follow-ups after tools and retries. Each trial has a 120-second timeout. The request cap does not set a monetary limit. Narrow the selection or adjust the budget as needed.

```sh
go run ./examples/agent_eval -live -only coding,time-tomorrow -repeat 2 -max-requests 60 -timeout 2m
```

`-only` accepts comma-separated categories and case IDs within the chosen `-suite`. Use `-repeat` for 1 to 10 independent trials per case. All trials share the same run budget.

## 3. Diagnose failures

Each run creates a directory under `agent-eval-results/`. Use `-out` to change the parent directory. Open the printed `report.html` to review checks, responses, tool inputs and outputs by category. Keep the adjacent `report.json` as a baseline. Review reports before sharing because they can contain input and output excerpts.

- **Failed** means the task missed at least one requirement. For example, `code-patch` fails if two separate edits produce the right files when the user requested one batch.
- **Errors** warrant checking credentials, quota, timeouts or the request budget. Check the unrun count after an early stop. Usage totals rely on the provider's counters.
- Each trial has a fresh temporary directory. Coding graders inspect real files and tool records without running generated code. Scores reflect these scenarios and can vary with formatting constraints, instructions and model behavior.

## 4. Rerun and compare

The current suite is `omnix-agent-v2`. Comparisons and retries reject v1 reports. Generate a fresh baseline with step 2, then set `BASE` to the JSON path from that live run. Retry failures first. Then keep the same model, cases and repeat count when testing new instructions so you can detect regressions on other cases.

```sh
BASE="agent-eval-results/replace-with-baseline-directory/report.json"
go run ./examples/agent_eval -live -baseline "$BASE" -retry-failed
go run ./examples/agent_eval -live -baseline "$BASE" -instructions examples/agent_eval/instructions.example.txt -label prompt-v2
```

The [example instructions](../../examples/agent_eval/instructions.example.txt) test tool ordering, evidence checks and output constraints. Substitute your own file to vary one instruction at a time. The `-instructions` flag appends nonempty text up to 32 KiB to system prompts. The report records a fingerprint of that file.

Baselines must match the mode and suite version. Comparisons pair **case ID and trial number** and count only changes between fail and pass. `-retry-failed` selects cases with any previous failure or error and runs them using the new `-repeat` setting. It excludes cases that never ran. A retry subset and a full suite have different denominators.

## Extend the suite

See [scenario](../../examples/agent_eval/scenario.go) and the [coding cases](../../examples/agent_eval/cases_coding.go). Assign each case a unique ID, define prompts, tools, offline replies and verifiable checks, and include it in [allCases](../../examples/agent_eval/cases.go). Test with incorrect calls or artifacts to catch false positives. Bump `suiteVersion` when grading changes, then run `go test ./examples/agent_eval` and the offline check.
