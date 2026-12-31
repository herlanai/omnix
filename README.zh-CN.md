# OmniX

[English](README.md) · [100 个开源项目调研](docs/research/README.md) · [使用手册](docs/guide.md) · [运行时设计](docs/runtime.md) · [实测记录](docs/validation.md)

用 Go 写一个工具，把它交给模型，拿回可核验的结果。OmniX 是一个可嵌入的 Agent 循环，同时提供单文件命令行程序。核心包只依赖标准库。需要调研、数据分析、办公文件、多媒体或 MCP 时，可按需引入相应的 Go 包。

这是一次不兼容的重写。旧版 `pkg/...`、Agent Lab、演示服务、配置文件和会话格式已退出当前代码树。使用当前检出的源码构建，旧版本的安装命令会取得另一套 API。

## 两条命令完成第一次任务

需要 Go 1.26 或以上。首次构建完整 CLI 需要获取 Go 模块，运行离线示例不需要密钥、浏览器、数据库、Office 或 FFmpeg。

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/omnix ./cmd/omnix
./bin/omnix demo -out out/research
```

演示把 [100 个项目的真实目录](docs/research/agents.csv) 作为输入，由确定性的本地流程选择工具。它检索 6 个示例来源，按用途和许可分别统计，再生成带引用的 Markdown 报告、可编辑的 Excel 工作簿、含原生图表的 5 页 PowerPoint、PNG 和 4 秒静音 MP4。原始证据、两份分析与五份成品共 8 个文件。全部经过回读校验。这个例子不调用在线语言模型。

图表默认用内置 Go 字体显示英文许可统计。传入支持中文的字体可生成中文分类图。macOS 若有 Arial Unicode，可这样运行。

```sh
./bin/omnix demo -out out/zh -font "/Library/Fonts/Arial Unicode.ttf"
```

## 一条命令分析自己的表格

输入 CSV、TSV、JSON、JSONL 或 XLSX。下面用仓库里的数据演示，直接换成业务表的路径和列名即可。默认生成分析 JSON、可编辑工作簿和演示稿。加上 `png,mp4` 可以一起生成图和短片。整个过程在本机运行。

```sh
./bin/omnix analyze -group license -formats xlsx,pptx,png,mp4 -out out/licenses docs/research/agents.csv
./bin/omnix analyze -lang zh -group 区域 -op sum -column 销售额 -title '各区域销售额' -out out/sales sales.xlsx
```

## 让模型完成任务

选择具体模型，并通过环境变量配置密钥。下例从内置数据生成演示稿，只有成功完成分析并写出 PPTX 的结果才会通过验收。

```sh
./bin/omnix run -provider deepseek -model "$OMNIX_MODEL" \
  -catalog -out out/deck -session .omnix/deck.json \
  -require analyze_data -deliver pptx \
  '分析 agents 表的 category 和 license，为技术负责人生成带原生图表的中文演示稿。'

./bin/omnix chat -provider openai -model "$OMNIX_MODEL" -workspace ./examples
```

| 对话服务 | 配置 |
|---|---|
| OpenAI Chat Completions | `-provider openai` 和 `OPENAI_API_KEY` |
| OpenAI Responses | `-provider responses` 和 `OPENAI_API_KEY`，由应用保存历史 |
| DeepSeek | `-provider deepseek` 和 `DEEPSEEK_API_KEY` |
| Anthropic Messages | `-provider anthropic` 和 `ANTHROPIC_API_KEY` |
| 自建兼容服务 | 加 `-base-url http://127.0.0.1:8080/v1`。只从 `OMNIX_API_KEY` 读取自建服务的密钥，可留空 |

选用支持工具调用的模型。默认流式接收，`-json-model` 可用于只支持整包 JSON 的模型端点。`-json` 输出最终结果，`-events` 向标准错误流发送逐行 JSON 事件，`-stream` 用于查看尚未验收的草稿。文件、表格、网络查询及 MCP 工具返回的数据，可能成为后续模型请求的一部分。

## 按需授权

| 任务 | 开启方式 | 可用能力 |
|---|---|---|
| 本地写作 | 默认 | 时间、Markdown 文档、演示稿、已保存证据的读取与引用 |
| 调研 | `-search catalog`、`github`、`wikipedia` 或 `deepseek` | 本地目录、公开仓库、百科、在线网页搜索与页面摘录，可合并多轮检索 |
| 数据 | `-data sales=sales.csv`，支持多次指定 | XLSX、CSV、TSV、JSON、JSONL 的选列、排序、分组、分位数与导出 |
| 图表与短片 | 加载表格后可用 | 本地 PNG 和 H.264 MP4，中文标签需要 `-font` |
| 文生图 | `-images openai` 或 `-images ark`，加 `-image-model` | 付费生成，保存经解码检查的 PNG 或 JPEG |
| 文生视频 | `-video -video-model <ID>` | 火山方舟异步提交、查进度、下载 MP4。上传首帧需额外开启 `-upload-frames` |
| 编程 | `-workspace <目录>` | 列目录、搜索与读取。再加 `-write` 可创建文件和执行有版本检查的精确替换 |
| 业务系统 | `-mcp <URL> -mcp-tool 本地名=远端名` | 仅接入明确选择的 MCP 工具，支持结构化结果和文本 |

检查当前可用工具或直接调用，不需要对话模型。

```sh
./bin/omnix tools -catalog -search catalog
./bin/omnix call -search github search '{"queries":["agent harness language:go"]}'
./bin/omnix call -catalog analyze_data '{"table":"agents","query":{"op":"count","group":"license"}}'
./bin/omnix call -workspace ./examples search_files '{"query":"func main"}'
```

## 嵌入 Go 应用

```go
type Input struct {
    City string `json:"city" doc:"City name"`
}

lookup := omnix.Define("lookup", "Look up a local office.", func(ctx context.Context, in Input) (string, error) {
    return directory.Find(ctx, in.City)
}).Parallel()

agent, err := omnix.New(omnix.Config{
    Model: model.OpenAI(model.Config{APIKey: os.Getenv("OPENAI_API_KEY"), Model: os.Getenv("OMNIX_MODEL")}),
    Tools: []omnix.Tool{lookup},
    Limits: omnix.Limits{Steps: 6, Calls: 4},
})
if err != nil { return err }
result, err := agent.Do(ctx, omnix.Task{Prompt: "查一下上海办公室", Require: []string{"lookup"}})
```

上面是接入已有业务接口的片段。完整、可离线运行的例子见 [quickstart](examples/quickstart/main.go)。根包也支持用 `omnix.Run` 完成一次调用。用 [studio](studio/studio.go) 组装内置能力，用 [flow](flow/flow.go) 为多个独立任务声明依赖和并发上限。

## 可恢复的执行

同一个 Agent 串行处理对话。不同 Agent 可以并发运行。工具默认串行，只有显式标注 `.Parallel()` 的相邻工具可以一起执行。宿主可以在 `Authorize` 里检查每个参数，用 `Check` 验收最终答案，或用 `Require` 和 `Deliver` 规定工具和文件要求。

`-review` 可指定执行前需要人审核的工具。`-session` 保存本地明文检查点。中断后先看 `status`，再按原配置 `resume`。若工具已发出但结果未知，框架会停止自动重放，可用 `uncertain` 查看待核对参数。查明服务端结果后，使用 `reconcile` 或 Go API 记录结果。不要把检查点提交到版本库或与其他用户共用。详见 [恢复步骤与安全边界](docs/guide.md)。

## 验证

```sh
go test -race -count=1 ./...
go vet ./...
go mod verify
```

测试会启动本机回环 HTTP 服务，无需真实付费账户。可选外网复核和 Pi 对照条件见 [实测记录](docs/validation.md)。任务质量取决于模型、工具和验收条件。仓库不承诺任意工作的成功率或统一性能倍数。

[MIT 许可](LICENSE)
