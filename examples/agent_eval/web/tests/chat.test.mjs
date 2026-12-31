import assert from "node:assert/strict"
import test from "node:test"
import { exportModel, messages, replies, runAgent } from "../src/lib/chat.ts"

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

test("knowledge search uses the selected source and local questions stay out of live requests", async t => {
  const sources = [{ ref: "K1", title: "报销指南", preview: "需要凭证", score: 0.87, truncated: true }]
  const fetch = mockEvents(t, [
    { type: "text", text: "参见 [K1]" },
    { type: "done", requests: 0, inputTokens: 0, outputTokens: 0, sources },
  ])
  const signal = new AbortController().signal
  const body = () => JSON.parse(fetch.mock.calls.at(-1).arguments[1].body)
  const previous = [
    { ...initial, knowledge: "local", answers: ["本地回复"], sources },
    { ...initial, knowledge: "ragflow", answers: ["远程回复"], sources },
    { ...initial, knowledge: "local", model: "offline", answers: ["离线检索"] },
    { ...initial, answers: ["普通对话"] },
    { ...initial, screens: [], answers: ["浏览器记录"] },
  ]
  for (const knowledge of ["local", "ragflow"]) {
    let run
    await runAgent(undefined, previous, { ...initial, knowledge, model: "offline" }, "隐私", signal, r => run = r)
    assert.deepEqual(body(), { knowledge, messages: [{ role: "user", content: "问题" }], model: "", mode: "offline", instructions: "" })
    assert.equal(run.knowledge, knowledge)
    assert.deepEqual(run.sources, sources)
    assert.equal(run.answers[0], "参见 [K1]")
    await runAgent(undefined, previous, { ...initial, knowledge }, "简洁", signal, () => {})
    assert.deepEqual(body(), {
      knowledge, mode: "live", model: initial.model, instructions: "简洁",
      messages: [
        { role: "user", content: "问题" },
        { role: "assistant", content: knowledge === "local" ? "本地回复" : "远程回复" },
        { role: "user", content: "问题" },
      ],
    })
  }
  await runAgent(undefined, previous, initial, "", signal, () => {})
  assert.deepEqual(body().messages.map(m => m.content), ["问题", "普通对话", "问题"])
})

test("knowledge cannot share a request with a browser or evaluation case", async t => {
  const fetch = mockEvents(t, [])
  const run = { ...initial, knowledge: "local" }
  const signal = new AbortController().signal
  await assert.rejects(runAgent(undefined, [], { ...run, screens: [] }, "", signal, () => {}), /独立对话/)
  await assert.rejects(runAgent({ id: "case" }, [], run, "", signal, () => {}), /独立对话/)
  assert.equal(fetch.mock.callCount(), 0)
})

test("3D previews and parameter history stay local when switching models", async t => {
  const spec = { parts: [{ kind: "sphere", radius: 12 }] }
  const artifact = { preview: "large-image", spec, report: { size_mm: [24, 24, 24], closed: true } }
  const fetch = mockEvents(t, [
    { type: "text", text: "检查通过" },
    { type: "done", requests: 0, inputTokens: 0, outputTokens: 0, artifact },
  ])
  const offline = { ...initial, model: "offline", model3d: true, prompts: [JSON.stringify(spec)] }
  const signal = new AbortController().signal
  let history
  await runAgent(undefined, [], offline, "私人信息", signal, r => history = r)
  assert.deepEqual(history.artifact, artifact)
  assert.deepEqual(JSON.parse(fetch.mock.calls[0].arguments[1].body), {
    model3d: true, mode: "offline", model: "", instructions: "", messages: [{ role: "user", content: JSON.stringify(spec) }],
  })
  const live = { ...initial, model3d: true, prompts: ["做一个圆筒"] }
  await runAgent(undefined, [history, { ...initial, answers: ["普通对话"] }], live, "", signal, () => {})
  assert.deepEqual(JSON.parse(fetch.mock.calls[1].arguments[1].body), {
    model3d: true, mode: "live", model: initial.model, instructions: "", messages: [{ role: "user", content: "做一个圆筒" }],
  })
  for (const extra of [{ screens: [] }, { knowledge: "local" }, { prompts: [JSON.stringify(spec)] }]) {
    await assert.rejects(runAgent(undefined, [], { ...live, ...extra }, "", signal, () => {}), /独立对话|JSON/)
  }
  assert.equal(fetch.mock.callCount(), 2)
})

test("model export posts only the requested format and spec, JSON downloads locally", async t => {
  const fetch = t.mock.method(globalThis, "fetch", async () => new Response("mesh"))
  const spec = { parts: [{ kind: "cylinder", height: 50, radius: 12 }] }
  assert.deepEqual(JSON.parse(await (await exportModel(spec, "json")).text()), spec)
  assert.equal(fetch.mock.callCount(), 0)
  const { signal } = new AbortController()
  for (const format of ["glb", "stl", "obj"]) {
    const file = await exportModel(spec, format, signal)
    assert.equal(await file.text(), "mesh")
    const [url, req] = fetch.mock.calls.at(-1).arguments
    assert.equal(url, "/api/model/export")
    assert.equal(req.signal, signal)
    assert.equal(req.headers["X-OmniX"], "chat")
    assert.deepEqual(JSON.parse(req.body), { format, spec })
  }
  fetch.mock.mockImplementation(async () => Response.json({ text: "模型无效" }, { status: 400 }))
  await assert.rejects(exportModel(spec, "obj"), /模型无效/)
})

test("continue from the last compatible live reply and retain its message history on retry", async t => {
  const fetch = mockEvents(t, [
    { type: "text", text: "已完成" },
    { type: "done", requests: 1, inputTokens: 25, outputTokens: 2, continuation: "first-run" },
  ])
  const signal = new AbortController().signal
  for (const run of [initial, { ...initial, model3d: true }]) {
    let previous
    await runAgent(undefined, [], run, "", signal, r => previous = r)
    assert.equal(previous.continuation, "first-run")
    const failed = { ...previous, error: "已停止", continuation: "failed-run" }
    for (const history of [[previous], [previous, failed]]) {
      await runAgent(undefined, history, { ...run, prompts: ["继续"] }, "", signal, () => {})
      const req = JSON.parse(fetch.mock.calls.at(-1).arguments[1].body)
      assert.equal(req.previous, "first-run")
      assert.deepEqual(req.messages.map(m => m.content), ["问题", "已完成", "继续"])
    }
  }
})

test("never cross a model, source, tool, case or offline boundary with a continuation", async t => {
  const fetch = mockEvents(t, [{ type: "done", requests: 1, inputTokens: 1, outputTokens: 1 }])
  const last = { ...initial, answers: ["回复"], continuation: "old-run" }
  async function request(history, next, testCase) {
    await runAgent(testCase, history, next, "", new AbortController().signal, () => {})
    const req = JSON.parse(fetch.mock.calls.at(-1).arguments[1].body)
    assert.equal(Object.hasOwn(req, "previous"), false)
  }
  for (const change of [
    { model: "offline" }, { model: "deepseek-v4-pro" }, { knowledge: "local" },
    { model3d: true }, { screens: [] }, { continuation: undefined }, { result: { status: "pass" } },
  ]) {
    await request([last, { ...last, ...change }], initial)
  }
  await request([{ ...last, knowledge: "local" }], { ...initial, knowledge: "ragflow" })
  await request([last], { ...initial, model3d: true })
  await request([last], { ...initial, model: "offline" })
  await request([last], initial, { id: "case" })
})
