// A Mermaid diagram's 导出 / 复制 control: hovering the whole button opens the
// export menu on desktop (moving into the menu keeps it open, moving away
// closes it); on a touch screen tapping the button opens it and tapping the
// backdrop closes it. Skips when the conversation has no Mermaid diagram.
import { Skip, openBrowserPage, openTalk, mouseMove } from '../lib/harness.mjs'

export const meta = { name: 'mermaid-menu', description: 'mermaid export/copy menu hover (desktop) and tap/backdrop (mobile)' }

const MENU = `(() => { const m = document.querySelector('[data-popup-menu]'); if (!m) return null; const r = m.getBoundingClientRect(); return { items: [...m.querySelectorAll('[data-popup-idx]')].map(e => e.textContent.trim()), left: r.left, right: r.right, top: r.top, bottom: r.bottom } })()`

async function requireDiagram(page) {
  const found = await page.js(`!![...document.querySelectorAll('[data-mermaid-export]')].length`)
  if (!found) throw new Skip('conversation has no Mermaid diagram to export')
  await page.js(`(() => { const el = [...document.querySelectorAll('[data-mermaid-export]')].pop(); el.scrollIntoView({ block: 'center' }) })()`)
  await page.wait(400)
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
  } finally {
    await page.close()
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
