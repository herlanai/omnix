# 多轮对话与工具调用限制

[文档目录](README.md) · [English](../en/agent-runtime.md) · [事件与钩子](agent.md) · [可运行示例](../../examples/harness/main.go)

运行 `go run ./examples/harness`，首轮模拟一次限流，重试后并行读取两项状态，第二轮直接用上一轮的工具结果统计通过数。运行 `go run ./examples/agent_loop -timezone Asia/Shanghai` 则先读一次时钟，再计算该次读数 90 分钟后的时间。两个示例都不需要密钥。配置模型后可用 `go run ./examples/chat` 连续对话。

## 复用一个会话

同一段对话共用一个 Agent、一个 SessionLog 和一个 [Harness](../../pkg/harness)。以下代码假设已按 [Agent 指南](agent.md) 创建会话、系统提示词、工具管道和模型适配器，并注册了时钟工具。

```go
a := agent.NewAgent(id, log, sys, pipeline, adapter, agent.AgentOptions{
    MaxSteps: 8, MaxHistoryTurns: 12, MaxToolCallsPerTurn: 12,
    MaxToolCallsPerStep: 4, MaxConsecutiveToolFailures: 3,
    StopBatchOnDenial: true, DefaultTimeout: 30 * time.Second,
})
defer a.Dispose()
chat := harness.New(a)
for _, prompt := range []string{"东京现在几点？", "从刚才的读数起算，90 分钟后呢？"} {
    result, err := chat.Run(ctx, prompt)
    if err != nil {
        return err
    }
    fmt.Println(result.Answer, result.ToolCalls, result.Usage)
}
```

- `Run` 串行处理同一会话的请求。排队时取消不会入队到 Agent。开始后取消会传给模型和工具，并等待它们退出。适配器和工具需要响应上下文取消。
- 成功时 `Answer` 只含最终答复。失败时查看 `Reason`、`Steps`、`ToolFailures`、`Retries` 等字段。可用 `errors.Is` 判断取消和超时。诊断用的 `Events` 可能含草稿、参数或敏感数据，请勿直接展示给用户。
- 需要异步调用时，使用 `a.RunContext(ctx, prompt)` 与 `a.WhenIdle`。忙碌、有待处理的输入或日志中存在未结束回合时，前者返回 `agent.ErrBusy`。单轮上下文与宿主权限取交集，单轮限时不会改动下一轮的设置。交给 Harness 管理的 Agent 请通过同一个 Harness 提交输入。

## 控制上下文与执行循环

下列新增选项默认关闭。模型请求中的历史窗口和截断不改变原始日志。

| 选项 | 行为 |
|---|---|
| `MaxHistoryTurns` | 保留最近 N 个已结束回合和当前回合，以整轮为单位保留工具请求与结果。可配合 `MaxToolResultRunes`、`MaxToolHistoryRunes` 控制单条和合计长度。 |
| `DeferredTools` | 将已注册的工具名延迟到 `search_tools` 命中后的下一步开放。发现状态只在本轮有效，开始新请求序列时重置。每步仍受权限约束。 |
| `MaxToolCallsPerTurn` | 限制一轮内模型发起的工具调用总数，包括搜索。超出剩余额度的整批请求在执行前被拒绝。恰好用完时，若 `MaxSteps` 还有余量，模型只能给出总结。 |
| `MaxConsecutiveToolFailures` | 按整批失败的连续步数计数。相同参数再失败会提示调整策略，达到上限后只允许总结。任一工具成功或收到用户追加指示会清零。 |
| `StopBatchOnDenial` | 中间件明确拒绝时跳过该批尚未开始的调用。已开始的并行调用仍可能完成。 |

按需发现示例可用 `go run ./examples/agent_eval -only tools-discovery`。把 `knowledge.SearchName` 和 `knowledge.ReadName` 放入 `DeferredTools` 时，显式允许名单要同时包含目标工具和 `agent.SearchToolsName`。请勿在管道里另注册同名搜索工具。搜索只返回候选信息，调用要在后续步骤进行。默认命中最多 3 个，可指定 1 到 5 个。

[Agent Lab](agent-eval.md) 中的建模与知识库对话还会在停止前检查本轮是否真的构建成功，或引用是否来自本轮检索。未通过时最多请求一次修正，失败的候选答复不会发布。评测模式按原始输出评分。

## 设计参考

工具发现和失败反馈参考 [ADK Go 工具搜索](https://github.com/google/adk-go/blob/a1febbfa2147edb91f0ac581960d9911c74f602e/tool/toolsearch/toolsearch.go)、[重试插件](https://github.com/google/adk-go/blob/a1febbfa2147edb91f0ac581960d9911c74f602e/plugin/retryandreflect/plugin.go) 和 [Noodle 循环](https://github.com/poteto/noodle/blob/82d2921c52370f23f29086de81ccfb600939c037/loop/loop_cycle_pipeline.go)。同批拒绝处理参考 [OpenCode](https://github.com/opencode-ai/opencode/blob/73ee493265acf15fcd8caab2bc8cd3bd375b63cb/internal/llm/agent/agent.go)。按需读取完整内容和限制检索结果长度参考 [Caveman](https://github.com/JuliusBrussee/caveman/blob/95227c7c981aa64e97c2398cb3d704e2612fe4b7/proxy/internal/middleware/recovery.go) 和 [RAGFlow](https://github.com/infiniflow/ragflow/blob/7b54155add26e3f94b0d1ea71fb36d436e8455d0/internal/handler/mcp_retrieval_budget.go)。具体接口和限制以 OmniX 的实现为准。
