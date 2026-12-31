import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { createInterface } from "node:readline"
import test from "node:test"
import { readFile } from "node:fs/promises"

const driver = await readFile(new URL("../../../../pkg/computeruse/browser/driver.mjs", import.meta.url), "utf8")
const html = await readFile(new URL("./tasks.html", import.meta.url), "utf8")

async function board(t, tasks) {
  const proc = spawn(process.execPath, ["--input-type=module", "-e", driver], {
    cwd: new URL("../", import.meta.url), stdio: ["pipe", "pipe", "inherit"],
  })
  const closed = once(proc, "close")
  const reader = createInterface({ input: proc.stdout })[Symbol.asyncIterator]()
  t.after(async () => {
    proc.stdin.end()
    const [code] = await closed
    assert.equal(code, 0)
  })
  async function send(op) {
    proc.stdin.write(JSON.stringify(op) + "\n")
    const row = await reader.next()
    assert.equal(row.done, false)
    return JSON.parse(row.value)
  }
  const opened = await send({ html, width: 900, height: 560, state: tasks })
  if (opened.error) throw Error(opened.error)
  let state
  async function act(action, data = {}) {
    state = await send({ action, ...data })
    assert.equal(state.error, undefined)
    assert.ok(state.image.startsWith("/9j/"), "frame must include a JPEG")
    assert.ok(state.elements.every(e => e.x >= 0 && e.x < 900 && e.y >= 0 && e.y < 560))
    return { ...state, tasks: state.state }
  }
  function target(name) {
    const found = state.elements.find(e => e.name === name)
    assert.ok(found, "missing control " + name)
    return { x: found.x, y: found.y }
  }
  return { act, send, target, click: name => act("click", target(name)) }
}

test("control the real board with pointer and keyboard actions", { timeout: 30000 }, async t => {
  const { act, click, target, send } = await board(t)
  const initial = await act("screenshot")
  assert.equal(initial.tasks.length, 3)
  assert.ok((await send({ action: "type", text: "不能输入" })).error)
  assert.ok((await send({ action: "restore", tasks: [] })).error)
  await act("move", target("新任务"))
  await act("double_click", target("新任务"))
  const edit = await act("type", { text: "草稿" })
  assert.match(edit.text, /新任务：草稿/)
  assert.ok(edit.elements.find(e => e.name === "新任务").focused)
  await act("key", { key: "Control+a" })
  await act("type", { text: "发布计划" })
  const added = await act("key", { key: "Enter" })
  assert.deepEqual(added.tasks[0], { title: "发布计划", done: false })
  assert.notEqual(added.image, initial.image)
  const check = await click("完成 发布计划")
  assert.equal(check.tasks[0].done, true)
  const filtered = await click("已完成")
  assert.match(filtered.text, /筛选：已完成/)
  assert.ok(!filtered.elements.some(e => e.name === "删除 整理会议纪要"))
  await click("全部")
  const dest = target("拖动 归档项目资料")
  const sorted = await act("drag", { ...target("拖动 发布计划"), to_x: dest.x, to_y: dest.y })
  assert.equal(sorted.tasks.at(-1).title, "发布计划")
  await click("取消完成 发布计划")
  const result = await click("删除 发布计划")
  assert.deepEqual(result.tasks, initial.tasks)
})

test("restore a long list and scroll to visible controls", { timeout: 30000 }, async t => {
  const tasks = Array.from({ length: 20 }, (_, i) => ({ title: "测试 " + i, done: i % 2 === 0 }))
  const { act, click } = await board(t, tasks)
  const state = await act("screenshot")
  assert.deepEqual(state.tasks, tasks)
  assert.ok(!state.elements.some(e => e.name === "完成 测试 19"))
  const bottom = await act("scroll", { delta_y: 4096 })
  assert.ok(!bottom.elements.some(e => e.name === "新任务"))
  const result = await click("完成 测试 19")
  assert.ok(result.tasks.at(-1).done)
  const top = await act("scroll", { delta_y: -4096 })
  assert.ok(top.elements.some(e => e.name === "新任务"))
})

test("reject invalid persisted state before rendering it", { timeout: 30000 }, async t => {
  const entry = { title: "重复", done: false }
  await assert.rejects(board(t, [entry, entry]), /initial state/)
})

test("treat arbitrary input as plain text and reject unknown or out-of-range actions", { timeout: 30000 }, async t => {
  const { act, send, click } = await board(t, [])
  const state = await act("screenshot")
  assert.deepEqual(state.tasks, [])
  const inert = "<b>文字</b>"
  await click("新任务")
  await act("type", { text: inert })
  const added = await click("添加")
  assert.ok(added.text.includes(inert))
  await click("新任务")
  await act("type", { text: inert })
  const repeat = await click("添加")
  assert.match(repeat.text, /任务已存在/)
  for (const op of [
    { action: "click", x: 900, y: 100 },
    { action: "key", key: "NotAKey" },
    { action: "scroll", delta_y: 9000 },
    { action: "type", text: "文".repeat(4097) },
    { action: "navigate" },
    null,
  ]) {
    assert.ok((await send(op)).error)
  }
  assert.deepEqual((await act("screenshot")).tasks, added.tasks)
})
