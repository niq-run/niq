// Full-screen reader's quick-send popover: opens from its trigger, stays open
// for inside clicks, dismisses on a blank click outside, and toggles closed
// from the trigger again.
import { openBrowserPage, openTalk, clickAt } from '../lib/harness.mjs'

export const meta = { name: 'quick-send', description: 'fullscreen quick-send popover outside-click dismissal and trigger toggle' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { clear: true })
    await page.waitFor(`document.querySelectorAll('[data-response-card]').length > 0`, 12000)
    await page.js(`(() => {
      const card = [...document.querySelectorAll('[data-response-card]')].pop()
      const sc = document.querySelector('.talk-scroll')
      const absTop = card.getBoundingClientRect().top - sc.getBoundingClientRect().top + sc.scrollTop
      sc.scrollTop = Math.max(0, absTop - 60)
    })()`)
    await page.wait(200)
    const f = await page.js(`(() => {
      const card = [...document.querySelectorAll('[data-response-card]')].pop()
      const b = [...card.querySelectorAll('[data-response-fullscreen-trigger] button, [data-response-actions] [role="button"]')].find(x => x.textContent.trim() === '全屏查看')
      const r = b.getBoundingClientRect()
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 }
    })()`)
    await clickAt(page, f.x, f.y)
    await page.wait(600)
    check(await page.js(`!!document.querySelector('[role="dialog"]')`), 'full-screen reader opened from the response actions')

    const trigger = await page.js(`(() => { const b = [...document.querySelectorAll('[role="dialog"] [role="button"]')].find(x => x.textContent.trim() === '发消息'); if (!b) return null; const r = b.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
    log('trigger:', JSON.stringify(trigger))
    check(!!trigger, 'quick-send trigger present in the full-screen reader')
    if (!trigger) return

    const openState = () => page.js(`(() => ({ textarea: !!document.querySelector('[role="dialog"] textarea'), hint: !!document.querySelector('[role="dialog"] textarea')?.closest('div')?.textContent.includes('Esc 关闭') }))()`)
    await clickAt(page, trigger.x, trigger.y)
    await page.wait(200)
    check((await openState()).textarea, 'clicking the trigger opens the quick-send popover')

    const ta = await page.js(`(() => { const r = document.querySelector('[role="dialog"] textarea').getBoundingClientRect(); return { x: r.left + 30, y: r.top + 20 } })()`)
    await clickAt(page, ta.x, ta.y)
    await page.wait(150)
    check((await openState()).textarea, 'clicking inside the popover keeps it open')

    await clickAt(page, 100, 500)
    await page.wait(200)
    check(!(await openState()).textarea, 'clicking a blank area outside dismisses the popover')

    await clickAt(page, trigger.x, trigger.y)
    await page.wait(150)
    check((await openState()).textarea, 'trigger reopens the popover')
    await clickAt(page, trigger.x, trigger.y)
    await page.wait(150)
    check(!(await openState()).textarea, 'trigger toggles the popover closed')
  } finally {
    await page.close()
  }
}
