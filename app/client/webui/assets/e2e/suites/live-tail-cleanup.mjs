// Live streaming cleanup: a round that ends with reason.response (or reason.end)
// must retire its live thinking/text frames. Otherwise a thinking branch with no
// committed reason.thinking lingers after the final reply as an empty trailing
// folded run until the page is refreshed.
import { WORKER, openBrowserPage, openTalk } from '../lib/harness.mjs'

export const meta = {
  name: 'live-tail-cleanup',
  description: 'live stream frames retire on round completion and do not leave an empty trailing process run',
}

const MOCK = `(() => {
  const WORKER = ${JSON.stringify(WORKER)}
  const base = Date.now() - 60000
  const initial = [
    { id: 'lt-01', type: 'worker.input', worker_id: 'user', target_worker_id: WORKER, timestamp: base, trace_id: 'lt-trace', payload: { content: [{ text: 'hello' }] } },
    { id: 'lt-02', type: 'reason.start', worker_id: WORKER, target_worker_id: '', timestamp: base + 1000, trace_id: 'lt-trace', payload: { worker_id: WORKER } },
    { id: 'lt-03', type: 'reason.response', worker_id: WORKER, target_worker_id: '', timestamp: base + 2000, trace_id: 'lt-trace', payload: { content: ['done'], meta: { duration_ms: 10, tool_calls: 0 } } },
  ]
  const origFetch = window.fetch.bind(window)
  window.fetch = async (input, init) => {
    const raw = typeof input === 'string' ? input : (input && input.url) || ''
    const u = new URL(raw, location.origin)
    if (u.pathname.includes('/api/events/before/')) {
      if (u.searchParams.getAll('type').length > 0) return new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } })
      return new Response(JSON.stringify(initial), { status: 200, headers: { 'Content-Type': 'application/json' } })
    }
    return origFetch(input, init)
  }
  window.__ltSeq = 0
  window.__ltInject = (type, worker, extra = {}) => {
    const evt = { id: 'lt-live-' + String(++window.__ltSeq).padStart(3, '0'), type, worker_id: worker, target_worker_id: '', timestamp: Date.now() + window.__ltSeq, trace_id: 'lt-trace', payload: {}, ...extra }
    if (window.__ltEs?.onmessage) window.__ltEs.onmessage({ data: JSON.stringify(evt) })
    return evt.id
  }
  class MockEventSource {
    constructor(url) {
      this.url = String(url); this.readyState = 1; this.listeners = {}; this.closed = false
      window.__ltEs = this
      setTimeout(() => {
        if (this.closed) return
        if (this.onopen) this.onopen({ type: 'open' })
        for (const fn of (this.listeners.watermark || [])) fn({ data: initial[initial.length - 1].id, type: 'watermark' })
      }, 0)
    }
    addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn) }
    removeEventListener(type, fn) { const l = this.listeners[type]; if (l) this.listeners[type] = l.filter(x => x !== fn) }
    close() { this.closed = true; this.readyState = 2 }
  }
  MockEventSource.CONNECTING = 0; MockEventSource.OPEN = 1; MockEventSource.CLOSED = 2
  window.EventSource = MockEventSource
})()`

const inject = (page, type, extra = {}) => page.js(`window.__ltInject(${JSON.stringify(type)}, ${JSON.stringify(WORKER)}, ${JSON.stringify(extra)})`)

const chips = (page) => page.js(`[...document.querySelectorAll('.talk-scroll [data-anchor-key]')].map((e) => ({ key: e.getAttribute('data-anchor-key'), text: (e.textContent || '').trim() }))`)

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1280, height: 900 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: MOCK })
    await openTalk(page, {
      clear: true,
      extra: { 'niq-sidebar-worker-select-mode': 'single' },
      settings: { collapseEvents: true, streamingMode: true, responseOnly: false },
    })
    await page.wait(300)
    const initial = await chips(page)
    check(initial.length === 1 && initial[0].key === 'run:lt-03:reason-worker:left:1' && !initial.some((c) => c.key.startsWith('run:end:')),
      'initial timeline has its process run keyed by the following response and no trailing run', initial)

    // 1) Live thinking streams, then the final response lands WITHOUT a
    // committed reason.thinking (e.g. a provider that drops invisible thinking).
    // The live thinking phase must be retired with the response instead of
    // lingering after it as a trailing folded run.
    await inject(page, 'reason.start', { payload: { worker_id: WORKER } })
    await page.wait(150)
    await inject(page, 'reason.thinking_delta', { payload: { delta: 'hidden thinking' } })
    await page.wait(150)
    await inject(page, 'reason.response', { payload: { content: ['first answer'], meta: { duration_ms: 10, tool_calls: 0 } } })
    await page.wait(400)
    const afterResponse = await chips(page)
    log('after response:', JSON.stringify(afterResponse))
    check(!afterResponse.some((c) => c.key.startsWith('run:end:')),
      'a round ending with reason.response leaves no trailing folded run for its orphaned live thinking', afterResponse)
    const lingering = await page.js(`(() => document.querySelector('.talk-scroll')?.innerText || '')()`)
    check(!lingering.includes('hidden thinking'),
      'the retired live thinking text is gone from the transcript after the response commits')

    // 2) The same turn's trace id starts a fresh next round: its thinking delta
    // must stream again (a terminal in round 1 must not silence round 2).
    await inject(page, 'reason.start', { payload: { worker_id: WORKER } })
    await page.wait(120)
    await inject(page, 'reason.thinking_delta', { payload: { delta: 'second round thinking' } })
    await page.wait(250)
    const liveChips = await chips(page)
    const liveLast = liveChips[liveChips.length - 1]
    log('live round2:', JSON.stringify(liveChips))
    check(!!liveLast && liveLast.text.includes('思考 1') && liveLast.text.includes('其他 1'),
      'a new reason.start resets the trace for the next round so its live thinking streams', liveChips)
    await inject(page, 'reason.thinking', { payload: { content: ['second round thinking'], meta: { duration_ms: 10 } } })
    await page.wait(150)
    await inject(page, 'reason.text_delta', { payload: { delta: 'second answer' } })
    await page.wait(150)
    await inject(page, 'reason.response', { payload: { content: ['second answer'], meta: { duration_ms: 10, tool_calls: 0 } } })
    await page.wait(400)
    const afterSecond = await chips(page)
    log('after second:', JSON.stringify(afterSecond))
    check(!afterSecond.some((c) => c.key.startsWith('run:end:')),
      'a normal multi-round stream also ends cleanly without a trailing folded run', afterSecond)
    const finalText = await page.js(`document.querySelector('.talk-scroll')?.innerText || ''`)
    check(finalText.includes('second answer') && !finalText.includes('second round thinking'),
      'the committed thinking and response replace their live frames cleanly', finalText.slice(-200))

    // 3) A round that closes with reason.end (no response), e.g. a failed or
    // tool-only round, also retires any in-flight live frames.
    await inject(page, 'reason.start', { payload: { worker_id: WORKER } })
    await page.wait(120)
    await inject(page, 'reason.thinking_delta', { payload: { delta: 'aborted thinking' } })
    await inject(page, 'reason.text_delta', { payload: { delta: 'partial answer' } })
    await page.wait(150)
    await inject(page, 'reason.end', { payload: { stop_reason: 'error', meta: { duration_ms: 10 } } })
    await page.wait(400)
    const afterEnd = await chips(page)
    const endText = await page.js(`document.querySelector('.talk-scroll')?.innerText || ''`)
    const endLast = afterEnd[afterEnd.length - 1]
    log('after end:', JSON.stringify(afterEnd))
    check(!!endLast && endLast.key.startsWith('run:end:') && endLast.text.includes('其他 1') && !endLast.text.includes('思考 1'),
      'a round closing on reason.end does not keep its live thinking frame in the trailing run', afterEnd)
    check(!endText.includes('aborted thinking') && !endText.includes('partial answer'),
      'reason.end retires both lingering thinking and answer frames', endText.slice(-200))
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
