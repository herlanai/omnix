import { useCallback, useEffect, useRef, useState } from "react"
import { CircleAlert } from "lucide-react"

import { Composer, Options, TopBar } from "./components/controls"
import { ComputerIntro, computerDemo } from "./components/computer"
import { Exchange, Preview } from "./components/conversation"
import { KnowledgeIntro } from "./components/knowledge"
import { Library, Welcome } from "./components/library"
import { ModelIntro } from "./components/model3d"
import { Button } from "./components/ui/button"
import { TooltipProvider } from "./components/ui/tooltip"
import { getConfig, runAgent, type Config, type Knowledge, type Run, type TestCase, type Thread } from "./lib/chat"

export function ChatApp() {
  const [config, setConfig] = useState<Config>()
  const [failed, setFailed] = useState(false)
  const [chatModel, setChatModel] = useState("offline")
  const [toolModel, setToolModel] = useState("offline")
  const [instructions, setInstructions] = useState("")
  const [panel, setPanel] = useState<"settings" | "details">()
  const [sidebar, setSidebar] = useState(true)
  const [history, setHistory] = useState<Thread[]>([])
  const [current, setCurrent] = useState<Thread>()
  const [prompts, setPrompts] = useState<string[]>([])
  const [input, setInput] = useState("")
  const [pending, setPending] = useState<Run>()
  const controller = useRef<AbortController | null>(null)
  const scroll = useRef<HTMLDivElement>(null)
  const pinned = useRef(true)
  const busy = !!pending
  const computer = !!current?.computer
  const knowledge = current?.knowledge
  const model3d = current?.model3d
  const model = knowledge || model3d ? toolModel : chatModel
  const setModel = knowledge || model3d ? setToolModel : setChatModel
  const runs = current?.runs ?? []
  const preview = current?.test && !runs.length ? current.test : undefined
  const settings = () => setPanel("settings")
  const cancel = () => controller.current?.abort()

  function connect() {
    setFailed(false)
    getConfig().then(info => {
      setConfig(info)
      setChatModel(info.configured ? info.model : "offline")
    }).catch(() => setFailed(true))
  }
  useEffect(() => {
    connect()
    const tool = new URLSearchParams(window.location.search).get("tool")
    if (tool === "computer_use") startComputer()
    if (tool === "knowledge") startKnowledge("local")
    if (tool === "model3d") startModel()
    const narrow = window.matchMedia("(max-width: 820px)")
    const resize = () => setSidebar(!narrow.matches)
    resize()
    narrow.addEventListener("change", resize)
    return () => {
      narrow.removeEventListener("change", resize)
      cancel()
    }
  }, [])

  const open = useCallback((thread?: Thread) => {
    if (controller.current) return
    setCurrent(thread)
    if (thread?.knowledge || thread?.model3d) setToolModel("offline")
    setPrompts(thread?.test?.prompts ?? [])
    setInput("")
    if (window.innerWidth <= 820) setSidebar(false)
    pinned.current = true
    if (scroll.current) scroll.current.scrollTop = 0
  }, [])

  const start = useCallback((test?: TestCase) => {
    open(test ? { id: crypto.randomUUID(), test, title: test.title, runs: [] } : undefined)
  }, [open])

  function startComputer() {
    if (busy) return
    open({ id: crypto.randomUUID(), title: "Computer Use", computer: true, runs: [] })
    setInput(computerDemo)
  }

  function startKnowledge(source: Knowledge) {
    if (source === "ragflow" && !config?.ragflow) return
    open({ id: crypto.randomUUID(), title: "知识库", knowledge: source, runs: [] })
  }

  function startModel() {
    open({ id: crypto.randomUUID(), title: "3D 建模", model3d: true, runs: [] })
  }

  function editSpec(spec: object) {
    setToolModel("offline")
    setInput(JSON.stringify(spec, null, 2))
    const field = document.querySelector<HTMLTextAreaElement>(".composer textarea")
    field?.focus()
    field?.setSelectionRange(0, 0)
  }

  useEffect(() => {
    function shortcut(e: KeyboardEvent) {
      if (panel) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault()
        start()
      }
      if (e.key === "Escape" && window.innerWidth <= 820) setSidebar(false)
    }
    window.addEventListener("keydown", shortcut)
    return () => window.removeEventListener("keydown", shortcut)
  }, [start, panel])

  useEffect(() => {
    const el = scroll.current
    if (el && !preview && pinned.current) el.scrollTop = el.scrollHeight
  }, [current, pending, preview])

  async function send(retry = false, demo?: string) {
    if (!config || controller.current) return
    const prior = retry ? runs.slice(0, -1) : runs
    const questions = preview ? prompts : retry ? runs.at(-1)!.prompts : [demo ?? input.trim()]
    if (questions.some(p => !p.trim())) return
    const thread = current ?? { id: crypto.randomUUID(), title: questions[0].slice(0, 60), runs: [] }
    if (demo) setModel("offline")
    const abort = new AbortController()
    controller.current = abort
    const started = performance.now()
    let latest: Run = { model: demo ? "offline" : model, prompts: questions, answers: [], tools: [],
      screens: computer ? [] : undefined, knowledge, model3d, requests: 0, inputTokens: 0, outputTokens: 0, ms: 0 }
    if (retry) setCurrent({ ...thread, runs: prior })
    else setInput("")
    setPending(latest)
    pinned.current = true
    try {
      await runAgent(preview, prior, latest, instructions, abort.signal, run => {
        latest = { ...run, ms: Math.round(performance.now() - started) }
        setPending(latest)
      })
    } catch (e) {
      const error = abort.signal.aborted ? "已停止生成" :
        e instanceof TypeError ? "无法连接本机服务，请检查服务是否正在运行。" :
        e instanceof Error ? e.message : "请求失败"
      latest = { ...latest, error, ms: Math.round(performance.now() - started) }
    } finally {
      controller.current = null
      setPending(undefined)
      const title = (computer || knowledge || model3d) && !prior.length ?
        model3d && questions[0].startsWith("{") ? "自定义 3D 模型" : questions[0].slice(0, 60) : thread.title
      const next = { ...thread, title, runs: [...prior, latest] }
      setCurrent(next)
      setHistory(list => [next, ...list.filter(t => t.id !== next.id)])
    }
  }

  return (
    <TooltipProvider>
      <div className="app">
        {sidebar && <>
          <button className="backdrop" aria-label="收起侧边栏" onClick={() => setSidebar(false)} />
          <aside>
            <Library config={config} model={chatModel} history={history} current={current} busy={busy} start={start} open={open} startComputer={startComputer}
              startKnowledge={() => startKnowledge("local")}
              startModel={startModel}
              remove={id => {
                if (current?.id === id) open()
                setHistory(list => list.filter(t => t.id !== id))
              }} settings={settings} close={() => setSidebar(false)} />
          </aside>
        </>}
        <main>
          <TopBar title={computer ? "Computer Use" : knowledge ? "知识库" : model3d ? "3D 建模" : current?.test?.title ?? "自由对话"} model={model} busy={busy} config={config}
            knowledge={knowledge}
            toggle={() => setSidebar(!sidebar)} setModel={setModel} start={() => start()}
            details={() => setPanel("details")} settings={settings} />
          {failed && <div className="notice"><CircleAlert size={16} />无法加载用例。请检查本机服务。
            <Button size="sm" variant="outline" onClick={connect}>重新连接</Button></div>}
          <div className="viewport" ref={scroll}
            onScroll={e => {
              const el = e.currentTarget
              pinned.current = el.scrollHeight - el.scrollTop - el.clientHeight < 90
            }}>
            {preview ?
              <Preview test={preview} prompts={prompts} edit={setPrompts} offline={model === "offline"}
                settings={settings} submit={() => send()} running={pending} cancel={cancel} /> :
              !runs.length && !pending ?
                computer ? <ComputerIntro select={setInput} demo={() => send(false, computerDemo)} ready={!!config} /> :
                knowledge ? <KnowledgeIntro source={knowledge} config={config} select={setInput} offline={model === "offline"} /> :
                model3d ? <ModelIntro ready={!!config} offline={model === "offline"} demo={name => send(false, name)} edit={editSpec} /> :
                <Welcome cases={config?.cases ?? []} select={start} /> :
                <div className="transcript">
                  {runs.map((r, i) => <Exchange key={i} run={r} busy={false}
                    editSpec={!busy && model3d ? editSpec : undefined}
                    retry={!busy && i === runs.length - 1 && !(i === 0 && current?.test) ? () => send(true) : undefined} />)}
                  {pending && <Exchange run={pending} busy />}
                </div>
            }
          </div>
          {!preview && <Composer model={model} config={config} input={input} setInput={setInput}
            computer={computer} startComputer={startComputer} leaveTool={() => start()}
            knowledge={knowledge} startKnowledge={startKnowledge}
            model3d={model3d} startModel={startModel}
            send={() => send()} cancel={cancel} settings={settings} custom={!!instructions} busy={busy}
            retry={current?.test ? () => {
              start(current.test)
              setPrompts(current.runs[0].prompts)
            } : undefined} />}
          {panel && <Options panel={panel} config={config} close={() => setPanel(undefined)}
            thread={current} instructions={instructions} save={setInstructions} offline={model === "offline"} />}
        </main>
      </div>
    </TooltipProvider>
  )
}
