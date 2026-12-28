// Talk view: a reader scrolled up must stay put while a reply streams, the
// jump-to-bottom button appears, and clicking it re-pins the tail for the
// rest of the stream.
import {
  WORKER, openBrowserPage, installSseInjection, openTalk, eventFactory, talkGap, talkSnap,
} from '../lib/harness.mjs'

export const meta = { name: 'talk-scroll', description: 'streaming while scrolled up keeps the viewport; jump-to-bottom re-pins' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installSseInjection(page)
    await openTalk(page, { settings: { streamingMode: true } })
    const snap = () => talkSnap(page)
    const initial = await snap()
    check(initial.top >= initial.max - 2 && !initial.jumpBtn, 'initial mount lands at the bottom without a jump button', { top: initial.top, max: initial.max })

    const mk = eventFactory()
    const send = (id, type, extra = {}, worker = WORKER) => page.js(`window.__injectEvt(${JSON.stringify(mk(id, type, worker, extra))})`)
    const words = ['回归', '测试', '滚动', '保持', '位置', '不', '跳动', '流式']
    const push = async (i) => {
      let chunk = ''
      for (let k = 0; k < 60; k++) chunk += words[(i * 3 + k) % words.length]
      await send('reg-d' + i, 'reason.thinking_delta', { payload: { delta: chunk + '\n\n' } })
    }

    await send('reg-rs', 'reason.start', { payload: {} })
    for (let i = 0; i < 5; i++) {
      await push(i)
      await page.wait(140)
    }
    await page.wait(400)
    const pinned = await snap()
    check(pinned.top >= pinned.max - 2 && !pinned.jumpBtn, 'streaming at the bottom stays pinned', { top: pinned.top, max: pinned.max, gap: await talkGap(page) })

    // Scroll up 300px mid-stream: follow switches off and the viewport holds.
    await page.js(`(() => {
      const sc = document.querySelector('.talk-scroll')
      sc.scrollTop = sc.scrollHeight - sc.clientHeight - 300
      sc.dispatchEvent(new Event('scroll', { bubbles: true }))
    })()`)
    await page.wait(120)
    const before = await snap()
    const gapBefore = await talkGap(page)
    check(Math.abs(gapBefore - 300) <= 3 && before.jumpBtn, 'scrolled-up state shows the jump-to-bottom button', { gap: gapBefore, jumpBtn: before.jumpBtn })

    const tops = [before.top]
    for (let i = 5; i < 14; i++) {
      await push(i)
      await page.wait(140)
      tops.push((await snap()).top)
    }
    await page.wait(200)
    const after = await snap()
    const drift = Math.max(...tops.map((t) => Math.abs(t - before.top)))
    log('scrolled-up:', JSON.stringify({ before: before.top, after: after.top, drift, gapBefore, gapAfter: await talkGap(page) }))
    check(drift <= 2 && Math.abs(after.top - before.top) <= 2, 'streaming deltas do not move a scrolled-up viewport', { drift, before: before.top, after: after.top })
    check(after.jumpBtn, 'jump-to-bottom button stays visible while away from the tail')
    check(!(await page.js(`!!document.querySelector('.scroll-bottom-unread')`)), 'live streaming growth alone does not raise the unread dot')

    // Jump back to the bottom: re-pins at gap 0 and follows the rest.
    await page.js(`document.querySelector('.scroll-bottom-primary')?.click()`)
    await page.wait(900)
    const jumped = await snap()
    const gapJumped = await talkGap(page)
    check(gapJumped <= 2 && !jumped.jumpBtn, 'jump-to-bottom button re-pins to the tail', { gap: gapJumped, jumpBtn: jumped.jumpBtn })
    for (let i = 14; i < 20; i++) {
      await push(i)
      await page.wait(140)
    }
    await page.wait(700)
    const gapPinned = await talkGap(page)
    check(gapPinned <= 1, 'subsequent streaming stays pinned after jumping back', { gap: gapPinned })
  } finally {
    await page.close()
  }
}
