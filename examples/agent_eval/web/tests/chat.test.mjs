import assert from "node:assert/strict"
import test from "node:test"
import { messages, replies, runAgent } from "../src/lib/chat.ts"

const initial = {
  model: "deepseek-flash", prompts: ["问题"], answers: [], tools: [],
  requests: 0, inputTokens: 0, outputTokens: 0, ms: 0,
}

test("carry both workflow stages and completed turns, excluding offline and aborted replies", () => {
  const workflow = { ...initial, answers: ["盘点", "补货"] }
  const context = messages([
    { ...initial, model: "offline", answers: ["本地演示"] },
    { ...initial, error: "已停止", answers: ["部分回复"] },
    workflow,
    { ...initial, prompts: ["A", "B"], answers: ["a", "b"] },
  ], "继续")
  assert.deepEqual(replies(workflow, 0), ["盘点", "补货"])
  assert.deepEqual(context.map(m => m.content), ["问题", "盘点\n\n补货", "A", "a", "B", "b", "继续"])
  assert.equal(messages(Array(60).fill(workflow), "继续").length, 101)
})

function mockEvents(t, events) {
  return t.mock.method(globalThis, "fetch", async () => {
    // Exercise both UTF-8 and NDJSON record boundaries. The last line has no newline.
    const bytes = new TextEncoder().encode(events.map(e => JSON.stringify(e)).join("\n"))
    return new Response(new ReadableStream({
      start(controller) {
        for (const byte of bytes) controller.enqueue(Uint8Array.of(byte))
        controller.close()
      },
    }))
  })
}

test("stream text, tools and usage across arbitrary network chunk boundaries", async t => {
  const tool = { tool: "get_current_time", input: "{}", output: "本地", failed: false, step: 1, turn: 1 }
  const fetch = mockEvents(t, [
    { type: "tool", tool }, { type: "text", text: "本地" }, { type: "text", text: "时间" },
    { type: "done", requests: 2, inputTokens: 100, outputTokens: 20 },
  ])
  let run
  await runAgent(undefined, [], initial, "简洁", new AbortController().signal, r => run = r)
  assert.equal(run.answers[0], "本地时间")
  assert.deepEqual(run.tools, [tool])
  assert.equal(run.inputTokens, 100)
  const [path, options] = fetch.mock.calls[0].arguments
  assert.equal(path, "/api/chat")
  assert.equal(options.headers["X-OmniX"], "chat")
  assert.equal(JSON.parse(options.body).instructions, "简洁")
})

test("send a case to the evaluator without unrelated history or offline instructions", async t => {
  const result = { answers: ["答案"], trace: [], status: "pass" }
  const fetch = mockEvents(t, [{ type: "done", result, requests: 1, inputTokens: 0, outputTokens: 0 }])
  let run
  await runAgent({ id: "case" }, [initial], { ...initial, model: "offline" }, "测试", new AbortController().signal, r => run = r)
  const [path, options] = fetch.mock.calls[0].arguments
  assert.equal(path, "/api/eval")
  assert.deepEqual(JSON.parse(options.body), { mode: "offline", model: "", prompts: ["问题"], instructions: "", caseId: "case" })
  assert.deepEqual(run.result, result)
})

test("incomplete streams are not treated as successful runs", async t => {
  mockEvents(t, [{ type: "text", text: "部分回复" }])
  await assert.rejects(runAgent(undefined, [], initial, "", new AbortController().signal, () => {}), /连接中断/)
})

test("restore only the last successful board in the same mode and never post screenshots", async t => {
  const tasks = [{ title: "在线测试", done: false }]
  const fetch = mockEvents(t, [
    { type: "screen", image: "local-frame", action: { action: "screenshot" }, tasks },
    { type: "text", text: "已查看清单" },
    { type: "done", requests: 2, inputTokens: 20, outputTokens: 6, result: { status: "pass" } },
  ])
  const prior = [
    { ...initial, screens: [{ image: "old-picture", tasks }] },
    { ...initial, screens: [{ tasks: [{ title: "中断的操作", done: false }] }], error: "已取消" },
    { ...initial, model: "offline", answers: ["离线任务"], screens: [{ tasks: [{ title: "离线", done: true }] }] },
  ]
  let run
  await runAgent(undefined, prior, { ...initial, screens: [] }, "", new AbortController().signal, r => run = r)
  const body = fetch.mock.calls[0].arguments[1].body
  assert.deepEqual(JSON.parse(body).computer.tasks, tasks)
  assert.doesNotMatch(body, /离线|中断|old-picture/)
  assert.equal(run.screens[0].image, "local-frame")
  assert.equal(run.answers[0], "已查看清单")
  assert.equal(run.result.status, "pass")
})
