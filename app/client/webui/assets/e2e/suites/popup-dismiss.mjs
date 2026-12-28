// Composer pickers (mention cascade, target, input mode): open, close on a
// blank click/tap or backdrop, stay open on inside clicks, toggle on their
// own trigger, and replace each other when switching triggers.
import {
  openBrowserPage, openTalk, clickAt,
} from '../lib/harness.mjs'

export const meta = { name: 'popup-dismiss', description: 'composer pickers dismiss on outside click/tap and toggle from their triggers' }

async function clickEl(page, sel) {
  const box = await page.js(`(() => {
    const el = document.querySelector(${JSON.stringify(sel)})
    if (!el) return null
    const r = el.getBoundingClientRect()
    return { x: r.left + Math.min(r.width / 2, 30), y: r.top + Math.min(r.height / 2, 12) }
  })()`)
  if (!box) throw new Error('missing element: ' + sel)
  await clickAt(page, box.x, box.y)
}

// Activate a trigger without moving the pointer onto it. The mode arrow opens
// on mouse hover too (composer-controls covers that), so a real mouse click
// there would hover-open and then click-toggle closed; these checks exercise
// the click/keyboard toggle and outside-dismiss paths directly.
const activate = (page, sel) => page.js(`document.querySelector(${JSON.stringify(sel)}).click()`)

const state = (page) => page.js(`(() => ({
  pickers: document.querySelectorAll('.picker-dropdown').length,
  backdrops: document.querySelectorAll('[data-popup-backdrop]').length,
  cascades: document.querySelectorAll('[data-picker-side]').length,
}))()`)

async function clickBlank(page, x, y) {
  const hit = await page.js(`(() => {
    const el = document.elementFromPoint(${x}, ${y})
    return { tag: el?.tagName, backdrop: !!el?.closest?.('[data-popup-backdrop]'), popup: !!el?.closest?.('.picker-dropdown') }
  })()`)
  const s = await state(page)
  await clickAt(page, x, y)
  return { hit, before: s }
}

async function testMobile({ check, log }) {
  const page = await openBrowserPage({ width: 390, height: 844 })
  try {
    await page.send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 2, mobile: true })
    await page.send('Emulation.setTouchEmulationEnabled', { enabled: true })
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'multi' } })
    await page.waitFor(`!!document.querySelector('.cm-content')`, 12000)
    log('mobile viewport:', await page.js(`JSON.stringify({ w: innerWidth, h: innerHeight, mobile: matchMedia('(max-width: 768px)').matches })`))

    const openMention = async () => {
      const box = await page.js(`(() => { const r = document.querySelector('.cm-content').getBoundingClientRect(); return { x: r.left + 20, y: r.top + 12 } })()`)
      await clickAt(page, box.x, box.y)
      await page.wait(80)
      await page.send('Input.insertText', { text: '@' })
      await page.wait(200)
      await page.waitFor(`document.querySelectorAll('.picker-dropdown').length === 1`)
    }
    const tap = async (x, y) => {
      await page.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] })
      await page.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      await page.wait(250)
    }

    // 1. Mention picker: blank click closes.
    await openMention()
    check((await state(page)).pickers === 1, 'mobile: @ opens the mention picker')
    await clickBlank(page, 20, 140)
    await page.wait(150)
    check((await state(page)).pickers === 0, 'mobile: blank click closes the mention picker')

    // 2. Touch tap on the backdrop also closes.
    await openMention()
    await tap(20, 140)
    check((await state(page)).pickers === 0, 'mobile: backdrop tap closes the mention picker')

    // 3. Clicking inside the panel keeps it open.
    await openMention()
    const panelBox = await page.js(`(() => { const r = document.querySelector('.picker-dropdown').getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + 10 } })()`)
    await clickAt(page, panelBox.x, panelBox.y)
    await page.wait(120)
    check((await state(page)).pickers === 1, 'mobile: inside click does not close the mention picker')
    await clickBlank(page, 20, 140)
    await page.wait(150)

    // 4. Target picker: blank closes; trigger toggles closed.
    await clickEl(page, '[data-picker-trigger="target"]')
    await page.wait(200)
    check((await state(page)).pickers === 1, 'mobile: target picker opens')
    await clickBlank(page, 20, 140)
    await page.wait(150)
    check((await state(page)).pickers === 0, 'mobile: target picker closes on blank click')
    await clickEl(page, '[data-picker-trigger="target"]')
    await page.wait(200)
    await clickEl(page, '[data-picker-trigger="target"]')
    await page.wait(200)
    check((await state(page)).pickers === 0, 'mobile: target trigger toggles its picker closed')

    // 5. Mode picker: blank closes; trigger toggles closed. Activate without
    //    moving the pointer (mouse hover on the arrow opens it; see
    //    composer-controls), so this exercises the tap/click toggle path.
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(200)
    check((await state(page)).pickers === 1, 'mobile: mode picker opens')
    await clickBlank(page, 20, 140)
    await page.wait(150)
    check((await state(page)).pickers === 0, 'mobile: mode picker closes on blank click')
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(200)
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(200)
    check((await state(page)).pickers === 0, 'mobile: mode trigger toggles its picker closed')

    // 6. With the mention backdrop open, a touch tap on the mode trigger hits
    //    the backdrop (closing mention) instead of passing through to the
    //    trigger (and a touch pointer never hover-opens the mode list).
    const modeTap = await page.js(`(() => { const b = document.querySelector('[data-picker-trigger="mode"]'); const r = b.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
    await openMention()
    await tap(modeTap.x, modeTap.y)
    check((await state(page)).pickers === 0, 'mobile: mention backdrop swallows a tap on another trigger')
    await clickBlank(page, 20, 140)
    await page.wait(150)
  } finally {
    await page.close()
  }
}

async function testDesktop({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'multi' } })
    await page.waitFor(`!!document.querySelector('[data-picker-trigger="mention"]')`, 12000)
    log('desktop viewport:', await page.js(`JSON.stringify({ w: innerWidth, h: innerHeight, mobile: matchMedia('(max-width: 768px)').matches })`))

    // Mention picker: blank click closes; trigger toggles closed.
    await clickEl(page, '[data-picker-trigger="mention"]')
    await page.waitFor(`document.querySelectorAll('.picker-dropdown').length === 1`)
    const blank1 = await clickBlank(page, 1200, 300)
    await page.wait(150)
    log('desktop blank hit:', JSON.stringify(blank1))
    check((await state(page)).pickers === 0, 'desktop: blank click closes the mention picker')

    await clickEl(page, '[data-picker-trigger="mention"]')
    await page.waitFor(`document.querySelectorAll('.picker-dropdown').length === 1`)
    await clickEl(page, '[data-picker-trigger="mention"]')
    await page.wait(150)
    check((await state(page)).pickers === 0, 'desktop: mention trigger toggles its picker closed')

    // Clicking a branch row inside the panel keeps it open; blank then closes.
    await clickEl(page, '[data-picker-trigger="mention"]')
    await page.waitFor(`document.querySelectorAll('.picker-dropdown').length === 1`)
    const branchRow = await page.js(`(() => { const el = [...document.querySelectorAll('.picker-dropdown .dd-row')].find(e => (e.textContent || '').includes('技能')); if (!el) return null; const r = el.getBoundingClientRect(); return { x: r.left + 20, y: r.top + r.height / 2 } })()`)
    if (branchRow) {
      await clickAt(page, branchRow.x, branchRow.y)
      await page.wait(200)
      check((await state(page)).pickers === 1, 'desktop: clicking an inside row keeps the mention picker open')
      await clickBlank(page, 1200, 300)
      await page.wait(150)
      check((await state(page)).pickers === 0, 'desktop: blank click still closes after an inside row click')
    } else {
      await clickBlank(page, 1200, 300)
      await page.wait(150)
    }

    // Target picker.
    await clickEl(page, '[data-picker-trigger="target"]')
    await page.wait(200)
    check((await state(page)).pickers === 1, 'desktop: target picker opens')
    await clickBlank(page, 1200, 300)
    await page.wait(150)
    check((await state(page)).pickers === 0, 'desktop: target picker closes on blank click')
    await clickEl(page, '[data-picker-trigger="target"]')
    await page.wait(200)
    await clickEl(page, '[data-picker-trigger="target"]')
    await page.wait(150)
    check((await state(page)).pickers === 0, 'desktop: target trigger toggles its picker closed')

    // Mode picker (activated without pointer hover — the arrow also opens on
    // hover, covered by composer-controls).
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(200)
    check((await state(page)).pickers === 1, 'desktop: mode picker opens')
    await clickBlank(page, 1200, 300)
    await page.wait(150)
    check((await state(page)).pickers === 0, 'desktop: mode picker closes on blank click')
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(200)
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(150)
    check((await state(page)).pickers === 0, 'desktop: mode trigger toggles its picker closed')

    // Switching triggers replaces the open picker.
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(200)
    await clickEl(page, '[data-picker-trigger="mention"]')
    await page.wait(200)
    check((await state(page)).pickers === 1, 'desktop: mode -> mention leaves one picker open')
    await activate(page, '[data-picker-trigger="mode"]')
    await page.wait(200)
    check((await state(page)).pickers === 1, 'desktop: mention -> mode leaves one picker open')
    await clickBlank(page, 1200, 300)
    await page.wait(150)
    check((await state(page)).pickers === 0, 'desktop: blank click closes the switched picker')
  } finally {
    await page.close()
  }
}

export default async function run(ctx) {
  await testMobile(ctx)
  await testDesktop(ctx)
}
