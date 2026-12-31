import { useEffect, useState } from "react"
import {
  ArrowUpRight, ChevronLeft, ChevronRight, ListChecks, Maximize2,
  MonitorPlay, MousePointer2, Pause, Play, ScanEye, SquareCheckBig,
} from "lucide-react"
import type { Screen } from "../lib/chat"
import { Button } from "./ui/button"
import { Dialog, DialogContent, DialogTitle } from "./ui/dialog"

export const computerDemo = "添加并完成「测试 OmniX」"

const examples = [
  { text: computerDemo, Icon: ListChecks },
  { text: "完成「核对发布清单」", Icon: SquareCheckBig },
  { text: "查看清单", Icon: ScanEye },
]

export function ComputerIntro({ select, demo, ready }: {
  select: (prompt: string) => void
  demo: () => void
  ready: boolean
}) {
  return (
    <div className="computer-intro">
      <span className="computer-icon"><MonitorPlay size={30} /></span>
      <h1>让 OmniX 操作电脑</h1>
      <p>在独立的 Chrome 窗口中操作待办清单，回放每一步。<br />
        仅限测试页面，无法访问你的桌面或其他网站。</p>
      <div className="task-examples">
        {examples.map(({ text, Icon }) => (
          <button key={text} onClick={() => select(text)}><Icon size={17} />{text}<ArrowUpRight size={15} /></button>
        ))}
      </div>
      <Button onClick={demo} disabled={!ready}><Play />离线试跑</Button>
      <span className="secondary">用脚本添加并完成「测试 OmniX」，不调用模型</span>
    </div>
  )
}

function actionLabel(a: Screen["action"]) {
  switch (a.action) {
    case "click": return "点击 (" + a.x + ", " + a.y + ")"
    case "double_click": return "双击 (" + a.x + ", " + a.y + ")"
    case "move": return "移动指针"
    case "scroll": return "滚动 " + a.delta_y + " px"
    case "drag": return "拖动到 (" + a.to_x + ", " + a.to_y + ")"
    case "key": return "按下 " + a.key
    case "type": return "输入「" + a.text + "」"
    default: return "截取画面"
  }
}

export function ScreenReplay({ screens, busy }: { screens: Screen[]; busy: boolean }) {
  const [at, setAt] = useState<number>()
  const [playing, setPlaying] = useState(false)
  const [enlarged, setEnlarged] = useState(false)
  const last = screens.length - 1
  const index = busy || at === undefined ? last : Math.min(at, last)
  useEffect(() => {
    if (!playing) return
    if (index >= last) { setPlaying(false); return }
    const timer = window.setTimeout(() => setAt(index + 1), 950)
    return () => window.clearTimeout(timer)
  }, [index, last, playing])

  if (index < 0) return null
  const { action: a, image } = screens[index]
  const pointer = ["click", "double_click", "move", "drag"].includes(a.action)
  const label = actionLabel(a)
  const frame = (
    <div className="screen-frame">
      <img alt={"第 " + (index + 1) + " 步 · " + label} width="900" height="560"
        src={"data:image/jpeg;base64," + image} />
      {pointer && <span className="cursor-point" style={{
        left: (a.action === "drag" ? a.to_x : a.x) / 9 + "%",
        top: (a.action === "drag" ? a.to_y : a.y) / 5.6 + "%",
      }}><MousePointer2 size={20} fill="#1d3230" stroke="white" /></span>}
    </div>
  )
  const controls = (
    <div className="screen-controls">
      <span title={label}>{label}</span>
      {!busy && last > 0 && <>
        <Button variant="ghost" size="icon-sm" aria-label={playing ? "暂停回放" : "回放操作"} onClick={() => {
          if (index === last) setAt(0)
          setPlaying(!playing)
        }}>{playing ? <Pause /> : <Play />}</Button>
        <Button variant="ghost" size="icon-sm" aria-label="上一步" disabled={index === 0}
          onClick={() => { setPlaying(false); setAt(index - 1) }}><ChevronLeft /></Button>
        <small>{index + 1} / {last + 1}</small>
        <Button variant="ghost" size="icon-sm" aria-label="下一步" disabled={index === last}
          onClick={() => { setPlaying(false); setAt(index + 1) }}><ChevronRight /></Button>
      </>}
    </div>
  )
  return (
    <div className="screen">
      <div className="screen-bar"><MonitorPlay size={16} />{busy ? "正在操作" : "操作回放"}
        <small>Chrome · 900 × 560</small>
        <Button variant="ghost" size="icon-sm" aria-label="放大画面" onClick={() => setEnlarged(true)}><Maximize2 /></Button>
      </div>
      {frame}{controls}
      <Dialog open={enlarged} onOpenChange={setEnlarged}>
        <DialogContent className="max-w-[948px]" aria-describedby={undefined}>
          <DialogTitle>Computer Use · 测试窗口</DialogTitle>
          {frame}{controls}
        </DialogContent>
      </Dialog>
    </div>
  )
}
