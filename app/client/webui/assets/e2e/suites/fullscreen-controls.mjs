// Full-screen reader top-right controls: the font-size button sits over the
// scrolling reply, so it carries the same opaque, bordered chrome as the close
// button beside it and stays legible/clickable wherever content passes under
// it. Also covers the size popover (presets, percentage, Escape).
import {
  BASE, WORKER, openBrowserPage, prepareApp, clickAt, pressEscape, storageKey,
} from '../lib/harness.mjs'

export const meta = { name: 'fullscreen-controls', description: 'fullscreen reader font-size button has opaque chrome, stays clickable over content, size popover works' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 600 })
  try {
    await prepareApp(page, { clear: true })
    await page.js(`localStorage.setItem(${JSON.stringify(storageKey('niq.fullscreen-profile.wide'))}, JSON.stringify({ fontScale: 1, width: 100 }))`)
    await page.navigate(BASE + '/?talk=' + encodeURIComponent(WORKER))
    await page.waitFor(`!!document.querySelector('[data-response-card]')`, 20000)
    await page.wait(800)

    // The sticky reply header stays clean: no arrow glyph after "回到顶部" and
    // no standalone vertical divider between copy and the fullscreen trigger.
    const stickyChrome = await page.js(`(() => {
      const sticky = document.querySelector('[data-response-sticky]')
      const top = sticky?.querySelector('[role="button"]')
      const actions = sticky?.querySelector('[data-response-actions]')
      const children = actions ? [...actions.children] : []
      return {
        topText: top?.textContent.trim() || '',
        topHasArrow: !!top?.querySelector('span[aria-hidden="true"]') || !!top?.querySelector('svg') || (top?.textContent || '').includes('↑'),
        actionChildCount: children.length,
        lastIsTrigger: !!children[children.length - 1]?.hasAttribute('data-response-fullscreen-trigger'),
      }
    })()`)
    check(stickyChrome.topText.endsWith('回到顶部') && !stickyChrome.topHasArrow, 'back-to-top control has no arrow icon', stickyChrome)
    check(stickyChrome.actionChildCount === 2 && stickyChrome.lastIsTrigger, 'copy action and fullscreen dropdown have no standalone vertical divider between them', stickyChrome)

    // Copy keeps the shared control radius; fullscreen stays a plain text
    // action with a trailing chevron instead of a bordered button.
    const radius = await page.js(`getComputedStyle(document.documentElement).getPropertyValue('--niq-control-radius').trim()`)
    const actions = await page.js(`(() => {
      const copy = document.querySelector('[data-response-actions] [role="button"]')
      const full = [...document.querySelectorAll('[data-response-fullscreen-trigger] button')].find(b => b.textContent.trim() === '全屏查看')
      const arrow = full?.parentElement?.querySelector('[data-response-fullscreen-menu]')
      const wrap = full?.parentElement?.parentElement
      const st = (e) => e ? { borderWidth: getComputedStyle(e).borderTopWidth, bg: getComputedStyle(e).backgroundColor } : null
      return {
        copy: copy ? { radius: getComputedStyle(copy).borderRadius } : null,
        full: full ? { radius: getComputedStyle(full).borderRadius, ...st(full), wrapBorder: wrap ? getComputedStyle(wrap).borderTopWidth : null, hasArrow: !!arrow?.querySelector('svg') } : null,
      }
    })()`)
    check(/^\d+(\.\d+)?px$/.test(radius) && parseFloat(radius) > 0, 'global control radius variable is defined', radius)
    check(actions.copy?.radius === radius, 'reply copy action uses the global control radius', actions.copy)
    check(actions.full?.hasArrow && parseFloat(actions.full.borderWidth) === 0 && parseFloat(actions.full.wrapBorder) === 0 && actions.full.bg === 'rgba(0, 0, 0, 0)', 'reply fullscreen action is a text control with a chevron, not a bordered button', actions.full)

    // Open full screen on the tallest answer (so the reader scrolls).
    const opened = await page.js(`(() => {
      const cards = [...document.querySelectorAll('[data-response-card]')]
      let best = null
      for (const c of cards) {
        const b = [...c.querySelectorAll('[data-response-fullscreen-trigger] button')].find(x => x.textContent.trim() === '全屏查看')
        if (!b) continue
        const h = c.getBoundingClientRect().height
        if (!best || h > best.h) best = { h, b }
      }
      if (!best) return false
      best.b.click()
      return true
    })()`)
    check(opened, 'a response with reading actions was found and opened')
    await page.waitFor(`!!document.querySelector('[role="dialog"][data-fullscreen-mode]')`, 5000)
    await page.wait(900)

    // Scroll the reply so its text sits underneath the top-right controls.
    const scrolled = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
      const sc = [...d.querySelectorAll('div')].find(el => getComputedStyle(el).overflowY === 'auto')
      if (!sc || sc.scrollHeight <= sc.clientHeight + 40) return { ok: false, sh: sc?.scrollHeight, ch: sc?.clientHeight }
      sc.scrollTop = 64
      sc.dispatchEvent(new Event('scroll'))
      return { ok: true, top: Math.round(sc.scrollTop), sh: sc.scrollHeight, ch: sc.clientHeight }
    })()`)
    check(scrolled.ok && scrolled.top === 64, 'reader content is scrolled under the top-right controls', scrolled)
    await page.wait(250)

    const ctl = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
      const fontBtn = [...d.querySelectorAll('span')].find(e => (e.textContent || '').startsWith('字体大小'))
      const closeBtn = [...d.querySelectorAll('span')].find(e => (e.getAttribute('title') || '').includes('退出全屏'))
      if (!fontBtn || !closeBtn) return { error: 'controls missing' }
      const fcs = getComputedStyle(fontBtn), ccs = getComputedStyle(closeBtn)
      const fr = fontBtn.getBoundingClientRect(), cr = closeBtn.getBoundingClientRect()
      const hit = document.elementFromPoint(fr.left + fr.width / 2, fr.top + fr.height / 2)
      return {
        fontText: fontBtn.textContent.trim(),
        fontBg: fcs.backgroundColor, fontBorder: fcs.borderTopWidth + ' ' + fcs.borderTopStyle + ' ' + fcs.borderTopColor,
        fontRadius: fcs.borderTopLeftRadius, fontColor: fcs.color,
        closeBg: ccs.backgroundColor, closeBorder: ccs.borderTopWidth, closeRadius: ccs.borderTopLeftRadius,
        fontH: Math.round(fr.height), closeH: Math.round(cr.height),
        rect: { x: fr.left + fr.width / 2, y: fr.top + fr.height / 2, top: Math.round(fr.top), bottom: Math.round(fr.bottom) },
        hitIsButton: hit === fontBtn || fontBtn.contains(hit),
        fontSize: getComputedStyle(d.querySelector('.md-fullscreen')).fontSize,
      }
    })()`)
    log('controls:', JSON.stringify(ctl))
    check(!ctl.error, 'font-size and close controls are present', ctl.error)
    if (ctl.error) return

    const opaque = (c) => /^rgb\(/.test(c) || /^rgba\([^)]*,\s*1\)$/.test(c)
    check(opaque(ctl.fontBg), 'font-size button has an opaque background colour (not transparent text over content)', ctl.fontBg)
    check(ctl.fontBg === ctl.closeBg, 'font-size button uses the same surface colour as the close button', { font: ctl.fontBg, close: ctl.closeBg })
    check(ctl.fontBorder.startsWith('1px solid') && ctl.closeBorder === '1px', 'font-size button has the same 1px border as the close button', { font: ctl.fontBorder, close: ctl.closeBorder })
    check(ctl.fontRadius === radius && ctl.closeRadius === radius && Math.abs(ctl.fontH - ctl.closeH) <= 1, 'font-size button matches the close button height and shared control radius', { fontH: ctl.fontH, closeH: ctl.closeH, radius: ctl.fontRadius, closeRadius: ctl.closeRadius, expected: radius })
    check(/^rgb\(/.test(ctl.fontColor) && ctl.fontColor !== ctl.fontBg, 'label colour contrasts with the button surface', { color: ctl.fontColor, bg: ctl.fontBg })
    check(ctl.hitIsButton, 'the font-size button is the top hit target over scrolled content')

    // Open the size popover with a real click on the button.
    await clickAt(page, ctl.rect.x, ctl.rect.y)
    await page.wait(300)
    const pop = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
      const range = d.querySelector('input[type="range"]')
      const lists = [...d.querySelectorAll('[role="tablist"]')]
      const fontList = lists.find(e => e.getAttribute('aria-label') === '字体大小')
      const tabs = fontList ? [...fontList.querySelectorAll('[role="tab"]')].map(e => e.textContent.trim()) : []
      return { range: !!range, tabs, lists: lists.map(e => e.getAttribute('aria-label')) }
    })()`)
    log('popover:', JSON.stringify(pop))
    check(pop.range && pop.tabs.length === 4 && pop.tabs.includes('大'), 'clicking the button opens the size popover with presets and slider', pop)

    // Pick the "大" preset: trigger percentage and reading text size update.
    await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
      const tab = [...d.querySelectorAll('[role="tab"]')].find(e => e.textContent.trim() === '大')
      tab?.click()
    })()`)
    await page.wait(250)
    const after = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
      const fontBtn = [...d.querySelectorAll('span')].find(e => (e.textContent || '').startsWith('字体大小'))
      return { text: fontBtn ? fontBtn.textContent.trim() : null, fontSize: getComputedStyle(d.querySelector('.md-fullscreen')).fontSize }
    })()`)
    log('after preset:', JSON.stringify(after))
    check(!!after.text && after.text.includes('125%'), 'choosing the large preset updates the percentage readout (125%)', after.text)
    check(parseFloat(after.fontSize) > parseFloat(ctl.fontSize), 'choosing a larger preset grows the reading text', { before: ctl.fontSize, after: after.fontSize })

    // Escape closes the popover first, leaving the reader open.
    await pressEscape(page)
    await page.wait(250)
    const closedPop = await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
      return { open: !!d, range: !!d?.querySelector('input[type="range"]') }
    })()`)
    check(closedPop.open && !closedPop.range, 'Escape closes the size popover but keeps the reader open', closedPop)

    // The close button in the same corner still exits full screen.
    await page.js(`(() => {
      const d = document.querySelector('[role="dialog"][data-fullscreen-mode]')
      const b = [...d.querySelectorAll('span')].find(e => (e.getAttribute('title') || '').includes('退出全屏'))
      b?.click()
    })()`)
    await page.wait(350)
    check(!(await page.js(`!!document.querySelector('[role="dialog"][data-fullscreen-mode]')`)), 'the close button leaves full screen')
  } finally {
    await page.close()
  }
}
