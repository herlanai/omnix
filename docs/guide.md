# OmniX 使用手册

[中文首页](../README.zh-CN.md) · [运行时设计](runtime.md) · [验证记录](validation.md) · [项目清单](research/README.md)

## 先运行，再接入模型

本页的 shell 示例从项目根目录运行。使用 Go 1.26 或以上版本。请在参数和任务正文之前放好所有选项。

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/omnix ./cmd/omnix
./bin/omnix demo -out out/demo
./bin/omnix tools -catalog -search catalog
./bin/omnix run -h
```

根据任务选择入口。

| 入口 | 适用场景 | 是否使用对话模型 |
|---|---|---|
| `demo` | 本地检查完整研究、分析和文件交付链路 | 使用确定性的测试规划器 |
| `analyze` | 一个本地表格直接出多种文件 | 否，运行固定流程 |
| `tools` / `call` | 查看 JSON Schema 或按确定参数直接调用一个工具 | 否。搜索、图片、视频、MCP 等工具仍可能联网或计费 |
| `run` | 一条指令交给模型自主决定步骤，可从标准输入读取 | 是 |
| `chat` | 连续对话和交互审批 | 是 |

可以将 `-` 用作 `run` 的完整提示词或 `call` 的 JSON 参数，从标准输入接收最多 2 MiB。建议用单引号包裹 JSON，用 `-json` 将结果送给另一个程序。`-events` 与 `-stream` 互斥，前者发送 NDJSON，后者预览模型文本。两者都写入标准错误流。只把退出状态为 0 的最终结果视为完成。运行时中断时 `-json` 返回已记录的步骤、工具与文件，错误说明写入标准错误流。使用 `-events` 时，CLI 提示和错误也会编码成 `kind` 为 `hint` 和 `cli_error` 的 JSON 行。CLI 的 `-steps`、`-calls` 和 `-parallel` 需要正整数。关闭所有工具用 `-allow=`。

## 模型配置

| `-provider` | 协议与模型选择 | 凭据 |
|---|---|---|
| `openai` | [Chat Completions](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create)，也是默认协议 | `OPENAI_API_KEY` |
| `responses` | [Responses](https://developers.openai.com/api/docs/guides/function-calling)，请求设置 `store=false`，在应用侧保留继续调用所需的输出项 | `OPENAI_API_KEY` |
| `deepseek` | [Chat Completions](https://api-docs.deepseek.com/api/create-chat-completion/)，保留多步调用所需的供应商上下文 | `DEEPSEEK_API_KEY` |
| `anthropic` | [Messages](https://platform.claude.com/docs/en/api/messages/create)，支持文本和客户端工具块 | `ANTHROPIC_API_KEY` |

用 `OMNIX_PROVIDER`、`OMNIX_MODEL` 设置默认值，也可以通过参数指定。模型 ID 由宿主配置，请选择账户中支持相应协议和工具调用的模型。外部服务的输入长度、定价和额度由服务端决定。

```sh
./bin/omnix chat -provider responses -model "$OMNIX_MODEL" \
  -session .omnix/office.json -out out/office -catalog

./bin/omnix run -base-url http://127.0.0.1:8080/v1 -provider openai \
  -model local-model -json-model -allow= '用一句话解释工具调用。'
```

第二个例子需要已有本地兼容服务。`-base-url` 是 API 前缀，须使用 HTTPS 或本机回环 HTTP。自定义端点只读取 `OMNIX_API_KEY`，避免将官方服务密钥发往别处。`-json-model` 可以关闭流式接收。[流事件](https://developers.openai.com/api/docs/guides/streaming-responses) 在完整应答结束前都属于草稿。代码只将最终完整的工具列表送入调度器。

如果模型经常在输出文件前提前宣布成功，可以配合 `-require` 试用 `-force-on-repair`。当只差一个尚未尝试的必需工具时，验收驳回提前给出的答案后，下一次请求只提供该工具并设置服务端工具选择策略。需确认服务和模型支持相应的 [OpenAI](https://developers.openai.com/api/docs/guides/function-calling) 或 [Anthropic](https://platform.claude.com/docs/en/agents-and-tools/tool-use/define-tools) 参数。[DeepSeek 的思考模式](https://api-docs.deepseek.com/api/create-chat-completion/) 不支持强制工具调用。该选项默认关闭。对写入或收费操作，仍应显式使用 `-review`。

`-instructions PATH` 读取最多 256 KiB 的可信 UTF-8 文本，追加为系统指令。可以使用自己编写的 SKILL.md。它不会自动安装包、执行脚本或给模型增加权限。

## 检索、追问与引用

```sh
./bin/omnix call -search github -out out/research search \
  '{"queries":["agent framework language:go","agent harness language:go"],"per_query":3}'

./bin/omnix call -search wikipedia -lang zh -out out/research search \
  '{"queries":["智能体","软件代理"],"per_query":2}'

./bin/omnix run -provider deepseek -model "$OMNIX_MODEL" \
  -search deepseek -out out/research -require search,write_report -deliver report \
  '调研 Go 智能体的中断恢复机制，检索至少两个角度，列出原始来源和仍未证实的结论。'
```

`catalog` 使用二进制内的 [100 个项目](research/agents.csv)，按标题与摘要做字面匹配。`github` 调用[公开仓库搜索](https://docs.github.com/en/rest/search/search#search-repositories)，默认匿名，限流时可设置仅有公开读取权限的 `OMNIX_GITHUB_TOKEN`。`wikipedia` 使用 [MediaWiki 搜索](https://www.mediawiki.org/wiki/API:Search) 和[纯文本摘录](https://www.mediawiki.org/wiki/Extension:TextExtracts)，默认英文。百科与仓库简介适合筛选线索，正式引用请核对原始材料。`deepseek` 使用 [搜索](https://api-docs.deepseek.com/api/search/) 和 [抓取](https://api-docs.deepseek.com/api/fetch/) 接口，需 `DEEPSEEK_API_KEY`，可能计费。只有支持页面抓取的提供方可以指定 `expand`。

一次允许 1 到 6 个查询，每项最多 10 条，最多保留 30 条独立来源，`expand` 最多 5 页。结果使用按查询轮换的方式合并。重复 URL 保留命中的多个检索词，未覆盖的问题写入 `uncovered`。检索文件保存的是有长度限制的摘录。

如果第一轮证据不足，可以用 `merge_evidence` 合并 2 到 6 个文件。`ids` 可选择某轮保留的条目，省略时使用全部。合并后必须使用**新文件里的编号**。后续命令用相同的 `-out`，把示意文件名替换为上一步返回的 `artifacts[].location`。

```sh
./bin/omnix call -out out/research merge_evidence \
  '{"rounds":[{"evidence":"FIRST.json","ids":["S1"]},{"evidence":"SECOND.json"}]}'

./bin/omnix call -out out/research read_source \
  '{"evidence":"MERGED.json","id":"S1"}'

./bin/omnix call -out out/research write_report \
  '{"evidence":"MERGED.json","title":"调研记录","sections":[{"heading":"发现","text":"替换为核实过的陈述。","sources":["S1"]}]}'
```

每一节必须引用存在的编号。程序可以检查链接与编号，不能证明一段文字在语义上得到了来源支持。检索结果、文件和 MCP 内容都可能包含恶意指令。不要同时开放不必要的私有数据与对外发送工具。

## 数据、工作簿和可编辑演示稿

### 直接交付

`analyze` 对单个输入文件运行固定流程。无需配置密钥，不调用远程模型。下面第一条可直接在仓库内运行。第二条针对自己的工作簿，按需修改文件名、工作表和列名。

```sh
./bin/omnix analyze -group license -formats xlsx,pptx,png,mp4 \
  -out out/licenses docs/research/agents.csv

./bin/omnix analyze -sheet Orders -lang zh -title '已付款订单销售额' \
  -group 区域 -op sum -column 销售额 -filter '状态,eq,已付款' \
  -out out/sales sales.xlsx
```

- `-formats` 默认值为 `xlsx,pptx`，可增加 `png,mp4`。仅需分析文件用 `-formats json`。所有组合都会保存分析 JSON。另加 `-json` 可以将执行结果与文件回执写到标准输出。
- 图表、PPTX 或视频默认按值降序展示前 10 组。可用 `-order` 和 `-limit` 改顺序或减少组数。同批次所有文件使用相同的选择。若只导出 JSON 或工作簿，默认上限为 1,000 组。计数工作簿中占比的分母为筛选后的全部匹配行。
- `-filter` 的格式为 `列名,运算符,值`，多个条件可以重复提供。空度量跳过并记录。图表要求分组标签非空、简短。PNG 和 MP4 默认字体不含中文，传 `-font` 指定可信的中文字体。短片默认 4 秒，可通过 `-seconds` 调整。
- 从 Go 调用 [Studio.Brief](../studio/brief.go) 时传入已注册表名和 `data.Query`。执行前会检查整个流程需要的工具权限，完成后复核文件内容。导出失败时，通过结果中的回执查看已写出的文件。

### 单步工具与模型

```sh
./bin/omnix call -catalog list_data
./bin/omnix call -catalog select_rows \
  '{"table":"agents","query":{"columns":["repository","license","focus"],"filters":[{"column":"category","op":"contains","value":"编排"}],"limit":5}}'
./bin/omnix call -catalog -out out/analysis analyze_data \
  '{"table":"agents","query":{"op":"count","group":"category"}}'

./bin/omnix run -provider openai -model "$OMNIX_MODEL" \
  -data sales=sales.xlsx -sheet sales=Orders -out out/sales \
  -require analyze_data -deliver xlsx,pptx \
  '先检查列名，按地区汇总销售额，导出工作簿和带原生图表的中文 PPT。'
```

`-catalog` 注册表 `agents`。`-data 表名=路径` 可以重复指定。XLSX 默认第一个可见工作表，`-sheet 表名=工作表名` 切换可见工作表。输入需要单行表头，首个非空行作为列名。XLSX 读取原始值和已有公式缓存，日期序列号、比例等不会按 Excel 样式重新格式化。公式未重算时缓存可能过期，无缓存的公式会报错。跳过空行，隐藏行仍可能被读取。宏和外部链接不会执行。可参考微软的[单元格值](https://learn.microsoft.com/en-us/office/open-xml/spreadsheet/how-to-retrieve-the-values-of-cells-in-a-spreadsheet)和[共享字符串](https://learn.microsoft.com/en-us/office/open-xml/spreadsheet/working-with-the-shared-string-table)说明。

CSV、TSV、JSON 数组和 JSONL 需要 UTF-8。JSON 每行是扁平对象，第一条记录决定列集合。输入文件最多 16 MiB，XLSX 解压后的总量上限 64 MiB，最多 20 万行、256 列、200 万个单元格。数据在进程内计算。需要查看明细用 `select_rows`，原始记录号从 1 开始，分页 `offset` 从 0 开始。

| 参数 | 语义 |
|---|---|
| `filters` | 多条件取交集。`eq`、`ne` 逐字比较，`contains` 忽略大小写，`lt`、`le`、`gt`、`ge` 对数字比较 |
| `op` | `count` 统计行数，不传 `column`。`distinct` 统计不同非空值。`sum`、`mean`、`min`、`max`、`median`、`p90`、`stddev` 需要数值列 |
| `group` | 分组列。省略则统计整体。最多 5 万个不同分组 |
| `order`、`limit` | 聚合结果默认按值降序取前 100 组，可改成 `asc`、`key`、`input`。最多返回 1,000 组 |

空度量值计入 `missing`，无效数值报告所在记录号。`p90` 取最近秩，`stddev` 使用总体标准差。计算采用 float64。需要财务级精确舍入时请接入宿主的十进制计算工具。

用 `analysis` 文件衔接输出。下面的 `RESULT.json` 是 `analyze_data` 返回的相对文件名。图表和动画支持 1 到 10 组，超出时先在分析请求里指定 `limit`。图表会读取保存的数值。演示稿包含原生图表和内嵌工作簿，分析文件名与来源摘要放入演讲者备注。

```sh
./bin/omnix call -catalog -out out/analysis export_workbook '{"analysis":"RESULT.json"}'
./bin/omnix call -out out/analysis make_deck \
  '{"title":"项目概况","slides":[{"title":"类别分布","analysis":"RESULT.json"},{"title":"后续工作","points":["抽样核查","执行测试"]}]}'
./bin/omnix call -catalog -out out/analysis -font "$CJK_FONT" chart_video \
  '{"analysis":"RESULT.json","title":"项目分类","seconds":4}'
```

`make_deck` 自动加封面，另可传入 1 到 50 张内容页。每页可写正文，搭配列表、分析图表或交付过的图片三者之一。指定 `evidence` 后，非分析页还需要提供 `sources`。超长文本会返回需要缩写的提示。`chart_image` 和 `chart_video` 使用本地字体和数据，支持 TTF、OTF 和部分 TTC，`-font-index` 选择集合中的字面。MP4 为静音 H.264，1280×720、24 fps，时长 1 到 10 秒。

## 模型生成图片与视频

以下命令会向外部服务提交任务，可能产生费用。模型名使用账号实际可用的 ID。工具参数使用 `tools` 查看，避免在提示词中放密钥。

```sh
./bin/omnix call -images openai -image-model "$OPENAI_IMAGE_MODEL" -out out/media \
  generate_image '{"prompt":"一间清晨的木工作室，天窗投下柔和的光，横向构图"}'

./bin/omnix call -video -video-model "$ARK_VIDEO_MODEL" -out out/media \
  start_video '{"prompt":"镜头缓慢靠近桌上的木制风车，叶片随风转动","ratio":"16:9","duration":5}'

./bin/omnix call -video -out out/media wait_video \
  '{"job":"JOB.json","seconds":90}'
```

- 图像可使用 [OpenAI GPT Image](https://developers.openai.com/api/reference/resources/images/methods/generate/) 或 [方舟 Seedream](https://docs.volcengine.com/docs/ark/seedream-5-5?lang=zh)。分别配置 `OPENAI_API_KEY` 与 `OPENAI_IMAGE_MODEL`，或 `ARK_API_KEY` 与 `ARK_IMAGE_MODEL`。适配器需要单张 base64 PNG 或 JPEG，落盘前检查解码与尺寸。
- 视频使用方舟 [创建任务](https://docs.volcengine.com/docs/ark/create-video-generation-task-api?lang=zh) 和 [查询任务](https://docs.volcengine.com/docs/ark/get-video-generation-task-api?lang=zh)。配置 `ARK_API_KEY` 与 `ARK_VIDEO_MODEL`。请求关闭音频，支持的参数仍取决于模型版本。`first_frame` 必须是已有图片回执且开启 `-upload-frames`，比例使用 `adaptive`。
- `start_video` 返回 `video_job` 文件。`wait_video` 用实际文件名替换 `JOB.json`。等待超时可以再次轮询相同任务。不要仅因等待超时就再次提交。下载只接受允许的 HTTPS 存储域名，临时签名地址不会写入作业回执。远端 MP4 做容器检查，播放质量需另外验证。
- Agent 里 `generate_image` 和 `start_video` 各限每轮尝试一次，包括否决和失败。每次独立执行 `call` 都是新的宿主操作，不共享这个额度。`-deliver video` 必须有本地视频文件，只有任务编号不能通过。

## 工作区与 MCP

```sh
./bin/omnix call -workspace ./examples search_files '{"query":"func main"}'
./bin/omnix tools -workspace ./examples -write
./bin/omnix tools -mcp "$MCP_URL"
./bin/omnix run -provider openai -model "$OMNIX_MODEL" \
  -mcp "$MCP_URL" -mcp-tool lookup=tasks.lookup -allow lookup \
  '查询任务 42 的状态'
```

`-workspace` 授予目录树访问，默认只读。`-write` 增加 `create_file` 与 `edit_file`。前者不覆盖已有文件，后者必须提供读取时的 SHA-256，每处旧文本须精确且只出现一次。同一批修改全部通过后再发布。文件上限 1 MiB。工具拒绝绝对路径、隐藏文件、符号链接和部分常见敏感文件名。请仅挂载专用的干净目录，隔离机密、硬链接、挂载点和其他写入者。工具不运行 shell，进程内的自定义 Go 函数仍受宿主信任。

MCP 使用[官方 Go SDK](https://github.com/modelcontextprotocol/go-sdk)的 [Streamable HTTP](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)。`OMNIX_MCP_TOKEN` 只用于指定的服务器。`tools -mcp URL` 仅列出远端目录。重复使用 `-mcp-tool 本地名=服务端名` 来授权。默认每轮每个绑定最多尝试一次，可用 Go 的 `mcp.Binding.MaxCalls` 调整。服务器提供的工具说明、参数和返回值仍须信任或审查。远程返回的 JSON 不自动获得本地文件交付资格。

## 审批、中断和恢复

```sh
./bin/omnix run -workspace ./examples -write -review create_file,edit_file \
  -session .omnix/changes.json -model "$OMNIX_MODEL" \
  '在 examples 目录的根下新建一份 README.md，简要解释各个示例。'
./bin/omnix status -session .omnix/changes.json
./bin/omnix reviews -session .omnix/changes.json
./bin/omnix approve -session .omnix/changes.json TICKET
./bin/omnix resume -workspace ./examples -write \
  -session .omnix/changes.json -model "$OMNIX_MODEL"
```

`-review '*'` 检查所有拟执行的工具。审阅时看清参数，把 `TICKET` 替换为实际值，使用 `approve` 或 `deny` 逐条记录。审批不执行工具。等待整个批次决定后再 `resume`。恢复时沿用原模型、服务端、输出目录、表格、工作区和工具配置。原始允许列表会保留，但框架不能根据同名工具判断宿主是否已更换服务端。`chat` 也有 `/reviews`、`/uncertain`、`/approve TICKET`、`/deny TICKET`、`/resume`、`/discard`、`/status`、`/tools`、`/quit`。

`status` 只显示汇总。若出现 `in_flight`，说明提交结果未知。运行 `./bin/omnix uncertain -session .omnix/changes.json` 可以查看尚未确认的调用及具体参数。输出可能包含私密内容。拿这些信息与外部系统核对，已确认的并行调用会自动排除。按原始顺序记录每个不确定调用的处理结果，每项仅传 `value`、`error` 或 `delivery` 中的一个。下例只适用于已经独立确认服务端拒绝的情形。

```sh
./bin/omnix reconcile -session .omnix/changes.json \
  '[{"id":"CALL_ID","error":"已核实服务端拒绝，没有产生外部操作"}]'
```

确认后使用 `resume`。`discard` 会放弃未完成轮次，不能撤销外部动作。检查点包含提示、工具参数、回复和供应商续接数据，属于敏感明文。按用户隔离存储，禁止不可信写入。密钥通过环境变量配置，避免出现在命令历史和会话中。更多状态和故障语义见[运行时设计](runtime.md)。
