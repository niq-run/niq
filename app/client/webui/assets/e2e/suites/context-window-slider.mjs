// Context-window slider in the model popover:
// 1. it responds to a direct touch drag anywhere on the bar (mobile): the
//    value follows the finger live, a drag does not scroll the dialog, and the
//    cap is committed once on release;
// 2. dragging to the far left hits the 32K minimum and dragging to the far
//    right clears the cap (0 = model maximum); tapping the bar jumps to it;
// 3. the same pointer slider still drags with a mouse on desktop, and the
//    keyboard arrows step it (role=slider).
import {
  WORKER, openBrowserPage, openTalk, clickAt, pressKey,
} from '../lib/harness.mjs'

export const meta = { name: 'context-window-slider', description: 'context-window slider drags directly by touch/mouse, commits on release, and supports keyboard step' }

const MODEL_ID = 'mock-200k-context-window-model'
const MODEL_MAX = 200000
const MIN = 32768
const STEP = 1024
const SLIDER_MAX = MIN + Math.floor((MODEL_MAX - MIN) / STEP) * STEP // 199680 (top stop = model max)

function snap(ratio) {
  const r = Math.min(1, Math.max(0, ratio))
  const steps = Math.round(((SLIDER_MAX - MIN) * r) / STEP)
  const snapped = Math.min(SLIDER_MAX, MIN + steps * STEP)
  return snapped >= SLIDER_MAX ? 0 : snapped
}
function effectiveOf(cap) {
  return cap > 0 ? Math.min(MODEL_MAX, cap) : MODEL_MAX
}
function formatWindow(n) {
  return n >= 1024 && n % 1024 === 0 ? n / 1024 + 'K' : Math.round(n / 1000) + 'K'
}

// Deterministic provider/context answers over the real API: records each
// committed context_window switch instead of changing the live worker.
async function installModelMock(page) {
  await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
    const orig = window.fetch.bind(window)
    window.__switches = []
    window.__cap = 0
    const json = (body) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
    const detail = { id: '${MODEL_ID}', context_window: ${MODEL_MAX}, reasoning: true, reasoning_efforts: ['low', 'medium', 'high'] }
    window.fetch = async (input, init) => {
      const u = typeof input === 'string' ? input : (input && input.url) || ''
      const method = ((init && init.method) || (input && input.method) || 'GET').toUpperCase()
      if (u.includes('/api/workers/${WORKER}/providers') && method === 'GET') {
        const cap = window.__cap
        return json({
          providers: [{ name: 'mock', default: '${MODEL_ID}', models: ['${MODEL_ID}'], model_details: [detail] }],
          current: {
            provider: 'mock', model: '${MODEL_ID}', effort: 'medium',
            context_window: cap > 0 ? Math.min(${MODEL_MAX}, cap) : ${MODEL_MAX},
            context_window_cap: cap, model_context_window: ${MODEL_MAX}, model_detail: detail,
          },
        })
      }
      if (u.includes('/api/workers/${WORKER}/provider') && !u.includes('/providers') && method === 'POST') {
        const body = JSON.parse((init && init.body) || '{}')
        window.__switches.push(body)
        if (body.context_window !== undefined) window.__cap = body.context_window
        return json({ done: true, provider: 'mock', model: '${MODEL_ID}', effort: body.effort || 'medium', context_window: window.__cap })
      }
      if (u.includes('/api/workers/${WORKER}/context') && method === 'GET') {
        const cap = window.__cap
        return json({
          context_window: cap > 0 ? Math.min(${MODEL_MAX}, cap) : ${MODEL_MAX},
          model_context_window: ${MODEL_MAX}, context_window_cap: cap,
          transcript_tokens: 1000, messages: 1, budget_soft: 0, budget_hard: 0, rounds: 0,
        })
      }
      return orig(input, init)
    }
  })()` })
}

const sliderInfo = (page) => page.js(`(() => {
  const el = document.querySelector('[data-context-window-slider]')
  const dlg = el ? el.closest('[role="dialog"]') : null
  const body = dlg ? dlg.querySelector('[data-modal-body]') : null
  if (!el) return null
  const r = el.getBoundingClientRect()
  const cs = getComputedStyle(el)
  return {
    rect: { x: r.left, y: r.top, w: r.width, h: r.height },
    role: el.getAttribute('role'),
    now: Number(el.getAttribute('aria-valuenow')),
    text: el.getAttribute('aria-valuetext'),
    touchAction: cs.touchAction,
    switches: window.__switches.slice(),
    bodyScroll: body ? body.scrollTop : null,
  }
})()`)

async function touch(page, type, x, y) {
  await page.send('Input.dispatchTouchEvent', {
    type, touchPoints: type === 'touchEnd' ? [] : [{ x, y, id: 1 }],
  })
}

async function dragTouch(page, x0, y, x1, { hold = false, steps = 6 } = {}) {
  await touch(page, 'touchStart', x0, y)
  for (let i = 1; i <= steps; i++) {
    await page.wait(25)
    await touch(page, 'touchMove', x0 + ((x1 - x0) * i) / steps, y)
  }
  await page.wait(80)
  if (!hold) {
    await touch(page, 'touchEnd', 0, 0)
    await page.wait(260)
  }
}

async function testMobile({ check, log }) {
  const page = await openBrowserPage({ width: 390, height: 844 })
  try {
    await installModelMock(page)
    await page.send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 2, mobile: true })
    await page.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 })
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'single' } })
    await page.waitFor(`!!document.querySelector('[data-w="more"] span')`, 12000)

    // Narrow pane folds the model control into the More menu; open the model
    // popover from there (the same route a phone user takes).
    await page.js(`document.querySelector('[data-w="more"] span').click()`)
    await page.waitFor(`!!document.querySelector('[role="dialog"]')`, 4000)
    const opened = await page.js(`(() => {
      const row = [...document.querySelectorAll('[role="dialog"] div')].find(e => e.children.length === 2 && e.children[0]?.textContent.trim() === '模型')
      if (!row) return false
      row.click()
      return true
    })()`)
    check(opened, 'mobile: the model entry is reachable from the More menu')
    await page.waitFor(`!!document.querySelector('[data-context-window-slider]')`, 4000)
    await page.wait(250)

    const s0 = await sliderInfo(page)
    log('initial slider:', JSON.stringify({ now: s0.now, text: s0.text, touchAction: s0.touchAction, role: s0.role }))
    check(s0.role === 'slider' && s0.now === MODEL_MAX && s0.text.includes('200K / 200K'), 'mobile: context-window slider opens at the model maximum', { now: s0.now, text: s0.text })
    check(s0.touchAction === 'none', 'mobile: the slider grabs touch gestures (touch-action: none) so the dialog cannot steal the drag', s0.touchAction)

    const { x, y, w, h } = s0.rect
    const cy = y + h / 2

    // 1. Direct touch drag: value follows the finger before release, no switch
    //    is sent yet, and the dialog body does not scroll.
    await dragTouch(page, x + w * 0.8, cy, x + w * 0.4, { hold: true })
    const mid = await sliderInfo(page)
    log('mid-drag:', JSON.stringify({ now: mid.now, text: mid.text, switches: mid.switches.length, bodyScroll: mid.bodyScroll }))
    check(mid.now === effectiveOf(snap(0.4)), 'mobile: dragging the bar moves the value live with the finger', { now: mid.now, expected: effectiveOf(snap(0.4)) })
    check(mid.text.includes(formatWindow(effectiveOf(snap(0.4))) + ' / 200K'), 'mobile: the readout follows the drag before release', mid.text)
    check(mid.switches.length === 0, 'mobile: no provider switch is sent while the finger is still down', mid.switches)
    check(mid.bodyScroll === 0, 'mobile: dragging the slider does not scroll the model dialog', mid.bodyScroll)
    await touch(page, 'touchEnd', 0, 0)
    await page.wait(300)
    const afterDrag = await sliderInfo(page)
    check(afterDrag.switches.length === 1 && afterDrag.switches[0].context_window === snap(0.4), 'mobile: releasing commits the chosen context-window cap exactly once', afterDrag.switches)
    check(afterDrag.switches[0].provider === undefined && afterDrag.switches[0].model === undefined && afterDrag.switches[0].effort === undefined, 'mobile: a context-only change sends only context_window', afterDrag.switches[0])

    // 2. Far left = 32K floor; far right = model maximum (cap 0, readout 200K).
    await dragTouch(page, x + w * 0.3, cy, x - 20)
    const left = await sliderInfo(page)
    log('after far-left drag:', JSON.stringify({ now: left.now, text: left.text, last: left.switches[left.switches.length - 1] }))
    check(left.now === MIN && left.text.includes('32K / 200K'), 'mobile: dragging to the far left lands on the 32K minimum', { now: left.now, text: left.text })
    check(left.switches.length === 2 && left.switches[1].context_window === MIN, 'mobile: the minimum is committed on release', left.switches[1])

    await dragTouch(page, x + w * 0.5, cy, x + w + 20)
    const right = await sliderInfo(page)
    log('after far-right drag:', JSON.stringify({ now: right.now, text: right.text, last: right.switches[right.switches.length - 1] }))
    check(right.now === MODEL_MAX && right.text.includes('200K / 200K'), 'mobile: dragging to the far right restores the model maximum', { now: right.now, text: right.text })
    check(right.switches.length === 3 && right.switches[2].context_window === 0, 'mobile: the top stop clears the cap (context_window 0) on release', right.switches[2])

    // 3. Tap anywhere on the bar jumps to that position and commits once.
    await touch(page, 'touchStart', x + w * 0.5, cy)
    await touch(page, 'touchEnd', 0, 0)
    await page.wait(300)
    const tap = await sliderInfo(page)
    log('after tap:', JSON.stringify({ now: tap.now, text: tap.text, switches: tap.switches.length }))
    check(tap.now === effectiveOf(snap(0.5)) && tap.switches.length === 4 && tap.switches[3].context_window === snap(0.5), 'mobile: tapping the bar jumps to that value and commits it', { now: tap.now, expected: effectiveOf(snap(0.5)), switches: tap.switches.length })
  } finally {
    await page.close()
  }
}

async function testDesktop({ check, log }) {
  const page = await openBrowserPage({ width: 1200, height: 900 })
  try {
    await installModelMock(page)
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'single' } })
    await page.waitFor(`!!document.querySelector('[data-w="model"] [role="button"]')`, 12000)
    await page.js(`document.querySelector('[data-w="model"] [role="button"]').click()`)
    await page.waitFor(`!!document.querySelector('[data-context-window-slider]')`, 4000)
    await page.wait(200)

    const s0 = await sliderInfo(page)
    const { x, y, w, h } = s0.rect
    const cy = y + h / 2
    // Mouse drag from 75% to 25% keeps the live update and single commit.
    const mouse = (type, px, buttons) => page.send('Input.dispatchMouseEvent', {
      type, x: px, y: cy, button: type === 'mouseMoved' ? 'left' : 'left', buttons, clickCount: 1,
    })
    await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: x + w * 0.75, y: cy, button: 'none' })
    await mouse('mousePressed', x + w * 0.75, 1)
    for (let i = 1; i <= 5; i++) {
      await page.wait(25)
      await mouse('mouseMoved', x + w * (0.75 - 0.1 * i), 1)
    }
    await page.wait(80)
    const mid = await sliderInfo(page)
    check(mid.now === effectiveOf(snap(0.25)) && mid.switches.length === 0, 'desktop: mouse drag updates the slider live before release', { now: mid.now, expected: effectiveOf(snap(0.25)), switches: mid.switches.length })
    await mouse('mouseReleased', x + w * 0.25, 0)
    await page.wait(300)
    const done = await sliderInfo(page)
    log('desktop drag:', JSON.stringify({ now: done.now, last: done.switches[done.switches.length - 1] }))
    check(done.switches.length === 1 && done.switches[0].context_window === snap(0.25), 'desktop: mouse release commits the chosen cap', done.switches)

    // Keyboard arrows step by 1K; the final step commits on keyup.
    await page.js(`document.querySelector('[data-context-window-slider]').focus()`)
    const before = done.now
    await pressKey(page, 'ArrowLeft', 'ArrowLeft', 37)
    await page.wait(300)
    const stepped = await sliderInfo(page)
    check(stepped.now === before - STEP && stepped.switches.length === 2 && stepped.switches[1].context_window === before - STEP, 'desktop: ArrowLeft steps the slider down by 1K and commits', { before, now: stepped.now, switches: stepped.switches })
    await pressKey(page, 'End', 'End', 35)
    await page.wait(300)
    const top = await sliderInfo(page)
    check(top.now === MODEL_MAX && top.switches.length === 3 && top.switches[2].context_window === 0, 'desktop: End jumps to the model maximum and clears the cap', { now: top.now, switches: top.switches })
  } finally {
    await page.close()
  }
}

export default async function run({ check, log }) {
  await testMobile({ check, log })
  await testDesktop({ check, log })
}
