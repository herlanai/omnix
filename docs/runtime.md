# Go 运行时与宿主边界

[使用手册](guide.md) · [设计取舍与 100 个来源](research/README.md) · [验证记录](validation.md)

## 从一个 Go 函数开始

`omnix` 根包只依赖标准库。宿主提供一个 `Model`，选择可用工具和权限。`omnix.Run` 创建一次性会话，`omnix.New` 创建可连续运行的会话。每个 `Agent` 对自己的对话串行处理。需要并发会话，就分别创建实例，按需共享并发安全的模型与只读数据。不要在同一 Agent 的回调内同步调用它的会话方法。

- [quickstart](../examples/quickstart/main.go) 用一个 Go 函数、一个小型模型替身验证工具调用。传 `-model` 可以切换到实际端点。
- [search](../examples/search/main.go) 直接运行公开仓库检索，保留原始来源，不需要对话模型。
- [team](../examples/team/main.go) 使用依赖图调度两个独立的评审会话，汇总者只接收这两项结果。未选择的历史、工作区或工具不会自动共享。

```go
type AddInput struct {
    A int `json:"a"`
    B int `json:"b"`
}
add := omnix.Define("add", "Add two integers.", func(_ context.Context, in AddInput) (int, error) {
    return in.A + in.B, nil
}).Parallel().Timeout(time.Second).MaxCalls(4)

agent, err := omnix.New(omnix.Config{
    Model: provider,
    Tools: []omnix.Tool{add},
    Limits: omnix.Limits{Steps: 5, Calls: 4},
    Observe: func(e omnix.Event) {
        if e.Kind == "tool_end" {
            log.Printf("tool=%s failed=%t", e.Tool, e.Failed)
        }
    },
})
if err != nil { return err }

result, err := agent.Do(ctx, omnix.Task{
    Prompt: "用 add 计算 19 + 23。",
    Allow: []string{"add"},
    Require: []string{"add"},
})
```

以上是宿主函数内的片段，`ctx` 和 `provider` 由应用提供。`Define` 从结构体推导参数 Schema。导出字段默认必填，`json` 标签里的 `omitempty` 或 `omitzero` 表示可选，`doc` 提供说明，`enum` 限定字符串取值。支持嵌套结构体、切片、数字、字符串和布尔值。对二进制请显式编码或传文件引用。解码器拒绝拼错或重复的字段、空值、越界数字与未知枚举。已有动态 Schema 时可用 `DefineJSON` 传入校验器和处理函数。框架先检查 JSON 对象及重复键，具体协议规则交给校验器。

`Tool.Invoke` 是宿主直接执行入口，遵守上下文允许列表、输入校验和该工具的超时。它不维护会话，不触发 Agent 级审批、调用额度、检查点或最终验收。需要这类约束时使用 `Agent.Do`。

## 一轮任务

1. 获取会话锁。若有 `Store`，加载版本和状态。已存在未完成任务时，新的 `Do` 会返回 `ErrPending`。
2. 固化本轮允许列表、必需工具与成品要求。未注册或被排除的必需工具会在首次模型请求前报错。
3. 拷贝模型能看到的消息与工具定义。`Request.Delta` 只发送草稿文本，流未完成时不执行工具。模型回复完整后，再检查批次数量、调用编号和 JSON 外形。
4. 保存提议的调用。命中 `Task.Review` 时整批等待审核，`Decide` 只记录决定。工具参数通过校验后，宿主的 `Authorize` 仍可独立拒绝。
5. 按顺序执行。标记为 `Parallel` 的相邻调用可以一起运行，普通调用在前一组结束后独占执行。即使实际完成顺序不同，结果也按模型发起顺序写回。失败与拒绝同样要对应原调用编号。
6. 模型给出文字答案后，检查成功的工具回执、交付种类以及 `Check`。失败时反馈给模型，最多修正限定次数。`studio.Agent` 还会核对输出文件的长度和完整 SHA-256。
7. 验收通过后保留完整的本轮历史，清空未完成状态，持久化成功再发送 `done`。中断时返回已记录的计数和文件信息，最终答案留空。

[核心循环](../loop.go) · [参数校验](../tool.go) · [调度器](../dispatch.go) · [审批与转向](../control.go) · [持久化](../checkpoint.go)

### 授权与中途输入

`WithAllowedTools(ctx, names)`、`Task.Allow`、`AllowStep` 取交集。`nil` 继承，显式的空切片禁用全部。限制既影响模型看见的工具列表，也在执行时重新检查。恢复不会扩大原任务和原步骤获准的工具名。`Authorize` 只在本地运行，按顺序检查具体参数。传给回调的是副本。自定义 Go 函数属于可信代码，不能靠上下文约束函数内部自行发起的系统调用。

`Review: []string{"*"}` 要求每个已开放的工具先审核。`ErrReview` 时调用 `Reviews` 获取参数和票据，使用 `Decide` 逐条处理，之后 `Resume`。票据与动作一起保存，新提议产生新票据。审批通过不能覆盖已收紧的权限。

把一个 `<-chan string` 交给 `Config.Steering` 可在模型或工具组之间追加用户输入。读取操作不阻塞，建议用带缓冲的通道。收到新指令后，尚未发出的旧调用以跳过结果配对，已产生的回执保留。原始权限、预算和交付要求仍然生效。用 `context.CancelFunc` 中断已发起的工作，具体工具必须主动响应取消。频道里的消息只在接收并保存后成为会话的一部分。

### 预算与重试

| 设置 | 默认值 | 作用 |
|---|---:|---|
| `Steps` / `Calls` | 24 / 48 | 每轮模型步骤与工具尝试总数 |
| `Batch` / `Parallel` | 8 / 4 | 一次提议的最大工具数、允许并行的最大组大小 |
| `HistoryTurns` | 8 | 成功轮次的保留数量，按整轮移除 |
| `ResultBytes` / `HistoryBytes` | 32 KiB / 128 KiB | 单个工具回填文本和模型可见的工具文本总量。不会截断原文件 |
| `Repairs` | 2 | 验收失败后再次请模型修正的次数 |
| `Timeout` | 10 分钟 | 单次驱动运行上限，每次恢复重新计时 |
| `Tokens` / `OutputTokens` | 0 / 0 | 可选的已报告总用量限制和单次输出请求上限 |
| `Retries` | 0 | 临时模型错误的可选额外重试次数 |

`Limits` 里的零表示默认值。总 token 以模型报告为准，最后一次请求可以超出阈值，无法等同于计费硬上限。工具级 `MaxCalls` 按本轮尝试计数，拒绝、失败和已跳过的提议也会计入。模型重试单独统计，只有发出任何可见草稿之前的可重试错误才会触发。遇到明确的 `ErrContextFull`，若有可删的旧轮次或可缩短的工具正文，框架最多做一次缩短重试，保留当前调用配对关系。预算没有覆盖任意自定义模型的内部工作量。

### 工具选择与文件衔接

对于输入固定的确定性工具，可以显式调用 `Memoize()`。在同一任务内，如果工具名相同且去掉无关 JSON 空白后参数完全相同，后续调用可复用第一次成功的工具消息。每次仍检查权限、审批和调用预算。字段顺序不同视作不同输入。回执中的 `reused` 和事件 `tool_reuse` 标记复用，文件列表中不重复添加同一交付。缓存只查找当前任务的历史，不跨任务使用，失败不会被缓存。仅适合来源不变、结果不依赖当前权限范围的工具，不能用它代替支付或订单系统的幂等机制。

模型端的 `Request.Artifacts` 是当前任务已收到的交付记录副本。运行时按尚未满足的要求更新提示，并把未完成的必需工具排在前面。`studio.Agent` 使用这些记录和上下文里出现的文件名来调整模型看到的工具。在生成或提及分析文件前，模型不必处理导出参数。纯文字演示也无需接触图片、数据、引用字段。直接调用 `Studio.Tools` 仍可读取完整定义。提示中的路径只能影响模型建议，不能越过目录、文件种类、摘要和权限检查。

`Task.ForceOnRepair` 默认关闭。启用时，如果验收驳回了提前给出的答案，只剩一个尚未尝试的必需工具且本步可用，下一次请求会仅提供该工具，并设置 `Request.MustCall`。支持该选项的模型适配器可向服务端要求一次工具调用。工具输入仍由模型提供，必须通过校验和审批。已拒绝或失败的调用不会被这个选项再次强制执行。中途追加的新指令会清除当前强制选择。

### 事件

`Observe` 同步、串行接收事件，慢回调会拖慢任务。常见事件为 `step`、`delta`、`retry`、`review`、`steer`、`tool_start`、`tool_end`、`tool_reuse`、`repair`、`done` 和 `interrupted`。`delta` 可能包含私有文本或被驳回的答案。执行前被拒绝的调用没有 `tool_start`。宿主审计应结合 `Result.Calls` 和检查点，事件本身没有回放承诺。

## 处理崩溃和外部动作

`Store` 管理单个会话的完整快照。无状态返回版本 0。`Save(ctx, expected, data)` 必须比较当前版本和 `expected`，只在相符时替换并将版本加一。不同实例发生冲突时，返回 `ErrConflict`。`FileStore` 使用短时排他锁、暂存文件、同步写入与同目录重命名。会话文件未加密。只使用受信任的私有目录。若进程在写入时崩溃，可能遗留 `.lock` 文件，只有确认不存在活跃写入者后才能清理。

| 中断位置 | 可以采取的动作 |
|---|---|
| 模型请求失败，未接受完整调用 | 保留先前回执，恢复后重新请求模型 |
| 已保存提议，还未通过审核 | 读取 `Reviews`，记录决定，再恢复 |
| 已记录可能发出的调用，缺少结果 | `Resume` 返回 `ErrUncertain`。通过 `InDoubt` 获取待核对参数 |
| 同组部分结果已知，另一些不明 | 如果已保存已知结果，只需核对缺失项。按 `InDoubt` 的顺序提交 `Reconcile` |
| 所有回执已落盘 | 从剩余队列或下一次模型请求继续 |
| 新任务与旧任务冲突 | 先查看 `Status`，按情况恢复，或显式 `Discard` |

外部服务与本地文件无法组成同一事务。在无法判定动作是否已生效时，工具应返回包装了 `omnix.ErrUncertain` 的错误。该批次会停止，宿主应查询真实服务记录。`Reconcile` 仅补录核实过的结果，不执行操作。需要幂等性时，业务系统仍应使用自己的订单号或幂等键。`Discard` 不会回滚外部动作。

同一会话恢复时应保持模型协议、工具含义、输入表格、输出根目录和连接端点一致。检查点不会自动打包外部依赖。对本地磁盘、工作区和 MCP 服务的可信边界由宿主决定。

## 文件和编排

`studio.Open` 为一次装配提供一个专用文件目录。`artifact.Store` 先写临时文件再用硬链接发布，操作系统必须支持硬链接。文件名使用种类与 SHA-256 前缀，完整摘要放在回执里。重复内容可以复用原文件。只把受信任工具返回的 `omnix.Delivery` 计为交付，模型写在正文里的文件名或 JSON 对象无法代替回执。`studio.Agent` 默认要求所有交付都能在自己的输出目录中通过检查。需要混合远端文件时，可取 `studio.Tools()` 并在 `omnix.New` 中配置自己的 `Check`。

复杂业务可以组合 `flow.Run[T]`。图执行前一次性校验节点名、依赖及环路。节点只接收其声明依赖的值，结果顺序固定。某个节点失败会取消同组任务并等待退出，未启动项标记为跳过。图调度器本身没有持久化，长期运行的节点可使用各自独立的检查点。

## 从旧版本迁移

模块名仍是 `github.com/herlanai/omnix`，旧版子包与新接口不兼容。先在独立分支或临时 Go 模块中使用本地 `replace`，按需迁移。不要让新版本写入旧会话库。

| 旧应用承担的职责 | 新接入点 |
|---|---|
| 发起一次对话或维护多轮会话 | `omnix.Run`、`New`、`Agent.Do` |
| 工具注册、范围、审批 | `Define`、`WithAllowedTools`、`Task.Review`、`Config.Authorize` |
| 会话保存和恢复 | `Store`、`FileStore`、`Status`、`Resume`、`Reconcile` |
| 连接外部模型和工具 | `model`、`mcp.Connect`、自定义 `ModelFunc` |
| 代码目录和并行工作流 | `workspace.Open`、`flow.Run` |
| 原 Agent Lab 或后端服务 | 在自己的宿主里消费 `Observe`、`Result`，或通过 CLI 的 `-json` 和 `-events` 集成 |

新代码没有继承旧前端、数据库迁移器或旧版部署脚本。升级前请对实际下游应用单独做构建与数据兼容测试。
