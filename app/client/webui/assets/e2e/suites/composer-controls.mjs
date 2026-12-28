// Composer (input box): every control inside it is square (no rounded
// corners) — target chip, mention button, stop, the split send + mode arrow,
// the expand chevron and any staged-attachment chips — unified with the
// conversation's sharp content controls. Popup panels keep their own radius.
import { openBrowserPage, openTalk, clickAt, pressEscape, mouseMove } from '../lib/harness.mjs'

export const meta = { name: 'composer-controls', description: 'composer controls are square; mode dropdown opens on arrow hover with an upward chevron' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { clear: true, extra: { 'niq-sidebar-worker-select-mode': 'multi' } })
    await page.waitFor(`!!document.querySelector('.cm-content')`, 12000)
    await page.wait(300)

    const collect = () => page.js(`(() => {
      const root = document.querySelector('[data-niq-sharp]:not([role])')
      if (!root) return { error: 'no composer root' }
      const row = [...root.querySelectorAll('button, [data-w], [data-picker-trigger]')].map(e => ({
        tag: e.tagName,
        ident: e.getAttribute('data-w') || e.getAttribute('data-picker-trigger') || (typeof e.className === 'string' ? e.className : '') || (e.getAttribute('title') || ''),
        cls: typeof e.className === 'string' ? e.className : '',
        radius: getComputedStyle(e).borderRadius,
        text: (e.textContent || '').trim().slice(0, 14),
      }))
      return { row }
    })()`)
    const info = await collect()
    log('composer controls:', JSON.stringify(info.row.map((r) => ({ id: r.ident, r: r.radius, text: r.text }))))
    check(!info.error, 'composer root found', info.error)
    if (info.error) return

    const byId = (id) => info.row.find((r) => r.ident === id)
    for (const id of ['chip', 'mention', 'stop', 'send']) {
      const c = byId(id)
      check(!!c && c.radius === '0px', `${id} control has square corners`, c)
    }
    check(info.row.filter((r) => r.tag === 'BUTTON').every((r) => r.radius === '0px'), 'every real button in the composer (stop, send, mode arrow, expand chevron) is square', info.row.filter((r) => r.tag === 'BUTTON'))
    const sendMain = info.row.find((r) => r.cls.includes('btn-send-split-main'))
    const sendArrow = info.row.find((r) => r.cls.includes('btn-send-split-arrow'))
    check(!!sendMain && sendMain.radius === '0px' && !!sendArrow && sendArrow.radius === '0px', 'both halves of the split send/mode control are square', { main: sendMain && sendMain.radius, arrow: sendArrow && sendArrow.radius })
    check(info.row.every((r) => r.radius === '0px'), 'no rounded control remains inside the input box', info.row.filter((r) => r.radius !== '0px'))

    // The target picker still opens from the square chip (and its panel is
    // portaled out of the sharp scope, keeping its own popup surface).
    const chip = await page.js(`(() => { const el = document.querySelector('[data-picker-trigger="target"]'); const r = el.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
    await clickAt(page, chip.x, chip.y)
    await page.wait(250)
    const picker = await page.js(`(() => {
      const p = document.querySelector('.picker-dropdown')
      if (!p) return { open: false }
      return { open: true, radius: parseFloat(getComputedStyle(p).borderTopLeftRadius) }
    })()`)
    check(picker.open, 'target picker still opens from the chip')
    check(picker.open && picker.radius > 0, 'dropdown panel keeps its own rounded popup surface (containers keep their radius)', picker)
    await pressEscape(page)
    await page.wait(200)
    check(!(await page.js(`!!document.querySelector('.picker-dropdown')`)), 'Escape closes the target picker')

    // ── Mode dropdown: hover opens it above the arrow, and the chevron points
    // up while expanded (back down when closed). ──
    const arrow = await page.js(`(() => {
      const b = document.querySelector('[data-picker-trigger="mode"]')
      const r = b.getBoundingClientRect()
      return { x: r.left + r.width / 2, y: r.top + r.height / 2, expanded: b.getAttribute('aria-expanded'), transform: getComputedStyle(b.querySelector('svg')).transform }
    })()`)
    check(arrow.expanded === 'false' && arrow.transform === 'none', 'mode dropdown starts closed with the chevron pointing down', arrow)
    await mouseMove(page, arrow.x, arrow.y)
    await page.wait(350)
    const hover = await page.js(`(() => {
      const b = document.querySelector('[data-picker-trigger="mode"]')
      const p = document.querySelector('.picker-dropdown')
      const br = b.getBoundingClientRect()
      const pr = p ? p.getBoundingClientRect() : null
      return {
        expanded: b.getAttribute('aria-expanded'), dropdown: !!p,
        transform: getComputedStyle(b.querySelector('svg')).transform,
        above: !!pr && pr.bottom <= br.top + 1,
        rect: pr ? { x: pr.left + pr.width / 2, y: pr.top + pr.height / 2 } : null,
      }
    })()`)
    log('hover mode arrow:', JSON.stringify(hover))
    check(hover.expanded === 'true' && hover.dropdown, 'hovering the mode arrow expands the mode dropdown', hover)
    check(hover.transform !== 'none', 'the chevron rotates to point up while the dropdown is expanded', hover.transform)
    check(hover.above, 'the mode dropdown opens upward above the control (matching the up chevron)', hover.above)

    await mouseMove(page, hover.rect.x, hover.rect.y)
    await page.wait(300)
    check(!!(await page.js(`!!document.querySelector('.picker-dropdown')`)), 'moving the pointer into the mode dropdown keeps it open')

    await mouseMove(page, 600, 300)
    await page.wait(450)
    const left = await page.js(`(() => {
      const b = document.querySelector('[data-picker-trigger="mode"]')
      return { expanded: b.getAttribute('aria-expanded'), dropdown: !!document.querySelector('.picker-dropdown'), transform: getComputedStyle(b.querySelector('svg')).transform }
    })()`)
    check(left.expanded === 'false' && !left.dropdown && left.transform === 'none', 'leaving the arrow and dropdown closes it and restores the down chevron', left)

    // Hover reopens; a click on the arrow while open still toggles it closed.
    await mouseMove(page, arrow.x, arrow.y)
    await page.wait(300)
    check(!!(await page.js(`!!document.querySelector('.picker-dropdown')`)), 'hovering the arrow again reopens the mode dropdown')
    await clickAt(page, arrow.x, arrow.y)
    await page.wait(300)
    check(!(await page.js(`!!document.querySelector('.picker-dropdown')`)), 'clicking the arrow while it is open closes the mode dropdown')
  } finally {
    await page.close()
  }
}
