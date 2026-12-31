export interface TestCase {
  id: string
  title: string
  category: string
  categoryName: string
  prompts: string[]
  smoke: boolean
}

export interface Config {
  configured: boolean
  model: string
  ragflow: boolean
  localDocs: boolean
  cases: TestCase[]
}

export type Knowledge = "local" | "ragflow"

export interface Source {
  ref: string
  title: string
  preview: string
  score: number
  truncated: boolean
}

export interface Trace {
  tool: string
  input: string
  output: string
  failed: boolean
  turn: number
  step: number
}

export interface Result {
  status: "pass" | "fail" | "error"
  hint: string
  error?: string
  checks?: { name: string; pass: boolean; detail?: string }[]
  answers?: string[]
  trace?: Trace[]
}

export interface Screen {
  image: string
  action: { action: string; x: number; y: number; to_x: number; to_y: number; key?: string; text?: string; delta_y?: number }
  tasks: { title: string; done: boolean }[]
}

export interface ModelArtifact {
  preview: string
  spec: object
  report: {
    size_mm: [number, number, number]
    triangles: number
    volume_mm3: number
    shells: number
    closed: boolean
    cell_mm?: number
  }
}

export type ModelFormat = "glb" | "stl" | "obj" | "json"

export async function exportModel(spec: object, format: ModelFormat, signal?: AbortSignal) {
  if (format === "json") return new Blob([JSON.stringify(spec, null, 2)], { type: "application/json" })
  const response = await fetch("/api/model/export", {
    method: "POST",
    signal,
    headers: { "Content-Type": "application/json", "X-OmniX": "chat" },
    body: JSON.stringify({ format, spec }),
  })
  if (!response.ok) {
    const error = await response.json().catch(() => null)
    throw new Error(error?.text || "导出失败，请检查模型参数")
  }
  const file = await response.blob()
  if (!file.size) throw new Error("模型文件为空，请重试")
  return file
}

export interface Run {
  model: string
  prompts: string[]
  answers: string[]
  tools: Trace[]
  requests: number
  inputTokens: number
  outputTokens: number
  ms: number
  error?: string
  modified?: boolean
  result?: Result
  screens?: Screen[]
  knowledge?: Knowledge
  sources?: Source[]
  model3d?: true
  artifact?: ModelArtifact
  continuation?: string
}

export interface Thread {
  id: string
  title: string
  test?: TestCase
  computer?: boolean
  knowledge?: Knowledge
  model3d?: true
  runs: Run[]
}

export function modelName(id: string) {
  if (id === "offline") return "离线演示"
  if (id === "deepseek-flash") return "DeepSeek Flash"
  if (id === "deepseek-v4-pro") return "DeepSeek V4 Pro"
  return id
}

// A single workflow prompt can produce a separate report from each agent.
export function replies(run: Run, index: number) {
  return run.prompts.length === 1 ? run.answers : run.answers.slice(index, index + 1)
}

// Never send offline exchanges, partial answers or tool traces to a live model.
export function messages(runs: Run[], prompt: string) {
  const history = runs.flatMap(run => run.prompts.flatMap((content, i) => {
    const answer = replies(run, i).join("\n\n")
    if (run.model === "offline" || run.error || run.result?.error || !answer.trim()) return []
    return [{ role: "user", content }, { role: "assistant", content: answer }]
  }))
  return [...history.slice(-100), { role: "user", content: prompt }]
}

export async function getConfig(): Promise<Config> {
  const response = await fetch("/api/config", { cache: "no-store" })
  if (!response.ok) throw new Error("无法获取配置")
  return response.json()
}

type StreamEvent =
  | { type: "text"; text: string }
  | { type: "tool"; tool: Trace }
  | ({ type: "screen" } & Screen)
  | { type: "progress"; requests: number }
  | { type: "error"; text: string }
  | { type: "done"; requests: number; inputTokens: number; outputTokens: number; modified?: boolean; result?: Result;
      sources?: Source[]; artifact?: ModelArtifact; continuation?: string }

export async function runAgent(
  test: TestCase | undefined, previous: Run[], initial: Run, instructions: string,
  signal: AbortSignal, update: (run: Run) => void,
) {
  const { model, prompts, knowledge, model3d } = initial
  const offline = model === "offline"
  if (model3d && (knowledge || initial.screens || test)) throw new Error("3D 建模需在独立对话中使用")
  if (model3d && !offline && /^\s*(?:\{|\[)/.test(prompts[0])) throw new Error("请切换到离线演示后提交 JSON 参数")
  if (knowledge && (initial.screens || test)) throw new Error("知识库需在独立对话中使用")
  // Keep source boundaries even if an old thread is opened in a different mode.
  // References and retrieved passages belong only to the run that issued them.
  const sameMode = (r: Run) => r.knowledge === knowledge && r.model3d === model3d &&
    !!r.screens === !!initial.screens && (r.model === "offline") === offline
  const context = previous.filter(sameMode)
  const recent = previous.slice().reverse()
  const board = initial.screens && recent.find(r => sameMode(r) && !r.error && r.screens?.length)?.screens?.at(-1)
  const computer = initial.screens ? { tasks: board?.tasks } : undefined
  // Look at the last completed exchange before testing compatibility. An
  // intervening answer from another model invalidates earlier continuations.
  const last = recent.find(r => !r.error && !r.result?.error)
  const token = !offline && last && !last.result && sameMode(last) && last.model === model ? last.continuation : undefined
  const payload = test ? { caseId: test.id, prompts } : {
    messages: messages(offline ? [] : context, prompts[0]), computer, knowledge, model3d, previous: token,
  }
  const response = await fetch(test ? "/api/eval" : "/api/chat", {
    method: "POST", signal,
    headers: { "Content-Type": "application/json", "X-OmniX": "chat" },
    body: JSON.stringify({ ...payload, model: offline ? "" : model,
      mode: offline ? "offline" : "live", instructions: offline ? "" : instructions }),
  })
  if (!response.ok || !response.body) {
    const error = await response.json().catch(() => null)
    throw new Error(error?.text || "请求失败，请检查本机服务（" + response.status + "）")
  }
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
  let run = initial
  let buffer = ""
  for (;;) {
    const { value, done } = await reader.read()
    buffer += value ?? ""
    const lines = buffer.split("\n")
    buffer = done ? "" : lines.pop()!
    for (const line of lines) {
      if (!line.trim()) continue
      const event: StreamEvent = JSON.parse(line)
      switch (event.type) {
        case "text":
          run = { ...run, answers: [(run.answers[0] || "") + event.text] }
          break
        case "tool":
          run = { ...run, tools: [...run.tools, event.tool] }
          break
        case "screen":
          run = { ...run, screens: [...(run.screens ?? []), event] }
          break
        case "progress":
          run = { ...run, requests: event.requests }
          break
        case "error":
          throw new Error(event.text)
        case "done": {
          const { requests, inputTokens, outputTokens, result, modified, sources, artifact, continuation } = event
          update({ ...run, requests, inputTokens, outputTokens, result, modified, sources, artifact, continuation,
            answers: result?.answers ?? run.answers, tools: result?.trace ?? run.tools })
          return
        }
      }
      update(run)
    }
    if (done) throw new Error("连接中断，未收到完整回复")
  }
}
