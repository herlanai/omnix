# 评测 Agent 能力

[文档目录](README.md) · [English](../en/agent-eval.md) · [评测程序](../../examples/agent_eval)

在仓库根目录运行。可以先在网页上试聊，也可以按下方编号步骤批量测试，先离线自检，再用 6 题快速验证在线配置，最后跑 v2 题库的全部 27 题。

## 自由对话或运行单题

```sh
go run ./examples/agent_eval -chat
```

打开[本地对话页](http://127.0.0.1:7820/)。服务只监听本机，端口占用时可加 `-port 7821`。检测到密钥时默认选中在线模型，可以在右上角切换到**离线演示**。打开页面、切换模型和预览题目都不会调用模型。

- **自由对话**支持连续追问和实时时钟工具。离线演示只支持简单的时间查询，可以试试“现在北京时间是几点？”。
- **单题评测**与批量评测共用 27 道题。选题后先预览各轮问题，点击**运行用例**才会在独立临时环境中执行。完成后可查看回答、工具调用和各项验收结果。离线模式使用原题和脚本回复。在线模式可修改问题，仍按原题规则评分。
- **在线测试**沿用第 2 步的密钥和模型配置，支持 `-config` 和 `-model`。密钥只保存在 Go 服务端。修改 JSON 文件后刷新页面即可，也可以在页面追加系统提示词。**使用 DeepSeek 发送消息或运行用例会按用量计费。** `-live` 仅用于批量评测。

`-chat` 模式下，`-timeout` 和 `-max-requests` 对每次发送消息或运行单题分别生效。单题结束后可以继续自由对话，题目专用的工具和临时文件随评测结束而释放。在线追问最多携带当前对话中最近 50 轮完整的在线问答，离线消息不会发给模型。对话只保留在当前页面内存中，刷新后清空。需要保存报告时，请用下方的批量评测命令。

前端使用 TanStack Start 和 shadcn/ui，建议使用 Node.js 24 和 pnpm 10。首次启动若缺少构建产物，程序会在[前端目录](../../examples/agent_eval/web)自动运行 `pnpm install --frozen-lockfile` 和 `pnpm build`。修改前端后可运行 `pnpm --dir examples/agent_eval/web test` 检查对话逻辑，再用 `pnpm --dir examples/agent_eval/web build` 重新构建。

## 3D 建模与多轮修改

打开[建模页](http://127.0.0.1:7820/?tool=model3d)，选择**青瓷花瓶**，点开预览后选择**交互预览**。修改参数、网格格式与精度限制详见[建模指南](model3d.md)。

运行 `go run ./examples/agent_eval -only model3d` 可独立检查两道题。第一题要求第二轮只把高度减半，评分时逐轮核对工具输入、实际体积、颜色和位置。第二题检查中心开孔后的网格是否闭合、是否只有一个通孔以及体积是否合理。离线运行通过脚本驱动真实建模工具。加 `-live` 才会评测在线模型选择参数的能力。

在线自由对话和建模可以带回最近一次成功的时钟读数或完整建模参数与报告。服务端仅在内存中缓存，最多 64 条，30 分钟后不可用。续接凭据绑定模型、密钥、提示词、模式和历史消息。过期、重启或不匹配时只传对话文字。旧结果不会当作本轮的新构建，失败后可从上一版卡片继续编辑。知识库、电脑操作和独立评测不会复用这份记录。

## 知识库与工具发现

打开[知识库对话](http://127.0.0.1:7820/?tool=knowledge)，发送“设备借用期限是多少天？”，展开**参考资料**核对原文。知识库默认使用离线演示。要换成自己的文档，改用 `go run ./examples/agent_eval -chat -knowledge-dir ./docs/zh-CN` 启动。若选择 RAGFlow，离线演示也会把检索词发给该服务。切到在线模型后，模型会收到问题和检索到的资料，并按用量计费。详见[知识库接入指南](knowledge.md)。

v2 的四道检索和发现题使用固定的本地测试资料，与对话页选中的知识库无关。以下命令只跑这四题。

```sh
go run ./examples/agent_eval -only knowledge,tools-discovery
```

[`knowledge-evidence`、`knowledge-read` 和 `knowledge-absent`](../../examples/agent_eval/cases_knowledge.go) 分别检查结论与引用、续读截短片段、无匹配时拒绝编造。`tools-discovery` 检查 Agent 能否先调用 `search_tools` 找到 `search_knowledge`，再在后续步骤实际检索并引用结果。加 `-live` 可用 DeepSeek 评测同一组任务。

## Computer Use

在[本地对话页](http://127.0.0.1:7820/)左栏或输入框下方的**工具**菜单中选择 **Computer Use**。点击**离线试跑**，试试 `添加并完成「测试 OmniX」`。脚本会在隔离浏览器里实际点击和输入，全程不调用模型。可逐步查看截图，核对新增任务是否已勾选。

离线脚本和在线评分都支持 `查看清单`、`添加「标题」`、`完成「标题」`、`删除「标题」` 和 `添加并完成「标题」`。把“标题”换成任务名，保留「」符号。要试其他操作，例如筛选已完成的任务，请切换到在线模型。这项测试独立于命令行的 27 道题。

每轮最多执行 16 次操作。工具只能操作内置待办页，无法访问真实桌面、本机文件或外部网站。同一对话、同一模式下，浏览器只保留任务清单。在线和离线清单互相独立，刷新页面后清空。

**在线调用按用量计费，请勿输入隐私信息。** 模型会收到操作指令、页面可见文本和控件坐标。使用 `deepseek-flash` 时，每次操作成功后，还会在下次请求中附上最新一张 JPEG 截图。详见 DeepSeek 的 [Computer Use 指南](https://api-docs.deepseek.com/guides/computer_use/)和[视觉输入指南](https://api-docs.deepseek.com/guides/vision/)。

使用 Node.js 24、pnpm 10 和本机安装的 Google Chrome 或 Playwright Chromium。首次构建完成后，可运行 `pnpm --dir examples/agent_eval/web test:computer` 验证内置浏览器驱动。对话页没有桌面操作权限。macOS 原生试跑与 SDK 集成请看 [Computer Use 指南](computer-use.md)。

## 1. 不用密钥，先检查环境

```sh
go run ./examples/agent_eval -list
go run ./examples/agent_eval
```

离线批量评测只用脚本模拟模型，实际运行 Agent、工具、评分器和报告流程。即使本地有密钥也不会读取模型配置或发起模型请求。离线全部通过只说明评测流程符合预期。`-list` 只列出题目 ID、类别和标题。

## 2. 配置 DeepSeek，运行在线评测

已有 `examples/agent_eval/config.local.json` 时直接编辑。首次使用可从[配置模板](../../examples/agent_eval/config.example.json)复制，`-n` 保留已有文件。

```sh
cp -n examples/agent_eval/config.example.json examples/agent_eval/config.local.json
```

仅在本地文件中填写 `app_key`，该文件已加入 Git 忽略规则。也可以直接使用环境变量。程序按下列顺序取首个非空值。

| 配置 | 从高到低 |
| --- | --- |
| 密钥 | `DEEPSEEK_API_KEY` → `APP_KEY` → `app_key` → JSON 的 `app_key` |
| 模型 | `-model` → `DEEPSEEK_MODEL` → JSON 的 `model` → `deepseek-flash` |

使用 `-config 路径` 可指定其他本地 JSON 文件。**`-live` 会向 DeepSeek 发送题目、提示词和相关工具结果，按实际用量计费**，见[官方模型列表与价格](https://api-docs.deepseek.com/quick_start/pricing/)。不要把密钥写进命令参数、题目或提示词。

```sh
go run ./examples/agent_eval -live -suite smoke
go run ./examples/agent_eval -live -suite full -label baseline
```

默认 `full` 覆盖推理与格式、多轮与长上下文、时区、工具发现与编排、知识库与引用、错误恢复、指令边界、编程、技能选择和多 Agent 交接。每次运行默认最多 160 次在线模型请求，含规划、工具调用后的续答和重试。每题每次默认超时 120 秒。请求次数不能直接换算成费用。可缩小范围或调整预算。

```sh
go run ./examples/agent_eval -live -only coding,time-tomorrow -repeat 2 -max-requests 60 -timeout 2m
```

`-only` 支持用英文逗号分隔的类别和题目 ID，可与 `-suite` 取交集。`-repeat` 为每题独立运行 1 至 10 次，所有轮次共用一次运行的请求预算。

## 3. 从失败中找到改进点

每次运行在 `agent-eval-results/` 下新建独立目录，可用 `-out` 更换根目录。打开终端打印的 `report.html`，按类别查看未通过的验收项、模型答复、工具参数和返回值。保留同目录的 `report.json` 作为基线。报告可能包含输入与输出片段，分享前先检查。

- **未通过**表示任务未满足全部验收条件。例如，分两次修改文件即使得到了正确内容，`code-patch` 仍会因为没有按要求一次提交补丁而失败。
- **运行错误**需先检查凭证、余额、超时或请求预算。中途停止后查看未运行题数。模型用量以服务端返回的数据为准。
- 每次试验使用独立临时目录。编程题核对真实文件和调用记录，不执行生成的代码。此题库只检验预设场景，严格格式、提示词和模型波动都会影响结果。

## 4. 重测与对照

当前题库版本为 `omnix-agent-v2`。v1 报告不能用作 v2 的比较或重测基线，请先按第 2 步生成新报告。把 `BASE` 设置为上次在线评测打印的 JSON 路径。先重测失败项，再用相同模型、题集和重复次数测试新提示词，检查其他题目是否退步。

```sh
BASE="agent-eval-results/替换为基线目录/report.json"
go run ./examples/agent_eval -live -baseline "$BASE" -retry-failed
go run ./examples/agent_eval -live -baseline "$BASE" -instructions examples/agent_eval/instructions.example.txt -label prompt-v2
```

[示例提示词](../../examples/agent_eval/instructions.example.txt)用来验证调用顺序、证据核对和输出约束是否有帮助。也可以换成自己的文件，一次只改一条指令。 `-instructions` 将不超过 32 KiB 的非空文本追加到系统提示词。报告记录提示词指纹，便于复现实验。

基线须使用相同模式和题库版本。比较按**题目 ID 和重复序号**匹配，仅计算未通过与通过之间的变化。`-retry-failed` 选择基线中至少一次未通过或出错的题目，按本次 `-repeat` 重新运行。它不包含上次未运行的题目。只重测失败项的通过率不宜与全量通过率直接比较。

## 扩展题库

参考 [scenario](../../examples/agent_eval/scenario.go) 和[编程题](../../examples/agent_eval/cases_coding.go)。为新题分配唯一 ID，定义问题、工具环境、离线回复和可验证的验收项，接入 [allCases](../../examples/agent_eval/cases.go)。用错误调用或错误产物验证评分器会拒绝假成功。变更评分口径时更新 `suiteVersion`，再运行 `go test ./examples/agent_eval` 和离线自检。
