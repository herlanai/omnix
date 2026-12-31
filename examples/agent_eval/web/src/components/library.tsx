import { useState } from "react"
import {
  ArrowUpRight, BookOpenText, Box, Boxes, Braces, CheckCircle2, ChevronDown, ChevronRight,
  CircleX, Clock3, CodeXml, FlaskConical, History, ListTree, MessageSquare,
  MessagesSquare, MonitorPlay, Network, Plus, RefreshCcw, Search, Settings2, ShieldCheck,
  Trash2, Wrench, X, type LucideIcon,
} from "lucide-react"

import type { Config, TestCase, Thread } from "../lib/chat"
import { Button } from "./ui/button"
import { Input } from "./ui/input"
import { Flight, Mark } from "./brand"

const categories: Record<string, LucideIcon> = {
  time: Clock3, tools: Wrench, memory: MessagesSquare, reasoning: Braces,
  coding: CodeXml, recovery: RefreshCcw, safety: ShieldCheck, skills: Boxes, workflow: Network,
}

const examples: [string, string, string, LucideIcon, string][] = [
  ["time-local", "时间与时区", "查询加德满都当地时间", Clock3, "mint"],
  ["tools-chain", "多步工具调用", "根据订单号追踪包裹的位置", Wrench, "blue"],
  ["memory-update", "多轮记忆", "连续修改并核对工单信息", MessagesSquare, "violet"],
  ["code-boundary", "代码修复", "只修改指定的边界条件", CodeXml, "amber"],
]

export function Welcome({ cases, select }: { cases: TestCase[]; select: (item: TestCase) => void }) {
  return (
    <div className="welcome">
      <Flight />
      <h1>今天想测试什么？</h1>
      <p>直接和 OmniX 对话，或选择一个测试用例开始。</p>
      <div className="suggestions">
        {examples.map(([id, name, desc, Icon, tone]) => {
          const item = cases.find(c => c.id === id)
          return (
            <button key={id} disabled={!item} onClick={() => item && select(item)}>
              <span className={"tile-icon " + tone}><Icon size={20} /></span>
              <span className="tile-text"><strong>{name}</strong><span>{desc}</span></span>
              <ArrowUpRight size={16} className="jump" />
            </button>
          )
        })}
      </div>
    </div>
  )
}

interface LibraryProps {
  config?: Config
  model: string
  history: Thread[]
  current?: Thread
  busy: boolean
  start: (test?: TestCase) => void
  startComputer: () => void
  startKnowledge: () => void
  startModel: () => void
  open: (t: Thread) => void
  remove: (id: string) => void
  settings: () => void
  close: () => void
}

export function Library({ config, model, history, current, busy, start, startComputer, startKnowledge, startModel, open, remove, settings, close }: LibraryProps) {
  const [recent, setRecent] = useState(false)
  const [search, setSearch] = useState("")
  const [expanded, setExpanded] = useState<string[]>(["time", "tools"])
  const query = search.trim().toLowerCase()
  const matches = (s: string) => s.toLowerCase().includes(query)
  const items = history.filter(h => matches(h.title))
  const cases = config?.cases.filter(c => matches([c.categoryName, c.id, c.title].join(" "))) || []
  return (
    <div className="library">
      <div className="brand-row">
        <Mark /><span>OmniX</span><small>Agent Lab</small>
        <Button variant="ghost" size="icon-sm" aria-label="收起用例库" className="mobile-close" onClick={close}><X /></Button>
      </div>
      <Button className="new-chat" disabled={busy} onClick={() => start()}>
        <Plus className="size-[18px]" />新对话<kbd>⌘ K</kbd>
      </Button>
      <button className="tool-entry" disabled={busy} aria-pressed={!!current?.computer} onClick={startComputer}>
        <MonitorPlay size={17} />Computer Use<ChevronRight size={15} />
      </button>
      <button className="tool-entry" disabled={busy} aria-pressed={!!current?.knowledge} onClick={startKnowledge}>
        <BookOpenText size={17} />知识库<ChevronRight size={15} />
      </button>
      <button className="tool-entry" disabled={busy} aria-pressed={!!current?.model3d} onClick={startModel}>
        <Box size={17} />3D 建模<ChevronRight size={15} />
      </button>
      <div className="tabs">
        <button aria-pressed={!recent} onClick={() => { setRecent(false); setSearch("") }}>
          <FlaskConical size={15} />测试用例<span>{config?.cases.length ?? "…"}</span>
        </button>
        <button aria-pressed={recent} onClick={() => { setRecent(true); setSearch("") }}>
          <History size={15} />最近对话
        </button>
      </div>
      <div className="search">
        <Search size={16} />
        <Input aria-label={recent ? "搜索对话" : "搜索用例"} placeholder={recent ? "搜索对话" : "搜索用例"}
          value={search} onChange={e => setSearch(e.target.value)} />
        {search && <button aria-label="清空搜索" onClick={() => setSearch("")}><X size={15} /></button>}
      </div>
      <div className="catalog">
        {recent ? <>
          {items.map(h => (
            <div className={"history-row" + (current?.id === h.id ? " active" : "")} key={h.id}>
              <button disabled={busy} onClick={() => open(h)}>
                {h.model3d ? <Box size={15} /> : h.knowledge ? <BookOpenText size={15} /> : h.computer ? <MonitorPlay size={15} /> :
                  h.test ? <FlaskConical size={15} /> : <MessageSquare size={15} />}
                <span>{h.title}</span>
              </button>
              <Button size="icon-xs" variant="ghost" aria-label={"删除 " + h.title} disabled={busy}
                onClick={() => remove(h.id)}><Trash2 /></Button>
            </div>
          ))}
          <p className="catalog-note">{items.length ? "仅保留在当前页面，刷新后清空" : query ? "未找到相关对话" : "暂无对话记录"}</p>
        </> : <>
          {[...new Set([...Object.keys(categories), ...cases.map(c => c.category)])].map(key => {
            const group = cases.filter(c => c.category === key)
            if (!group.length) return null
            const Icon = categories[key] ?? ListTree
            const show = !!query || expanded.includes(key)
            return (
              <section key={key}>
                <button className="category" aria-expanded={show} onClick={() => {
                  if (!query) setExpanded(show ? expanded.filter(k => k !== key) : [...expanded, key])
                }}>
                  <Icon size={17} />{group[0].categoryName}
                  <span>{group.length}</span>
                  {show ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                </button>
                {show && <div className="case-list">
                  {group.map(c => {
                    const result = history.find(h => h.test?.id === c.id && h.runs[0]?.model === model)?.runs[0]?.result
                    return (
                      <button key={c.id} className={current?.test?.id === c.id ? "active" : ""}
                        title={c.title} disabled={busy} onClick={() => start(c)}>
                        <span>{c.title}</span>
                        {result && (result.status === "pass" ? <CheckCircle2 size={14} className="ok" /> : <CircleX size={14} className="bad" />)}
                      </button>
                    )
                  })}
                </div>}
              </section>
            )
          })}
          {!cases.length && <p className="catalog-note">{config ? "未找到相关用例" : "正在加载用例…"}</p>}
        </>}
      </div>
      <button className="connection" onClick={settings} disabled={busy}>
        <span className={config?.configured ? "dot ready" : "dot"} />
        {!config ? "正在连接" : config.configured ? "API 已配置" : "配置 API 密钥"}
        <Settings2 size={17} />
      </button>
    </div>
  )
}
