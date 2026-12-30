# 运行 Agent

[文档目录](README.md) · [English](../en/agent.md) · [工具](tools.md)

`Agent` 在 Go 进程内执行模型请求和工具调用。构造函数接收会话日志、适配器，以及可选的提示词和工具组件。日志保存在内存中，存储接入由宿主另外负责。

## 从离线适配器开始

使用 [`go.mod`](../../go.mod) 指定的 Go 版本。将以下完整程序保存为 `/tmp/omnix-agent-guide.go`，在仓库根目录执行 `go run /tmp/omnix-agent-guide.go`。程序不需要凭证或网络连接。

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/herlanai/omnix/pkg/agent"
	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/llm"
	"github.com/herlanai/omnix/pkg/session"
)

type offlineAdapter struct{}

func (offlineAdapter) Name() string { return "offline" }

func (offlineAdapter) Chat(ctx context.Context, req llm.ChatRequest, emit func(llm.StreamChunk)) (llm.Usage, error) {
	if err := ctx.Err(); err != nil {
		return llm.Usage{}, err
	}
	emit(llm.StreamChunk{Kind: llm.ChunkText, Text: "Hello from the offline adapter."})
	emit(llm.StreamChunk{Kind: llm.ChunkDone})
	return llm.Usage{}, nil
}

func main() {
	id := brand.NewSessionID("offline-guide")
	log := session.NewSessionLog(id)
	a := agent.NewAgent(id, log, nil, nil, offlineAdapter{}, agent.AgentOptions{
		DefaultTimeout: 5 * time.Second,
	})
	defer a.Dispose()

	if err := a.Run("Hello"); err != nil {
		panic(err)
	}
	waitCtx, stopWaiting := context.WithTimeout(context.Background(), 10*time.Second)
	defer stopWaiting()
	if err := a.WhenIdle(waitCtx); err != nil {
		a.Cancel(agent.CancelUser)
		panic(err)
	}

	// Idle is a lifecycle state, not a successful execution result.
	for _, event := range log.Events() {
		switch data := event.Data.(type) {
		case session.AssistantMessageData:
			fmt.Println(data.Content)
		case session.AgentErrorData:
			fmt.Printf("execution error: %s\n", data.Message)
		case session.TurnEndData:
			fmt.Printf("turn %d: %s\n", data.Turn, data.Reason)
		}
	}
}
```

输出为 `Hello from the offline adapter.`，随后是 `turn 0: finished`。当前循环使用值为 `finished` 的 `ReasonFinished`；另外定义的 `ReasonCompleted` 是不同的值。

## 装配应用边界

[`NewAgent`](../../pkg/agent/agent.go) 接收 `(id, log, prompt, pipeline, adapter, options...)`。应传入有效日志，并使用创建该日志时相同的会话 ID。提示词组装器和流水线可以为 nil。构造时允许传入 nil 适配器，但执行 step 时会失败。

[`LLMAdapter`](../../pkg/llm/llm.go) 接口有两个方法：`Name` 和 `Chat`。`Chat` 接收请求，通过回调按顺序交付分片，再返回用量或错误。适配器应顺序调用回调，并在返回前停止使用回调；通过传入的上下文响应取消。

内置网络适配器是 [`provider_deepseek`](../../pkg/llm/provider_deepseek/deepseek.go)。[`examples/chat`](../../examples/chat/main.go) 展示凭证配置和直接请求。使用 `RegisterProvider(name, adapter)` 注册其他服务。非空的 `AgentOptions.Provider` 必须匹配已注册名称或构造时适配器的 `Name()`，否则该步失败。

`Model`、`MaxTokens` 和 `ReasoningEffort` 会进入请求；模型名为空时，当前默认值是 `deepseek-chat`。[工具流水线](tools.md) 提供模型可见的 schema 和执行查找。在提交任务前完成配置，不要在执行期间修改流水线或工具定义。

## 提交和等待

`Run` 按需启动 worker 并将一个 turn 入队。`Followup` 将另一个 turn 入队，不会向当前模型流注入输入。worker 顺序处理 turn，每个 turn 可以包含多个模型与工具 step。

提交成功只表示接受，不表示完成。使用 `errors.Is` 处理 `agent.ErrTurnQueueFull` 和 `agent.ErrDisposed`。队列有容量限制，但 worker 会并发取出请求，因此不要依赖固定数量的提交必定被接受。

提交成功后调用 `WhenIdle(ctx)`。它等待当前忙碌期间已接受的工作结束；后续提交可能开启新的忙碌期间。返回值只表示等待结果，不表示模型或工具是否成功。

## 控制执行生命周期

| 方法 | 行为 |
|---|---|
| `SetRunContext(parent, timeout)` | 设置 turn 开始时使用的父上下文和超时。非正 timeout 回落到 `DefaultTimeout`；两者为零时只受父上下文取消约束。 |
| `Cancel(cause)` | 取消活动执行，丢弃排队请求。 |
| `CancelWithOptions(cause, agent.CancelOptions{KeepInbox: true})` | 取消活动执行，保留排队请求。 |
| `Dispose()` | 永久关闭 Agent，取消工作并等待 worker；支持重复和并发调用。 |

传给 **WhenIdle** 的上下文超时只会停止等待。停止执行需要调用 `Cancel`，或取消通过 `SetRunContext` 设置的父上下文。已经取消的父上下文也会影响之后继续使用它的 turn。

取消是协作式的。忽略上下文的工具或适配器可能使 `Dispose` 一直等待。不要在 Agent 自己的工具回调中同步调用 `Dispose`：它会等待正在执行该回调的 worker。

## 读取结果和错误

等待结束后读取 `log.Events()`，检查具体事件载荷：

- `AssistantMessageData` 包含累计的助手文本和推理内容；取消前收到的部分文本会保留。
- `ToolResultData` 包含 `IsError` 和输出文本。工具失败通常会成为下一次模型 step 的输入，而不是立即令整个 turn 失败。
- `AgentErrorData` 记录执行错误。当前 `TurnEndData.Reason` 正常结束为 `finished`，取消或 deadline 错误为 `aborted`，其他执行错误为 `interrupted`。

直接调用适配器时，`Chat` 会返回错误。使用 `errors.As` 提取 `*llm.LlmFailure`，使用 `errors.Is` 检查包装后的上下文错误。Agent 持久化的错误事件是文本，不是原始 Go error 对象。

复用同一日志能让新的执行器读取既有对话，包括工具调用和结果。不要让两个执行器同时驱动同一日志。加载得到的事件切片不会自动成为可运行的 `SessionLog`；存储、恢复、检查点和重启编排由宿主负责。应将返回的事件载荷视为只读。

## 多步执行与预算

[离线示例](../../examples/harness/main.go)演示两个模型分工完成一次任务。队列和步骤边界参考 [DeepSeek Harness 的 Agent 循环](https://github.com/deepseek-ai/deepseek-harness/blob/741a7ae1a55f760398cf93ae3fd9dbd97cb07e90/packages/core/agent-loop/src/agent.ts)。

- `Steer(text)` 在下一步追加指令，空闲时唤醒 Agent。`Inject(text)` 仅排队。每个新轮次先领取全部步骤消息，再领取一条轮次消息。队列变化写入日志，`Resume()` 唤醒已恢复日志中的待领取输入。宿主负责保存日志和修复中断时未闭合的轮次。
- `SetPreStep` 可以改写输入或拒绝执行。拒绝产生 `blocked`，首步改写为空产生 `completed`。`StartsRequestSeries` 从本次输入开始构造新的模型历史，保留原始日志。原始排队内容在钩子之前已写入日志，敏感信息应在提交前脱敏。
- `SelectModel(&agent.ModelSelection{Provider: "report", Model: "summary"})` 设置后续步骤的路由，传入 nil 恢复构造参数。当前步骤在调用钩子前已锁定路由，重试时保持不变。重建 Agent 时需重新配置路由。
- `MaxParallelToolCalls` 默认为串行。设置大于 1 的上限后，连续且标记了 `ParallelSafe` 的工具可以并发运行，其他工具单独执行。结果按请求顺序写入。执行函数与全部中间件均需支持并发，具有顺序依赖的工具应保持串行。
- `MaxSteps` 限制每轮模型步骤数。`MaxToolCallsPerStep` 超限时整批拒绝，两个限制均以 `interrupted` 结束。`MaxToolResultRunes` 按 Unicode 码点限制发给模型的单条结果，日志保留全文。三项默认为零，表示不限。
- 将 `llm.DefaultRetryConfig()` 的地址传给 `AgentOptions.Retry`，仅在尚未输出任何分片时重试过载或限流错误。默认关闭。查看 `llm/retry`、`llm/error`、`llm/done` 获取重试、失败类型和用量。工具不会自动重试。
- 通过 `SetCompactor(compaction.New(cfg, nil))` 启用离线摘要。也可显式传入 `&compaction.LLMEngine{Adapter: adapter, Model: model}`，这会把旧对话与工具输入输出发给指定模型并可能产生额外费用。摘要请求独立于主循环的用量统计，失败时保留原上下文。阈值为估算值，最新用户指令和配对的工具交互会受到保护。

### 限制工具历史

`AgentOptions.MaxToolHistoryRunes` 在单条结果裁剪之后，按 Unicode 码点限制一次请求中所有工具结果的正文总量。默认零表示不限。优先保留最近结果。旧内容可能缩成省略号，预算极小时最早的正文可能为空。调用 ID、错误标志和原始事件仍保留。此限制也适用于重试和送入摘要器的历史，不包含提示词、调用参数、对话文本等其他内容。[离线测量](../../pkg/agent/history_budget_test.go)可复现结果。

### 在结束前检查任务

通过 [SetBeforeStop](../../pkg/agent/stop.go) 安装宿主验收函数。每轮开始时固定函数和继续次数上限。当模型未请求工具且没有待处理的步骤消息时，钩子收到 `StopAttempt` 的轮次、步骤、候选答复与已要求继续的次数。

- 返回 `("", nil)` 接受，返回非空白反馈和 nil 则在同一轮的下一步继续，仍受 `MaxSteps`、原时限、按步工具范围和准入钩子约束。反馈以 `before_stop` 来源的用户角色消息保存。只在此处发送可信指令，将不可信诊断保留在工具结果中。
- 返回错误或超出允许的继续次数会中断。上限为零时首次拒绝就中断。传入 nil 可移除钩子。
- 候选答复仍保存在日志里，不能将最后一个流式文本片段当作验收证据。参见[编程任务](coding.md)的 `TaskResult`。

## 每步可用的工具

在 `SetPreStep` 中设置 `PreStepDecision.AllowedTools`。例如首步设置为 `[]string{"list_files", "search_files", "read_file"}`，让 [编程 Agent](coding.md) 先调查再修改。只填已注册的名称，拼写错误会在请求发出前中断该轮。空切片 `[]string{}` 禁用所有工具，nil 继承当前权限。每步重新决定，`agent/pre-step` 记录该步的配置。

白名单同时过滤模型可见的 Schema 和流水线派发，包含 `run_code` 的嵌套工具调用。越权调用会生成配对的错误结果，模型可以换一种方式继续。宿主可通过 `tools.WithAllowedTools(ctx, names)` 给父上下文设置上限，子范围只能进一步收窄。授权按工具名生效，仍需宿主限制已授权工具可以执行的操作。

## 模型拒绝过长的上下文时

参考 [Pi 的上下文恢复流程](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/src/core/agent-session.ts)，设置 `AgentOptions.RecoverContextOverflow = true` 可允许每步额外发起一次更短的请求。默认关闭。这次请求独立于限流和过载的退避次数，记录为 `llm/retry`，可能产生额外费用。

1. 仅当模型明确返回 `llm.FailContextOverflow`、尚未交付任何分片且上下文未取消时才尝试恢复。
2. 如果通过 `SetCompactor` 配置了压缩器，可以在预估阈值以下压缩旧历史。仍保护最新指令、`KeepTail` 和工具配对，摘要必须减少预估用量。
3. 没有可用摘要时，仅在重试副本中将单条长工具结果缩至 1,024 个 Unicode 码点，保留首尾和调用 ID。无法缩小时，返回原错误。重试保留模型、系统提示词和工具范围，已执行的工具不会重放。

DeepSeek 适配器收到 `[DONE]` 且整批工具调用校验通过后才交付调用。中途断流、格式损坏或超出输出长度均会报错。无法分类的 HTTP 400/422 记为 `unknown`，不会触发压缩。

## 验证行为

参考 [Agent 实现](../../pkg/agent/agent.go)、[生命周期和重放测试](../../pkg/agent/agent_test.go)，以及[离线工具循环示例](../../examples/agent_loop/main.go)。

```sh
go test ./pkg/agent
go run ./examples/agent_loop
```
