// Sidebar worker switch with mocked history/stream data: a collapsed process
// run fits the viewport, so the client must still load several history pages
// on entry (initial probe + automatic fill), keep the explicit top load control
// visible, and let wheel-up load another page even though the timeline cannot
// scroll. Reloading the same worker must produce the same history pages.
import {
  BASE, WORKER, Skip, openBrowserPage, openTalk,
} from '../lib/harness.mjs'

export const meta = { name: 'worker-switch-backfill', description: 'sidebar worker switch backfills a fitted collapsed timeline like a reload (mocked history)' }

const MOCK = `(() => {
  const TOTAL = 520
  const cache = new Map()
  const eventsFor = (worker) => {
    if (!cache.has(worker)) {
      const list = []
      for (let i = 0; i < TOTAL; i++) {
        list.push({
          id: 'mock-' + worker + '-' + String(i).padStart(4, '0'),
          type: 'reason.start',
          worker_id: worker,
          target_worker_id: '',
          timestamp: Date.now() - (TOTAL - i) * 1000,
          trace_id: 'mock-trace-' + Math.floor(i / 20),
          payload: {},
        })
      }
      cache.set(worker, list)
    }
    return cache.get(worker)
  }
  window.__mockHistory = []
  const origFetch = window.fetch.bind(window)
  window.fetch = async (input, init) => {
    const raw = typeof input === 'string' ? input : (input && input.url) || ''
    const u = new URL(raw, location.origin)
    if (u.pathname.includes('/api/events/before/')) {
      const limit = Number(u.searchParams.get('limit') || '0')
      if (u.searchParams.getAll('type').length > 0) {
        return new Response('[]', { status: 200, headers: { 'Content-Type': 'application/json' } })
      }
      const worker = u.searchParams.get('worker') || 'mock-all'
      const all = eventsFor(worker)
      const anchor = decodeURIComponent(u.pathname.split('/before/')[1] || '')
      const m = /^mock-.+-(\\d+)$/.exec(anchor)
      const end = m ? Math.max(0, Math.min(all.length, Number(m[1]))) : all.length
      const start = Math.max(0, end - limit)
      const page = all.slice(start, end)
      window.__mockHistory.push({ worker, limit, anchor, start, end, n: page.length })
      return new Response(JSON.stringify(page), { status: 200, headers: { 'Content-Type': 'application/json' } })
    }
    return origFetch(input, init)
  }
  class MockEventSource {
    constructor(url) {
      this.url = String(url)
      this.readyState = 1
      this.listeners = {}
      this.closed = false
      const u = new URL(this.url, location.origin)
      const worker = u.searchParams.get('worker') || 'mock-all'
      setTimeout(() => {
        if (this.closed) return
        if (this.onopen) this.onopen({ type: 'open' })
        const all = eventsFor(worker)
        const wm = all[all.length - 1].id
        for (const fn of (this.listeners.watermark || [])) fn({ data: wm, type: 'watermark' })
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

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1200 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: MOCK })
    await openTalk(page, {
      clear: true,
      extra: { 'niq-sidebar-worker-select-mode': 'single' },
      settings: { collapseEvents: true, streamingMode: false, responseOnly: false },
    })
    await page.waitFor(`document.querySelector('.talk-scroll')?.innerText.includes('240')`, 15000)

    const target = await page.js(`(() => {
      for (const r of document.querySelectorAll('[data-worker-list] [data-worker-row]')) {
        const id = r.getAttribute('data-worker-row') || ''
        if (id && id !== ${JSON.stringify(WORKER)}) return id
      }
      return ''
    })()`)
    if (!target) throw new Skip('sidebar has no second worker row to switch to')
    log('switching to:', target)

    const snap = () => page.js(`(() => {
      const sc = document.querySelector('.talk-scroll')
      const text = (sc?.innerText || '').replace(/\\s+/g, ' ')
      return {
        url: location.href,
        text: text.slice(0, 100),
        history: window.__mockHistory.map(h => ({ worker: h.worker, limit: h.limit, n: h.n })),
        loadBtn: [...document.querySelectorAll('.talk-scroll span')].some(e => e.textContent.trim() === '加载更早的事件'),
        fits: !!sc && sc.scrollHeight <= sc.clientHeight + 1,
        blocks: document.querySelectorAll('.talk-scroll [data-block-key]').length,
      }
    })()`)

    await page.js(`window.__mockHistory = []`)
    const clicked = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-worker-list] [data-worker-row]')].find(r => r.getAttribute('data-worker-row') === ${JSON.stringify(target)})
      if (!row) return false
      row.click()
      return true
    })()`)
    check(clicked, 'clicked the other worker in the sidebar')
    await page.waitFor(`decodeURIComponent(location.search).includes('talk=${target}')`, 5000)
    await page.waitFor(`document.querySelector('.talk-scroll')?.innerText.includes('240')`, 15000)
    await page.wait(500)
    const switched = await snap()
    log('after switch:', JSON.stringify(switched))
    const switchHist = switched.history
    check(switchHist.length === 3 && switchHist[0].limit === 40 && switchHist[1].limit === 100 && switchHist[2].limit === 100 && switchHist.every(h => h.worker === target), 'switching loads the initial probe plus two automatic backfill pages for the new worker', switchHist)
    check(switched.fits && switched.loadBtn && switched.blocks > 0, 'a fitted collapsed timeline shows the top load-earlier control', switched)

    // Wheel-up at the top of the non-scrollable collapsed view asks for the
    // next older page too.
    await page.js(`window.__mockHistory = []`)
    const pt = await page.js(`(() => { const sc = document.querySelector('.talk-scroll'); const r = sc.getBoundingClientRect(); return { x: r.left + 80, y: r.top + 120 } })()`)
    await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: pt.x, y: pt.y })
    await page.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: pt.x, y: pt.y, deltaX: 0, deltaY: -120 })
    await page.waitFor(`document.querySelector('.talk-scroll')?.innerText.includes('340')`, 8000)
    await page.wait(300)
    const wheeled = await snap()
    log('after wheel:', JSON.stringify(wheeled))
    check(wheeled.history.length === 1 && wheeled.history[0].limit === 100 && wheeled.history[0].n === 100, 'wheel-up on the fitted collapsed timeline loads one older page', wheeled.history)

    // The top control loads exactly one page per click.
    await page.js(`window.__mockHistory = []`)
    const btnClicked = await page.js(`(() => {
      const el = [...document.querySelectorAll('.talk-scroll span')].find(e => e.textContent.trim() === '加载更早的事件')
      if (!el) return false
      el.click()
      return true
    })()`)
    check(btnClicked, 'clicked the top load-earlier control')
    await page.waitFor(`document.querySelector('.talk-scroll')?.innerText.includes('440')`, 8000)
    await page.wait(300)
    const manual = await snap()
    log('after manual:', JSON.stringify(manual))
    check(manual.history.length === 1 && manual.history[0].limit === 100, 'top control loads one page without auto-chaining', manual.history)

    // A fresh reload of the same worker goes through the same backfill path.
    await page.navigate(BASE + '/?talk=' + encodeURIComponent(target))
    await page.waitFor(`!!document.querySelector('.talk-scroll [data-block-key]')`, 15000)
    await page.waitFor(`document.querySelector('.talk-scroll')?.innerText.includes('240')`, 15000)
    await page.wait(500)
    const reloaded = await snap()
    log('after reload:', JSON.stringify(reloaded))
    check(reloaded.history.length === 3 && reloaded.history[0].limit === 40 && reloaded.history[1].limit === 100 && reloaded.history[2].limit === 100, 'reload of the same worker loads the same probe and backfill pages', reloaded.history)
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
