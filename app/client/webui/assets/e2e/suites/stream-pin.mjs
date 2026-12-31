// Talk view: while the reader is at the tail, every streamed delta (and the
// send that starts a turn) keeps the scroller pinned to the true bottom — the
// bottom edge never kicks away from the newest content, sampled every frame.
import {
  WORKER, openBrowserPage, installSseInjection, openTalk, eventFactory,
} from '../lib/harness.mjs'

export const meta = { name: 'stream-pin', description: 'pinned-at-bottom follow holds gap ~0 across a long streaming burst' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installSseInjection(page)
    await openTalk(page, { settings: { streamingMode: true } })

    // Sending normally posts the draft to the worker; answer 204 so the test
    // never writes into the real conversation.
    await page.js(`(() => {
      const orig = window.fetch.bind(window)
      window.fetch = (input, init) => {
        const u = typeof input === 'string' ? input : input?.url || ''
        if (u.includes('/api/input') && init?.method === 'POST') return Promise.resolve(new Response(null, { status: 204 }))
        return orig(input, init)
      }
    })()`)
    const box = await page.js(`(() => { const r = document.querySelector('.cm-content').getBoundingClientRect(); return { x: r.left + 30, y: r.top + 12 } })()`)
    await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: box.x, y: box.y, button: 'left', clickCount: 1 })
    await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: box.x, y: box.y, button: 'left', clickCount: 1 })
    await page.wait(100)
    await page.send('Input.insertText', { text: 'pin test' })
    await page.wait(150)
    await page.send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13, text: '\r' })
    await page.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 })
    await page.wait(150)

    await page.js(`(() => {
      window.__pin = { maxGap: 0, minGap: 0, samples: 0, active: true }
      const sc = document.querySelector('.talk-scroll')
      const tick = () => {
        if (!window.__pin.active) return
        const g = sc.scrollHeight - sc.scrollTop - sc.clientHeight
        if (g > window.__pin.maxGap) window.__pin.maxGap = g
        if (g < window.__pin.minGap) window.__pin.minGap = g
        window.__pin.samples++
        requestAnimationFrame(tick)
      }
      requestAnimationFrame(tick)
    })()`)

    const mk = eventFactory()
    const send = (id, type, extra = {}, worker = WORKER) => page.js(`window.__injectEvt(${JSON.stringify(mk(id, type, worker, extra))})`)
    await send('pin-in', 'worker.input', { target_worker_id: WORKER, payload: { content: [{ type: 'text', text: 'pin test' }] } }, 'user')
    await send('pin-rs', 'reason.start', { trace_id: 'trace-pin', payload: {} })
    const words = ['系统', '需要', '优化', '流式', '渲染', '性能', '滚动', '动画', '避免', '掉帧', '卡顿', '以及', '频繁', '布局']
    for (let i = 0; i < 24; i++) {
      let chunk = ''
      for (let k = 0; k < 50; k++) chunk += words[(i * 7 + k) % words.length]
      await send('pin-d' + i, 'reason.thinking_delta', { trace_id: 'trace-pin', payload: { delta: chunk + '\n\n' } })
      await page.wait(160)
    }
    await page.wait(700)
    const out = await page.js(`(() => {
      window.__pin.active = false
      const sc = document.querySelector('.talk-scroll')
      return {
        maxGap: +window.__pin.maxGap.toFixed(2), minGap: +window.__pin.minGap.toFixed(2),
        samples: window.__pin.samples,
        finalGap: +(sc.scrollHeight - sc.scrollTop - sc.clientHeight).toFixed(2),
        live: document.querySelectorAll('.stream-text-height').length,
        textLen: (document.querySelector('.stream-text-content')?.innerText || '').length,
      }
    })()`)
    log('pin:', JSON.stringify(out))
    check(out.samples > 100, 'frame sampler collected samples across the burst', out.samples)
    check(out.maxGap <= 2 && out.minGap >= -2, 'gap stayed at the bottom (<= 2px) on every sampled frame', { maxGap: out.maxGap, minGap: out.minGap })
    check(out.finalGap <= 1, 'final gap stays at the tail', out.finalGap)
    check(out.live >= 1 && out.textLen > 0, 'the live thinking block is mounted with streamed text', { live: out.live, textLen: out.textLen })
  } finally {
    await page.close()
  }
}
