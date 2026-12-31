# OmniX 实测记录

2026 年 12 月 31 日，Apple M5，macOS 27.2.1，arm64，Go 1.26.2。下面分别检验文件是否可用、模型能否调用工具、外部服务是否真实连通，以及进程本身消耗多少资源。

## 能够复现的结果

| 验证 | 结果 | 范围 |
|---|---|---|
| 开源项目 | 100 个独立仓库，覆盖 8 类，200 份固定版本文件在线复核通过 | [清单与方法](research/README.md) · [摘要](research/sources.sha256)。核读项目说明和根许可，未逐一安装或横评 |
| 本地语言模型 | 6 项固定任务，最终默认配置连续 3 轮通过 18/18。另一次启用可选纠错策略的测试通过 6/6 | [测试代码](../bench/live_test.go) · [原始记录](../bench/inference.json)。包含调试前的失败基线，属于小规模回归用例 |
| 真实网络搜索 | GitHub 两个查询取得 6 个仓库，英文 Wikipedia 两个查询取得 4 个条目 | 取其中 6 个仓库和 2 个百科来源合并，引用编号与链接检查通过。查询结果会变化 |
| 离线工作流 | 3 步、8 次工具调用、8 份文件，逐文件复核 SHA-256 | 固定规划器调用实际工具。报告使用 6 个项目作为案例，图表统计全部 100 个 |
| 文件互操作 | 5 页中文演示稿、工作簿、PNG、H.264 MP4 均可读取 | 桌面端 LibreOffice 转 PDF，检查每一页。AVFoundation 解码并抽查 4 帧。未用微软 Office 逐版本验证 |
| 构建与测试 | 22 个 Go 包，竞态检查通过，语句覆盖率 82.1%，`go vet`、`go mod verify` 和 `go mod tidy -diff` 通过 | 含 2 个只有示例入口的包。默认测试需要回环 TCP，无需付费账号 |
| 便携性 | macOS arm64 裁剪后二进制 10,171,346 字节，约 9.70 MiB | `CGO_ENABLED=0`。另外交叉编译 macOS amd64、Linux amd64 / arm64、Windows amd64，未在这四种目标系统运行 |

## 真实本地模型

使用 [Qwen3-0.6B 的官方 Q8_0 量化文件](https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/blob/main/Qwen3-0.6B-Q8_0.gguf)，从 Qwen 的 ModelScope 仓库取得权重并核对 SHA-256。推理端为 [llama.cpp 的这次提交](https://github.com/ggml-org/llama.cpp/tree/f5e6915c28f10330885fcb9243a93ae98d3115ab)，使用 CPU、4 线程、8192 上下文、单并发、温度 0、种子 42，关闭思考。推理服务和权重只用于测试，不随框架分发。OmniX 通过 HTTP 调用它。

```sh
llama-server --offline --model /path/to/Qwen3-0.6B-Q8_0.gguf \
  --host 127.0.0.1 --port 18473 --alias qwen3 --threads 4 --ctx-size 8192 \
  --parallel 1 --jinja --temp 0 --seed 42 --no-ui --reasoning off --cors-origins localhost

go test -v -count=3 -timeout=20m ./bench -run '^TestLocalModel$' -args \
  -local-url http://127.0.0.1:18473/v1 -local-model qwen3
```

每次测试重新建立会话和临时输出目录。每项仅提供必要的工具，最多 6 步、6 次提议，每次请求限制 512 个输出 token。需要实际执行并验证文件内容。不能据此推断其他提示词、服务、模型、工具数量或难度下的总体成功率。

| 任务 | 检查条件 | 最后三轮耗时范围 |
|---|---|---:|
| 读取项目 | 回答含只有测试文件中才有的标识 | 0.88–1.03 秒 |
| 目录检索 | 内置目录的第一条来源确为指定仓库 | 1.20–2.13 秒 |
| Markdown 写作 | 文件包含指定标题和句子 | 1.30–1.31 秒 |
| 统计 | 100 条记录，四类根许可，数值为 57、40、2、1 | 2.59–2.72 秒 |
| PowerPoint | 检查封面标题、正文标题和两个要点 | 1.42–1.48 秒 |
| 聚合后导出 Excel | 重读 XLSX，四项数量正确，每个必需工具仅实际成功执行一次 | 6.36–7.30 秒 |

第一轮旧实现通过 4/6。模型给文字页编造了不存在的图片与数据引用，也曾把分析 JSON 当成已交付的工作簿。中间版本还出现重复统计、工具选择未生效和回复截断。最终实现按当前文件调整工具参数，提示尚未完成的要求，并对明确允许复用的确定性工具保留结果。三轮工作簿任务中，每轮都复用一次先前的统计，验收驳回一次过早给出的答案，之后成功导出。测试还会检查每个必需工具实际成功执行的次数。记录文件提供首轮、最终默认配置、可选 `-force-on-repair` 和连续复测的原始数据。固定测试集用于发现和修复问题，没有独立留出的盲测集。

CLI 另做了中文端到端检查。模型按许可分组后给出的四项数字与 JSON 一致。两页中文 PPTX 中确实存在“季度计划”“本季重点”“完善文档”“验证交付”。另用独立 CLI 进程测试先审批再写入，待审核和刚批准时输出目录均为空，`resume` 后产生且只产生一份符合原文的文件，检查点显示本轮已结束。

## 文件与联网验证

```sh
CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/omnix ./cmd/omnix
./bin/omnix demo -out out/demo -json
./bin/omnix analyze -group license -formats xlsx,pptx,png,mp4 \
  -out out/licenses docs/research/agents.csv
./bin/omnix call -search github search \
  '{"queries":["topic:ai-agents language:go","agent harness language:go"],"per_query":3}'
./bin/omnix call -search wikipedia search \
  '{"queries":["Intelligent agent","Software agent"],"per_query":2}'
go test -count=1 ./docs/research -args -online
```

- 默认演示使用内置英文字体。用 `-font "/Library/Fonts/Arial Unicode.ttf"` 另测了中文版本。PPTX 中两张原生图表有各自的内嵌工作簿，图表读取分析文件中的数值。导出的 XLSX 回读得到 8 个分组、合计 100 行样本，占比总计 100%。另用 LibreOffice 生成三行 XLSX，在 `analyze` 中按区域求和，华东 4,900，华北 3,200。
- 在 macOS 上用 `avmediainfo` 检查 4 秒静音 MP4，1 条 H.264 视频轨，1280×720，24 fps，共 96 帧，未报告容器错误。额外抽查了第 0、20、55、95 帧。演示视频展示本地绘制的动态图表。
- 联网检索使用真实公开端点。另行调用合并、引用和写报告工具，段落由测试方提供。程序可验证引用编号和链接存在，无法自动证明论点真实。
- OpenAI、Anthropic、DeepSeek、方舟生成式图片和视频未使用真实收费接口。流响应、畸形输入、工具事件与提交、轮询、下载流程使用本地协议测试。MCP 与本机测试服务完成握手和工具调用。各供应商的实际模型权限、额度和可用性仍取决于账户。

## 与 Pi 的本地进程对照

[对照程序](../bench/cli_test.go) 使用本机安装的 [Pi](https://pi.dev/) 1.6.1、Node.js v24.15.0 和本次 Go CLI。每次从新进程启动，用同一个回环 Chat Completions 模拟服务，检查退出状态、标准输出和模型请求次数。读取用例还检查模型收到测试文件中的标识。两侧禁用会话保存，仅授权读文件或关闭工具。Pi 使用隔离的临时配置，关闭用户扩展、MCP、技能与项目上下文。每项先跑一对预热，之后交替启动顺序。

| 每次响应附加延迟 | 任务 | 每侧次数 | OmniX 中位 / P95 | Pi 中位 / P95 | Pi 中位耗时 ÷ OmniX | 峰值 RSS 中位数，OmniX / Pi |
|---|---|---:|---:|---:|---:|---:|
| 0 ms | 文本，1 次请求 | 30 | 6.86 / 7.39 ms | 140.40 / 153.27 ms | 20.47 | 15.23 / 124.94 MiB |
| 0 ms | 读文件，2 次请求 | 30 | 7.41 / 8.03 ms | 145.96 / 150.05 ms | 19.69 | 15.55 / 125.36 MiB |
| 100 ms | 文本，1 次请求 | 20 | 111.28 / 115.00 ms | 251.61 / 272.15 ms | 2.26 | 15.30 / 124.95 MiB |
| 100 ms | 读文件，2 次请求 | 20 | 217.39 / 219.97 ms | 368.17 / 386.15 ms | 1.69 | 15.66 / 125.24 MiB |

[0 ms 样本](../bench/local.json) · [100 ms 样本](../bench/latency.json)。这里测量从启动进程到完成短任务的墙钟时间。对照服务没有推理成本。延迟来自每次模拟回答前的计时器。实际模型延迟、输出长度、工具质量和任务成功率可能主导总耗时。结果不支持宣称任何工作都快 10 倍、功能强 100 倍或使用体验优于所有框架。

```sh
go test -v -count=1 -timeout=6m ./bench -run TestCompareCLI -args \
  -omnix "$PWD/bin/omnix" -pi "$(command -v pi)" -rounds 30 -delay 0s
go test -v -count=1 -timeout=6m ./bench -run TestCompareCLI -args \
  -omnix "$PWD/bin/omnix" -pi "$(command -v pi)" -rounds 20 -delay 100ms
```

## Go 包级验证

```sh
go test -race -coverprofile=/tmp/omnix.cover -count=1 ./...
go tool cover -func /tmp/omnix.cover
go vet ./...
go mod tidy -diff
go mod verify
go test -run '^$' -bench=. -benchmem -benchtime=1s -count=3 .
go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' .
```

最后一条命令只列出 `github.com/herlanai/omnix`，说明核心包仅用标准库。完整 CLI 还会链接其他 Go 模块，见 [go.mod](../go.mod)。用独立 Go 模块通过本地 `replace` 导入根包，已验证最小示例。三个采样轮次的[进程内基准](../benchmark_test.go)结果如下，模型为固定返回值，排除 HTTP、磁盘和真实推理。

| 路径 | 每次用时范围 | 每次分配 |
|---|---:|---:|
| 一次性创建并回答 | 669.5–677.7 ns | 1,753 B |
| 保留历史的纯文本轮次 | 872.7–896.8 ns | 3,633 B |
| 一次类型化工具调用 | 3.37–3.44 µs | 14,716 B |
| 四次并行工具调用 | 11.07–11.14 µs | 30,690–30,691 B |
