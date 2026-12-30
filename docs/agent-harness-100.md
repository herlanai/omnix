# Omnix 编程 Agent 调研与 100 个开源项目

[编程指南](zh-CN/coding.md) · [English guide](en/coding.md) · [执行循环](../pkg/agent/agent.go) · [任务入口](../pkg/coding/task.go)

截至 2026-12-30，以下清单按 GitHub 的实际仓库地址去重。逐项核对公开项目说明及许可证标注，对混合许可项目另查说明。项目名链接到上游，许可列指向根文件或上游说明。收录的是可参考的开源代码、协议和评测工具，其中包含已归档的实现。许可证只概括所列代码或文档，不能代替对托管服务、数据集、模型权重、企业版及各子目录的单独核查。最后一列是给 Omnix 的设计建议，并非每个项目都实现了相应功能。

[Claude Code 的许可证](https://github.com/anthropics/claude-code/blob/main/LICENSE.md)保留权利，使用受商业条款约束。本文将其公开的 [Stop 钩子](https://code.claude.com/docs/en/hooks#stop)作为行为参考，未把 CLI 本体计入 100 项。第 30 和 36 项是独立发布的开源集成代码。OpenHands 只考察开源部分，Serena 按组件区分，MCP 部分项目的新旧代码适用不同许可。没有引入这些项目的运行时依赖。

## 优先解决的五个问题

基线为 `68ea902`。已有事件回放、按步授权、并发读取、上下文溢出恢复和分阶段工作流。以下改动优先补齐一个任务从定位到验收的缺口。

| 原有行为 | 主要参考 | 本次实现与边界 |
| --- | --- | --- |
| 只能列文件或逐行查字面量，截断后只能缩小范围 | [Aider 仓库地图](https://aider.chat/docs/repomap.html) 和 [Serena](https://github.com/oraios/serena) | [Go 声明定位](../pkg/coding/symbols.go)、[正则和分页](../pkg/coding/search.go)。仅做语法解析，未实现跨语言引用解析或依赖图排名。 |
| 多处编辑要发出多次操作，第一个写入后才发现后续冲突 | [Codex 补丁处理](https://github.com/openai/codex/blob/main/codex-rs/apply-patch/src/lib.rs) 和 [Pi 编辑工具](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/src/core/tools/edit.ts) | [批量补丁](../pkg/coding/patch.go)使用结构化 JSON，支持预览和全量预检。与 Codex 的文本补丁格式不同，发布按单文件进行，部分失败会列出已写路径。 |
| 真实项目没有测试反馈，模型停止调用工具就能结束 | [Claude Code Stop](https://code.claude.com/docs/en/hooks#stop)、[DeepSeek Harness 循环](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/core/agent-loop/src/agent.ts) | [结束检查](../pkg/agent/stop.go)允许宿主要求继续。模型只能选择[已注册的命令](../pkg/coding/check.go)。工作区工具每次成功写入都使旧的通过结果失效。 |
| 大量短于单条上限的结果一起占满单轮历史 | [Pi 的会话管理](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/src/core/agent-session.ts)、[Deep Agents](https://github.com/langchain-ai/deepagents) | [工具结果总预算](../pkg/agent/history_budget.go)优先保留新结果和调用关系，原始日志可追查。不能限制用户输入、工具参数或完整请求的 token 数。 |
| 调用方需从示例复制装配逻辑，空闲状态不能说明验证通过 | [OpenHands SDK](https://github.com/OpenHands/software-agent-sdk)、[SWE-bench](https://github.com/SWE-bench/SWE-bench) | [RunTask](../pkg/coding/task.go)封装一次任务，交付接受的答案、写入路径、通过和待验证项及用量。验收强度取决于宿主提供的检查。 |

## 怎样验证改进

在仓库根目录执行下列命令。离线适配器和本地 HTTP 模拟不消耗模型额度，后者需要监听回环地址。

```sh
go run ./examples/coding
go test ./tests -run '^TestCodingTaskVerifiedEditSSE$' -count=1 -v
go test ./pkg/agent -run '^TestToolHistoryVisibleRunes$' -count=1 -v
```

- [离线样例](../examples/coding/demo.go)用 8 个模型步骤复现两个错误，批量修复两个文件，阻止一次提前结束，再运行同一测试通过。工具错误计数中的一次失败是修复前的预期结果。
- [跨包测试](../tests/coding_task_test.go)走 DeepSeek 流式适配器，11 次本地请求，拒绝首步的两次越权调用，拦下两次缺少验证的答复。三次真实 Go 测试依次通过、失败、通过。
- [历史预算测试](../pkg/agent/history_budget_test.go)对照同一版代码开关总预算。20 批共 100 条结果，每条 32,768 个 ASCII 字符，单条上限相同。末次请求的工具正文由 3,276,800 降至 65,536 个码点，21 次请求累计由 34,406,400 降至 1,310,720。结果包含省略标记，排除了工具入参、其他消息、模型计费和延迟。代价是早期细节可能需重新读取。

要检验“100 倍”目标，先固定真实任务集、仓库提交、模型版本、预算和独立验收脚本。分别从基线和候选版本的新工作副本开始，每题多次独立运行。主指标用**相同费用下通过独立验收的任务数**，并记录一次通过率、误报完成率、回归数、每次成功的成本和耗时分位数。代理可改动的测试不能充当唯一裁判。基线为零时报告绝对增量。这里尚未运行付费模型的对照实验。

## 尚未完成的能力

1. **执行隔离**。目前命名命令会以宿主身份运行。引入独立执行器前，用隔离工作副本和外部可信检查。验收要覆盖文件、网络和进程清理。
2. **多语言定位**。先对 Go 的方法重名、跨包调用和构建标签建立准确率基线，再比较 LSP 和增量索引的召回率与开销。
3. **中断恢复与并行写入**。用独立工作副本隔离写任务，记录检查所覆盖的快照。跨进程恢复前需重新校验文件，避免重放有副作用的操作。

## 项目目录

### 终端编程与自主修复（1–20）

| 编号 | 公开仓库 | 许可概览 | 研究对象 | 给 Omnix 的建议 |
| ---: | --- | --- | --- | --- |
| 1 | [openai/codex](https://github.com/openai/codex) | [Apache-2.0](https://github.com/openai/codex/blob/main/LICENSE) | 终端编程与补丁 | 把多文件改动作为一次调用校验，保留逐文件的实际写入记录。 |
| 2 | [deepseek-ai/deepseek-harness](https://github.com/deepseek-ai/deepseek-harness) | [MIT](https://github.com/deepseek-ai/deepseek-harness/blob/master/LICENSE) | 插件化执行循环 | 把步骤准入、模型调用、工具执行和结束判断拆成独立决策。 |
| 3 | [earendil-works/pi](https://github.com/earendil-works/pi) | [MIT](https://github.com/earendil-works/pi/blob/main/LICENSE) | 可扩展编程代理 | 把读取、检索和编辑做成可独立注册的工具，避免一个开关解锁所有权限。 |
| 4 | [anomalyco/opencode](https://github.com/anomalyco/opencode) | [MIT](https://github.com/anomalyco/opencode/blob/dev/LICENSE) | 多前端编程代理 | 让终端与编辑器共用同一会话和工具协议。 |
| 5 | [google-gemini/gemini-cli](https://github.com/google-gemini/gemini-cli) | [Apache-2.0](https://github.com/google-gemini/gemini-cli/blob/main/LICENSE) | 终端任务与工具 | 给目录遍历、命令运行、输出截断分别设置预算。 |
| 6 | [Aider-AI/aider](https://github.com/Aider-AI/aider) | [Apache-2.0](https://github.com/Aider-AI/aider/blob/main/LICENSE.txt) | 仓库地图与结对编程 | 先传声明和位置，按需读取正文。再评估依赖关系排序的收益。 |
| 7 | [cline/cline](https://github.com/cline/cline) | [Apache-2.0](https://github.com/cline/cline/blob/main/LICENSE) | 编辑器内自主操作 | 在执行前展示影响范围，将审批记录关联到具体调用。 |
| 8 | [continuedev/continue](https://github.com/continuedev/continue) | [Apache-2.0](https://github.com/continuedev/continue/blob/main/LICENSE) | 可定制的编程助手 | 把仓库规则与会话输入分开，给每次运行记录规则来源。 |
| 9 | [aaif-goose/goose](https://github.com/aaif-goose/goose) | [Apache-2.0](https://github.com/aaif-goose/goose/blob/main/LICENSE) | 可扩展本地代理 | 为不同工具扩展分配能力，禁止扩展隐式放宽父级权限。 |
| 10 | [QwenLM/qwen-code](https://github.com/QwenLM/qwen-code) | [Apache-2.0](https://github.com/QwenLM/qwen-code/blob/main/LICENSE) | 多端编程与技能 | 让子任务拿到最小工具集和独立的可见历史。 |
| 11 | [Kilo-Org/kilocode](https://github.com/Kilo-Org/kilocode) | [MIT](https://github.com/Kilo-Org/kilocode/blob/main/LICENSE) | 编程工作台 | 记录每次切换模式时增减的工具，验证实际派发和展示一致。 |
| 12 | [OpenHands/OpenHands](https://github.com/OpenHands/OpenHands) | [MIT](https://github.com/OpenHands/OpenHands/blob/main/LICENSE) | 软件开发代理平台 | 把工作区生命周期与模型驱动器分开，便于切换本地和隔离执行。 |
| 13 | [SWE-agent/SWE-agent](https://github.com/SWE-agent/SWE-agent) | [MIT](https://github.com/SWE-agent/SWE-agent/blob/main/LICENSE) | 从问题到修补 | 按问题、仓库版本、候选补丁、测试结果保存完整轨迹。 |
| 14 | [SWE-agent/mini-swe-agent](https://github.com/SWE-agent/mini-swe-agent) | [MIT](https://github.com/SWE-agent/mini-swe-agent/blob/main/LICENSE.md) | 极简修复循环 | 给新增的规划或记忆功能保留一个简单对照组，比较任务成功率。 |
| 15 | [MoonshotAI/kimi-code](https://github.com/MoonshotAI/kimi-code) | [MIT](https://github.com/MoonshotAI/kimi-code/blob/main/LICENSE) | 终端编程与交互 | 把流式进度和终态分开，避免把中途文本当作最终答复。 |
| 16 | [bytedance/trae-agent](https://github.com/bytedance/trae-agent) | [MIT](https://github.com/bytedance/trae-agent/blob/main/LICENSE) | 软件工程任务执行 | 对失败轨迹保留可重放的动作、参数和观察结果。 |
| 17 | [mistralai/mistral-vibe](https://github.com/mistralai/mistral-vibe) | [Apache-2.0](https://github.com/mistralai/mistral-vibe/blob/main/LICENSE) | 小型编程 CLI | 让用户从一个命令启动，同时保留嵌入式 SDK。 |
| 18 | [plandex-ai/plandex](https://github.com/plandex-ai/plandex) | [MIT](https://github.com/plandex-ai/plandex/blob/main/LICENSE) | 大项目规划与修改 | 在提交多文件修改前展示预览，冲突时明确需要重读的文件。 |
| 19 | [gptme/gptme](https://github.com/gptme/gptme) | [MIT](https://github.com/gptme/gptme/blob/master/LICENSE) | 终端本地工具 | 给不同执行器设计统一的退出码与诊断格式。 |
| 20 | [AntonOsika/gpt-engineer](https://github.com/AntonOsika/gpt-engineer) | [MIT](https://github.com/AntonOsika/gpt-engineer/blob/main/LICENSE) | 从需求生成工程 | 验收生成的项目能否构建并运行，保留失败的最小复现。 |

### 编辑器、协作与持续集成（21–35）

| 编号 | 公开仓库 | 许可概览 | 研究对象 | 给 Omnix 的建议 |
| ---: | --- | --- | --- | --- |
| 21 | [RooCodeInc/Roo-Code](https://github.com/RooCodeInc/Roo-Code) | [Apache-2.0](https://github.com/RooCodeInc/Roo-Code/blob/main/LICENSE) | 编辑器工作模式 | 将调查、实现和审查分别绑定不同工具集。 |
| 22 | [codestoryai/sidecar](https://github.com/codestoryai/sidecar) | [AGPL-3.0](https://github.com/codestoryai/sidecar/blob/main/LICENSE.md) | 本地编辑器后端 | 评估把语言服务与代理进程分开时的缓存更新和取消成本。 |
| 23 | [phodal/auto-dev](https://github.com/phodal/auto-dev) | [MPL-2.0](https://github.com/phodal/auto-dev/blob/master/LICENSE) | 多代理开发环境 | 让独立审阅者核对文件位置和任务验收条件。 |
| 24 | [BloopAI/vibe-kanban](https://github.com/BloopAI/vibe-kanban) | [Apache-2.0](https://github.com/BloopAI/vibe-kanban/blob/main/LICENSE) | 多任务看板 | 并行任务使用独立工作副本，合并前对冲突文件重新验证。 |
| 25 | [microsoft/vscode-copilot-chat](https://github.com/microsoft/vscode-copilot-chat) | [MIT](https://github.com/microsoft/vscode-copilot-chat/blob/main/LICENSE.txt) | 编辑器对话扩展 | 把选区、当前文件和诊断作为有来源的上下文提供。 |
| 26 | [The-PR-Agent/pr-agent](https://github.com/The-PR-Agent/pr-agent) | [MIT](https://github.com/The-PR-Agent/pr-agent/blob/main/LICENSE) | PR 自动审查 | 要求每条问题都带变更文件、具体行和可复现条件。 |
| 27 | [cline/kanban](https://github.com/cline/kanban) | [Apache-2.0](https://github.com/cline/kanban/blob/main/LICENSE) | 并行 CLI 管理 | 按任务限制并发数，汇总子进程的结果与退出原因。 |
| 28 | [humanlayer/humanlayer](https://github.com/humanlayer/humanlayer) | [Apache-2.0](https://github.com/humanlayer/humanlayer/blob/main/LICENSE) | 协作编程工作区 | 在长任务中记录人工介入前后的权限和决策。 |
| 29 | [openai/codex-action](https://github.com/openai/codex-action) | [Apache-2.0](https://github.com/openai/codex-action/blob/main/LICENSE) | Codex 的 CI 接入 | 把 CI 身份、可写区域与允许回传的输出分开配置。 |
| 30 | [anthropics/claude-code-action](https://github.com/anthropics/claude-code-action) | [MIT](https://github.com/anthropics/claude-code-action/blob/main/LICENSE) | Claude Code 的 CI 接入 | 校验任务触发来源，限制可使用的凭证和仓库写权限。 |
| 31 | [github/gh-aw](https://github.com/github/gh-aw) | [MIT](https://github.com/github/gh-aw/blob/main/LICENSE) | GitHub 代理工作流 | 将可审计的工作流定义转换为受限的执行步骤。 |
| 32 | [openai/symphony](https://github.com/openai/symphony) | [Apache-2.0](https://github.com/openai/symphony/blob/main/LICENSE) | 工单驱动的任务编排 | 为每个工单分配工作区、重试上限和明确的清理时机。 |
| 33 | [snarktank/ralph](https://github.com/snarktank/ralph) | [MIT](https://github.com/snarktank/ralph/blob/main/LICENSE) | 按需求迭代 | 用宿主维护的验收条件约束循环，连续失败时停止并暴露原因。 |
| 34 | [gastownhall/beads](https://github.com/gastownhall/beads) | [MIT](https://github.com/gastownhall/beads/blob/main/LICENSE) | 代理任务依赖记录 | 将阻塞关系和工作进度保存在会话上下文之外。 |
| 35 | [gastownhall/gastown](https://github.com/gastownhall/gastown) | [MIT](https://github.com/gastownhall/gastown/blob/main/LICENSE) | 多代理工作区管理 | 为长时间并发运行增加任务认领、交接与过期回收。 |

### 技能、任务编排与代理运行时（36–59）

| 编号 | 公开仓库 | 许可概览 | 研究对象 | 给 Omnix 的建议 |
| ---: | --- | --- | --- | --- |
| 36 | [anthropics/claude-agent-sdk-python](https://github.com/anthropics/claude-agent-sdk-python) | [MIT](https://github.com/anthropics/claude-agent-sdk-python/blob/main/LICENSE) | Claude Agent 的 Python SDK | 分别暴露过程事件、工具许可决策和最终结构化结果。 |
| 37 | [agentskills/agentskills](https://github.com/agentskills/agentskills) | [Apache-2.0](https://github.com/agentskills/agentskills/blob/main/LICENSE) | 技能格式 | 发现阶段只提供技能名与摘要，匹配任务后再加载正文。 |
| 38 | [agentsmd/agents.md](https://github.com/agentsmd/agents.md) | [MIT](https://github.com/agentsmd/agents.md/blob/main/LICENSE) | 仓库指引格式 | 固定指引查找层级，允许宿主指定可信目录。 |
| 39 | [obra/superpowers](https://github.com/obra/superpowers) | [MIT](https://github.com/obra/superpowers/blob/main/LICENSE) | 编程技能工作流 | 在修复流程中先写一个能复现问题的测试，再修改实现。 |
| 40 | [github/spec-kit](https://github.com/github/spec-kit) | [MIT](https://github.com/github/spec-kit/blob/main/LICENSE) | 规范驱动开发 | 把需求转换为可追踪的计划、任务和验证条件。 |
| 41 | [Fission-AI/OpenSpec](https://github.com/Fission-AI/OpenSpec) | [MIT](https://github.com/Fission-AI/OpenSpec/blob/main/LICENSE) | 变更规范管理 | 将当前行为与待实施变更分别保存，避免混淆目标与现状。 |
| 42 | [Orchestra-Research/AI-Research-SKILLs](https://github.com/Orchestra-Research/AI-Research-SKILLs) | [MIT](https://github.com/Orchestra-Research/AI-Research-SKILLs/blob/main/LICENSE) | 科研工程技能集 | 检查技能目录规模、同名冲突以及按需加载成本。 |
| 43 | [langchain-ai/deepagents](https://github.com/langchain-ai/deepagents) | [MIT](https://github.com/langchain-ai/deepagents/blob/main/LICENSE) | 带规划和文件工具的代理框架 | 将规划、文件访问与委派作为可选模块组装。 |
| 44 | [langchain-ai/langgraph](https://github.com/langchain-ai/langgraph) | [MIT](https://github.com/langchain-ai/langgraph/blob/main/LICENSE) | 持久化图执行 | 恢复时从已提交的节点继续，副作用使用幂等标识。 |
| 45 | [OpenHands/software-agent-sdk](https://github.com/OpenHands/software-agent-sdk) | [MIT](https://github.com/OpenHands/software-agent-sdk/blob/main/LICENSE) | 软件代理 SDK | 从应用层提取可复用的单任务入口，调用方可以拿到完整轨迹。 |
| 46 | [microsoft/agent-framework](https://github.com/microsoft/agent-framework) | [MIT](https://github.com/microsoft/agent-framework/blob/main/LICENSE) | 跨语言代理编排 | 为多阶段任务区分输入、产物与失败事件。 |
| 47 | [openai/openai-agents-python](https://github.com/openai/openai-agents-python) | [MIT](https://github.com/openai/openai-agents-python/blob/main/LICENSE) | 代理交接和追踪 | 给工具、子代理和重试共享一条任务追踪链。 |
| 48 | [google/adk-go](https://github.com/google/adk-go) | [Apache-2.0](https://github.com/google/adk-go/blob/main/LICENSE) | Go 代理开发包 | 将上下文取消和事件流作为 Go 接口的一部分。 |
| 49 | [cloudwego/eino](https://github.com/cloudwego/eino) | [Apache-2.0](https://github.com/cloudwego/eino/blob/main/LICENSE-APACHE) | Go 组件编排 | 对模型、检索器和工具适配层做独立的接口契约测试。 |
| 50 | [pydantic/pydantic-ai](https://github.com/pydantic/pydantic-ai) | [MIT](https://github.com/pydantic/pydantic-ai/blob/main/LICENSE) | 类型化代理输出 | 在宿主侧校验结构和业务规则，返回具体可修正的错误。 |
| 51 | [crewAIInc/crewAI](https://github.com/crewAIInc/crewAI) | [MIT](https://github.com/crewAIInc/crewAI/blob/main/LICENSE) | 角色分工 | 以明确的输入输出约束安排调查、修改和验收职责。 |
| 52 | [huggingface/smolagents](https://github.com/huggingface/smolagents) | [Apache-2.0](https://github.com/huggingface/smolagents/blob/main/LICENSE) | 代码动作 | 对比一次组合调用与多次独立工具调用的成本和可审计性。 |
| 53 | [agentscope-ai/agentscope](https://github.com/agentscope-ai/agentscope) | [Apache-2.0](https://github.com/agentscope-ai/agentscope/blob/main/LICENSE) | 可观测代理 | 将消息来源、执行状态和模型消耗关联到同一轮次。 |
| 54 | [strands-agents/harness-sdk](https://github.com/strands-agents/harness-sdk) | [Apache-2.0](https://github.com/strands-agents/harness-sdk/blob/main/LICENSE.APACHE) | 可定制执行框架 | 把重试、终止和历史裁剪放入可替换的执行策略。 |
| 55 | [JetBrains/koog](https://github.com/JetBrains/koog) | [Apache-2.0](https://github.com/JetBrains/koog/blob/develop/LICENSE.txt) | JVM 代理策略 | 让不同模型路由共用同一套状态转换测试。 |
| 56 | [FoundationAgents/MetaGPT](https://github.com/FoundationAgents/MetaGPT) | [MIT](https://github.com/FoundationAgents/MetaGPT/blob/main/LICENSE) | 软件开发角色协作 | 每次交接只发送已验收的产物与明确待办。 |
| 57 | [openai/swarm](https://github.com/openai/swarm) | [MIT](https://github.com/openai/swarm/blob/main/LICENSE) | 轻量代理交接 | 交接时区分需传递的会话事实与临时工具权限。 |
| 58 | [a2aproject/A2A](https://github.com/a2aproject/A2A) | [Apache-2.0](https://github.com/a2aproject/A2A/blob/main/LICENSE) | 代理互操作协议 | 映射任务进度、取消和产物类型，避免远端成功被误读为本地成功。 |
| 59 | [a2aproject/a2a-go](https://github.com/a2aproject/a2a-go) | [Apache-2.0](https://github.com/a2aproject/a2a-go/blob/main/LICENSE) | A2A 的 Go 实现 | 用跨进程测试验证重复投递、超时与取消的兼容性。 |

### 代码定位与跨会话记忆（60–69）

| 编号 | 公开仓库 | 许可概览 | 研究对象 | 给 Omnix 的建议 |
| ---: | --- | --- | --- | --- |
| 60 | [BloopAI/bloop](https://github.com/BloopAI/bloop) | [Apache-2.0](https://github.com/BloopAI/bloop/blob/oss/LICENSE) | 代码检索 | 对相同符号名的多处定义按路径和声明类型消歧。 |
| 61 | [coderamp-labs/gitingest](https://github.com/coderamp-labs/gitingest) | [MIT](https://github.com/coderamp-labs/gitingest/blob/main/LICENSE) | 仓库文本提取 | 先估算候选文件大小，再选择可发送的内容。 |
| 62 | [yamadashy/repomix](https://github.com/yamadashy/repomix) | [MIT](https://github.com/yamadashy/repomix/blob/main/LICENSE) | 仓库打包 | 将包含、忽略和秘密文件排除策略作为独立配置。 |
| 63 | [tree-sitter/tree-sitter](https://github.com/tree-sitter/tree-sitter) | [MIT](https://github.com/tree-sitter/tree-sitter/blob/master/LICENSE) | 增量语法解析 | 比较多语言解析器与 Go 标准库方案的依赖成本和符号覆盖率。 |
| 64 | [ast-grep/ast-grep](https://github.com/ast-grep/ast-grep) | [MIT](https://github.com/ast-grep/ast-grep/blob/main/LICENSE) | 语法结构检索 | 将按语法模式匹配与按字面量替换分成两种明确操作。 |
| 65 | [oraios/serena](https://github.com/oraios/serena) | [GPL-3.0-or-later / MIT](https://github.com/oraios/serena/blob/main/LICENSE) | 语言服务与语义编辑 | 评估跨文件引用和重命名，保持版本检查与只读模式。 |
| 66 | [getzep/graphiti](https://github.com/getzep/graphiti) | [Apache-2.0](https://github.com/getzep/graphiti/blob/main/LICENSE) | 时序知识图谱 | 文件版本变化时让旧事实失效，并保留溯源。 |
| 67 | [mem0ai/mem0](https://github.com/mem0ai/mem0) | [Apache-2.0](https://github.com/mem0ai/mem0/blob/main/LICENSE) | 跨会话记忆 | 按用户、项目、会话划分可检索信息，支持显式删除。 |
| 68 | [letta-ai/letta](https://github.com/letta-ai/letta) | [Apache-2.0](https://github.com/letta-ai/letta/blob/main/LICENSE) | 有状态代理 | 区分短期工作信息和长期稳定事实，让摘要可追查原文。 |
| 69 | [thedotmack/claude-mem](https://github.com/thedotmack/claude-mem) | [Apache-2.0](https://github.com/thedotmack/claude-mem/blob/main/LICENSE) | 会话记忆扩展 | 先返回匹配的观察索引，再按需读取轨迹片段。 |

### 工具、编辑器协议与浏览器验收（70–79）

| 编号 | 公开仓库 | 许可概览 | 研究对象 | 给 Omnix 的建议 |
| ---: | --- | --- | --- | --- |
| 70 | [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk) | [MIT / Apache-2.0](https://github.com/modelcontextprotocol/go-sdk/blob/main/LICENSE) | 官方 MCP Go SDK | 验证工具发现、协商、请求取消与断线重连。 |
| 71 | [modelcontextprotocol/inspector](https://github.com/modelcontextprotocol/inspector) | [MIT / Apache-2.0](https://github.com/modelcontextprotocol/inspector/blob/main/LICENSE) | MCP 检查器 | 为宿主工具重放成功、参数错误和超时三类协议样例。 |
| 72 | [modelcontextprotocol/servers](https://github.com/modelcontextprotocol/servers) | [MIT / Apache-2.0](https://github.com/modelcontextprotocol/servers/blob/main/LICENSE) | MCP 参考服务器 | 将读文件与改文件的授权作为独立互操作用例。 |
| 73 | [mark3labs/mcp-go](https://github.com/mark3labs/mcp-go) | [MIT](https://github.com/mark3labs/mcp-go/blob/main/LICENSE) | Go MCP 实现 | 用第二种实现验证同名工具冲突和 schema 转换。 |
| 74 | [agentclientprotocol/agent-client-protocol](https://github.com/agentclientprotocol/agent-client-protocol) | [Apache-2.0](https://github.com/agentclientprotocol/agent-client-protocol/blob/main/LICENSE) | 编辑器与代理通信协议 | 将计划、补丁预览和权限请求从终端输出迁移到结构化事件。 |
| 75 | [github/github-mcp-server](https://github.com/github/github-mcp-server) | [MIT](https://github.com/github/github-mcp-server/blob/main/LICENSE) | GitHub 工具服务 | 按需开放只读工单查询，提交和发布使用独立授权。 |
| 76 | [microsoft/playwright-mcp](https://github.com/microsoft/playwright-mcp) | [Apache-2.0](https://github.com/microsoft/playwright-mcp/blob/main/LICENSE) | 浏览器自动化服务 | 为前端修改提供可回放的交互式验收步骤。 |
| 77 | [ChromeDevTools/chrome-devtools-mcp](https://github.com/ChromeDevTools/chrome-devtools-mcp) | [BSD-3-Clause](https://github.com/ChromeDevTools/chrome-devtools-mcp/blob/main/LICENSE) | 浏览器诊断 | 把控制台错误、网络失败与具体复现步骤一起交给修复代理。 |
| 78 | [vercel-labs/agent-browser](https://github.com/vercel-labs/agent-browser) | [Apache-2.0](https://github.com/vercel-labs/agent-browser/blob/main/LICENSE) | 浏览器 CLI | 限制每次页面观察的体积，只保留交互需要的节点。 |
| 79 | [googleapis/mcp-toolbox](https://github.com/googleapis/mcp-toolbox) | [Apache-2.0](https://github.com/googleapis/mcp-toolbox/blob/main/LICENSE) | 数据库工具服务 | 用命名的宿主操作替代模型拼装任意后端命令。 |

### 执行隔离、策略与观测（80–87）

| 编号 | 公开仓库 | 许可概览 | 研究对象 | 给 Omnix 的建议 |
| ---: | --- | --- | --- | --- |
| 80 | [SWE-agent/SWE-ReX](https://github.com/SWE-agent/SWE-ReX) | [MIT](https://github.com/SWE-agent/SWE-ReX/blob/main/LICENSE.txt) | 软件代理执行后端 | 把工作目录、资源限制和会话清理写入执行器契约。 |
| 81 | [e2b-dev/E2B](https://github.com/e2b-dev/E2B) | [Apache-2.0](https://github.com/e2b-dev/E2B/blob/main/LICENSE) | 隔离代码运行环境 | 让用户选择独立工作区、网络策略和可回收的执行实例。 |
| 82 | [opensandbox-group/OpenSandbox](https://github.com/opensandbox-group/OpenSandbox) | [Apache-2.0](https://github.com/opensandbox-group/OpenSandbox/blob/main/LICENSE) | 沙箱生命周期 | 对启动、探活、超时、终止和销毁分别设置故障测试。 |
| 83 | [agent-infra/sandbox](https://github.com/agent-infra/sandbox) | [Apache-2.0](https://github.com/agent-infra/sandbox/blob/main/LICENSE) | 浏览器和终端工作区 | 按任务隔离文件、浏览器会话和命令执行的共享状态。 |
| 84 | [anthropics/sandbox-runtime](https://github.com/anthropics/sandbox-runtime) | [Apache-2.0](https://github.com/anthropics/sandbox-runtime/blob/main/LICENSE) | 进程访问限制 | 将本机文件工具的边界和子进程的系统级限制独立验证。 |
| 85 | [microsoft/agent-governance-toolkit](https://github.com/microsoft/agent-governance-toolkit) | [MIT](https://github.com/microsoft/agent-governance-toolkit/blob/main/LICENSE) | 代理策略治理 | 记录每次授权的来源和拒绝理由，重放时避免重复授权。 |
| 86 | [openlit/openlit](https://github.com/openlit/openlit) | [Apache-2.0](https://github.com/openlit/openlit/blob/main/LICENSE) | 用量与观察 | 对外报告步骤数、工具错误、消耗与任务结果。 |
| 87 | [traceloop/openllmetry](https://github.com/traceloop/openllmetry) | [Apache-2.0](https://github.com/traceloop/openllmetry/blob/main/LICENSE) | 模型调用追踪 | 用独立的 span 表示每个提供商尝试，默认隐藏敏感载荷。 |

### 编程和代理评测（88–100）

| 编号 | 公开仓库 | 许可概览 | 研究对象 | 给 Omnix 的建议 |
| ---: | --- | --- | --- | --- |
| 88 | [SWE-bench/SWE-bench](https://github.com/SWE-bench/SWE-bench) | [MIT](https://github.com/SWE-bench/SWE-bench/blob/main/LICENSE) | 真实仓库问题评测 | 固定仓库版本，用独立测试判断修复与回归。 |
| 89 | [SWE-bench/SWE-smith](https://github.com/SWE-bench/SWE-smith) | [MIT](https://github.com/SWE-bench/SWE-smith/blob/main/LICENSE) | 修复样本生成 | 从受控错误生成多个修复样例，按项目划分训练与评测集合。 |
| 90 | [OpenHands/benchmarks](https://github.com/OpenHands/benchmarks) | [MIT](https://github.com/OpenHands/benchmarks/blob/main/LICENSE) | 软件代理评测运行器 | 保存每道题的环境指纹、补丁和失败日志。 |
| 91 | [harbor-framework/terminal-bench-1](https://github.com/harbor-framework/terminal-bench-1) | [Apache-2.0](https://github.com/harbor-framework/terminal-bench-1/blob/main/LICENSE) | 终端操作评测 | 依据最终工作区状态和命令退出码判定任务是否完成。 |
| 92 | [harbor-framework/harbor](https://github.com/harbor-framework/harbor) | [Apache-2.0](https://github.com/harbor-framework/harbor/blob/main/LICENSE) | 隔离任务评测框架 | 分开统计环境初始化失败、模型失败和超时。 |
| 93 | [bigcode-project/bigcodebench](https://github.com/bigcode-project/bigcodebench) | [Apache-2.0](https://github.com/bigcode-project/bigcodebench/blob/main/LICENSE) | 复杂函数调用编程题 | 测试跨库调用与约束遵循，避免只测字符串替换。 |
| 94 | [evalplus/evalplus](https://github.com/evalplus/evalplus) | [Apache-2.0](https://github.com/evalplus/evalplus/blob/master/LICENSE) | 扩充程序测试 | 用额外边界输入复核通过基础测试的补丁。 |
| 95 | [LiveCodeBench/LiveCodeBench](https://github.com/LiveCodeBench/LiveCodeBench) | [MIT](https://github.com/LiveCodeBench/LiveCodeBench/blob/main/LICENSE) | 按时间组织的编程评测 | 按题目时间切分样本，减少历史题目造成的偏差。 |
| 96 | [openai/human-eval](https://github.com/openai/human-eval) | [MIT](https://github.com/openai/human-eval/blob/master/LICENSE) | 函数级代码评估 | 以可重复的最小用例单独测量生成函数的正确性。 |
| 97 | [sierra-research/tau2-bench](https://github.com/sierra-research/tau2-bench) | [MIT](https://github.com/sierra-research/tau2-bench/blob/main/LICENSE) | 带用户交互的工具任务 | 在执行中插入需求变更，验证旧步骤不会覆盖新要求。 |
| 98 | [confident-ai/deepeval](https://github.com/confident-ai/deepeval) | [Apache-2.0](https://github.com/confident-ai/deepeval/blob/main/LICENSE.md) | 模型与代理评测 | 将工具参数正确性、结果正确性和预算合规分开评分。 |
| 99 | [promptfoo/promptfoo](https://github.com/promptfoo/promptfoo) | [MIT](https://github.com/promptfoo/promptfoo/blob/main/LICENSE) | 可配置测试矩阵 | 固定题集，对照不同提示、模型与策略组合的结果。 |
| 100 | [microsoft/agent-lightning](https://github.com/microsoft/agent-lightning) | [MIT](https://github.com/microsoft/agent-lightning/blob/main/LICENSE) | 代理训练与反馈 | 保留可脱敏的步骤轨迹与外部验收结果，支持离线误差分析。 |
