# Computer Use

[Documentation](README.md) · [简体中文](../zh-CN/computer-use.md) · [SDK](../../pkg/computeruse)

OmniX ships two drivers. The browser driver operates a self-contained page supplied by the host. The macOS driver observes and controls the frontmost window of a selected application. Both expose the same optional `computer_use` tool.

## Try the browser

From the repository root, run `go run ./examples/agent_eval -chat`. Open the [Computer Use chat page](http://127.0.0.1:7820/?tool=computer_use) and choose **离线试跑**. A script clicks, types and completes an item on the task board. Inspect the screenshots step by step. This exercise requires no key or desktop permissions. See the [evaluation guide](agent-eval.md#computer-use) for more commands and live trials.

## Try a Mac window

Use macOS 14.2 or newer, a corresponding macOS SDK and a Go toolchain with cgo enabled. On other platforms or builds without cgo, the native driver returns `computeruse.ErrUnsupported`. The browser driver is independent of native support.

1. Run `go run ./examples/computer_use` in a terminal. With no flags the command only checks support, permissions and the foreground application. It never takes screenshots or requests access.
2. If needed, open System Settings → Privacy & Security. Enable Screen & System Audio Recording and Accessibility for the host, such as Terminal. Restart the host if prompted and check again.
3. Open a new blank TextEdit document entirely on the main display. Click inside the document. In the terminal, run `go run ./examples/computer_use -test-textedit`.
4. Each time you choose **允许** (Allow), return to the same document within **four seconds**. Keep the window in place at its original size. The program captures the window, asks again before typing and checks that an empty text area still has focus. Look for `OmniX 测试` in the document. This trial keeps screenshots local, makes no model calls and leaves the document unsaved.

### Let a model control the window

**This live trial sends the task and target window screenshots to DeepSeek Flash and incurs API charges.** Use a separate test window with no sensitive content. Set `app_key` in the [evaluation config](agent-eval.md) or supply `DEEPSEEK_API_KEY` in the environment, which takes precedence.

```sh
go run ./examples/computer_use -live -app com.apple.TextEdit \
  -config examples/agent_eval/config.local.json \
  -prompt 'Type OmniX in the empty document and verify the result. Leave it unsaved.'
```

Launch from a terminal and wait for the first dialog before switching windows. The first approval covers automatic screenshots for this task. Each mouse or keyboard action requires confirmation. Choose **停止** (Stop) to cancel. A confirmation timeout or window check failure also ends the run. The example allows 12 actions including observations and five minutes in total. Cancellation cannot undo input already sent.

## Integrate the Go SDK

Import `github.com/herlanai/omnix/pkg/computeruse` and `github.com/herlanai/omnix/pkg/tools`. Open a session while the intended window is frontmost. Implement `approve(ctx context.Context, action tools.ComputerAction) error` in the host. It runs before each action including screenshots. Return an error to deny access. This snippet assumes consent to send images to a `client` that supports images in tool results.

```go
desktop, err := computeruse.OpenDesktop("com.apple.TextEdit", computeruse.Options{
    MaxActions: 12,
    Authorize:  approve,
})
if err != nil {
    return err
}
defer desktop.Close()
pipeline := tools.NewPipeline().WithTool(desktop.Tool())
adapter := desktop.WithScreenshots(client)
```

Pass `pipeline` and `adapter` to `agent.NewAgent` with `MaxToolCallsPerStep: 1`. See the [desktop example](../../examples/computer_use/main.go). For local image processing, use `Options.OnFrame` and pass the original model adapter. Mac text results only contain dimensions and coordinate instructions. A vision model needs screenshots to see the window contents.

- Create a session per run. Start with `screenshot`, then use the latest frame for `click`, `double_click`, `move`, `drag`, `type`, `key` or `scroll`. Coordinates start at the top left. See the [action schema](../../pkg/tools/computer_use.go).
- A session serializes calls. The default budget is 16 driver attempts, including failed attempts. After a denial or execution failure, another observation is required before input. The native driver checks process, window identity, focus and geometry. Open a new session if the window changes. The target app can still cause external effects. Use test data and review each action.
- `WithScreenshots` attaches the latest JPEG to the matching tool result on the next model request. Image bytes stay out of normal tool logs. Tool arguments and page text can appear in logs, so keep secrets out of the task.

### Connect an isolated browser

Use Node.js 24, `playwright-core` and Google Chrome or Playwright Chromium. Import `github.com/herlanai/omnix/pkg/computeruse/browser`. This snippet assumes the repository root as the working directory and uses the evaluation frontend's Node dependencies.

```go
page, err := browser.Open(ctx, browser.Options{
    HTML:      `<label>Title<input></label><button>Submit</button>`,
    ModuleDir: "examples/agent_eval/web",
})
if err != nil {
    return err
}
s, err := computeruse.New(page, computeruse.Options{})
if err != nil {
    page.Close()
    return err
}
defer s.Close()
pipeline := tools.NewPipeline().WithTool(s.Tool())
```

Keep `ctx` alive throughout the page lifetime. Only supply trusted, self-contained HTML controlled by the host. Never execute model output as page source. Each page uses a fresh browser context with network requests blocked. Observations include page text and visible control centers. The [task board](../../examples/agent_eval/web/computer/tasks.html) illustrates optional host state hooks `window.omnix.state()` and `restore(data)`. For another environment, implement `computeruse.Driver` and pass it to `computeruse.New`.

## Run the tests

```sh
pnpm --dir examples/agent_eval/web install --frozen-lockfile
pnpm --dir examples/agent_eval/web test:computer
OMNIX_BROWSER_MODULE_DIR="$PWD/examples/agent_eval/web" go test -race -count=1 ./pkg/computeruse/... ./examples/computer_use
```

These commands exercise a real isolated browser. Desktop tests use a simulated window and model. Use `-test-textedit` separately to test native input.
