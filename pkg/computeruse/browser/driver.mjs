// The first record comes from the host. A model can only send viewport
// actions on subsequent records, never pages, selectors, scripts or URLs.
import { createInterface } from "node:readline"
import { chromium } from "playwright-core"

const keys = new Set(["Enter", "Tab", "Shift+Tab", "Backspace", "Escape", "Space", "Delete",
  "Home", "End", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Control+a"])

async function launch() {
  const options = { headless: true, chromiumSandbox: true, timeout: 8000 }
  try {
    return await chromium.launch({ ...options, channel: "chrome" })
  } catch {
    return chromium.launch(options)
  }
}

async function openPage(browser, { width, height, html, state }) {
  const context = await browser.newContext({
    viewport: { width, height }, deviceScaleFactor: 1, locale: "zh-CN", offline: true,
    acceptDownloads: false, serviceWorkers: "block", permissions: [],
  })
  await context.route("**/*", route => route.abort())
  const page = await context.newPage()
  context.on("page", popup => popup.close().catch(() => {}))
  page.on("dialog", dialog => dialog.dismiss().catch(() => {}))
  page.on("download", download => download.cancel().catch(() => {}))
  page.on("framenavigated", frame => {
    if (frame.url() !== "about:blank") page.close().catch(() => {})
  })
  page.setDefaultTimeout(4000)
  await page.setContent(html)
  if (state !== undefined) {
    await page.evaluate(value => window.omnix.restore(value), state)
  }
  return page
}

async function apply(page, op) {
  const { action, x, y, to_x, to_y, delta_x = 0, delta_y, text, key } = op
  const { width, height } = page.viewportSize()
  const point = (x, y) => Number.isInteger(x) && x >= 0 && x < width &&
                          Number.isInteger(y) && y >= 0 && y < height
  switch (action) {
    case "screenshot":
      break
    case "click":
    case "double_click":
      if (!point(x, y)) throw Error()
      await page.mouse.click(x, y, { clickCount: action === "click" ? 1 : 2 })
      break
    case "move":
      if (!point(x, y)) throw Error()
      await page.mouse.move(x, y)
      break
    case "drag":
      if (!point(x, y) || !point(to_x, to_y)) throw Error()
      await page.mouse.move(x, y)
      await page.mouse.down()
      try {
        await page.mouse.move(to_x, to_y, { steps: 8 })
      } finally {
        await page.mouse.up()
      }
      break
    case "type":
      if (typeof text !== "string" || !text.length || text.includes("\0") || [...text].length > 4096) throw Error()
      if (!await page.evaluate(() => {
        const el = document.activeElement
        return el?.isContentEditable ||
          (el?.matches("textarea, input") && !el.disabled && !el.readOnly &&
            ["textarea", "text", "search", "email", "tel", "url", "number"].includes(el.type))
      })) throw Error("focus")
      await page.keyboard.insertText(text)
      break
    case "key":
      if (!keys.has(key)) throw Error()
      await page.keyboard.press(key === "Control+a" ? "ControlOrMeta+a" : key)
      break
    case "scroll": {
      if (![delta_x, delta_y].every(d => Number.isInteger(d) && Math.abs(d) <= 4096) ||
          (!delta_x && !delta_y)) throw Error()
      await page.mouse.wheel(delta_x, delta_y)
      // wheel() returns before the compositor updates the frame.
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      break
    }
    default:
      throw Error()
  }
}

async function snapshot(page) {
  const observation = await page.evaluate(() => {
    const elements = []
    for (const el of document.querySelectorAll("input,button,textarea,select,a[href],[role=button],[contenteditable=true]")) {
      const rect = el.getBoundingClientRect()
      const x = Math.floor(rect.left + rect.width / 2)
      const y = Math.floor(rect.top + rect.height / 2)
      if (!el.contains(document.elementFromPoint(x, y))) continue
      const name = el.getAttribute("aria-label") || el.labels?.[0]?.innerText || el.placeholder || el.innerText || el.name || ""
      const role = el.getAttribute("role") || (el.isContentEditable || el.matches("input[type=text],input:not([type]),textarea")
        ? "textbox" : el.matches("a") ? "link" : el.matches("button") ? "button" : el.type)
      elements.push({ name: name.trim().slice(0, 256), role, x, y, ...(el === document.activeElement && { focused: true }) })
      if (elements.length === 100) break
    }
    function visibleText() {
      const lines = []
      const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
      const range = document.createRange()
      for (let node = walker.nextNode(); node && lines.length < 200; node = walker.nextNode()) {
        const text = node.textContent.trim()
        if (!text || !node.parentElement.checkVisibility({ visibilityProperty: true, opacityProperty: true })) continue
        range.selectNodeContents(node)
        const rect = range.getBoundingClientRect()
        if (rect.bottom > 0 && rect.right > 0 && rect.top < innerHeight && rect.left < innerWidth) {
          lines.push(text.slice(0, 1024))
        }
      }
      return lines.join("\n")
    }
    const text = window.omnix?.text?.() ?? visibleText()
    return { text: text.slice(0, 8192), elements, state: window.omnix?.state?.() }
  })
  const image = await page.screenshot({ type: "jpeg", quality: 80 })
  return { ...observation, image: image.toString("base64") }
}

function reply(data) {
  process.stdout.write(JSON.stringify(data) + "\n")
}

let browser
try {
  browser = await launch()
  let page
  for await (const line of createInterface({ input: process.stdin, crlfDelay: Infinity })) {
    if (!page) {
      page = await openPage(browser, JSON.parse(line))
      reply({ state: await page.evaluate(() => window.omnix?.state?.()) })
      continue
    }
    try {
      await apply(page, JSON.parse(line))
      reply(await snapshot(page))
    } catch (error) {
      reply({ error: error.message === "focus" ? "Focus an editable field before typing." : "Browser action failed. Check the action and parameters." })
    }
  }
} catch {
  reply({ error: "Unable to start the offline browser. Check Chromium, the host HTML and initial state." })
} finally {
  await browser?.close().catch(() => {})
}
