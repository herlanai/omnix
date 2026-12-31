import { useRef, useState } from "react"
import {
  ArrowUp, BookOpenText, Box, ChartNoAxesColumn, Check, ChevronDown, Clock3, Cpu, Laptop,
  MessageSquarePlus, MonitorPlay, PanelLeft, RotateCcw, SlidersHorizontal, Square, Wrench, X,
} from "lucide-react"

import { modelName, type Config, type Knowledge, type Thread } from "../lib/chat"
import { Button } from "./ui/button"
import { Textarea } from "./ui/textarea"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "./ui/dialog"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "./ui/dropdown-menu"
import { Tooltip, TooltipContent, TooltipTrigger } from "./ui/tooltip"
import { Diagnostics } from "./conversation"
import { KnowledgePicker, knowledgeNotice } from "./knowledge"

interface ModelProps {
  model: string
  config?: Config
  knowledge?: Knowledge
  busy: boolean
  settings: () => void
}

export function TopBar({ title, config, model, busy, toggle, setModel, details, settings, start, knowledge }: ModelProps & {
  title: string
  toggle: () => void
  setModel: (id: string) => void
  details: () => void
  start: () => void
}) {
  const models = [...new Set([config?.model || "deepseek-flash", "deepseek-flash", "deepseek-v4-pro"])]
  return (
    <header className="top-bar">
      <Button size="icon-sm" variant="ghost" onClick={toggle} aria-label="切换侧边栏"><PanelLeft className="size-[18px]" /></Button>
      <span className="vline" />
      <h2>{title}</h2>
      <Button className="quick-new" size="icon-sm" variant="ghost" aria-label="新对话" onClick={start} disabled={busy}><MessageSquarePlus /></Button>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" disabled={busy || !config} className="model" aria-label={"选择模型 · " + modelName(model)}>
            {model === "offline" ? <Laptop /> : <Cpu className="size-[17px]" />}
            <span>{modelName(model)}</span><ChevronDown className="size-3.5" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-60">
          <p className="menu-label">{knowledge ? knowledgeNotice(knowledge, false) : "在线模型 · 按 API 用量计费"}</p>
          {models.map(id => (
            <DropdownMenuItem key={id} onSelect={() => setModel(id)} disabled={!config?.configured}>
              <Cpu />{modelName(id)}{model === id && <Check className="ml-auto text-primary" />}
            </DropdownMenuItem>
          ))}
          {!config?.configured && <DropdownMenuItem onSelect={settings}>如何配置 API 密钥</DropdownMenuItem>}
          <DropdownMenuSeparator />
          <DropdownMenuItem onSelect={() => setModel("offline")}><Laptop />离线演示
            {model === "offline" && <Check className="ml-auto text-primary" />}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <span className="vline" />
      <Button className="metrics" variant="ghost" aria-label="运行详情" onClick={details}>
        <ChartNoAxesColumn className="size-[18px]" /><span>运行详情</span>
      </Button>
    </header>
  )
}

export function Composer({ input, setInput, send, cancel, busy, model, config, settings, custom, retry,
  computer, startComputer, knowledge, startKnowledge, model3d, startModel, leaveTool }: ModelProps & {
  input: string
  setInput: (text: string) => void
  send: () => void
  cancel: () => void
  retry?: () => void
  custom: boolean
  computer: boolean
  startComputer: () => void
  startKnowledge: (source: Knowledge) => void
  model3d?: boolean
  startModel: () => void
  leaveTool: () => void
}) {
  const textarea = useRef<HTMLTextAreaElement>(null)
  const offline = model === "offline"
  const disabled = !config || !input.trim()
  return (
    <footer className="composer-area">
      <div className="composer">
        {retry && <div className="follow-up">
          <span>继续自由对话，或选择工具开始新测试</span>
          <Button size="xs" variant="ghost" onClick={retry} disabled={busy}><RotateCcw />重测用例</Button>
        </div>}
        <Textarea
          ref={textarea} aria-label="消息" rows={2} value={input}
          placeholder={model3d ? (offline ? "输入示例名称或完整 JSON 参数…" : "描述模型的形状、颜色和尺寸…") :
            knowledge ? (offline ? "输入关键词或问题，检索原文…" : "根据知识库回答问题…") :
            computer ? (offline ? "查看清单，或输入 添加「任务名」" : "让 OmniX 操作测试清单…") :
            offline ? "离线演示，试试问「现在北京时间是几点？」" : "给 OmniX 发送消息…"}
          onChange={e => setInput(e.target.value)}
          onKeyDown={e => {
            if (e.key !== "Enter" || e.shiftKey || e.nativeEvent.isComposing || e.keyCode === 229) return
            e.preventDefault()
            if (!busy && !disabled) send()
          }}
        />
        <div className="composer-actions">
          {knowledge ? <KnowledgePicker source={knowledge} config={config} busy={busy} select={startKnowledge} leave={leaveTool} /> :
            model3d ? <Button variant="ghost" size="sm" className="ok" aria-label="退出 3D 建模" disabled={busy} onClick={leaveTool}>
              <Box />3D 建模<X className="size-3" />
            </Button> :
            computer ? <Button variant="ghost" size="sm" className="ok" aria-label="退出 Computer Use" disabled={busy} onClick={leaveTool}>
            <MonitorPlay />Computer Use<X className="size-3" />
          </Button> : <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="sm" aria-label="可用工具" disabled={busy}><Wrench />工具<span className="count">4</span><ChevronDown className="size-3" /></Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" side="top" className="w-64">
              <p className="menu-label">工具与测试环境</p>
              <DropdownMenuItem onSelect={startComputer}><MonitorPlay />Computer Use · 隔离浏览器</DropdownMenuItem>
              <DropdownMenuItem onSelect={() => startKnowledge("local")}><BookOpenText />知识库 · 检索文档</DropdownMenuItem>
              <DropdownMenuItem onSelect={startModel}><Box />3D 建模 · 预览与导出</DropdownMenuItem>
              <DropdownMenuItem onSelect={() => {
                setInput("现在北京时间是几点？")
                window.setTimeout(() => textarea.current?.focus(), 80)
              }}><Clock3 /><span>当前时间 <small>get_current_time</small></span></DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>}
          <span className="vline" />
          <Button variant="ghost" size="sm" onClick={settings} disabled={busy} className={custom && !offline ? "ok" : ""}>
            <SlidersHorizontal />系统提示词{custom && !offline && <span className="dot ready" />}
          </Button>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button size="icon" className="send" aria-label={busy ? "停止生成" : "发送"}
                disabled={!busy && disabled} onClick={busy ? cancel : send}>
                {busy ? <Square fill="currentColor" /> : <ArrowUp strokeWidth={2.3} className="size-[21px]" />}
              </Button>
            </TooltipTrigger>
            <TooltipContent>{busy ? "停止生成" : "发送消息"}</TooltipContent>
          </Tooltip>
        </div>
      </div>
      <div className="footnote">
        <span>{model3d ? offline ? "本机建模与导出 · 尺寸单位为毫米" : "描述会发送给在线模型，按用量计费。预览和导出在本机完成。" :
          knowledge ? knowledgeNotice(knowledge, offline) : computer ? offline ? "离线脚本 · 在线和离线清单相互独立" :
          model === "deepseek-flash" ? "测试页截图和文字将发送给模型，按用量计费" : "仅发送页面文字和控件坐标，按用量计费" :
          offline ? "离线支持时间、电脑操作、知识库、3D 建模和用例自检" : "使用在线模型会消耗 API 额度"}</span>
        <span className="keyboard">Enter 发送　 Shift + Enter 换行</span>
      </div>
    </footer>
  )
}

export function Options({ panel, close, thread, config, instructions, save, offline }: {
  panel: "details" | "settings"
  close: () => void
  thread?: Thread
  config?: Config
  instructions: string
  save: (value: string) => void
  offline: boolean
}) {
  const [text, setText] = useState(instructions)
  const details = panel === "details"
  const tooLong = new TextEncoder().encode(text).length > 32768
  return (
    <Dialog open onOpenChange={open => { if (!open) close() }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{details ? "运行详情" : "对话设置"}</DialogTitle>
          <DialogDescription>
            {details ? thread?.title || "当前对话" : "设置仅在当前页面生效，刷新后清空。"}
          </DialogDescription>
        </DialogHeader>
        {details ? <Diagnostics runs={thread?.runs ?? []} /> : <>
          <div className="config-note">
            <b>{config?.configured ? "已检测到本机 API 密钥" : "未检测到可用的本机配置"}</b>
            <p>在 <code>examples/agent_eval/config.local.json</code> 中设置 <code>app_key</code>，保存后刷新页面。也可在启动服务前设置环境变量 <code>DEEPSEEK_API_KEY</code>。</p>
            {thread?.knowledge && <p>本地知识库可在启动时添加 <code>-knowledge-dir ./docs/zh-CN</code>，读取 UTF-8 编码的 .md 和 .txt 文件。连接 RAGFlow 请在启动前设置环境变量 <code>RAGFLOW_BASE_URL</code>、<code>RAGFLOW_API_KEY</code> 和 <code>RAGFLOW_DATASET_IDS</code>。</p>}
          </div>
          <label className="question">追加系统提示词
            <Textarea value={text} placeholder="例如，使用简洁的中文作答，给出结论和依据。" rows={5}
              onChange={e => setText(e.target.value)} />
          </label>
          <p className={tooLong ? "bad text-sm" : "secondary"}>{tooLong ? "请将提示词缩短到 32 KiB 以内。" :
            (offline ? "离线演示不使用提示词。切换至在线模型并发送时生效。" : "下一次在线请求时生效。请勿在提示词或对话中填写密钥。")}</p>
          <DialogFooter>
            <Button variant="outline" onClick={() => setText("")}>清空提示词</Button>
            <Button disabled={tooLong} onClick={() => { save(text.trim()); close() }}>保存设置</Button>
          </DialogFooter>
        </>}
      </DialogContent>
    </Dialog>
  )
}
