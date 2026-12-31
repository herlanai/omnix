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
  cases: TestCase[]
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
}

export interface Thread {
  id: string
  title: string
  test?: TestCase
  computer?: boolean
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
  | { type: "done"; requests: number; inputTokens: number; outputTokens: number; modified?: boolean; result?: Result }

export async function runAgent(
  test: TestCase | undefined, previous: Run[], initial: Run, instructions: string,
  signal: AbortSignal, update: (run: Run) => void,
) {
  const { model, prompts } = initial
  const offline = model === "offline"
  // Offline tasks, like offline conversation history, stay on the local machine.
  const context = initial.screens ? previous.filter(r => (r.model === "offline") === offline) : previous
  const board = context.slice().reverse().find(r => !r.error && r.screens?.length)?.screens?.at(-1)
  const computer = initial.screens ? { tasks: board?.tasks } : undefined
  const payload = test ? { caseId: test.id, prompts } : { messages: messages(offline ? [] : context, prompts[0]), computer }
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
          const { requests, inputTokens, outputTokens, result, modified } = event
          update({ ...run, requests, inputTokens, outputTokens, result, modified,
            answers: result?.answers ?? run.answers, tools: result?.trace ?? run.tools })
          return
        }
      }
      update(run)
    }
    if (done) throw new Error("连接中断，未收到完整回复")
  }
}
