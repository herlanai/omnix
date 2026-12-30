# 在工作区运行编程 Agent

[文档目录](README.md) · [English](../en/coding.md) · [Agent 配置](agent.md)

## 先运行离线示例

```sh
go run ./examples/coding
```

[示例](../../examples/coding)在临时目录创建有缺陷的 Go 函数，用脚本适配器驱动真实工具。Agent 并行列出和搜索文件，读取函数，修复缺失的空格，新增测试，再读回源码。宿主最后只在这份离线样本上执行固定的 `go test greet.go greet_test.go`。退出时清理临时目录。即使已配置 API Key，无参数运行也不会请求模型。

## 在实际项目中使用

准备好 `DEEPSEEK_API_KEY`，可选设置 `DEEPSEEK_MODEL`。在 omnix 仓库根目录运行，替换示例路径与任务。

```sh
go run ./examples/coding -root /path/to/project '找出请求超时在哪里设置，列出文件和行号'
go run ./examples/coding -root /path/to/project -skills '使用 review 技能检查 API 改动'
go run ./examples/coding -root /path/to/project -instructions . -write '修复 Greet 漏掉空格的问题，补一条回归测试'
```

指定 `-root` 和任务后会调用 DeepSeek，可能产生费用。只选择允许模型读取的项目目录。工具结果、任务和显式加载的项目指引会发送给模型。隐藏文件也可能被读取，遍历忽略规则不能保护密钥。建议在去掉凭证的独立工作副本上操作。

仅在信任[项目技能](skill-orders.md)时使用 `-skills`。该选项把目录提供给模型，允许它调用 `skill` 工具按需加载正文。加载技能不改变文件权限。关闭技能目录后，文件工具仍能读取工作区内的文件。

默认只读。`-write` 允许模型从第二步开始编辑和新建文件，直接写入磁盘，无逐次确认或自动回滚。真实项目模式没有命令执行工具，也不会自动运行项目测试。需要单次审批时，在宿主的[工具流水线](tools.md)中配置审批中间件。

## 接入自己的 Agent

在创建 Agent 前打开一个 [Workspace](../../pkg/coding)。每个 Agent 单独打开，避免共享文件读取记录。以下片段假设宿主已提供 `id`、`log`、`adapter` 等变量，所在函数返回 `error`。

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

工具路径使用工作区相对路径和 `/` 分隔符，禁止绝对路径、`..` 与符号链接。操作通过 Go 的 `os.Root` 执行。文件读写限 1 MiB 以内、不含 NUL 的 UTF-8 普通文件。

| 工具 | 参数与行为 |
| --- | --- |
| `list_files` | 递归列出普通文件。可选 `path` 目录、`glob` 文件名模式和 `limit` 条数。 |
| `search_files` | 接受相同的范围参数，另需 `query`。按行做区分大小写的字面搜索，返回路径、行号和匹配片段。 |
| `read_file` | 必填 `path`。从 `offset` 指定的行开始，首行为 1。默认 200 行，最多 500 行和 32 KiB。超长行会截断。 |
| `edit_file` | 先用 `read_file` 读取，再用 `path`、`old_string` 和 `new_string` 做唯一匹配替换。原文必须非空。文件内容变化时返回 `FS_STALE_VERSION`，请重新读取。 |
| `write_file` | 用 `path` 和 `content` 在已有目录新建文件。通过硬链接发布以避免覆盖，文件系统需要支持硬链接。 |

前三个工具支持并发。遍历默认从 `.` 开始，跳过符号链接以及 `.git`、`vendor`、`node_modules` 等目录。每次最多扫描 20,000 个目录项，搜索读取量上限为 32 MiB，默认返回 50 条，最多 200 条和 16 KiB。看到截断提示时可缩小目录或文件名范围。搜索和加载项目指引均不会授权编辑。编辑在重命名前复核内容，保留普通权限位，无法消除其他进程在最后检查与重命名之间写入的竞争。

## 项目指引与分步授权

`-instructions pkg/web` 从工作区根目录依次读取到 `pkg/web`。每层优先读取非空的 `AGENTS.override.md`，缺失或为空时读取 `AGENTS.md`。合并结果含路径标题，超过 32 KiB 时返回错误。只对可信项目启用。SDK 可通过 `w.ProjectInstructions(ctx, "pkg/web")` 获取文本，再用 `sys.Register` 放入系统提示词。此参数只决定指引来源，文件工具仍以 `-root` 为边界。

通过 `SetPreStep` 返回 `PreStepDecision.AllowedTools` 限制某一步。示例首步只开放三个只读工具。后续步骤恢复宿主注册的工具。详见[运行 Agent](agent.md)。

设计参考了 [Pi 的编程工具](https://github.com/earendil-works/pi/tree/main/packages/coding-agent/src/core/tools)、[Codex 的项目指引层级](https://developers.openai.com/codex/guides/agents-md/)和 [DeepSeek Harness 的逐步工具选择](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/core/agent-loop/src/agent.ts)。这些能力在 Go 进程内实现，无需安装上述 CLI。
