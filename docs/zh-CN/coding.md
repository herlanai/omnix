# 在工作区运行编程 Agent

[文档目录](README.md) · [English](../en/coding.md) · [Agent 配置](agent.md) · [100 个开源项目与对照实验](../agent-harness-100.md)

## 先运行离线示例

```sh
go run ./examples/coding
```

[示例](../../examples/coding/demo.go)用脚本适配器驱动真实工具。它在临时 Go 项目中并行查找声明和引用，读取两个文件，新增回归测试。第一次 `go test` 应该失败，诊断中能看到 `HelloGo` 和 `ByeGo`。Agent 用一个补丁修复两个文件并尝试结束，宿主要求验证最新修改，第二次测试通过后才接受答复。退出时清理目录。即使已配置 API Key，无参数运行也不会请求模型。

## 在实际项目中使用

准备好 `DEEPSEEK_API_KEY`，可选设置 `DEEPSEEK_MODEL`。在 omnix 仓库根目录运行，替换项目路径与任务。

```sh
go run ./examples/coding -root /path/to/project '找出请求超时在哪里设置，列出文件和行号'
go run ./examples/coding -root /path/to/project -skills '使用 review 技能检查 API 改动'
go run ./examples/coding -root /path/to/project -instructions . -write -go-test '修复 Greet 漏掉空格的问题，补回归测试并验证'
```

真实任务会调用 DeepSeek，可能产生费用。模型可能收到任务、文件、检查输出及显式加载的项目指引。隐藏文件也可能被读取，遍历时忽略某些目录不能保护密钥。请使用去掉凭证的独立工作副本。

| 参数 | 授权范围 |
| --- | --- |
| 仅指定 `-root` 与任务 | 只读文件工具，无项目代码执行。 |
| `-instructions pkg/web` | 读取根目录到 `pkg/web` 的可信指引。每层优先非空 `AGENTS.override.md`，其次 `AGENTS.md`，合计含路径标题最多 32 KiB。不改变工具范围。 |
| `-skills` | 公开[可信项目技能](skill-orders.md)目录，允许通过 `skill` 按需加载正文。关闭目录仍能用文件工具读到这些文件。 |
| `-write` | 第二步起可创建和修改文件，直接落盘，无逐次确认或自动回滚。 |
| `-go-test` | 第二步起可调用名为 `test` 的固定命令 `go test -count=1 ./...`，成功成为结束条件。与 `-write` 相互独立。 |

**检查命令以当前用户身份执行。** 即使没有 `-write`，测试本身也能写文件、访问网络、读取宿主资源。启用写入后，模型可生成将被执行的代码。请只在可信项目或受隔离的执行环境中授权。固定参数和环境变量白名单不能代替操作系统隔离。文件工具的 `os.Root` 约束不适用于子进程。

## 用 SDK 提交任务

[RunTask](../../pkg/coding/task.go)适合一次性任务。以下片段假设宿主已提供上下文、工作区路径、任务和 `llm.LLMAdapter`，并已授权在隔离环境中执行测试。只读时改用 `coding.TaskOptions{}`。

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

- 每次任务使用新的工作区和日志。首步只有四个只读工具和可选技能，后续按宿主授权开放。默认最多 24 步、每步 8 次工具调用、4 个并行只读调用、总时限 5 分钟。通过 `MaxSteps` 和 `Timeout` 修改步数和总时限。保留[瞬态错误重试和溢出恢复](agent.md)。模型可见的单条工具结果上限为 32,768 个 Unicode 码点，全部结果正文合计 65,536 个码点。
- 配置 `Checks` 后，至少需要首步调查、每 8 项检查一步和最后一步答复。若步数或执行次数从一开始就不足，会在请求模型前报错。所有命名检查都必须在工作区工具最后一次成功写入后通过。预览和未写入的失败不使旧结果失效。相同检查重跑失败会清除先前的通过状态。外部进程和测试自行写入不计入版本。重要验收应使用模型不能改写的独立测试。
- 未验证或答复为空时，宿主最多要求继续两次。检查次数不足、步骤耗尽或取消会返回错误。`Answer` 仅保留被接受的答复。`Files` 包括已写入的路径，不代表最终差异。`PassedChecks` 和 `PendingChecks` 描述当前版本的证据，未配置检查时均为空。即使执行失败，也可读取进度和 `Log`。日志可能包含敏感信息和被拒绝的答复。
- 默认每条检查超时 2 分钟，所有命令共享 4 次机会。宿主用 `CheckOptions.Env` 添加或删除环境变量，默认只保留路径、用户目录、临时目录及 Go 缓存等设置。标准输出与错误输出合并，保留首尾各 8 KiB 的原始字节并清理控制字符。

## 工具契约

文件工具只接受工作区内以 `/` 分隔的相对路径。拒绝绝对路径、`..` 和符号链接。读写限 1 MiB 以内、不含 NUL 的 UTF-8 普通文件。

| 工具 | 参数和行为 |
| --- | --- |
| `list_files` | 递归列出普通文件。可选 `path` 目录、`glob` 文件名模式、`limit` 和 `offset`。 |
| `search_files` | 同上，必填 `query`。默认区分大小写、按行字面搜索。可设 `regex` 使用 Go 正则及 `ignore_case` 忽略大小写。 |
| `symbols` | 在相同目录范围解析 Go 声明，返回文件、行号、类别和名称。可按 `query` 名称子串和 `ignore_case` 过滤，如 `Cache.Get`。跳过有语法错误的文件，不做类型和构建标签解析。 |
| `read_file` | 必填 `path`，从第 `offset` 行读取，首行为 1。默认 200 行，最多 500 行和 32 KiB。超长行会截断。 |
| `edit_file` | 先读取，再传 `path`、非空且唯一的 `old_string` 和 `new_string`。遇到 `FS_STALE_VERSION` 时重新读取。 |
| `write_file` | 用 `path` 和 `content` 在已有目录新建文件。依赖硬链接避免覆盖。 |
| `apply_patch` | `changes` 含 1–64 项，最多 16 个文件。每项沿用编辑或新建格式。一份文件的所有替换均匹配同一份已读原文且不能重叠。可选 `preview: true` 只预检并显示片段。 |
| `run_check` | 只接受已注册的 `name`，不能追加参数、目录或 shell 文本。失败作为带诊断的工具错误返回给模型。 |

前三个工具默认返回 50 条，最多 200 条和 16 KiB。截断时保留原过滤条件，根据提示的 `offset` 从第几条匹配结果继续。每次重新扫描，文件变动可能影响分页。扫描上限为 20,000 个目录项和 32 MiB 读取量，遇到此类限制需缩小 `path` 或 `glob`。默认从 `.` 开始，跳过符号链接和 `.git`、`vendor`、`node_modules` 等目录。只有 `read_file` 能建立初次编辑所需的读取记录。

补丁先预检所有文件，再按首次出现的路径顺序逐个发布。每个文件单独发布，写入中途失败会列出已写路径，不做跨文件回滚。旧文件在重命名前复核内容和普通权限位，最后一次检查与重命名之间仍可能有外部写入竞争。

## 自行装配

每个 Agent 单独 `coding.Open(dir)`，在 Agent 停止后关闭工作区。`w.ReadOnlyPipeline()` 仍只注册列表、搜索、读取。用 `.WithTool(w.SymbolsTool())` 添加符号定位。允许同时创建和编辑时才能注册 `w.ApplyPatchTool()`。需要单次审批时在[流水线](tools.md)添加审批中间件。

用 `w.NewChecks(opts)` 冻结检查配置，再注册 `checks.Tool()`。宿主可在 [SetBeforeStop](agent.md) 中查询 `checks.Passed(name)` 和 `checks.Remaining()`。单独注册检查工具不会强制验收。通过 `w.ProjectInstructions(ctx, dir)` 和 `sys.Register` 加载指引。
