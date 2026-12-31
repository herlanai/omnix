# omnix 使用文档

[English](../en/README.md) · [项目介绍](../../README.zh-CN.md)

omnix 是在 Go 进程内运行的 Agent SDK，以事件日志组织执行状态。应用负责提供模型适配器、工具、持久化和执行策略。建议先通过离线示例了解生命周期，再接入模型服务。

## 开始使用

使用 Go 1.26.6 或更新版本，版本要求见 [go.mod](../../go.mod)。在已有 Go 模块中添加 SDK：

```sh
go get github.com/herlanai/omnix
```

本地开发时，在仓库根目录运行：

```sh
go run ./examples/agent_loop
```

这个示例使用本地适配器，不需要 API Key。[Agent 指南](agent.md) 提供完整离线程序，说明如何从事件日志读取执行结果。接着可以通过[工具指南](tools.md) 注册工具并使用执行流水线调用。

## 阅读导航

| 文档 | 内容 |
| --- | --- |
| [运行时架构](architecture.md) | Turn/Step 执行、事件、投影以及组件职责。 |
| [运行 Agent](agent.md) | 构造、提交请求、读取结果、取消和关闭。 |
| [评测 Agent 能力](agent-eval.md) | 离线自检、在线模型评测、失败分析与提示词对照实验。 |
| [Computer Use](computer-use.md) | 让 Agent 观察并操作隔离的 Chromium 页面或经授权的 macOS 窗口。 |
| [工作区编程 Agent](coding.md) | 符号定位、批量修改与执行检查。另见 [100 个开源项目调研](../agent-harness-100.md)。 |
| [项目技能与分阶段任务](skill-orders.md) | 按需加载技能、规划任务、并行执行、验收与重试。 |
| [工具与执行策略](tools.md) | Schema、注册表、流水线、上下文、审批和沙箱边界。 |
| [会话持久化](persistence.md) | JSONL 检查点与恢复、SQLite 写入和搜索、加载投影。 |
| [用量与性能观测](observability.md) | 采集适配器用量、解释缓存计数、接入遥测和运行基准。 |
| [开发指南](development.md) | 代码布局、验证命令、回归测试和开发规范。 |

[DeepSeek 网页工具](web-tools.md)：启用模型自主搜索和网页抓取。

[方舟图片生成](image-tools.md)：配置独立 Key，让 Agent 自主调用图片生成。

## 结合源码阅读

[示例目录](../../examples) 展示集成方式，[包源码](../../pkg) 定义公开行为，[测试目录](../../tests) 覆盖跨包场景。各篇文档都链接到对应实现。压缩、审批、持久化和遥测等组件需要由应用显式接入，仓库中存在某个组件并不代表每个 Agent 都会自动启用它。

中英文目录使用相同文件名，每篇文档都可直接切换语言。公开 API 或文档描述的行为变化时，请同步修改两种语言，并基于同一版本验证可运行示例。
