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

    // ── Mode dropdown: hover opens it above the arrow. Resting chevron points
    // up (toward where the list opens) and flips down while expanded via an
    // opacity cross-fade — no rotation animation. ──
    const chevron = () => page.js(`(() => {
      const b = document.querySelector('[data-picker-trigger="mode"]')
      const up = b.querySelector('[data-mode-chevron="up"]')
      const down = b.querySelector('[data-mode-chevron="down"]')
      const cu = getComputedStyle(up), cd = getComputedStyle(down)
      return {
        expanded: b.getAttribute('aria-expanded'),
        up: Number(cu.opacity), down: Number(cd.opacity),
        rotated: cu.transform !== 'none' || cd.transform !== 'none',
        transitions: cu.transitionProperty + '|' + cd.transitionProperty,
      }
    })()`)
    const arrow = await page.js(`(() => { const b = document.querySelector('[data-picker-trigger="mode"]'); const r = b.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
    const c0 = await chevron()
    check(c0.expanded === 'false' && c0.up >= 0.99 && c0.down <= 0.01, 'mode dropdown starts closed with the chevron pointing up (the list opens upward)', c0)
    check(!c0.rotated && !c0.transitions.includes('transform'), 'the chevron is never rotated (cross-fade only)', c0)

    await mouseMove(page, arrow.x, arrow.y)
    await page.wait(350)
    const hover = await page.js(`(() => {
      const b = document.querySelector('[data-picker-trigger="mode"]')
      const p = document.querySelector('.picker-dropdown')
      const br = b.getBoundingClientRect()
      const pr = p ? p.getBoundingClientRect() : null
      return {
        dropdown: !!p,
        above: !!pr && pr.bottom <= br.top + 1,
        rect: pr ? { x: pr.left + pr.width / 2, y: pr.top + pr.height / 2 } : null,
      }
    })()`)
    const c1 = await chevron()
    log('hover mode arrow:', JSON.stringify({ hover, chevron: c1 }))
    check(hover.dropdown && c1.expanded === 'true', 'hovering the mode arrow expands the mode dropdown', { hover, c1 })
    check(c1.up <= 0.01 && c1.down >= 0.99, 'the expanded chevron is flipped to point down', c1)
    check(!c1.rotated && !c1.transitions.includes('transform') && c1.transitions.includes('opacity'), 'the flip is an opacity cross-fade, not a rotation animation', c1)
    check(hover.above, 'the mode dropdown opens upward above the control', hover.above)

    await mouseMove(page, hover.rect.x, hover.rect.y)
    await page.wait(300)
    check(!!(await page.js(`!!document.querySelector('.picker-dropdown')`)), 'moving the pointer into the mode dropdown keeps it open')

    await mouseMove(page, 600, 300)
    await page.wait(450)
    const left = await page.js(`(() => ({ expanded: document.querySelector('[data-picker-trigger="mode"]').getAttribute('aria-expanded'), dropdown: !!document.querySelector('.picker-dropdown') }))()`)
    const c2 = await chevron()
    check(left.expanded === 'false' && !left.dropdown && c2.up >= 0.99 && c2.down <= 0.01, 'leaving the arrow and dropdown closes it and restores the upward chevron', { left, c2 })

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
