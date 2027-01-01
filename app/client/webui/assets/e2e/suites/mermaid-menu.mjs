// A Mermaid diagram's 导出 / 复制 control: hovering the whole button opens the
// export menu on desktop (moving into the menu keeps it open, moving away
// closes it); on a touch screen tapping the button opens it and tapping the
// backdrop closes it. Skips when the conversation has no Mermaid diagram.
import { Skip, openBrowserPage, openTalk, mouseMove, clickAt, talkSnap, storageKey } from '../lib/harness.mjs'

export const meta = { name: 'mermaid-menu', description: 'mermaid export/copy menu hover (desktop) and tap/backdrop (mobile)' }

const MENU = `(() => { const m = document.querySelector('[data-popup-menu]'); if (!m) return null; const r = m.getBoundingClientRect(); return { items: [...m.querySelectorAll('[data-popup-idx]')].map(e => e.textContent.trim()), left: r.left, right: r.right, top: r.top, bottom: r.bottom } })()`

async function centerDiagram(page) {
  // A pending history anchor, a diagram still rendering, or the mobile top bar
  // / sticky reply header can leave the button outside the viewport or covered
  // right after scrollIntoView. Retry until the button is actually the hit
  // target at its own centre (not just "roughly in the viewport").
  for (let k = 0; k < 10; k++) {
    const state = await page.js(`(() => {
      const el = [...document.querySelectorAll('[data-mermaid-export]')].pop()
      if (!el) return null
      const r = el.getBoundingClientRect()
      const x = r.left + r.width / 2, y = r.top + r.height / 2
      const inside = r.top >= 8 && r.bottom <= innerHeight - 8 && r.left >= 0 && r.right <= innerWidth
      const hit = inside ? document.elementFromPoint(x, y) : null
      const ok = !!hit && (hit === el || el.contains(hit) || hit.closest('[data-mermaid-export]') === el)
      if (!ok) { el.scrollIntoView({ block: 'center' }); return { ok: false, top: Math.round(r.top), bottom: Math.round(r.bottom) } }
      return { ok: true, top: Math.round(r.top), bottom: Math.round(r.bottom) }
    })()`)
    await page.wait(300)
    if (state && state.ok) return true
  }
  return false
}

async function requireDiagram(page) {
  // The diagram may be older than the initially loaded window: page backwards
  // with the top-of-list wheel (one page per gesture) until one shows up.
  for (let i = 0; i < 6; i++) {
    if (await page.js(`!![...document.querySelectorAll('[data-mermaid-export]')].length`)) {
      await centerDiagram(page)
      return
    }
    const before = await talkSnap(page)
    if (!before || before.blocks === 0) break
    const pt = await page.js(`(() => { const el = document.querySelector('.talk-scroll'); const r = el.getBoundingClientRect(); return { x: r.left + 12, y: r.top + 200 } })()`)
    await page.js(`(() => { const sc = document.querySelector('.talk-scroll'); sc.scrollTop = 0; sc.dispatchEvent(new Event('scroll', { bubbles: true })) })()`)
    await mouseMove(page, pt.x, pt.y)
    await page.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: pt.x, y: pt.y, deltaX: 0, deltaY: -120 })
    // Wait for the older page to merge (or give up quickly when the store is
    // exhausted / nothing changed).
    const end = Date.now() + 1800
    let grew = false
    while (Date.now() < end) {
      await page.wait(150)
      const now = await talkSnap(page)
      if (now && (now.blocks > before.blocks || now.sh !== before.sh)) { grew = true; break }
    }
    if (!grew) break
    await page.wait(350)
  }
  if (!(await page.js(`!![...document.querySelectorAll('[data-mermaid-export]')].length`))) {
    throw new Skip('conversation has no Mermaid diagram within the loaded history window')
  }
  await centerDiagram(page)
}

async function testDesktop({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'multi' } })
    await requireDiagram(page)
    const btn = await page.js(`(() => { const el = [...document.querySelectorAll('[data-mermaid-export]')].pop(); const r = el.getBoundingClientRect(); return { x: r.left + 8, y: r.top + r.height / 2, text: el.textContent } })()`)
    log('desktop button:', JSON.stringify({ x: Math.round(btn.x), y: Math.round(btn.y), text: btn.text.trim() }))
    await mouseMove(page, btn.x, btn.y)
    await page.wait(250)
    const m = await page.js(MENU)
    check(!!m, 'hovering the diagram export/copy button opens the menu')
    if (!m) return
    check(m.items.length >= 1, 'menu lists export actions', m.items)
    await mouseMove(page, (m.left + m.right) / 2, (m.top + m.bottom) / 2)
    await page.wait(300)
    check(!!(await page.js(MENU)), 'moving the pointer into the menu keeps it open')
    await mouseMove(page, 1200, 300)
    await page.wait(350)
    check(!(await page.js(MENU)), 'moving the pointer away closes the menu')
    await testFullscreen(page, check, log)
  } finally {
    await page.close()
  }
}

async function openFullscreen(page) {
  const opened = await page.js(`(() => {
    const el = [...document.querySelectorAll('[data-mermaid-export]')].pop()
    if (!el) return false
    const wrap = el.closest('div[data-block]')
    const btn = wrap && [...wrap.querySelectorAll('button')].find(b => b.title === '全屏')
    if (!btn) return false
    btn.click()
    return true
  })()`)
  if (!opened) return false
  await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode] [data-mermaid-fullscreen-controls]')`, 5000)
  await page.wait(350)
  return true
}

const CONTROL_STATE = `(() => {
  const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
  if (!d) return null
  const wrap = d.querySelector('[data-mermaid-fullscreen-controls]')
  const pct = d.querySelector('[data-mermaid-zoom-percent]')
  if (!wrap || !pct) return null
  const close = [...d.querySelectorAll('span')].find(e => (e.getAttribute('title') || '').includes('退出全屏'))
  if (!close) return null
  const box = (e) => { const r = e.getBoundingClientRect(); return { l: Math.round(r.left), t: Math.round(r.top), r: Math.round(r.right), b: Math.round(r.bottom) } }
  const zoomOut = [...wrap.querySelectorAll('button')].find(b => b.title === '缩小')
  const zoomIn = [...wrap.querySelectorAll('button')].find(b => b.title === '放大')
  const cs = (e) => getComputedStyle(e)
  return {
    corner: wrap.getAttribute('data-mermaid-fullscreen-controls'),
    vw: innerWidth, vh: innerHeight,
    dialogBg: cs(d).backgroundColor,
    wrapBg: cs(wrap).backgroundColor,
    wrapPadding: cs(wrap).padding,
    pct: { box: box(pct), bg: cs(pct).backgroundColor },
    zoomOut: zoomOut ? box(zoomOut) : null,
    zoomIn: zoomIn ? box(zoomIn) : null,
    close: { box: box(close), bg: cs(close).backgroundColor, radius: cs(close).borderTopLeftRadius },
    buttons: [...wrap.querySelectorAll('button')].map(b => ({ title: b.title, text: (b.textContent || '').trim(), bg: cs(b).backgroundColor, radius: cs(b).borderTopLeftRadius })),
  }
})()`

const CORNERS = [
  { label: '左上角', key: 'top-left' },
  { label: '左下角', key: 'bottom-left' },
  { label: '右下角', key: 'bottom-right' },
  { label: '右上角', key: 'top-right' },
]
const CORNER_STATE = `(() => {
  const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
  if (!d) return null
  const wrap = d.querySelector('[data-mermaid-fullscreen-controls]')
  const close = [...d.querySelectorAll('span')].find(e => (e.getAttribute('title') || '').includes('退出全屏'))
  if (!wrap || !close) return null
  const box = (e) => { const r = e.getBoundingClientRect(); return { l: Math.round(r.left), t: Math.round(r.top), r: Math.round(r.right), b: Math.round(r.bottom) } }
  return { corner: wrap.getAttribute('data-mermaid-fullscreen-controls'), box: box(wrap), close: box(close), vw: innerWidth, vh: innerHeight }
})()`

function cornerMatches(st, key) {
  const atTop = key.startsWith('top')
  const atLeft = key.endsWith('left')
  const edgeV = atTop ? st.box.t : st.vh - st.box.b
  const edgeH = atLeft ? st.box.l : st.vw - st.box.r
  const expectedV = key === 'bottom-right' ? 62 : 18
  const expectedH = key === 'top-right' ? 60 : 24
  return Math.abs(edgeV - expectedV) <= 1 && Math.abs(edgeH - expectedH) <= 1
}

async function testFullscreen(page, check, log) {
  check(await openFullscreen(page), 'full-screen opens from the diagram toolbar')
  const radius = await page.js(`getComputedStyle(document.documentElement).getPropertyValue('--niq-control-radius').trim()`)
  const s = await page.js(CONTROL_STATE)
  check(!!s, 'full-screen Mermaid controls are present')
  if (!s) return
  // The export/copy button in the full-screen toolbar opens on hover too.
  const fsExport = await page.js(`(() => {
    const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
    const el = d && d.querySelector('[data-mermaid-export]')
    if (!el) return null
    const r = el.getBoundingClientRect()
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 }
  })()`)
  if (fsExport) {
    await mouseMove(page, fsExport.x, fsExport.y)
    await page.wait(250)
    const fsMenu = await page.js(MENU)
    check(!!fsMenu && fsMenu.items.length >= 1, 'hovering the full-screen export/copy button opens the menu')
    await mouseMove(page, 1200, 400)
    await page.wait(350)
    check(!(await page.js(MENU)), 'moving away from the full-screen export/copy button closes the menu')
  } else {
    check(false, 'full-screen export/copy button is present')
  }
  log('fullscreen controls:', JSON.stringify({ corner: s.corner, wrapBg: s.wrapBg, pctBg: s.pct.bg, close: s.close, radius }))
  const opaque = (c) => /^rgb\(/.test(c) || /^rgba\([^)]*,\s*1\)$/.test(c)
  check(s.wrapBg === 'rgba(0, 0, 0, 0)', 'full-screen control group has no overall background', s.wrapBg)
  check(s.wrapPadding === '0px', 'full-screen control group has no padding behind the controls', s.wrapPadding)
  check(s.pct.bg === s.dialogBg && opaque(s.pct.bg), 'percentage readout carries its own opaque background', { pct: s.pct.bg, canvas: s.dialogBg })
  check(!!s.zoomOut && !!s.zoomIn && s.zoomOut.r < s.pct.box.l && s.pct.box.r < s.zoomIn.l, 'minus, percentage and plus are separate controls (no shared band)', { out: s.zoomOut, pct: s.pct.box, in: s.zoomIn })
  check(s.buttons.length >= 5 && s.buttons.every(b => opaque(b.bg) && b.bg === s.dialogBg), 'every full-screen control button has its own opaque canvas background', s.buttons)
  check(s.buttons.every(b => b.radius === radius) && s.close.radius === radius && opaque(s.close.bg), 'full-screen controls and close button use the shared control radius and opaque fill', { radius, close: s.close })
  check(s.corner === 'top-right' && s.close.box.r === s.vw - 24 && s.close.box.t === 18, 'close button stays fixed in the top-right corner', s.close.box)
  const close0 = s.close.box

  const selectCorner = async (label) => {
    const trigger = await page.js(`(() => { const b = document.querySelector('[data-mermaid-fullscreen-controls] [data-mermaid-position]'); const r = b.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
    await clickAt(page, trigger.x, trigger.y)
    await page.wait(250)
    const menu = await page.js(`(() => {
      const m = document.querySelector('[data-popup-menu]')
      if (!m) return null
      const r = m.getBoundingClientRect()
      return {
        l: Math.round(r.left), t: Math.round(r.top), r: Math.round(r.right), b: Math.round(r.bottom),
        vw: innerWidth, vh: innerHeight,
        items: [...m.querySelectorAll('[data-popup-idx]')].map(e => e.textContent.trim()),
      }
    })()`)
    check(!!menu && menu.items.length === 4 && menu.items.some(t => t.includes(label)), `position menu offers four corners including ${label}`, menu)
    if (!menu) return false
    check(menu.l >= 0 && menu.t >= 0 && menu.r <= menu.vw && menu.b <= menu.vh, `position menu stays on-screen from the current corner (${label})`, menu)
    const hit = await page.js(`(() => { const m = document.querySelector('[data-popup-menu]'); const it = [...m.querySelectorAll('[data-popup-idx]')].find(e => e.textContent.includes(${JSON.stringify(label)})); if (!it) return false; it.click(); return true })()`)
    await page.wait(300)
    return hit
  }

  for (const c of CORNERS) {
    if (!(await selectCorner(c.label))) { check(false, `could select ${c.label}`); return }
    const st = await page.js(CORNER_STATE)
    check(!!st && st.corner === c.key, `choosing ${c.label} moves the control group to ${c.key}`, st && st.corner)
    check(!!st && cornerMatches(st, c.key), `controls sit in the ${c.key} corner`, st && st.box)
    check(!!st && st.close.l === close0.l && st.close.t === close0.t && st.close.r === close0.r && st.close.b === close0.b, `close button remains fixed top-right from ${c.key}`, st && st.close)
    const stored = await page.js(`localStorage.getItem(${JSON.stringify(storageKey('niq-mermaid-controls-corner'))})`)
    check(stored === c.key, `chosen corner ${c.key} is persisted`, stored)
    if (c.key === 'bottom-left') {
      // Close/reopen to confirm the corner survives a fresh full-screen mount.
      await clickAt(page, (st.close.l + st.close.r) / 2, (st.close.t + st.close.b) / 2)
      await page.wait(400)
      check(!(await page.js(`!!document.querySelector('[role="dialog"][data-fullscreen-mode]')`)), 'close button leaves Mermaid full-screen')
      check(await openFullscreen(page), 'full-screen reopens from the diagram toolbar')
      const again = await page.js(CORNER_STATE)
      check(!!again && again.corner === 'bottom-left' && cornerMatches(again, 'bottom-left'), 'chosen corner persists when full-screen reopens', again)
    }
  }

  // macOS desktop shell: the native traffic lights overlay the window's
  // top-left, so a window-level top-left toolbar starts after them.
  if (await page.js(`/Mac/i.test(navigator.platform)`)) {
    await page.js(`window.__TAURI_INTERNALS__ = { invoke: async () => null }`)
    const selected = await selectCorner('左上角')
    const desktop = await page.js(CORNER_STATE)
    log('desktop window top-left controls:', JSON.stringify(desktop && desktop.box))
    check(selected && !!desktop && desktop.corner === 'top-left' && desktop.box.l === 90 && desktop.box.t === 18,
      'desktop app window-level top-left controls clear the native traffic lights', desktop && desktop.box)
    await page.js(`delete window.__TAURI_INTERNALS__`)
  }
}

async function testMobile({ check, log }) {
  const page = await openBrowserPage({ width: 390, height: 844 })
  try {
    await page.send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 2, mobile: true })
    await page.send('Emulation.setTouchEmulationEnabled', { enabled: true })
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'multi' } })
    await requireDiagram(page)
    const pos = await page.js(`(() => {
      const el = [...document.querySelectorAll('[data-mermaid-export]')].pop()
      const r = el.getBoundingClientRect()
      const x = r.left + r.width / 2, y = r.top + r.height / 2
      return { x, y, hit: !!document.elementFromPoint(x, y)?.closest('[data-mermaid-export]') }
    })()`)
    log('mobile button:', JSON.stringify({ x: Math.round(pos.x), y: Math.round(pos.y), hit: pos.hit }))
    check(pos.hit, 'diagram export button is hit-testable on mobile')
    const open = () => page.js(`[...document.querySelectorAll('[data-mermaid-export]')].some(e => e.getAttribute('aria-expanded') === 'true')`)
    const tap = async (x, y) => {
      await page.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] })
      await page.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      await page.wait(350)
    }
    await tap(pos.x, pos.y)
    check(await open(), 'tapping the export button opens the menu')
    await tap(20, 120)
    check(!(await open()), 'tapping the backdrop closes the menu')
    await tap(pos.x, pos.y)
    check(await open(), 'tapping the export button again reopens the menu')
  } finally {
    await page.close()
  }
}

export default async function run(ctx) {
  await testDesktop(ctx)
  await testMobile(ctx)
}
