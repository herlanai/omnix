import {
  ArrowUpRight, BookOpenText, CalendarDays, Check, ChevronDown, ChevronRight, Database,
  FileText, Laptop, ReceiptText, X,
} from "lucide-react"
import type { Config, Knowledge, Source } from "../lib/chat"
import { Button } from "./ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "./ui/dropdown-menu"

const examples = [
  { text: "差旅报销需要哪些凭证？", Icon: ReceiptText },
  { text: "设备借用期限是多少天？", Icon: Laptop },
  { text: "年假可以结转吗？", Icon: CalendarDays },
]

export function knowledgeNotice(source: Knowledge, offline: boolean) {
  if (source === "ragflow") return offline ? "问题会发往 RAGFlow 服务器，不调用模型" :
    "问题发往 RAGFlow，资料发给在线模型并按用量计费"
  return offline ? "仅在本机检索，不调用模型" : "问题和匹配资料会发送给在线模型，按用量计费"
}

export function KnowledgeIntro({ source, config, offline, select }: {
  source: Knowledge
  config?: Config
  offline: boolean
  select: (prompt: string) => void
}) {
  const demo = config && source === "local" && !config.localDocs
  return (
    <div className="tool-intro">
      <span className="tool-icon"><BookOpenText size={30} /></span>
      <h1>从知识库查找答案</h1>
      <p>{!config ? "正在读取知识库配置…" : demo ? "试试检索三份示例文档，也可以直接输入问题。" :
        source === "ragflow" ? "在已连接的 RAGFlow 数据集中检索。" : "在本地 Markdown 和文本文档中检索。"}
        <br />{offline ? "展开参考资料，核对命中的原文片段。" : "模型将根据检索结果回答并标注引用编号。"}</p>
      {demo && <div className="task-examples">
        {examples.map(({ text, Icon }) => (
          <button key={text} onClick={() => select(text)}><Icon size={17} />{text}<ArrowUpRight size={15} /></button>
        ))}
      </div>}
      {offline && <span className="secondary">切换到在线模型后，匹配资料会发给模型并按用量计费。</span>}
    </div>
  )
}

export function KnowledgePicker({ source, config, busy, select, leave }: {
  source: Knowledge
  config?: Config
  busy: boolean
  select: (source: Knowledge) => void
  leave: () => void
}) {
  const local = config?.localDocs ? "本地文档" : "示例文档"
  const name = source === "local" ? local : "RAGFlow"
  return (
    <div className="knowledge-picker">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button size="sm" variant="ghost" disabled={busy || !config} className="ok" aria-label={"选择知识库 · " + name}>
            <BookOpenText />{name}<ChevronDown className="size-3" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" side="top" className="w-64">
          <p className="menu-label">切换知识库会开启新的离线对话</p>
          <DropdownMenuItem onSelect={() => { if (source !== "local") select("local") }}>
            <FileText />{local}{source === "local" && <Check className="ml-auto text-primary" />}
          </DropdownMenuItem>
          <DropdownMenuItem disabled={!config?.ragflow} onSelect={() => { if (source !== "ragflow") select("ragflow") }}>
            <Database />RAGFlow · {config?.ragflow ? "远程服务器" : "未配置"}
            {source === "ragflow" && <Check className="ml-auto text-primary" />}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <Button size="icon-xs" variant="ghost" disabled={busy} aria-label="退出知识库" onClick={leave}><X className="size-3.5" /></Button>
    </div>
  )
}

export function KnowledgeSources({ sources }: { sources: Source[] }) {
  if (!sources.length) return null
  return (
    <section className="knowledge-sources" aria-label="本次参考资料">
      <h3>参考资料 · {sources.length}</h3>
      {sources.map(item => (
        <details key={item.ref}>
          <summary>
            <span>{item.ref}</span><strong>{item.title}</strong>
            <small>得分 {item.score.toFixed(3)}</small><ChevronRight size={15} />
          </summary>
          <p>{item.preview}</p>
          {item.truncated && <small>仅展示部分原文</small>}
        </details>
      ))}
    </section>
  )
}
