// Talk view: a live reply streaming while the reader is scrolled up. Deltas
// grow the live block without yanking the viewport, the live row hands off to
// the committed response when the terminal event lands, the unread dot appears
// on the jump-to-bottom button, and jumping back re-pins the following stream.
import {
  WORKER, openBrowserPage, installSseInjection, openTalk, eventFactory, talkGap,
} from '../lib/harness.mjs'

export const meta = { name: 'stream-follow', description: 'live delta streaming while scrolled up, unread cue, final handoff, jump re-pin' }

const TRACE = 'trace-follow'
const TRACE2 = 'trace-follow2'

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installSseInjection(page)
    await openTalk(page, { settings: { streamingMode: true } })

    const mk = eventFactory()
    const send = (id, type, extra = {}) => page.js(`window.__injectEvt(${JSON.stringify(mk(id, type, WORKER, extra))})`)
    const words = ['流式', '回归', '滚动', '保持', '不', '跳动', '未读', '提示', '稳定']
    let streamed = ''
    const pushText = async (trace, i, count = 55) => {
      let chunk = ''
      for (let k = 0; k < count; k++) chunk += words[(i * 3 + k) % words.length]
      streamed += chunk + '\n\n'
      await send('fl-d' + trace + '-' + i, 'reason.text_delta', { trace_id: trace, payload: { delta: chunk + '\n\n' } })
    }
    const snap = () => page.js(`(() => {
      const sc = document.querySelector('.talk-scroll')
      const btn = document.querySelector('.scroll-bottom-primary')
      const unread = document.querySelector('.scroll-bottom-unread')
      return {
        top: Math.round(sc.scrollTop),
        gap: +(sc.scrollHeight - sc.scrollTop - sc.clientHeight).toFixed(1),
        jumpBtn: !!btn,
        unreadDot: !!unread,
        btnTitle: btn ? btn.getAttribute('title') : null,
        liveTextLen: [...document.querySelectorAll('.stream-text-content')].reduce((s, el) => s + (el.innerText || '').length, 0),
      }
    })()`)

    // 1. Stream at the bottom: pinned the whole time, no jump button.
    await send('fl-start', 'reason.start', { trace_id: TRACE, payload: {} })
    for (let i = 0; i < 4; i++) {
      await pushText(TRACE, i)
      await page.wait(120)
    }
    await page.wait(300)
    const pinned = await snap()
    log('pinned while streaming:', JSON.stringify(pinned))
    check(pinned.gap <= 1 && !pinned.jumpBtn && !pinned.unreadDot, 'streaming at the bottom stays pinned without the jump button', pinned)
    check(pinned.liveTextLen > 0, 'live streamed text is rendered')
    check(await page.js(`(() => [...document.querySelectorAll('[data-block-key]')].some(e => e.getAttribute('data-block-key') === 'row:stream-response-${TRACE}'))()`),
      'the live answer occupies its own provisional block')

    // 2. Scroll up mid-stream: follow switches off, live growth must not move
    // the viewport and must not raise the unread dot.
    await page.js(`(() => {
      const sc = document.querySelector('.talk-scroll')
      sc.scrollTop = sc.scrollHeight - sc.clientHeight - 300
      sc.dispatchEvent(new Event('scroll', { bubbles: true }))
    })()`)
    await page.wait(150)
    const away0 = await snap()
    check(Math.abs(away0.gap - 300) <= 3 && away0.jumpBtn && !away0.unreadDot, 'scrolled-up state shows the jump button without an unread dot', away0)
    const textBefore = away0.liveTextLen
    const samples = [away0.top]
    for (let i = 4; i < 12; i++) {
      await pushText(TRACE, i)
      await page.wait(120)
      samples.push((await snap()).top)
    }
    await page.wait(300)
    const away1 = await snap()
    const drift = Math.max(...samples.map((t) => Math.abs(t - away0.top)))
    log('after more deltas while away:', JSON.stringify({ before: away0.top, after: away1.top, drift, gap: away1.gap }))
    check(drift <= 2 && Math.abs(away1.top - away0.top) <= 2, 'streaming deltas did not move the scrolled-up viewport', { drift, samples })
    check(away1.gap > 300 && away1.jumpBtn && !away1.unreadDot, 'live growth keeps the reader away from the tail without an unread cue', away1)
    check(away1.liveTextLen > textBefore, 'live streaming text keeps growing while scrolled up', { before: textBefore, after: away1.liveTextLen })

    // 3. Terminal response: a new visible tail. Still no yank; unread dot on;
    // the provisional live block is replaced by the committed response row.
    // Like the real terminal event, its payload carries the full accumulated
    // text, so swapping the live block for the committed row does not shrink
    // the content below the scrolled-up viewport (which would clamp the
    // scroll position to the bottom and legitimately re-enter follow mode).
    await send('fl-resp', 'reason.response', {
      trace_id: TRACE,
      payload: { content: [streamed + '最终回复内容-流式回归测试'], meta: { duration_ms: 1234 } },
    })
    await page.wait(600)
    const tail = await snap()
    log('after finalized tail while away:', JSON.stringify({ top: tail.top, gap: tail.gap, jumpBtn: tail.jumpBtn, unreadDot: tail.unreadDot, title: tail.btnTitle }))
    check(Math.abs(tail.top - away0.top) <= 2, 'new finalized tail did not yank the scrolled-up viewport', { before: away0.top, after: tail.top })
    check(tail.jumpBtn && tail.unreadDot, 'unread dot appears on the jump-to-bottom button for a new tail', tail)
    check(!!tail.btnTitle && tail.btnTitle !== away0.btnTitle, 'jump button title switches to the unread wording', { before: away0.btnTitle, after: tail.btnTitle })
    check(await page.js(`document.body.innerText.includes('最终回复内容-流式回归测试')`), 'finalized response is rendered in the timeline')
    const markers = await page.js(`[...document.querySelectorAll('[data-block-key]')].map(e => e.getAttribute('data-block-key'))`)
    check(markers.includes('row:fl-resp') && !markers.includes('row:stream-response-' + TRACE), 'provisional live block is replaced by the committed response block', { hasCommitted: markers.includes('row:fl-resp'), hasLive: markers.includes('row:stream-response-' + TRACE) })

    // 4. Jump to bottom: pins at gap 0, clears unread, and a fresh trace follows.
    await page.js(`document.querySelector('.scroll-bottom-primary')?.click()`)
    await page.wait(1000)
    const jumped = await snap()
    check(jumped.gap <= 2 && !jumped.jumpBtn && !jumped.unreadDot, 'jump-to-bottom re-pins and clears the unread dot', jumped)

    await send('fl2-start', 'reason.start', { trace_id: TRACE2, payload: {} })
    const afterSamples = []
    for (let i = 0; i < 5; i++) {
      await pushText(TRACE2, i)
      await page.wait(120)
      afterSamples.push(await snap())
    }
    await page.wait(300)
    const repinned = await snap()
    check(afterSamples.every((s) => s.gap <= 1) && repinned.gap <= 1 && !repinned.jumpBtn && !repinned.unreadDot,
      'streaming after re-pinning stays pinned', { gaps: afterSamples.map((s) => s.gap), final: repinned.gap })
    check((await talkGap(page)) <= 1, 'final gap stays at the tail')
  } finally {
    await page.close()
  }
}
