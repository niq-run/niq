// request.progressed updates are published by the tool's executor (workspace)
// while the invocation belongs to the reason worker. Sync call progress folds
// into its invocation card instead of rendering standalone rows; async
// progress and async result rows stay in the caller's folded process run
// without splitting it into alternating fragments.
import { WORKER, openBrowserPage, openTalk } from '../lib/harness.mjs'

export const meta = {
  name: 'progress-fold',
  description: 'sync progress merges into its call card; async progress/results stay in the caller process run',
}

const MOCK = `(() => {
  const WORKER = ${JSON.stringify(WORKER)}
  const now = Date.now()
  const events = [
    { id: 'pf-01', type: 'reason.start', worker_id: WORKER, target_worker_id: '', timestamp: now - 10000, trace_id: 'pf-trace', payload: { worker_id: WORKER } },
    { id: 'pf-02', type: 'reason.thinking', worker_id: WORKER, target_worker_id: '', timestamp: now - 9000, trace_id: 'pf-trace', payload: { content: ['thinking'] } },
    { id: 'pf-03', type: 'bash', worker_id: WORKER, target_worker_id: '', timestamp: now - 8500, trace_id: 'pf-trace', request_id: 'call_pf_1', payload: { command: 'sleep 5' } },
    { id: 'pf-04', type: 'request.progressed', worker_id: 'ws', target_worker_id: WORKER, timestamp: now - 8000, trace_id: 'pf-trace', request_id: 'call_pf_1', payload: { text: 'chunk-1' } },
    { id: 'pf-05', type: 'request.progressed', worker_id: 'ws', target_worker_id: WORKER, timestamp: now - 7500, trace_id: 'pf-trace', request_id: 'call_pf_1', payload: { text: 'chunk-2' } },
    { id: 'pf-06', type: 'request.completed', worker_id: 'ws', target_worker_id: WORKER, timestamp: now - 7000, trace_id: 'pf-trace', request_id: 'call_pf_1', payload: { result: 'ok' } },
    { id: 'pf-07', type: 'bash', worker_id: WORKER, target_worker_id: '', timestamp: now - 6500, trace_id: 'pf-trace', request_id: 'call_pf_2', async: true, payload: { command: 'sleep 10' } },
    { id: 'pf-07p', type: 'request.progressed', worker_id: 'ws', target_worker_id: WORKER, timestamp: now - 6200, trace_id: 'pf-trace', request_id: 'call_pf_2', payload: { text: 'async-chunk' } },
    { id: 'pf-08', type: 'request.completed', worker_id: 'ws', target_worker_id: WORKER, timestamp: now - 6000, trace_id: 'pf-trace', request_id: 'call_pf_2', async: true, payload: { result: 'async-ok' } },
    { id: 'pf-09', type: 'reason.start', worker_id: WORKER, target_worker_id: '', timestamp: now - 5000, trace_id: 'pf-trace', payload: { worker_id: WORKER } },
    { id: 'pf-10', type: 'reason.response', worker_id: WORKER, target_worker_id: '', timestamp: now - 4000, trace_id: 'pf-trace', payload: { content: ['done'] } },
  ]
  const origFetch = window.fetch.bind(window)
  window.fetch = async (input, init) => {
    const raw = typeof input === 'string' ? input : (input && input.url) || ''
    const u = new URL(raw, location.origin)
    if (u.pathname.includes('/api/events/before/')) {
      if (u.searchParams.getAll('type').length > 0) return new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } })
      const anchor = decodeURIComponent(u.pathname.split('/before/')[1] || '')
      const idx = events.findIndex((e) => e.id === anchor)
      const end = idx >= 0 ? idx : events.length
      const limit = Number(u.searchParams.get('limit') || '0')
      return new Response(JSON.stringify(events.slice(Math.max(0, end - limit), end)), { status: 200, headers: { 'Content-Type': 'application/json' } })
    }
    return origFetch(input, init)
  }
  class MockEventSource {
    constructor(url) {
      this.url = String(url)
      this.readyState = 1
      this.listeners = {}
      this.closed = false
      setTimeout(() => {
        if (this.closed) return
        if (this.onopen) this.onopen({ type: 'open' })
        for (const fn of (this.listeners.watermark || [])) fn({ data: 'pf-10', type: 'watermark' })
      }, 0)
    }
    addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn) }
    removeEventListener(type, fn) {
      const list = this.listeners[type]
      if (list) this.listeners[type] = list.filter(x => x !== fn)
    }
    close() { this.closed = true; this.readyState = 2 }
  }
  MockEventSource.CONNECTING = 0
  MockEventSource.OPEN = 1
  MockEventSource.CLOSED = 2
  window.EventSource = MockEventSource
})()`

const snapshot = (page) => page.js(`(() => {
  const chips = [...document.querySelectorAll('.talk-scroll [data-anchor-key^="run:"]')]
  const visible = [...document.querySelectorAll('.talk-scroll [data-evt-id]')]
  return {
    chips: chips.map((c) => ({ key: c.getAttribute('data-anchor-key'), text: (c.textContent || '').trim() })),
    visible: visible.filter((e) => e.getClientRects().length > 0).map((e) => ({
      id: e.getAttribute('data-evt-id'),
      progress: e.querySelector('[data-request-progress]')?.getAttribute('data-request-progress') || '',
      asyncResult: e.querySelector('[data-async-result]')?.getAttribute('data-async-result') || '',
    })),
    progressRows: document.querySelectorAll('.talk-scroll [data-request-progress]').length,
  }
})()`)

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1280, height: 900 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: MOCK })
    await openTalk(page, {
      clear: true,
      extra: { 'niq-sidebar-worker-select-mode': 'single' },
      settings: { collapseEvents: true, streamingMode: false, responseOnly: false },
    })
    await page.waitFor(`document.querySelectorAll('.talk-scroll [data-anchor-key^="run:"]').length > 0`, 10000)
    await page.wait(250)
    const folded = await snapshot(page)
    log('folded:', JSON.stringify(folded))
    check(folded.chips.length === 1,
      'progress and async executor events stay in one folded process run instead of splitting it', folded.chips)
    check(folded.chips.length === 1 && folded.chips[0].text.includes('7 条过程事件') && folded.chips[0].text.includes('工具 4'),
      'the single run counts its process events (thinking, invocations, async progress and async result)', folded.chips[0])
    check(folded.progressRows === 0 && !folded.visible.some((v) => v.progress || v.asyncResult),
      'while folded no progress / async-result card leaks outside the run chip', folded)

    // Expand the run: sync progress has no standalone row (it folds into the
    // sync bash card), while async progress and the async result render inside
    // the run in chronological order.
    await page.js(`document.querySelector('.talk-scroll [data-anchor-key^="run:"]').click()`)
    await page.waitFor(`document.querySelectorAll('.talk-scroll [data-request-progress]').length === 1`, 4000)
    await page.wait(150)
    const open = await page.js(`(() => {
      const ids = [...document.querySelectorAll('.talk-scroll [data-evt-id]')]
        .filter((e) => e.getClientRects().length > 0)
        .map((e) => e.getAttribute('data-evt-id'))
      return {
        ids,
        progress: [...document.querySelectorAll('.talk-scroll [data-request-progress]')].map((e) => ({
          req: e.getAttribute('data-request-progress'),
          text: (e.textContent || '').trim(),
        })),
        asyncRows: [...document.querySelectorAll('.talk-scroll [data-async-result]')].map((e) => e.getAttribute('data-async-result')),
        blocks: [...document.querySelectorAll('.talk-scroll [data-block]')].map((e) => ({
          prog: e.getAttribute('data-request-progress') || '',
          async: e.getAttribute('data-async-result') || '',
          text: (e.textContent || '').replace(/\\s+/g, ' ').trim().slice(0, 70),
        })),
      }
    })()`)
    log('expanded:', JSON.stringify(open))
    check(open.progress.length === 1 && open.progress[0].req === 'call_pf_2' &&
      open.asyncRows.length === 1 && open.asyncRows[0] === 'call_pf_2',
      'expanding the run keeps only async progress and the async result as standalone rows', open)
    const bashIdx = open.blocks.findIndex((b) => b.text.includes('请求 [bash]') && !b.text.includes('异步'))
    const syncProgIdxs = open.blocks.map((b, i) => (b.prog === 'call_pf_1' ? i : -1)).filter((i) => i >= 0)
    const asyncCallIdx = open.blocks.findIndex((b) => b.text.includes('[bash]') && b.text.includes('异步'))
    const asyncProgIdx = open.blocks.findIndex((b) => b.prog === 'call_pf_2')
    const asyncIdx = open.blocks.findIndex((b) => b.async === 'call_pf_2')
    log('block order:', JSON.stringify(open.blocks.map((b, i) => ({ i, prog: b.prog, async: b.async, text: b.text }))))
    check(bashIdx >= 0 && syncProgIdxs.length === 0 && asyncProgIdx > asyncCallIdx && asyncIdx > asyncProgIdx,
      'sync progress has no standalone row; async progress/result stay in chronological order inside the run',
      { bashIdx, syncProgIdxs, asyncCallIdx, asyncProgIdx, asyncIdx, blocks: open.blocks.map((b) => b.text) })
    // The sync call's progress is merged into its invocation card.
    await page.js(`(() => {
      const b = [...document.querySelectorAll('.talk-scroll [data-block]')].find((e) =>
        (e.textContent || '').includes('请求 [bash]') && !(e.textContent || '').includes('异步'))
      b?.querySelector('div')?.click()
    })()`)
    await page.waitFor(`(() => {
      const b = [...document.querySelectorAll('.talk-scroll [data-block]')].find((e) =>
        (e.textContent || '').includes('请求 [bash]') && !(e.textContent || '').includes('异步'))
      return !!b && (b.textContent || '').includes('chunk-1') && (b.textContent || '').includes('chunk-2')
    })()`, 4000)
    const syncCard = await page.js(`(() => {
      const b = [...document.querySelectorAll('.talk-scroll [data-block]')].find((e) =>
        (e.textContent || '').includes('请求 [bash]') && !(e.textContent || '').includes('异步'))
      return (b?.textContent || '').replace(/\\s+/g, ' ').trim()
    })()`)
    log('sync card:', JSON.stringify(syncCard))
    check(syncCard.includes('进度') && syncCard.includes('chunk-1') && syncCard.includes('chunk-2'),
      'expanding the sync invocation card shows the merged progress chunks', syncCard)
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
