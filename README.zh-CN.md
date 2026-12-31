# omnix

**可嵌入 Go 应用的 Agent 运行时，支持持久会话状态与工具调用。**

[English](README.md) · [简体中文](README.zh-CN.md)

omnix 将 Agent 执行循环、工具调用和可重放的会话状态放在同一个 Go 进程中。核心由追加式事件日志、状态投影、四阶段工具流水线和 DeepSeek 流式适配器组成，规划、持久化、子代理和工作流则以独立包提供。

项目仍在持续开发。可以先运行本地示例，再按应用需求装配各个组件。

## 可以用来做什么

- **构建历史可追踪的 Agent。** 将轮次、模型回复、工具调用和结果记录为会话事件，派生当前状态，或重放已保存的对话。
- **为工具配置执行策略。** 通过中间件校验参数，处理审批、访问限制、超时和结果加工。
- **管理有状态的规划。** 在会话中维护目标、待办和计划模式，并按需向模型提供规划工具。
- **接入 Go 应用。** 注入模型适配器、注册工具、选择持久化方式，在应用内组合子代理和工作流。

## 快速开始

需要 **Go 1.26.6 或更新版本**。SQLite 使用 `github.com/liustack/sqlite` 驱动。

```bash
git clone https://github.com/herlanai/omnix.git
cd omnix
go run ./examples/agent_loop
go run ./examples/tutorial
```

这两个示例均不需要模型 API Key。试试 `go run ./examples/agent_loop -timezone Asia/Shanghai`，首轮调用[当前时间工具](docs/zh-CN/tools.md#获取当前时间)，第二轮沿用这次读数计算 90 分钟后的时间。加 `-single` 可查看首轮事件记录。`tutorial` 介绍会话与投影，其中的目标工具部分尚未创建目标，因此当前会输出 `GOAL_NOT_FOUND`。

在已有 Go 模块中引入：

```bash
go get github.com/herlanai/omnix
```

### 创建会话

会话状态由事件日志派生。如果需要随事件追加反复读取状态，可以启用增量投影。

```go
package main

import (
	"fmt"

	"github.com/herlanai/omnix/pkg/brand"
	"github.com/herlanai/omnix/pkg/session"
)

func main() {
	log := session.NewSessionLog(brand.NewSessionID("hello"))
	log.EnableIncrementalProjection()

	if _, err := log.Append(session.UserMessageData{Content: "Hello, omnix!"}); err != nil {
		panic(err)
	}

	for _, message := range log.Projection().Messages {
		fmt.Printf("%s: %s\n", message.Role, message.Content)
	}
}
```

输出：

```text
user: Hello, omnix!
```

### 运行 Agent

[Agent 循环示例](examples/agent_loop/main.go) 将 `SessionLog`、系统提示词、工具 `Pipeline` 和 `llm.LLMAdapter` 传入 `agent.NewAgent`。要进行[多轮对话](docs/zh-CN/agent-runtime.md)，只需创建一次 `chat := harness.New(a)`，逐轮调用 `chat.Run(ctx, prompt)`。每次调用等待本轮结束，返回回答、工具调用次数、用量和事件。会话结束后由调用方执行 `a.Dispose()`。

需要直接控制异步执行时，可使用以下 Agent 方法。

1. 启动前完成适配器、工具和中间件配置。
2. 使用 `SetRunContext` 设置执行上下文。
3. 通过 `Run` 或 `Followup` 提交输入；返回值表示输入是否已被接受。
4. 使用 `WhenIdle(ctx)` 等待已接受的工作结束；从会话事件中读取模型或工具错误，以及轮次结束原因。
5. 使用 `Cancel` 取消活动执行，在不再使用 Agent 时调用 `Dispose`。

`WhenIdle` 的上下文超时只会结束等待。执行的取消由运行上下文或 `Cancel` 控制，工具实现需要响应自己的上下文。

### 试用编程 Agent

```sh
go run ./examples/coding
```

[编程任务入口](pkg/coding/task.go)支持定位 Go 声明、批量预检和修改文件、运行宿主指定的检查。离线示例先运行一个会失败的回归测试，修复两个文件后重新测试，通过后才能结束。

传入 `-root` 和任务可接入 DeepSeek，默认只读。`-write` 允许写入，`-go-test` 单独授权并要求运行项目测试。测试可执行模型生成的代码，请先阅读[执行权限与工作区范围](docs/zh-CN/coding.md)。设计依据与可复现实验见 [100 个开源项目调研](docs/agent-harness-100.md)。

### 用项目技能协调多个 Agent

```sh
go run ./examples/skill_order
```

两个 Agent 并行读取客户端和服务端代码。宿主核对引用的文件和行号后，第三个没有文件访问权限的 Agent 比对接口路径。示例可离线运行。模型规划、工具授权和失败重试见[项目技能与分阶段任务](docs/zh-CN/skill-orders.md)。

### 评测 Agent 能力

运行 `go run ./examples/agent_eval -chat`，打开 [Agent Lab](http://127.0.0.1:7820/)。可以连续追问，也可以从 **27 道题**里选一题运行，查看工具调用和评分结果。首次构建使用 Node.js 24 和 pnpm 10。选择离线演示不会消耗模型额度。

- [知识库](http://127.0.0.1:7820/?tool=knowledge)默认检索本地示例文档，可展开参考资料核对原文。接入本地文件或 RAGFlow 请看[检索指南](docs/zh-CN/knowledge.md)。选用 RAGFlow 后，离线演示也会将查询发往该服务器。
- [3D 建模](http://127.0.0.1:7820/?tool=model3d)可在本机生成复古火箭、青瓷花瓶或打孔法兰，检查网格、修改参数并下载 GLB、STL、OBJ 或 JSON。详见[建模指南](docs/zh-CN/model3d.md)。
- [Computer Use](http://127.0.0.1:7820/?tool=computer_use) 在隔离的 Google Chrome 或 Playwright Chromium 中运行。点击**离线试跑**可查看实际操作与截图。要操作 [macOS 指定窗口](docs/zh-CN/computer-use.md)，先运行 `go run ./examples/computer_use` 检查权限。

批量测试可先列出题目，再离线自检。

```sh
go run ./examples/agent_eval -list
go run ./examples/agent_eval
```

在 `examples/agent_eval/config.local.json` 填写 `app_key` 后，可以在对话页使用 DeepSeek，也可以运行 `go run ./examples/agent_eval -live -suite smoke`。两种在线调用都会产生费用。配置、全量测试、失败分析和改进前后对比见[评测指南](docs/zh-CN/agent-eval.md)。

### 体验 DeepSeek 适配器

聊天示例会发起真实 API 请求，需要提供自己的凭证：

```bash
export DEEPSEEK_API_KEY="your-api-key"
export DEEPSEEK_MODEL="deepseek-chat"
go run ./examples/chat
```

`DEEPSEEK_MODEL` 默认使用 `deepseek-chat`。首轮直接演示模型流式访问，交互续聊时由 Agent 调用 `get_current_time`。可以试着问“东京今天是星期几？”或“纽约距离午夜还有多久？”。

## 工作方式

```text
Application input
       |
       v
Agent turn / step loop <----> LLM adapter
       |                         |
       |                    Tool requests
       |                         v
       |        pre -> execute -> post -> result
       |                         |
       +------ session events ---+
                    |
                    v
             Append-only log
              /           \
       Projections     Persistence
```

一个轮次可以包含多次模型请求与工具执行。事件记录执行过程，投影提供当前状态视图，持久化保存历史以供加载和重放。压缩通过表面替换调整可见历史，保留原始事件。

## 模块

| 领域 | 包 | 职责 |
| --- | --- | --- |
| 运行时 | [`agent`](pkg/agent)、[`harness`](pkg/harness)、[`session`](pkg/session)、[`eventbus`](pkg/eventbus) | 多轮执行、事件历史、投影、通知 |
| 编程 | [`coding`](pkg/coding) | 编程任务、符号定位、批量补丁、版本校验与测试反馈 |
| 模型访问 | [`llm`](pkg/llm)、[`provider_deepseek`](pkg/llm/provider_deepseek) | 适配器接口、流式响应、用量、错误分类 |
| 工具 | [`tools`](pkg/tools)、[`approval`](pkg/approval)、[`sandbox`](pkg/sandbox) | 参数 Schema、中间件、访问决策、执行约束 |
| Computer Use | [`computeruse`](pkg/computeruse)、[`browser`](pkg/computeruse/browser) | macOS 窗口和隔离 Chromium 的截图、键鼠操作与授权 |
| 知识库 | [`knowledge`](pkg/knowledge)、[`ragflow`](pkg/knowledge/ragflow) | 本地或远程检索、片段分页与来源引用 |
| 3D 建模 | [`model3d`](pkg/model3d) | 纯 Go 网格构建、检查、PNG 预览与导出 |
| 规划 | [`goal`](pkg/goal)、[`todo`](pkg/todo)、[`plan`](pkg/plan)、[`skills`](pkg/skills) | 目标状态、待办、计划模式、技能发现 |
| 存储 | [`persistence`](pkg/persistence)、[`sqlite`](pkg/persistence/sqlite)、[`storage`](pkg/storage) | JSONL、SQLite/FTS5、作用域存储 |
| 编排 | [`subagent`](pkg/subagent)、[`workflow`](pkg/workflow)、[`mcp`](pkg/mcp) | 子代理接口、工作流、MCP 工具桥接 |
| 本地执行 | [`fs`](pkg/fs)、[`shell`](pkg/shell)、[`subprocess`](pkg/subprocess)、[`jobs`](pkg/jobs) | 文件、命令、进程、后台任务 |
| 可观测性 | [`telemetry`](pkg/telemetry)、[`tokenmeter`](pkg/tokenmeter) | 会话指标、Token 估算与预算 |

## 示例

在仓库根目录运行以下命令。

| 命令 | 内容 |
| --- | --- |
| `go run ./examples/tutorial` | 事件、投影与目标工具校验 |
| `go run ./examples/coding` | [编程示例](examples/coding)在临时目录复现失败、修复两个文件并重新测试 |
| `go run ./examples/harness` | [两轮离线对话](examples/harness/main.go)演示限流重试、并发查询、切换适配器和复用上轮结果 |
| `go run ./examples/agent_loop` | 查询当前时间，再用同一次读数计算 90 分钟后的时间 |
| `go run ./examples/agent_eval` | [Agent 评测](docs/zh-CN/agent-eval.md)，生成 HTML 和 JSON 报告。加 `-live` 调用 DeepSeek |
| `go run ./examples/agent_eval -chat` | 在 [Agent Lab](http://127.0.0.1:7820/) 中对话、运行单题评测和试用工具 |
| `go run ./examples/knowledge -full` | [检索示例文档](docs/zh-CN/knowledge.md)，逐页读取匹配片段的全文 |
| `go run ./examples/model3d` | 在临时目录中[生成复古火箭](docs/zh-CN/model3d.md)，加 `-sample flange` 生成打孔法兰 |
| `go run ./examples/computer_use` | [Mac 桌面权限自检](docs/zh-CN/computer-use.md)，加 `-test-textedit` 在空白文档中试用中文输入 |
| `go run ./examples/usage` | SDK 组件与 JSONL 持久化 |
| `go run ./examples/todo` | 待办写入与状态派生 |
| `go run ./examples/workflow` | 串行与并行编排 |
| `go run ./examples/skill_order` | 用[项目技能](examples/skill_order)并行检查代码，验收通过后交接结果 |
| `go run ./examples/subagent` | 子代理后端与生命周期 |
| `go run ./examples/sandbox_approval` | 沙箱模式与审批策略解析 |
| `go run ./examples/mcp` | 使用内存传输实现 MCP 工具桥接 |
| `go run ./examples/chat` | DeepSeek 流式对话，需要 API Key |

## 性能

### 长会话中的本地 Agent 循环

[基准代码](pkg/agent/benchmark_test.go)先生成流式历史，每组包含一条用户消息、98 个文本分片和一条助手消息。预热一轮后，连续执行 1,000 次 `Run` 到 `WhenIdle`，期间会话持续增长。下表是 Apple M2 Max、macOS arm64、Go 1.26.6 上五次测试的中位数。基线为提交 `54763b1`，将同一份基准文件复制到该版本即可对比。

测试使用只读离线适配器，覆盖调度、历史构建和事件写入。未计入首次历史加载、请求编码、网络、模型推理或外部工具。日志扩容与垃圾回收会影响不同规模的耗时。

| 初始事件数 | 原耗时/轮 | 新耗时/轮 | 加速 | 分配字节/轮 |
| ---: | ---: | ---: | ---: | ---: |
| 1,000 | 346.960 µs | 7.531 µs | 46× | 1,452,866 → 9,958 |
| 10,000 | 969.614 µs | 7.866 µs | 123× | 3,213,077 → 10,722 |
| 100,000 | 4,722.720 µs | 5.650 µs | 836× | 20,901,355 → 16,088 |

```sh
go test ./pkg/agent -run '^$' -bench '^BenchmarkAgentLongSession$' -benchtime=1000x -benchmem -count=5
```

### 事件与投影

近期优化减少了事件分发的内存分配，使用合并区间过滤可见历史，并去掉了增量预设比较中的反射。以下为 Apple M5、macOS arm64、Go 1.26.2 环境中三次测试的中位数。

| 微基准场景 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 向 16 个监听器分发事件 | 34.17 ns/op；1 alloc/op | 13.28 ns/op；0 allocs/op |
| 过滤含替换区间的 10,000 条事件 | 215.73 μs/op | 99.27 μs/op |
| 增量处理 10,000 条事件 | 1.010 ms/op；21,683 allocs/op | 0.493 ms/op；1,683 allocs/op |

结果取决于硬件和工作负载。事件总线将列表复制放在注册与注销阶段，使分发无需分配内存，适合分发频繁、监听器变更较少的场景。

复现当前实现的基准：

```bash
go test ./pkg/eventbus ./pkg/session -run '^$' \
  -bench 'BenchmarkEmit|BenchmarkEffectiveEvents' -benchmem -count=3
go test ./tests -run '^$' \
  -bench '^BenchmarkIncrementalH04IncrementalPath$' -benchmem -count=3
go test ./tests -run '^$' -bench '^BenchmarkSQLiteSearch$' -benchmem
```

## 开发与验证

```bash
gofmt -w examples internal pkg tests
go vet ./...
go test ./...
go test -race ./...
```

测试包含本地 HTTP/SSE 模拟服务，运行环境需要允许监听回环地址。代码注释统一使用英文；行为变更应补充回归测试，性能改动使用独立基准衡量。

## 当前实现范围

内置模型适配器面向 DeepSeek，其他模型服务需要实现 `llm.LLMAdapter`。通过 `RegisterProvider` 注册适配器，使用 `SelectModel` 切换后续步骤的模型。详见 [Agent 配置](docs/zh-CN/agent.md)。

宿主提供 MCP 网络传输，按需启用重试、历史压缩与工具并发。沙箱约束能力因后端而异，Windows 实现仍有未完成的约束路径；部署前应核对对应包的实现。

详细行为见 [SDK 执行链路与集成边界](docs/zh-CN/agent.md)。

## 文档

从[简体中文文档](docs/zh-CN/README.md)或 [English guides](docs/en/README.md) 开始阅读。

- [运行时架构](docs/zh-CN/architecture.md)
- [运行 Agent](docs/zh-CN/agent.md)
- [多轮对话与工具调用限制](docs/zh-CN/agent-runtime.md)
- [知识库检索与引用](docs/zh-CN/knowledge.md)
- [3D 建模](docs/zh-CN/model3d.md)
- [工具与执行策略](docs/zh-CN/tools.md)
- [会话持久化](docs/zh-CN/persistence.md)
- [用量与性能观测](docs/zh-CN/observability.md)
- [DeepSeek 网页搜索和抓取](docs/zh-CN/web-tools.md)
- [方舟图片生成](docs/zh-CN/image-tools.md)
- [开发指南](docs/zh-CN/development.md)

## 来源与许可证

omnix 起源于 `dsh-go`，设计参考了 DeepSeek Harness。本仓库独立演进 Go 实现，不声明与上游全部功能完全兼容。

采用 [MIT License](LICENSE)，保留原始版权声明。
