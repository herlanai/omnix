# Computer Use

[文档目录](README.md) · [English](../en/computer-use.md) · [SDK](../../pkg/computeruse)

OmniX 内置两种驱动。浏览器驱动操作宿主提供的独立 HTML 页面。Mac 驱动可在指定应用的前台窗口中截图和输入。两者都通过 `computer_use` 调用，默认不注册到 Agent。

## 在浏览器中试跑

在仓库根目录运行 `go run ./examples/agent_eval -chat`，打开 [Computer Use 对话页](http://127.0.0.1:7820/?tool=computer_use)，点击**离线试跑**。脚本会实际点击、输入并勾选待办事项。可以逐步检查截图，无需密钥或桌面授权。浏览器只运行测试页面。其他指令和在线测试见[评测指南](agent-eval.md#computer-use)。

## 在 Mac 上试跑

需要 macOS 14.2 及以上、支持对应接口的 macOS SDK 和启用 cgo 的 Go 工具链。其他平台或禁用 cgo 时，原生驱动返回 `computeruse.ErrUnsupported`，浏览器驱动仍可单独使用。

1. 在终端运行 `go run ./examples/computer_use`。无参数时只检查支持情况、权限和前台应用，不截图、不申请权限。
2. 若缺少权限，请在「系统设置 → 隐私与安全性」为启动程序的宿主（例如终端）开启「屏幕与系统音频录制」和「辅助功能」，按系统提示重启宿主后再次检查。
3. 在主显示器上打开「文本编辑」，新建空白文档并点击正文。保持整个窗口可见。在终端运行 `go run ./examples/computer_use -test-textedit`。
4. 每次点「允许」后，在 **4 秒内**切回同一文档，不要移动或缩放窗口。程序会先截图，输入前再次确认并检查焦点仍在空白编辑区。检查文档是否出现 `OmniX 测试`。此测试不保存文档、不上传截图、不调用模型。

### 让模型操作窗口

**在线试用会把任务和目标窗口的截图发送给 DeepSeek Flash，并按用量计费。** 请使用独立的测试窗口，关闭敏感内容。先准备[评测配置](agent-eval.md)中的 `app_key`，也可以设置优先级更高的 `DEEPSEEK_API_KEY`。

```sh
go run ./examples/computer_use -live -app com.apple.TextEdit \
  -config examples/agent_eval/config.local.json \
  -prompt '在空白文档里输入 OmniX 并核对，不要保存'
```

从终端启动，看到确认框后再切到目标窗口。首次确认授权本轮自动截图，每次键鼠操作都单独显示待执行动作。点「停止」、确认超时或窗口检查失败都会终止任务。示例最多执行 12 次操作（含截图），总时限 5 分钟。已发送的输入无法自动撤销。

## 接入 Go SDK

引入 `github.com/herlanai/omnix/pkg/computeruse` 和 `github.com/herlanai/omnix/pkg/tools`。在目标窗口位于前台时创建会话。宿主提供 `approve(ctx context.Context, action tools.ComputerAction) error`，每次操作（包括截图）前调用，返回错误即拒绝。下面的片段假定用户已同意把画面发给支持图像工具结果的 `client`。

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

将 `pipeline` 和 `adapter` 传给 `agent.NewAgent`，建议设置 `MaxToolCallsPerStep: 1`。完整流程见[桌面示例](../../examples/computer_use/main.go)。如果只在本机处理截图，用 `Options.OnFrame` 接收画面，直接传入原始模型适配器。Mac 驱动的文字结果仅含窗口尺寸和坐标说明，视觉模型需要截图才能看到窗口内容。

- 每次运行独立创建会话。先调用 `screenshot`，再根据最新画面执行 `click`、`double_click`、`move`、`drag`、`type`、`key` 或 `scroll`。坐标从画面左上角开始。详见[参数定义](../../pkg/tools/computer_use.go)。
- 会话串行处理动作。默认上限为 16 次驱动调用，失败的调用也计数。授权被拒或执行失败后，需要重新截图才能继续。Mac 驱动会检查进程、窗口、焦点和位置。窗口改变后请新建会话。目标应用自身仍可产生外部影响，建议使用测试数据并逐步确认。
- `WithScreenshots` 只在下一次匹配的工具结果上附加最新 JPEG。截图字节不进入常规工具日志。输入参数和页面文本可能出现在记录中，请勿输入密钥。

### 接入隔离浏览器

使用 Node.js 24、`playwright-core` 和 Google Chrome 或 Playwright Chromium。引入 `github.com/herlanai/omnix/pkg/computeruse/browser`。以下片段从仓库根目录运行，使用评测页的 Node 依赖。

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

`ctx` 覆盖页面的整个生命周期。宿主仅应传入可信、自包含的 HTML，不能把模型输出直接当成页面。每次启动都使用临时浏览器环境，禁止外部网络请求。工具返回页面文字和可见控件的中心坐标。可通过 `window.omnix.state()` 与 `restore(data)` 读写宿主管理的状态，详见[待办页](../../examples/agent_eval/web/computer/tasks.html)。接入其他环境时，实现 `computeruse.Driver` 后同样调用 `computeruse.New`。

## 运行测试

```sh
pnpm --dir examples/agent_eval/web install --frozen-lockfile
pnpm --dir examples/agent_eval/web test:computer
OMNIX_BROWSER_MODULE_DIR="$PWD/examples/agent_eval/web" go test -race -count=1 ./pkg/computeruse/... ./examples/computer_use
```

上述命令运行真实的隔离浏览器测试。桌面测试使用模拟窗口和模型，实际桌面输入需单独运行 `-test-textedit`。
