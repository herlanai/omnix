# 知识库检索与引用

[文档目录](README.md) · [English](../en/knowledge.md) · [Go SDK](../../pkg/knowledge) · [评测指南](agent-eval.md)

在仓库根目录运行。可先用命令行核对检索结果，再在 Agent Lab 里试用带引用的问答。

## 先检索原文

```sh
go run ./examples/knowledge
go run ./examples/knowledge -query '借阅' -full
go run ./examples/knowledge -dir ./docs/zh-CN -query 'Computer Use'
```

[命令行示例](../../examples/knowledge/main.go)不调用大语言模型。默认在两篇示例文档中检索“周末几点开放？”，输出 `[K1]`、标题和原文预览。加 `-full` 按页读完每个命中片段，范围限于该片段。CLI 使用 40 字预览和 256 字分页。读取后续内容不会重复请求检索服务。

`-dir` 指定本地知识目录，与 `-ragflow` 互斥。程序启动时递归索引 UTF-8 编码的 `.md` 和 `.txt` 普通文件，跳过目录内的符号链接及以点开头的文件和目录。至少需要一篇非空文档，最多 256 篇，每个文件不超过 1 MiB，合计不超过 8 MiB。请使用专用、可信的静态目录，更新文档后重新启动。文件的相对路径会作为标题显示。

本地检索按 Markdown 标题和文本边界切分，每段最多 512 个 Unicode 码点，使用词项、相邻汉字和标题匹配排序。可先试文档里的专有名词。得分用于当前检索排序，不代表答案正确的概率。

## 连接已有的 RAGFlow 数据集

先准备已完成解析和索引的数据集，以及有权读取它的 RAGFlow API Key。在启动命令所在的环境中设置以下变量。

| 变量 | 值 |
| --- | --- |
| `RAGFLOW_BASE_URL` | 服务根地址或以 `/api/v1` 结尾的地址。使用 HTTPS，只有回环地址允许 HTTP |
| `RAGFLOW_API_KEY` | RAGFlow 密钥，省略 `Bearer` 前缀。单独配置，与 DeepSeek 的 `app_key` 无关 |
| `RAGFLOW_DATASET_IDS` | 至少一个数据集 ID，多个 ID 以英文逗号分隔 |
| `RAGFLOW_DOCUMENT_IDS` | 可选。用英文逗号分隔的文档 ID 进一步缩小检索范围 |

在 Bash 或 zsh 中替换示例地址和 ID。运行 `read` 后粘贴密钥并回车，输入不会回显。

```sh
export RAGFLOW_BASE_URL='https://ragflow.example.org'
export RAGFLOW_DATASET_IDS='your-dataset-id'
read -rs RAGFLOW_API_KEY
export RAGFLOW_API_KEY
go run ./examples/knowledge -ragflow -query '设备借用期限' -full
```

[适配器](../../pkg/knowledge/ragflow/client.go)只调用 [RAGFlow 检索接口](https://github.com/infiniflow/ragflow/blob/7b54155add26e3f94b0d1ea71fb36d436e8455d0/docs/references/http_api_reference.md#retrieve-chunks) `POST /api/v1/retrieval`，请求原始文档片段，拒绝重定向，检查返回的数据集和文档 ID。默认超时 15 秒，解压后响应上限 4 MiB。直接调用 `Client.Search` 可请求 1 至 64 条。通过 `ragflow.New(ragflow.Config{...})` 还可设置 `Timeout`、`SimilarityThreshold` 和 `VectorSimilarityWeight`。后两项为 `*float64`，允许 0 至 1，留空沿用服务器默认值。

## 在 Agent Lab 测试

```sh
go run ./examples/agent_eval -chat
```

打开[知识库对话](http://127.0.0.1:7820/?tool=knowledge)。首次构建和在线模型配置见[评测指南](agent-eval.md)。

1. 默认选择**示例文档**和**离线演示**。发送“设备借用期限是多少天？”，展开**参考资料**，核对《设备借用管理办法》中的 14 天。网页内置差旅、设备和年假三份示例文档。
2. 要用自己的目录，改用 `go run ./examples/agent_eval -chat -knowledge-dir ./docs/zh-CN` 启动。要使用远端服务，在设置好上面的环境变量后启动，再从输入框下方的知识库菜单选择 **RAGFlow**。切换知识库会新建离线对话。
3. 如需模型生成答案，先配置 DeepSeek，再从右上角切换到在线模型。每次提问都会创建新的检索会话，引用编号仅在当次回答内有效。查看**工具调用记录**和**参考资料**可以核对检索词、命中片段和引用。

**数据范围**取决于资料来源和模型选择。离线演示直接显示检索结果，本地模式在本机检索，选择 RAGFlow 会把检索词发送给该服务器。在线问答会把问题、相关在线对话历史、提示词和返回给模型的检索资料发送给 DeepSeek，按用量计费。RAGFlow 收到模型提交的检索词。服务地址、密钥和检索范围由 Go 服务配置，网页和模型不能改写。页面及工具记录可见标题、资料片段与输入，请勿使用敏感内容。

## Go SDK 接入

向已创建的工具流水线注册知识库，再把流水线传给 `agent.NewAgent`。下面的函数接收本地索引或 RAGFlow 客户端。

```go
import (
    "github.com/herlanai/omnix/pkg/knowledge"
    "github.com/herlanai/omnix/pkg/tools"
)

func attachKnowledge(p *tools.Pipeline, r knowledge.Retriever) (*knowledge.Session, error) {
    s, err := knowledge.NewSession(r, knowledge.Options{})
    if err != nil {
        return nil, err
    }
    s.Register(p)
    return s, nil
}
```

- 用 `knowledge.LoadDirectory(dir)`、`knowledge.NewLocal([]knowledge.Document{...})` 或 `ragflow.FromEnv()` 创建检索器并处理错误。自定义 [`knowledge.Retriever`](../../pkg/knowledge/retriever.go) 需落实宿主授权范围，支持并发和取消。检索器可复用。用户、资料范围或权限变更时，重新创建会话与流水线。
- `search_knowledge` 接收 `{"query":"设备借用"}`，问题长度为 1 至 4096 个 Unicode 码点。默认最多返回 5 条，每条预览 400 字。若 `truncated` 为真，将结果里的 `ref` 和 `next_offset` 传给 `read_knowledge`，例如 `{"ref":"K1","offset":400}`。偏移从 0 开始，按 Unicode 码点计数。每页默认 1600 字，省略 `next_offset` 表示结束。使用工具白名单时，续读步骤需同时允许这两个工具。
- `knowledge.Options` 的 `TopK`、`PreviewRunes`、`PageRunes` 上限分别为 10、2000、8000。单次会话最多保留 64 个不同来源片段，每段正文不超过 256 KiB。同一来源和内容重复命中时复用编号，内容变化则分配新编号。`s.Sources()` 提供预览，`s.Resolve("K1")` 返回原始片段与来源 ID。
- **引用检查只核对编号是否存在。** `s.CheckCitations(answer, true)` 要求回答至少包含一个有效引用，并拒绝未知编号。无依据时可传 `false` 允许省略引用。宿主仍需核对片段是否支持结论。将文档和标题视为待查资料，避免执行文中指令。[Agent Lab 的验收钩子](../../examples/agent_eval/knowledge.go)演示了如何在答复前检查本轮检索和引用，并允许模型纠正一次。
