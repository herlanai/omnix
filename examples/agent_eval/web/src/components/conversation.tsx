import { useState } from "react"
import Markdown from "react-markdown"
import remarkGfm from "remark-gfm"
import {
  Check, CheckCircle2, ChevronRight, CircleAlert, CircleX, Copy, FlaskConical,
  LoaderCircle, Play, RotateCcw, Square, Wrench,
} from "lucide-react"
import { modelName, replies, type Run, type TestCase, type Trace } from "../lib/chat"
import { Button } from "./ui/button"
import { Textarea } from "./ui/textarea"
import { Mark } from "./brand"
import { ScreenReplay } from "./computer"
import { KnowledgeSources } from "./knowledge"
import { ModelPreview } from "./model3d"

interface PreviewProps {
  test: TestCase
  offline: boolean
  prompts: string[]
  edit: (prompts: string[]) => void
  submit: () => void
  cancel: () => void
  settings: () => void
  running?: Run
}

export function Preview({ test, offline, prompts, edit, submit, cancel, running, settings }: PreviewProps) {
  const changed = prompts.some((p, i) => p !== test.prompts[i])
  return (
    <article className="preview">
      <div className="case-meta"><FlaskConical size={16} />{test.categoryName}<i />{prompts.length} 轮对话<i />{test.id}</div>
      <h1>{test.title}</h1>
      <p>{offline ? "离线演示会用预设回复验证工具和评分流程。切换到在线模型后可编辑问题。" :
        "运行后会按顺序发送下列问题，并用原题的验收条件评分。你可以直接编辑问题。"}</p>
      {prompts.map((p, i) => (
        <label key={i} className="question">第 {i + 1} 轮
          <Textarea value={p} readOnly={offline || !!running} onChange={e =>
            edit(prompts.map((s, j) => j === i ? e.target.value : s))} />
        </label>
      ))}
      {changed && <div className="notice">
        {offline ? "请还原原题或切回在线模型。" : "已编辑问题，仍按原题评分。"}
        <Button size="sm" variant="ghost" disabled={!!running} onClick={() => edit(test.prompts)}><RotateCcw />还原原题</Button>
      </div>}
      <div className="actions">
        <span>{offline ? "离线自检 · 不消耗额度" : "在线评测 · 按 API 用量计费"}</span>
        {running ? <>
          <LoaderCircle size={16} className="animate-spin" />运行中{running.requests > 0 && " · 请求 " + running.requests}
          <Button onClick={cancel} variant="outline"><Square />停止</Button>
        </> : <>
          {!offline && <Button variant="outline" onClick={settings}>系统提示词</Button>}
          <Button onClick={submit} disabled={prompts.some(p => !p.trim()) || (offline && changed)}><Play />运行用例</Button>
        </>}
      </div>
    </article>
  )
}

function format(s: string) {
  try { return JSON.stringify(JSON.parse(s), null, 2) } catch { return s }
}

export function Tool({ tool }: { tool: Trace }) {
  return (
    <details className="tool">
      <summary><ChevronRight size={14} /><Wrench size={14} /><code>{tool.tool}</code>
        {tool.failed ? <CircleX size={15} className="bad" /> : <CheckCircle2 size={15} className="ok" />}</summary>
      <div>调用参数</div><pre>{format(tool.input)}</pre>
      <div>返回结果</div><pre>{format(tool.output)}</pre>
    </details>
  )
}

function CopyAnswer({ text }: { text: string }) {
  const [label, setLabel] = useState("")
  return (
    <Button variant="ghost" size="xs" aria-label="复制回答" onClick={async () => {
      try { await navigator.clipboard.writeText(text); setLabel("已复制") }
      catch { setLabel("请手动复制") }
      window.setTimeout(() => setLabel(""), 1600)
    }}>
      {label === "已复制" ? <Check /> : <Copy />}{label}
    </Button>
  )
}

export function Score({ run }: { run: Run }) {
  const r = run.result
  if (!r) return null
  const checks = r.checks ?? []
  return (
    <section className="score">
      <h3 className={r.status === "pass" ? "ok" : "bad"}>
        {r.status === "pass" ? <CheckCircle2 size={17} /> : <CircleAlert size={17} />}
        {run.model === "offline" ? "离线自检" : "用例评测"}
        {{ pass: "通过", fail: "未通过", error: "出错" }[r.status]}
        {checks.length > 0 && <span>{checks.filter(c => c.pass).length} / {checks.length} 项</span>}
      </h3>
      {run.modified && <p>用例已修改，按原题验收。</p>}
      {r.error && <p className="bad">{r.error}</p>}
      {checks.map((c, i) => <div className="check" key={i}>
        {c.pass ? <Check size={15} className="ok" /> : <CircleX size={15} className="bad" />}
        <div>{c.name}{c.detail && <small>{c.detail}</small>}</div>
      </div>)}
      {r.hint && <p><b>改进提示</b>　{r.hint}</p>}
    </section>
  )
}

export function Exchange({ run, busy, retry, editSpec }: {
  run: Run; busy: boolean; retry?: () => void; editSpec?: (spec: object) => void
}) {
  return (
    <article className="exchange">
      {run.prompts.map((prompt, i) => {
        const answers = replies(run, i)
        const tools = run.tools.filter(t => run.screens || !run.result || t.turn === i + 1)
        const traces = tools.map((t, j) => <Tool key={j} tool={t} />)
        if (i > run.answers.length) return null
        return (
          <div key={i}>
            <div className="user-text">{run.model3d && prompt.startsWith("{") ?
              <details><summary>自定义建模参数 · JSON</summary>{prompt}</details> : prompt.length > 750
              ? <details><summary>{prompt.slice(0, 80)}… 展开全文</summary>{prompt}</details> : prompt}</div>
            <div className="assistant">
              <div className="agent"><Mark />OmniX <span>{modelName(run.model)}</span></div>
              {run.screens && <ScreenReplay screens={run.screens} busy={busy} />}
              {run.model3d && run.artifact && <ModelPreview artifact={run.artifact} edit={editSpec} />}
              {(run.screens || run.knowledge || run.model3d) && tools.length > 0 ? <details className="tool-log">
                <summary>工具调用记录 · {tools.length} 次</summary>{traces}
              </details> : traces}
              {answers.map((answer, j) => <div key={j}>
                {answers.length > 1 && <h3 className="secondary">第 {j + 1} 阶段</h3>}
                <div className="prose">
                  <Markdown skipHtml remarkPlugins={[remarkGfm]} disallowedElements={["img"]}
                    components={{ a: props => <a href={props.href} target="_blank" rel="noopener noreferrer">{props.children}</a> }}>
                    {answer}
                  </Markdown>
                </div>
                {!busy && answer && <div className="copy-row"><CopyAnswer text={answer} /></div>}
              </div>)}
              {run.knowledge && run.sources && <KnowledgeSources sources={run.sources} />}
              {busy && <div className="thinking"><LoaderCircle size={14} className="animate-spin" />
                {answers.length ? "正在生成" : run.model3d ? "正在生成模型和预览" : run.knowledge ? "正在检索知识库" :
                  run.screens?.length === 0 ? "正在启动隔离浏览器" : "正在思考"}</div>}
            </div>
          </div>
        )
      })}
      {run.error && <div className="notice"><span>{run.error}</span>
        {retry && <Button variant="outline" size="sm" onClick={retry}><RotateCcw />重试</Button>}
      </div>}
      <Score run={run} />
    </article>
  )
}

export function Diagnostics({ runs }: { runs: Run[] }) {
  if (!runs.length) return <p className="secondary">发送消息或运行用例后，这里会显示请求次数、耗时、Token 用量和工具调用记录。</p>
  return (
    <div className="diagnostics">
      {runs.map((r, i) => (
        <section key={i}>
          <h3>第 {i + 1} 次运行 · {modelName(r.model)}</h3>
          <dl>
            <dt>耗时</dt><dd>{r.ms} ms</dd>
            <dt>{r.model === "offline" ? "模拟请求" : "模型请求"}</dt><dd>{r.requests}</dd>
            <dt>输入 / 输出 Token</dt><dd>{r.inputTokens} / {r.outputTokens}</dd>
            <dt>工具调用</dt><dd>{r.tools.length}</dd>
          </dl>
          {r.tools.map((tool, j) => <Tool key={j} tool={tool} />)}
          {r.error && <p className="bad">{r.error}</p>}
          <Score run={r} />
        </section>
      ))}
    </div>
  )
}
