# 100 个开源 Agent 项目给 OmniX 的设计启发

2026 年 12 月 31 日采集。浏览 [CSV](agents.csv) 可按类别、许可证、设计问题筛选。[文件摘要](sources.sha256) 记录了实际下载的 100 份 README 和 100 份许可文件。下表每个项目名与许可证都指向同一次提交。

## 样本与方法

从 180 条候选记录中选出 100 个不同的 GitHub 仓库。入选条件是有公开源码、能核对根目录许可证、采集时未标记归档，并且能观察到智能体循环、工具运行时、任务编排或明确的领域代理。排除了单纯的资源清单、评测集和缺乏明确开源授权的候选。跨语言独立实现按仓库计数，同一仓库内的多个包只算一次。维护状态和模型服务可用性可能变化。

核对了规范仓库名、提交号、README 和许可文本中的标志段落。100 份 README 的 SHA-256 均不同。根许可分布为 MIT 57、Apache-2.0 40、AGPL-3.0 2、MPL-2.0 1。这个口径不覆盖训练数据、权重、商用子模块或外部 API 条款。调研没有引入这些项目的代码。各行的“对 OmniX 的启发”是设计判断，既包括已采用的做法，也包括供后续宿主集成的想法。未对 100 个项目逐一安装、性能测试或全面审计。

## 哪些选择进入了实现

| 面对的问题 | 参考项目与取舍 | OmniX 里的落点 |
|---|---|---|
| 低成本嵌入 | [ADK Go](https://github.com/google/adk-go) 和 [Eino](https://github.com/cloudwego/eino) 展示了 Go 应用的组件边界。只调用模型时，无需装配整张工作流图。 | [单次 Run 和多轮 Agent](../../omnix.go)、[可选 DAG](../../flow/flow.go) |
| 何时执行工具 | [Pi 的循环](https://github.com/earendil-works/pi/blob/58ac65df2476a35430267a9d0c77fb9f9cb9a5a4/packages/agent/src/agent-loop.ts) 支持工具调度与中途指令。对有副作用的调用，先完整收齐请求，再执行标记为可并行的相邻工具。 | [调度与屏障](../../dispatch.go)、[流协议测试](../../model/model_test.go) |
| 什么时候算完成 | [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness/blob/c66d0951286d8351e85186dc50d660ae2703ba4c/packages/core/agent-loop/src/agent.ts) 的停止判断值得单独设计。模型声称“文件已生成”不构成交付证据。 | [任务验收](../../loop.go)、[文件校验](../../artifact/store.go) |
| 崩溃后如何重启 | [LangGraph 持久化](https://docs.langchain.com/oss/python/langgraph/persistence) 让状态边界显式可见。网络提交与本地存储无法合成一次原子操作，模糊结果需要人工或业务系统核对。 | [检查点和核对](../../checkpoint.go)、[断线回归](../../studio/studio_test.go) |
| 调研如何追溯 | [GPT Researcher](https://github.com/assafelovic/gpt-researcher) 与 [STORM](https://github.com/stanford-oval/storm) 从多个问题组织研究。保留原始检索词、去重后的来源、未覆盖问题和段落引用。 | [证据收集](../../research/research.go)、[报告](../../research/report.go) |
| 图表会不会改错数字 | [Data Formulator](https://github.com/microsoft/data-formulator) 与 [PPTAgent](https://github.com/icip-cas/PPTAgent) 引出从数据变换到演示稿修改的连续需求。把聚合结果存成文件，图、表和演示稿共用数值。 | [聚合](../../data/query.go)、[原生图表](../../deck/chart.go)、[本地动画](../../chart/chart.go) |
| 谁可改动文件 | [Codex](https://github.com/openai/codex)、[Aider](https://github.com/Aider-AI/aider) 和终端代理都涉及仓库写入。目录授权、写入授权和旧内容校验分开处理。 | [文件范围](../../workspace/workspace.go)、[精确替换](../../workspace/edit.go) |

## 怎样验证“比 Pi 好用”

以 [Pi](https://pi.dev/) 为体验参照。在同一机器、模型版本、输入、权限、预算和外部工具条件下，分别做首次运行、注册一个工具、带证据调研、CSV 生成可编辑演示稿、中断续跑和项目编辑。记录首次成功用时、手工操作次数、通过验收的任务比例、模型调用与 token、外部费用、峰值内存和重复写入次数。对于一方需要另外安装扩展的任务，单独记录安装成本和扩展版本。每个任务重复多轮，公开失败样本和中位数，避免把本地调度开销当作模型耗时。这里提供样本、实现和可复现验证，不给出缺乏同条件实测的倍数排名。

## 复核方式

```sh
go test ./docs/research ./data
go test -count=1 ./docs/research -args -online
go run ./cmd/omnix demo -out out/survey
```

第一条离线检查仓库唯一性、提交号、源文件索引、分类和许可统计。第二条可选，向 GitHub 的原始文件域名发送 200 个公开 GET 请求，对照已记录的摘要，网络或地址变更都会令复核失败。第三条把这份样本送入框架，执行本地检索、聚合和文件生成。目录中的六项精读示例是报告采用的子集，图表统计覆盖全部 100 个仓库。

## Go 与轻量运行时（10）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 1 | [google/adk-go](https://github.com/google/adk-go/blob/a1febbfa2147edb91f0ac581960d9911c74f602e/README.md) | [Apache-2.0](https://github.com/google/adk-go/blob/a1febbfa2147edb91f0ac581960d9911c74f602e/LICENSE) | Go 原生 Agent 开发包 | 让模型、工具和取消机制遵循同一个 context.Context。 |
| 2 | [cloudwego/eino](https://github.com/cloudwego/eino/blob/2a53e467b071335fc9010f829f7a9aae76743668/README.md) | [Apache-2.0](https://github.com/cloudwego/eino/blob/2a53e467b071335fc9010f829f7a9aae76743668/LICENSE-APACHE) | 组件与图编排 | 让检索器和模型可以分开替换，业务逻辑不依赖具体厂商。 |
| 3 | [trpc-group/trpc-agent-go](https://github.com/trpc-group/trpc-agent-go/blob/85eb59611f6a0ebf56165be87744bacecccfc892/README.md) | [Apache-2.0](https://github.com/trpc-group/trpc-agent-go/blob/85eb59611f6a0ebf56165be87744bacecccfc892/LICENSE) | 会话、工具与工作流 | 会话的持久状态与本次请求的临时参数分开保存。 |
| 4 | [go-kratos/blades](https://github.com/go-kratos/blades/blob/a4e462d972feb587f3dfbcbc4223e370f9f07233/README.md) | [MIT](https://github.com/go-kratos/blades/blob/a4e462d972feb587f3dfbcbc4223e370f9f07233/LICENSE) | 事件驱动的多模态 Agent | 统一过程事件，明确标记草稿与最终答案。 |
| 5 | [tmc/langchaingo](https://github.com/tmc/langchaingo/blob/1e54b7628a6c4c2e2b08677b2c7c1c6ed4159ea9/README.md) | [MIT](https://github.com/tmc/langchaingo/blob/1e54b7628a6c4c2e2b08677b2c7c1c6ed4159ea9/LICENSE) | Go 的模型链与工具执行 | 一个模型接口就应能接入本地测试实现。 |
| 6 | [genkit-ai/genkit](https://github.com/genkit-ai/genkit/blob/e10d9d877fb18cc351b2cec5c23bef108f1a985e/README.md) | [Apache-2.0](https://github.com/genkit-ai/genkit/blob/e10d9d877fb18cc351b2cec5c23bef108f1a985e/LICENSE) | 跨语言 AI 应用框架及 Go SDK | 用同一份工具定义产生模型描述和运行时校验。 |
| 7 | [go-go-golems/geppetto](https://github.com/go-go-golems/geppetto/blob/fd6a11c67751f67b47c726413cf82a8edf83b833/README.md) | [MIT](https://github.com/go-go-golems/geppetto/blob/fd6a11c67751f67b47c726413cf82a8edf83b833/LICENSE) | Go 推理引擎与工具循环 | 模型传输层只提交完整批次，执行循环负责副作用。 |
| 8 | [sipeed/picoclaw](https://github.com/sipeed/picoclaw/blob/bbf6893ca7afad27f1d00a0f5a45982a549c6ed6/README.md) | [MIT](https://github.com/sipeed/picoclaw/blob/bbf6893ca7afad27f1d00a0f5a45982a549c6ed6/LICENSE) | 面向低资源设备的个人助手 | 用无服务依赖的命令行自检冷启动和二进制体积。 |
| 9 | [smallnest/goclaw](https://github.com/smallnest/goclaw/blob/e05c79d44dee419bdf1ac9d8d441de1a47397c80/README.md) | [MIT](https://github.com/smallnest/goclaw/blob/e05c79d44dee419bdf1ac9d8d441de1a47397c80/LICENSE) | Go 个人助手及技能工具 | 按宿主授予的能力加载工具，文件和网络分别开放。 |
| 10 | [gastownhall/gastown](https://github.com/gastownhall/gastown/blob/c781c1204077a55db0f0a5413293d518ca69ee43/README.md) | [MIT](https://github.com/gastownhall/gastown/blob/c781c1204077a55db0f0a5413293d518ca69ee43/LICENSE) | 带持久任务记录的多代理编排 | 每个并行任务应有独立工作区与可追溯的交接结果。 |

## 通用 Harness 与编程循环（18）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 11 | [earendil-works/pi](https://github.com/earendil-works/pi/blob/58ac65df2476a35430267a9d0c77fb9f9cb9a5a4/README.md) | [MIT](https://github.com/earendil-works/pi/blob/58ac65df2476a35430267a9d0c77fb9f9cb9a5a4/LICENSE) | 可扩展终端 Harness | 保留一次调用、连续对话、机器可读事件三种入口。 |
| 12 | [deepseek-ai/deepseek-harness](https://github.com/deepseek-ai/deepseek-harness/blob/c66d0951286d8351e85186dc50d660ae2703ba4c/README.md) | [MIT](https://github.com/deepseek-ai/deepseek-harness/blob/c66d0951286d8351e85186dc50d660ae2703ba4c/LICENSE) | 插件化 Agent 运行时 | 把每步可用工具、批准与最终验收设为独立决策。 |
| 13 | [openai/codex](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/README.md) | [Apache-2.0](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/LICENSE) | 终端编程 Agent | 把可见工具和执行权限一起收窄，禁止模型自行扩大权限。 |
| 14 | [anomalyco/opencode](https://github.com/anomalyco/opencode/blob/7daf7e7199f6a716636d9d0b8df023229cc12de8/README.md) | [MIT](https://github.com/anomalyco/opencode/blob/7daf7e7199f6a716636d9d0b8df023229cc12de8/LICENSE) | 多端编程助手 | CLI 和 Go 应用共用同一套请求与结果类型。 |
| 15 | [Aider-AI/aider](https://github.com/Aider-AI/aider/blob/5dc9490bb35f9729ef2c95d00a19ccd30c26339c/README.md) | [Apache-2.0](https://github.com/Aider-AI/aider/blob/5dc9490bb35f9729ef2c95d00a19ccd30c26339c/LICENSE.txt) | 仓库感知的结对编程 | 把大输入存为具名资源，先索引再选择需要的部分。 |
| 16 | [google-gemini/gemini-cli](https://github.com/google-gemini/gemini-cli/blob/4b0312ccb8e66991d2d927894b1baf2eaf4c3268/README.md) | [Apache-2.0](https://github.com/google-gemini/gemini-cli/blob/4b0312ccb8e66991d2d927894b1baf2eaf4c3268/LICENSE) | 带工具的终端助手 | 以事件形式公布工具开始与结束，区分异常和正常完结。 |
| 17 | [cline/cline](https://github.com/cline/cline/blob/9989d14323e87ca176c90916100e9437751b9129/README.md) | [Apache-2.0](https://github.com/cline/cline/blob/9989d14323e87ca176c90916100e9437751b9129/LICENSE) | 自主编码与交互确认 | 让宿主在参数校验之后、产生外部影响之前做审批。 |
| 18 | [aaif-goose/goose](https://github.com/aaif-goose/goose/blob/250d77def390b48065d22aa8841e1404361b69d8/README.md) | [Apache-2.0](https://github.com/aaif-goose/goose/blob/250d77def390b48065d22aa8841e1404361b69d8/LICENSE) | 可复用代理组件和本地执行 | 把执行能力拆成可独立启用的工具，默认不开放 shell。 |
| 19 | [QwenLM/qwen-code](https://github.com/QwenLM/qwen-code/blob/771fcdd191b18d99c99524c43d1fe4c0aa854a81/README.md) | [Apache-2.0](https://github.com/QwenLM/qwen-code/blob/771fcdd191b18d99c99524c43d1fe4c0aa854a81/LICENSE) | 多端终端 Agent | 把模型地址和认证交给应用配置，与工具参数隔离。 |
| 20 | [OpenHands/software-agent-sdk](https://github.com/OpenHands/software-agent-sdk/blob/de083aaac0ffa744f25bca5ff09adcd10b892a57/README.md) | [MIT](https://github.com/OpenHands/software-agent-sdk/blob/de083aaac0ffa744f25bca5ff09adcd10b892a57/LICENSE) | 软件工程 Agent SDK | 每个对话只由一个执行者推进，多个会话可共享无状态工具。 |
| 21 | [SWE-agent/SWE-agent](https://github.com/SWE-agent/SWE-agent/blob/3ea751c087f32b16e039a2233dd6eefecef325d5/README.md) | [MIT](https://github.com/SWE-agent/SWE-agent/blob/3ea751c087f32b16e039a2233dd6eefecef325d5/LICENSE) | 问题驱动的仓库修复 | 用独立验收器核验任务完成，保留工具失败记录。 |
| 22 | [SWE-agent/mini-swe-agent](https://github.com/SWE-agent/mini-swe-agent/blob/eea7bc9f9c5eed05a176203c4eb8734c95d26e1e/README.md) | [MIT](https://github.com/SWE-agent/mini-swe-agent/blob/eea7bc9f9c5eed05a176203c4eb8734c95d26e1e/LICENSE.md) | 极简软件修复循环 | 用一个工具往返作为最小性能基线，单独计量框架开销。 |
| 23 | [MoonshotAI/kimi-code](https://github.com/MoonshotAI/kimi-code/blob/fc88f7dc420257ae6f4947909ed5c676a60f6033/README.md) | [MIT](https://github.com/MoonshotAI/kimi-code/blob/fc88f7dc420257ae6f4947909ed5c676a60f6033/LICENSE) | 终端读写与任务执行 | 一次模型响应先整体校验，再开始处理命令。 |
| 24 | [bytedance/trae-agent](https://github.com/bytedance/trae-agent/blob/e839e559ac61bdd0e057c375dd1dee391fee797d/README.md) | [MIT](https://github.com/bytedance/trae-agent/blob/e839e559ac61bdd0e057c375dd1dee391fee797d/LICENSE) | 可检查的工程任务执行 | 用调用 ID 关联请求与结果，即使工具被拒绝也要配对。 |
| 25 | [mistralai/mistral-vibe](https://github.com/mistralai/mistral-vibe/blob/62b3b081172cc08bb6a4a74ae38aab9b51fba685/README.md) | [Apache-2.0](https://github.com/mistralai/mistral-vibe/blob/62b3b081172cc08bb6a4a74ae38aab9b51fba685/LICENSE) | 终端编程与工具配置 | 提供短命令和环境配置，不要求先搭建服务。 |
| 26 | [plandex-ai/plandex](https://github.com/plandex-ai/plandex/blob/e2d772072efadbe41d2946d97d79be55532dbab5/README.md) | [MIT](https://github.com/plandex-ai/plandex/blob/e2d772072efadbe41d2946d97d79be55532dbab5/LICENSE) | 大任务规划和修改 | 写操作两侧设置屏障，避免未完成的读取与写入交叉。 |
| 27 | [phodal/auto-dev](https://github.com/phodal/auto-dev/blob/397c1b7c1d2a3ecf1b8bf88061ccb3a0914531b9/README.md) | [MPL-2.0](https://github.com/phodal/auto-dev/blob/397c1b7c1d2a3ecf1b8bf88061ccb3a0914531b9/LICENSE) | 跨平台编码运行时 | 断点格式要有版本号，拒绝静默加载不兼容状态。 |
| 28 | [HKUDS/DeepCode](https://github.com/HKUDS/DeepCode/blob/422d5e31d2dbf6e4993913eacb1a0135f856f3cb/README.md) | [MIT](https://github.com/HKUDS/DeepCode/blob/422d5e31d2dbf6e4993913eacb1a0135f856f3cb/LICENSE) | 可恢复的编程任务 | 把决定执行和保存结果分成两次提交，崩溃后显式核对。 |

## 模型与工具框架（15）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 29 | [openai/openai-agents-python](https://github.com/openai/openai-agents-python/blob/8cb8402ff1aaca57a2935c9479a80d2d0764be1e/README.md) | [MIT](https://github.com/openai/openai-agents-python/blob/8cb8402ff1aaca57a2935c9479a80d2d0764be1e/LICENSE) | 轻量代理 SDK 与工具交接 | 用类型区分模型草稿、工具请求和已接受的结果。 |
| 30 | [microsoft/agent-framework](https://github.com/microsoft/agent-framework/blob/99d0048a17d780267ad11fde49e21ba48cbeab88/README.md) | [MIT](https://github.com/microsoft/agent-framework/blob/99d0048a17d780267ad11fde49e21ba48cbeab88/LICENSE) | 多语言 Agent 和工作流 | 显式传递节点输入，调度器独立控制并发与取消。 |
| 31 | [microsoft/semantic-kernel](https://github.com/microsoft/semantic-kernel/blob/f63e0ed87184485933684c2178660f161731f73e/README.md) | [MIT](https://github.com/microsoft/semantic-kernel/blob/f63e0ed87184485933684c2178660f161731f73e/LICENSE) | 插件与模型连接器 | 模型提供商和业务工具采用独立接口，切换模型无需重写工具。 |
| 32 | [google/adk-python](https://github.com/google/adk-python/blob/345588edfca66298f636d6dcebcde98095ead6e0/README.md) | [Apache-2.0](https://github.com/google/adk-python/blob/345588edfca66298f636d6dcebcde98095ead6e0/LICENSE) | 代码优先的 Agent 开发框架 | 让离线模型和在线模型共用同一组端到端任务。 |
| 33 | [langchain-ai/langchain](https://github.com/langchain-ai/langchain/blob/08101315df9fb128c463ca30402b4764b51258a9/README.md) | [MIT](https://github.com/langchain-ai/langchain/blob/08101315df9fb128c463ca30402b4764b51258a9/LICENSE) | 可组合模型与工具 | 用小函数适配已有业务服务，避免要求继承类或启动容器。 |
| 34 | [pydantic/pydantic-ai](https://github.com/pydantic/pydantic-ai/blob/c7a768c6d8330c1980c7fa135e1fa349c45ef833/README.md) | [MIT](https://github.com/pydantic/pydantic-ai/blob/c7a768c6d8330c1980c7fa135e1fa349c45ef833/LICENSE) | 类型化输入输出与重试 | 将缺字段、枚举错误、错误类型反馈给模型进行有限修复。 |
| 35 | [huggingface/smolagents](https://github.com/huggingface/smolagents/blob/e31bf18292d54d7708759a6b026f88f7cf06b6cc/README.md) | [Apache-2.0](https://github.com/huggingface/smolagents/blob/e31bf18292d54d7708759a6b026f88f7cf06b6cc/LICENSE) | 紧凑的代码行动循环 | 支持短路径注册组合工具，保留边界清晰的权限检查。 |
| 36 | [agentscope-ai/agentscope](https://github.com/agentscope-ai/agentscope/blob/818e574b50e29e6336da88c00e70a3e049cb0e19/README.md) | [Apache-2.0](https://github.com/agentscope-ai/agentscope/blob/818e574b50e29e6336da88c00e70a3e049cb0e19/LICENSE) | 消息与智能体运行抽象 | 公开结构化事件流，默认不输出工具参数与推理上下文。 |
| 37 | [strands-agents/harness-sdk](https://github.com/strands-agents/harness-sdk/blob/2d31323627c4d1317161f590f6c151400a71af14/README.md) | [Apache-2.0](https://github.com/strands-agents/harness-sdk/blob/2d31323627c4d1317161f590f6c151400a71af14/LICENSE.APACHE) | 模型驱动的可定制 Harness | 限制步骤、工具批次和输出，宿主可调整各项预算。 |
| 38 | [JetBrains/koog](https://github.com/JetBrains/koog/blob/61d14d597001e1abfb4ca20a99022f384b64cfc8/README.md) | [Apache-2.0](https://github.com/JetBrains/koog/blob/61d14d597001e1abfb4ca20a99022f384b64cfc8/LICENSE.txt) | 基于策略的 Kotlin Agent | 对停止、修复和继续执行使用可测试的状态转换。 |
| 39 | [agno-agi/agno](https://github.com/agno-agi/agno/blob/10852708ffd69dcdc11dafb07d81c5c8bfb041b0/README.md) | [Apache-2.0](https://github.com/agno-agi/agno/blob/10852708ffd69dcdc11dafb07d81c5c8bfb041b0/LICENSE) | 有目标的 Agent 和团队应用 | 区分用户目标和程序可验证的交付要求。 |
| 40 | [VoltAgent/voltagent](https://github.com/VoltAgent/voltagent/blob/856c0a415566993b8cd8032e8266ef459be7c6cc/README.md) | [MIT](https://github.com/VoltAgent/voltagent/blob/856c0a415566993b8cd8032e8266ef459be7c6cc/LICENCE) | 代理开发、工作流与观察 | 记录重试、修复、用量和失败调用，便于复盘任务。 |
| 41 | [langchain4j/langchain4j](https://github.com/langchain4j/langchain4j/blob/3f5fb68bd6a80dc895a2c1643efdf2181102ef84/README.md) | [Apache-2.0](https://github.com/langchain4j/langchain4j/blob/3f5fb68bd6a80dc895a2c1643efdf2181102ef84/LICENSE) | Java 类型化模型和工具 | 从 Go 结构体生成约束，拒绝未知键和大小写混淆。 |
| 42 | [QwenLM/Qwen-Agent](https://github.com/QwenLM/Qwen-Agent/blob/31a4d36d123688581a9e9744427272b33ce940e0/README.md) | [Apache-2.0](https://github.com/QwenLM/Qwen-Agent/blob/31a4d36d123688581a9e9744427272b33ce940e0/LICENSE) | 模型工具调用与检索 Agent | 用标准工具结果携带出处，避免依赖单个模型的提示格式。 |
| 43 | [0xPlaygrounds/rig](https://github.com/0xPlaygrounds/rig/blob/55796a73bcc9c8de271827ce753844ae6910dfb5/README.md) | [MIT](https://github.com/0xPlaygrounds/rig/blob/55796a73bcc9c8de271827ce753844ae6910dfb5/LICENSE) | Rust Harness 与编码 Agent | 核心只依赖标准库，专用工具按包引入。 |

## 编排与协作（17）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 44 | [langchain-ai/langgraph](https://github.com/langchain-ai/langgraph/blob/0c679ad980faf1102a74e78e9ac975061f06debc/README.md) | [MIT](https://github.com/langchain-ai/langgraph/blob/0c679ad980faf1102a74e78e9ac975061f06debc/LICENSE) | 有状态图与持久执行 | 先保存已完成动作的回执，恢复时从下一步开始。 |
| 45 | [langchain-ai/deepagents](https://github.com/langchain-ai/deepagents/blob/55c6a4df15866f4e97fd4e5470999a8373240bb9/README.md) | [MIT](https://github.com/langchain-ai/deepagents/blob/55c6a4df15866f4e97fd4e5470999a8373240bb9/LICENSE) | 带规划、文件和委派的 Harness | 将任务拆为专用能力，向模型返回小型交付物索引。 |
| 46 | [crewAIInc/crewAI](https://github.com/crewAIInc/crewAI/blob/7122963e4f05905a6c9581f8669830f362b4c5a6/README.md) | [MIT](https://github.com/crewAIInc/crewAI/blob/7122963e4f05905a6c9581f8669830f362b4c5a6/LICENSE) | 角色团队和流程 | 让角色消费显式上游结果，避免共享可变历史。 |
| 47 | [FoundationAgents/MetaGPT](https://github.com/FoundationAgents/MetaGPT/blob/11cdf466d042aece04fc6cfd13b28e1a70341b1f/README.md) | [MIT](https://github.com/FoundationAgents/MetaGPT/blob/11cdf466d042aece04fc6cfd13b28e1a70341b1f/LICENSE) | 角色化软件工作流 | 把角色之间的交付条件写成可验证的产物类型。 |
| 48 | [camel-ai/camel](https://github.com/camel-ai/camel/blob/e1414804a2c748e03f5c09354805317b4fadb6e9/README.md) | [Apache-2.0](https://github.com/camel-ai/camel/blob/e1414804a2c748e03f5c09354805317b4fadb6e9/LICENSE) | 角色协作与代理社会 | 限制每位执行者的工具范围和独立任务预算。 |
| 49 | [OpenBMB/ChatDev](https://github.com/OpenBMB/ChatDev/blob/464a681ba7bda869db97a50c5fa707c9a0fb57a0/README.md) | [Apache-2.0](https://github.com/OpenBMB/ChatDev/blob/464a681ba7bda869db97a50c5fa707c9a0fb57a0/LICENSE) | 多角色可视化工作流 | 图定义必须先整体验证，避免发现环之前已有副作用。 |
| 50 | [OpenBMB/AgentVerse](https://github.com/OpenBMB/AgentVerse/blob/f90c4bd9680fdd3bcff8c52c9170911a59b23478/README.md) | [Apache-2.0](https://github.com/OpenBMB/AgentVerse/blob/f90c4bd9680fdd3bcff8c52c9170911a59b23478/LICENSE) | 多智能体任务与模拟 | 并行任务结果按声明顺序汇合，支持稳定复现。 |
| 51 | [OpenBMB/XAgent](https://github.com/OpenBMB/XAgent/blob/0dea79924347fad46e114621d7334d1136b30691/README.md) | [Apache-2.0](https://github.com/OpenBMB/XAgent/blob/0dea79924347fad46e114621d7334d1136b30691/LICENSE) | 自主任务分解和执行 | 由宿主选择可执行动作，禁止由外部文本直接触发执行。 |
| 52 | [langroid/langroid](https://github.com/langroid/langroid/blob/c654cb9aa1439224c25ecf2ede3a33ef546653c0/README.md) | [MIT](https://github.com/langroid/langroid/blob/c654cb9aa1439224c25ecf2ede3a33ef546653c0/LICENSE) | 基于消息的多代理任务 | 相邻任务只交换必要的结构化消息。 |
| 53 | [i-am-bee/beeai-framework](https://github.com/i-am-bee/beeai-framework/blob/91a310a92aabadc9d3b8e4f536b78ca46a16a1bd/README.md) | [Apache-2.0](https://github.com/i-am-bee/beeai-framework/blob/91a310a92aabadc9d3b8e4f536b78ca46a16a1bd/LICENSE) | 可组合智能体与约束 | 失败节点要明确传播错误，不能被空字符串伪装为成功。 |
| 54 | [lastmile-ai/mcp-agent](https://github.com/lastmile-ai/mcp-agent/blob/f62d849350816588b1c6294e7914bbe4d8b84072/README.md) | [Apache-2.0](https://github.com/lastmile-ai/mcp-agent/blob/f62d849350816588b1c6294e7914bbe4d8b84072/LICENSE) | 基于 MCP 的组合代理 | 把外部工具接入与运行调度分开，由宿主筛选允许的工具。 |
| 55 | [HKUDS/AutoAgent](https://github.com/HKUDS/AutoAgent/blob/16c12b052ef2330a198063c62a07a7f9723031e3/README.md) | [MIT](https://github.com/HKUDS/AutoAgent/blob/16c12b052ef2330a198063c62a07a7f9723031e3/LICENSE) | 自动构建代理流程 | 模型可以建议任务结构，启动前仍需由宿主验证依赖。 |
| 56 | [TransformerOptimus/SuperAGI](https://github.com/TransformerOptimus/SuperAGI/blob/c3c1982e7bd6a11cfed53c5a193ea502f924b1b6/README.MD) | [MIT](https://github.com/TransformerOptimus/SuperAGI/blob/c3c1982e7bd6a11cfed53c5a193ea502f924b1b6/LICENSE) | 自主代理管理 | 每个任务均有超时、错误记录和恢复入口。 |
| 57 | [HKUDS/ClawTeam](https://github.com/HKUDS/ClawTeam/blob/01198332ef9270c32c5460b8a178f964fc0df451/README.md) | [MIT](https://github.com/HKUDS/ClawTeam/blob/01198332ef9270c32c5460b8a178f964fc0df451/LICENSE) | 团队协作与并发执行 | 以依赖就绪为调度条件，避免无关慢任务阻塞下一步。 |
| 58 | [Kocoro-lab/Shannon](https://github.com/Kocoro-lab/Shannon/blob/db86e54f5f65b3c489c60a35ddddd710309d650e/README.md) | [MIT](https://github.com/Kocoro-lab/Shannon/blob/db86e54f5f65b3c489c60a35ddddd710309d650e/LICENSE) | 多策略调度与预算 | 用调用次数和报告用量双重约束，单独记录重试。 |
| 59 | [openai/symphony](https://github.com/openai/symphony/blob/be10a1b79df723d6d7612b5651c8522704dafb2e/README.md) | [Apache-2.0](https://github.com/openai/symphony/blob/be10a1b79df723d6d7612b5651c8522704dafb2e/LICENSE) | 独立工作的工程任务调度 | 以工作单元隔离输出目录，减少跨任务文件覆盖。 |
| 60 | [openai/swarm](https://github.com/openai/swarm/blob/6af0b4caf37dca4526dfd98e9fbd8ce36e7eeb22/README.md) | [MIT](https://github.com/openai/swarm/blob/6af0b4caf37dca4526dfd98e9fbd8ce36e7eeb22/LICENSE) | 教学型轻量交接框架 | 将委派限制在明确的子任务中，不复制父代理的工具权限。 |

## 个人助手与长任务（10）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 61 | [gptme/gptme](https://github.com/gptme/gptme/blob/69b9914ea1e749f43a8d45107cbecc5a01be3d38/README.md) | [MIT](https://github.com/gptme/gptme/blob/69b9914ea1e749f43a8d45107cbecc5a01be3d38/LICENSE) | 终端个人助手 | 无密钥也能检查本地文件和运行确定性示例。 |
| 62 | [FoundationAgents/OpenManus](https://github.com/FoundationAgents/OpenManus/blob/3309bf4e416fb1c74b008f3e86494439a31bad53/README.md) | [MIT](https://github.com/FoundationAgents/OpenManus/blob/3309bf4e416fb1c74b008f3e86494439a31bad53/LICENSE) | 通用自主执行循环 | 把搜索、分析和文档工具组合在同一次任务中。 |
| 63 | [modelscope/ms-agent](https://github.com/modelscope/ms-agent/blob/72f87e1bad39fd77b756833319cc3b252e9cd8ae/README.md) | [Apache-2.0](https://github.com/modelscope/ms-agent/blob/72f87e1bad39fd77b756833319cc3b252e9cd8ae/LICENSE) | 轻量自主探索框架 | 为多轮探索设置停止条件，避免同一问题无限循环。 |
| 64 | [openinterpreter/openinterpreter](https://github.com/openinterpreter/openinterpreter/blob/60fe0c1209337e5b38000907ee2ea8139923c303/README.md) | [Apache-2.0](https://github.com/openinterpreter/openinterpreter/blob/60fe0c1209337e5b38000907ee2ea8139923c303/LICENSE) | 偏低成本模型的编程代理 | 按模型返回的用量计数，明确区分估算与真实计费。 |
| 65 | [openclaw/openclaw](https://github.com/openclaw/openclaw/blob/d5ad608f4288d4204841f643cdfa8965a22f66d3/README.md) | [MIT](https://github.com/openclaw/openclaw/blob/d5ad608f4288d4204841f643cdfa8965a22f66d3/LICENSE) | 跨消息渠道的个人助手 | 同一会话中区分独立任务与跟进，跨会话隔离历史。 |
| 66 | [HKUDS/nanobot](https://github.com/HKUDS/nanobot/blob/8fc6c57cedae1e259d4362069c5cc11ea8b12a7d/README.md) | [MIT](https://github.com/HKUDS/nanobot/blob/8fc6c57cedae1e259d4362069c5cc11ea8b12a7d/LICENSE) | 小型个人助理 | 让纯 Go 命令行和嵌入式应用复用工具与会话代码。 |
| 67 | [zeroclaw-labs/zeroclaw](https://github.com/zeroclaw-labs/zeroclaw/blob/ded707ef88047a3ac81b870c673a58a85c18fea9/README.md) | [Apache-2.0](https://github.com/zeroclaw-labs/zeroclaw/blob/ded707ef88047a3ac81b870c673a58a85c18fea9/LICENSE-APACHE) | 本地优先助手 | 默认不启用付费生成，只有宿主配置才暴露外部能力。 |
| 68 | [letta-ai/letta-code](https://github.com/letta-ai/letta-code/blob/13aae2bbba22b520cc7a104b5a9ac859e585710d/README.md) | [Apache-2.0](https://github.com/letta-ai/letta-code/blob/13aae2bbba22b520cc7a104b5a9ac859e585710d/LICENSE) | 有状态记忆和终端交互 | 长期保留完整轮次边界，独立裁剪模型可见的工具文本。 |
| 69 | [OpenCoworkAI/open-cowork](https://github.com/OpenCoworkAI/open-cowork/blob/e94ee2c50239e64ba0e18921e339d49b93dae31f/readme.md) | [MIT](https://github.com/OpenCoworkAI/open-cowork/blob/e94ee2c50239e64ba0e18921e339d49b93dae31f/LICENSE) | 面向办公任务的桌面 Agent | 报告和演示稿使用可再编辑的文件格式。 |
| 70 | [openakita/openakita](https://github.com/openakita/openakita/blob/5f5b38da728274f0fd06461a481851be7c0bca6a/README.md) | [AGPL-3.0](https://github.com/openakita/openakita/blob/5f5b38da728274f0fd06461a481851be7c0bca6a/LICENSE) | 团队型个人助手 | 把耗时任务分给独立执行者，保留可追踪的父任务。 |

## 检索、研究与证据（12）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 71 | [run-llama/llama_index](https://github.com/run-llama/llama_index/blob/84453fa82764fb8053e4ab9e32d68be486f1230d/README.md) | [MIT](https://github.com/run-llama/llama_index/blob/84453fa82764fb8053e4ab9e32d68be486f1230d/LICENSE) | 文档索引与检索型代理 | 每个检索结果保留原始定位信息，方便回查。 |
| 72 | [deepset-ai/haystack](https://github.com/deepset-ai/haystack/blob/be71a386a8524facda16b2397c4706060bf153a6/README.md) | [Apache-2.0](https://github.com/deepset-ai/haystack/blob/be71a386a8524facda16b2397c4706060bf153a6/LICENSE) | 模块化检索和生成流水线 | 分离取回、去重和引用选择，独立测试每个失败点。 |
| 73 | [assafelovic/gpt-researcher](https://github.com/assafelovic/gpt-researcher/blob/4ba90d3d7280a5696f562b0bb24da476171c432f/README.md) | [Apache-2.0](https://github.com/assafelovic/gpt-researcher/blob/4ba90d3d7280a5696f562b0bb24da476171c432f/LICENSE) | 本地与网络深度调研 | 支持本地数据和网络来源，明确来源及证据范围。 |
| 74 | [dzhng/deep-research](https://github.com/dzhng/deep-research/blob/97fbcdb638f993b12507087dc424116fa82fe024/README.md) | [MIT](https://github.com/dzhng/deep-research/blob/97fbcdb638f993b12507087dc424116fa82fe024/LICENSE) | 迭代式深度调研 | 分别约束查询数、每次命中数和总证据数量。 |
| 75 | [bytedance/deer-flow](https://github.com/bytedance/deer-flow/blob/0bed5c23514b10f200db36fd8fc5b15b9f51a842/README.md) | [MIT](https://github.com/bytedance/deer-flow/blob/0bed5c23514b10f200db36fd8fc5b15b9f51a842/LICENSE) | 研究与多工具长任务 | 同一工具链贯通证据、数据图和可交付文件。 |
| 76 | [stanford-oval/storm](https://github.com/stanford-oval/storm/blob/fb951af7744dab086e34962e9bc6fe878e145f83/README.md) | [MIT](https://github.com/stanford-oval/storm/blob/fb951af7744dab086e34962e9bc6fe878e145f83/LICENSE) | 多角度提问与写作 | 按研究子问题保留来源，合并多次发现的同一链接。 |
| 77 | [HKUDS/AI-Researcher](https://github.com/HKUDS/AI-Researcher/blob/1cc7303946899996e06a9b497f06f31220e0b059/README.md) | [MIT](https://github.com/HKUDS/AI-Researcher/blob/1cc7303946899996e06a9b497f06f31220e0b059/LICENSE) | 自主科研流程 | 分离证据、分析与撰写，给每个阶段提供独立验证。 |
| 78 | [SkyworkAI/DeepResearchAgent](https://github.com/SkyworkAI/DeepResearchAgent/blob/5e3c95d14266f8c4aa6a5deae1fe165c7cd1b87b/README.md) | [MIT](https://github.com/SkyworkAI/DeepResearchAgent/blob/5e3c95d14266f8c4aa6a5deae1fe165c7cd1b87b/LICENSE) | 研究型代理运行时与策略 | 检索未命中时明确返回空结果，避免凭空补齐。 |
| 79 | [run-llama/llama-agents](https://github.com/run-llama/llama-agents/blob/cd0e61755737746598a5cfd9a96e055e28a65ad2/README.md) | [MIT](https://github.com/run-llama/llama-agents/blob/cd0e61755737746598a5cfd9a96e055e28a65ad2/LICENSE) | 文档工作流与 Agent | 文档工具接受结构化章节，产物以路径和摘要回传。 |
| 80 | [Alibaba-NLP/DeepResearch](https://github.com/Alibaba-NLP/DeepResearch/blob/f72f75d8c3eb842f2bbbab096a12206ff66e270f/README.md) | [Apache-2.0](https://github.com/Alibaba-NLP/DeepResearch/blob/f72f75d8c3eb842f2bbbab096a12206ff66e270f/LICENSE) | 深度研究与工具推理 | 使用查询和来源记录复盘搜索，不从最终回答反推检索轨迹。 |
| 81 | [HKUDS/DeepTutor](https://github.com/HKUDS/DeepTutor/blob/514d192bbfa519726a69214016abbd80fce349e9/README.md) | [Apache-2.0](https://github.com/HKUDS/DeepTutor/blob/514d192bbfa519726a69214016abbd80fce349e9/LICENSE) | 研究、练习和辅导工作区 | 后续任务按标识引用已有资料，无需反复传输原文。 |
| 82 | [xlang-ai/OpenAgents](https://github.com/xlang-ai/OpenAgents/blob/ff2e46440699af1324eb25655b622c4a131265bb/README.md) | [Apache-2.0](https://github.com/xlang-ai/OpenAgents/blob/ff2e46440699af1324eb25655b622c4a131265bb/LICENSE) | 数据、网页和插件代理 | 按任务组合数据和网络权限，默认不向外上传本地文件。 |

## 数据与办公（8）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 83 | [agno-agi/dash](https://github.com/agno-agi/dash/blob/6d86fca8e85b17349238389f5fad92d15e8f633f/README.md) | [Apache-2.0](https://github.com/agno-agi/dash/blob/6d86fca8e85b17349238389f5fad92d15e8f633f/LICENSE) | 面向数据问题的专用代理 | 统计之前明确字段、聚合方法与缺失值处理。 |
| 84 | [microsoft/data-formulator](https://github.com/microsoft/data-formulator/blob/5477f0e236426dc8f74a498ec400414fba7fbc0f/README.md) | [MIT](https://github.com/microsoft/data-formulator/blob/5477f0e236426dc8f74a498ec400414fba7fbc0f/LICENSE) | 数据变换与可视化 | 由同一聚合结果驱动图表和数值摘要。 |
| 85 | [microsoft/RD-Agent](https://github.com/microsoft/RD-Agent/blob/484776c211e4fbbeef03e0ec00d6bbee7362a4f4/README.md) | [MIT](https://github.com/microsoft/RD-Agent/blob/484776c211e4fbbeef03e0ec00d6bbee7362a4f4/LICENSE) | 研发提案与实验自动化 | 区分待验证假设和实际观测结果，记录可重复的输入。 |
| 86 | [ruc-datalab/DeepAnalyze](https://github.com/ruc-datalab/DeepAnalyze/blob/afc697a11675c59683b9f6596c3ab3b3d661182a/README.md) | [MIT](https://github.com/ruc-datalab/DeepAnalyze/blob/afc697a11675c59683b9f6596c3ab3b3d661182a/LICENSE) | 自主数据科学工作流 | 保留数据行数、有效样本和无效输入的诊断信息。 |
| 87 | [business-science/ai-data-science-team](https://github.com/business-science/ai-data-science-team/blob/4ffeb7f38178aa250917f29b01355f8b89ba809e/README.md) | [MIT](https://github.com/business-science/ai-data-science-team/blob/4ffeb7f38178aa250917f29b01355f8b89ba809e/LICENSE) | 数据处理与分析专用 Agent 团队 | 优先提供确定性的表格处理工具，避免模型口算。 |
| 88 | [icip-cas/PPTAgent](https://github.com/icip-cas/PPTAgent/blob/beadb5eca51531f6c6e6a4074fef8aaf4805d092/README.md) | [MIT](https://github.com/icip-cas/PPTAgent/blob/beadb5eca51531f6c6e6a4074fef8aaf4805d092/LICENSE) | 可编辑演示文稿生成与修订 | 文本、图形和数据说明保留为原生幻灯片对象。 |
| 89 | [dataelement/bisheng](https://github.com/dataelement/bisheng/blob/db54672d16e81b842a5493c287c23ccd9009ad52/README.md) | [Apache-2.0](https://github.com/dataelement/bisheng/blob/db54672d16e81b842a5493c287c23ccd9009ad52/LICENSE) | 企业知识与办公 Agent 平台 | 输出目录由应用指定，模型只能提出受限文件名。 |
| 90 | [TauricResearch/TradingAgents](https://github.com/TauricResearch/TradingAgents/blob/d25ed9596a620534371509bad36966af32d732e0/README.md) | [Apache-2.0](https://github.com/TauricResearch/TradingAgents/blob/d25ed9596a620534371509bad36966af32d732e0/LICENSE) | 多角色研究与辩论流程 | 独立研究任务先各自取证，最终主张应指向已收集来源。 |

## 浏览器与设备操作（10）

| # | 仓库 | 许可 | 关注点 | 对 OmniX 的启发 |
|---:|---|---|---|---|
| 91 | [microsoft/magentic-ui](https://github.com/microsoft/magentic-ui/blob/7904a8396e418295458cc0c8a51000c5e14e73a9/README.md) | [MIT](https://github.com/microsoft/magentic-ui/blob/7904a8396e418295458cc0c8a51000c5e14e73a9/LICENSE) | 交互式网页任务 Agent | 用户可以在有外部影响的操作之前介入审批。 |
| 92 | [browserbase/stagehand](https://github.com/browserbase/stagehand/blob/5ef2e6f9e0c6c75802906b54dc4941282f53a3ef/README.md) | [MIT](https://github.com/browserbase/stagehand/blob/5ef2e6f9e0c6c75802906b54dc4941282f53a3ef/LICENSE) | 浏览器 Agent SDK | 让观察工具和动作工具分开授权。 |
| 93 | [browser-use/browser-use](https://github.com/browser-use/browser-use/blob/fb2d8d0d31b2ad1203c291c9f304a53e833d360f/README.md) | [MIT](https://github.com/browser-use/browser-use/blob/fb2d8d0d31b2ad1203c291c9f304a53e833d360f/LICENSE) | 浏览器操作循环 | 把网站内容视为不可信输入，将其与宿主指令分离。 |
| 94 | [Skyvern-AI/skyvern](https://github.com/Skyvern-AI/skyvern/blob/0dd323ae62d5d3353df363fa4cfe2314d917f849/README.md) | [AGPL-3.0](https://github.com/Skyvern-AI/skyvern/blob/0dd323ae62d5d3353df363fa4cfe2314d917f849/LICENSE) | 视觉网页自动化 | 记录外部动作结果，通过回执验证状态变化。 |
| 95 | [web-infra-dev/midscene](https://github.com/web-infra-dev/midscene/blob/03085749d9d2c639b7c23e78373ee93ade6f079f/README.md) | [MIT](https://github.com/web-infra-dev/midscene/blob/03085749d9d2c639b7c23e78373ee93ade6f079f/LICENSE) | 视觉驱动的多端交互验证 | 结果按独立断言验收，不依赖模型自评。 |
| 96 | [microsoft/UFO](https://github.com/microsoft/UFO/blob/eae3c0a8d168c47cb10df0652e293e092eda1078/README.md) | [MIT](https://github.com/microsoft/UFO/blob/eae3c0a8d168c47cb10df0652e293e092eda1078/LICENSE) | 跨设备任务编排 | 不同设备资源的写操作串行执行，独立读取可并发。 |
| 97 | [agentsea/surfkit](https://github.com/agentsea/surfkit/blob/b0edeabc6d4e6e3877eb9d411bb0cb9016bad46c/README.md) | [MIT](https://github.com/agentsea/surfkit/blob/b0edeabc6d4e6e3877eb9d411bb0cb9016bad46c/LICENSE) | 可操作设备的 Agent 开发套件 | 把实际设备访问留给宿主提供的适配器。 |
| 98 | [alibaba/page-agent](https://github.com/alibaba/page-agent/blob/d8dd334487cb2de14206aa8ca939a1613cd612dc/README.md) | [MIT](https://github.com/alibaba/page-agent/blob/d8dd334487cb2de14206aa8ca939a1613cd612dc/LICENSE) | 嵌入网页的 GUI 代理 | 将模型可接触的能力限制在当前应用和本次任务。 |
| 99 | [lavague-ai/LaVague](https://github.com/lavague-ai/LaVague/blob/9024bb832c40291cd012916757f27ef60469b22d/README.md) | [Apache-2.0](https://github.com/lavague-ai/LaVague/blob/9024bb832c40291cd012916757f27ef60469b22d/LICENSE) | 面向网页的动作规划 | 将动作生成与执行分开，校验后才能改变外部状态。 |
| 100 | [zai-org/Open-AutoGLM](https://github.com/zai-org/Open-AutoGLM/blob/86f55382982fb054e8fc98ca80609dff8a2cdc3c/README.md) | [Apache-2.0](https://github.com/zai-org/Open-AutoGLM/blob/86f55382982fb054e8fc98ca80609dff8a2cdc3c/LICENSE) | 手机图形界面 Agent | 取消只阻止后续操作，已发出的远程动作需要核对。 |
