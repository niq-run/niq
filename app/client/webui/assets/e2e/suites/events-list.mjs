// Events view: history pagination over the event table. A near-top scroll
// pulls one older page, prepended rows keep the previously first row at the
// same viewport offset (anchor) across the merge, the list does not chain
// another page by itself, and scrolled-up rows stay put while following is off.
import {
  BASE, Skip, openBrowserPage, installHistoryLog, prepareApp, clickAt, startScrollSampler, stopScrollSampler,
} from '../lib/harness.mjs'

export const meta = { name: 'events-list', description: 'events table paging: near-top prefetch, prepend anchor, no chaining' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installHistoryLog(page)
    await prepareApp(page)
    await page.navigate(BASE + '/?view=events')
    await page.waitFor(`!!document.querySelector('tr[data-evt-id]')`, 20000)
    await page.wait(1200)

    // Enough older history for two full pages of table rows? Probe the same
    // endpoint the view pages from (no worker/type filter on the events view).
    const probe = await page.js(`(async () => {
      const hist = (window.__hist || []).filter(h => h.ids && h.ids.length)
      if (!hist.length) return { ok: false, full: 0 }
      const last = hist[hist.length - 1]
      let anchor = last.ids[last.ids.length - 1]
      const base = location.pathname.replace(/\\/+$/, '') + '/api/events/before/'
      let full = 0
      for (let i = 0; i < 2; i++) {
        const r = await fetch(base + encodeURIComponent(anchor) + '?limit=100')
        if (!r.ok) return { ok: false, full }
        const list = await r.json()
        if (!Array.isArray(list) || list.length < 100) return { ok: false, full }
        full++
        anchor = list[list.length - 1].id
      }
      return { ok: true, full }
    })()`)
    if (!probe || !probe.ok) throw new Skip(`events list paging needs at least 2 full older history pages (found ${probe?.full ?? 0})`)

    const snap = () => page.js(`(() => {
      const row = document.querySelector('tr[data-evt-id]')
      const sc = row ? row.closest('tbody').closest('table').parentElement : null
      if (!sc) return null
      const sr = sc.getBoundingClientRect()
      const rows = [...sc.querySelectorAll('tr[data-evt-id]')]
      return {
        top: Math.round(sc.scrollTop), max: Math.round(sc.scrollHeight - sc.clientHeight),
        sh: sc.scrollHeight, ch: sc.clientHeight,
        rows: rows.length, ids: rows.map(r => r.getAttribute('data-evt-id')),
        firstId: rows[0] ? rows[0].getAttribute('data-evt-id') : null,
        firstOffset: rows[0] ? Math.round((rows[0].getBoundingClientRect().top - sr.top) * 10) / 10 : null,
        histCount: window.__hist.length,
        lastHist: window.__hist[window.__hist.length - 1],
        jumpBtn: !!document.querySelector('.scroll-bottom-primary'),
      }
    })()`)

    const b = await snap()
    log('initial: ' + JSON.stringify({ top: b.top, max: b.max, rows: b.rows, unique: new Set(b.ids).size, hist: b.histCount, limit: b.lastHist && b.lastHist.limit }))
    check(b && b.rows > 0 && b.rows === new Set(b.ids).size, 'events rows rendered uniquely', b && b.rows)
    check(b.sh > b.ch + 1 && b.top >= b.max - 2, 'events list overflows and starts pinned at the bottom', { sh: b.sh, ch: b.ch, top: b.top, max: b.max })

    await page.js(`window.__delayHist = 350`)
    const evPoint = await page.js(`(() => {
      const row = document.querySelector('tr[data-evt-id]')
      const sc = row.closest('tbody').closest('table').parentElement
      window.__evScroller = sc
      const r = sc.getBoundingClientRect()
      return { x: r.left + 8, y: r.top + 300 }
    })()`)

    for (let pageNo = 1; pageNo <= 2; pageNo++) {
      // A real pointer gesture on the list marks it as manually scrolled, so
      // the events list stops following the tail (otherwise a prepend would be
      // pinned back to the bottom).
      await clickAt(page, evPoint.x, evPoint.y)
      const preId = await page.js(`(() => {
        const sc = window.__evScroller
        sc.scrollTop = 80
        const sr = sc.getBoundingClientRect()
        const first = sc.querySelector('tr[data-evt-id]')
        return {
          firstId: first.getAttribute('data-evt-id'),
          firstOffset: Math.round((first.getBoundingClientRect().top - sr.top) * 10) / 10,
          rows: sc.querySelectorAll('tr[data-evt-id]').length,
          hist: window.__hist.length,
          top: Math.round(sc.scrollTop),
        }
      })()`)
      await page.js(`window.__evScroller.dispatchEvent(new Event('scroll', { bubbles: true }))`)
      await page.waitFor(`window.__hist.length > ${preId.hist}`, 5000)
      const req = await page.js(`window.__hist[window.__hist.length - 1]`)
      check(req.limit === 100, `events page ${pageNo} requests limit=100`, req.limit)
      await startScrollSampler(page, `'tr[data-evt-id="' + CSS.escape(${JSON.stringify(preId.firstId)}) + '"]'`, 'window.__evScroller')
      const end = Date.now() + 15000
      let done = false
      let lastRows = -1
      let stableSince = Date.now()
      while (Date.now() < end) {
        const st = await page.js(`(() => {
          const sc = window.__evScroller
          const h = window.__hist[window.__hist.length - 1]
          return { hist: window.__hist.length, done: !!(h && h.done), status: h && h.status, rows: sc.querySelectorAll('tr[data-evt-id]').length }
        })()`)
        if (st.hist > preId.hist && st.done && st.status === 200) {
          if (st.rows === lastRows) {
            if (st.rows > preId.rows && Date.now() - stableSince >= 600) { done = true; break }
          } else {
            lastRows = st.rows
            stableSince = Date.now()
          }
        }
        await page.wait(80)
      }
      if (!done) throw new Error('events page did not settle')
      const samp = await stopScrollSampler(page)
      const s = await snap()
      const oldOffset = await page.js(`(() => {
        const sc = window.__evScroller; const sr = sc.getBoundingClientRect()
        const el = sc.querySelector('tr[data-evt-id="' + CSS.escape(${JSON.stringify(preId.firstId)}) + '"]')
        return el ? Math.round((el.getBoundingClientRect().top - sr.top) * 10) / 10 : null
      })()`)
      log(`events page${pageNo}: ` + JSON.stringify({ beforeRows: preId.rows, afterRows: s.rows, top: s.top, oldRowOffset: { before: preId.firstOffset, after: oldOffset }, sampler: samp, hist: s.histCount }))
      check(s.rows > preId.rows && s.rows === new Set(s.ids).size, `events page ${pageNo} prepended unique rows`, { before: preId.rows, after: s.rows })
      check(s.ids.includes(preId.firstId) && oldOffset !== null && Math.abs(oldOffset - preId.firstOffset) <= 2, `events page ${pageNo} anchored row kept its viewport offset`, { before: preId.firstOffset, after: oldOffset })
      check(samp.dev <= 2 && samp.missing === 0, `events page ${pageNo} anchor stable during the row merge`, samp)
      check(s.histCount === preId.hist + 1 && s.top > 1000, `events page ${pageNo} did not chain and scrolled with the prepend`, { hist: s.histCount, top: s.top })
      check(s.ids.includes(preId.firstId), `events page ${pageNo} kept the previous oldest row`, preId.firstId)
      check(s.jumpBtn, `events page ${pageNo} offers jump-to-bottom while scrolled up`)
    }

    // A row click still opens its detail panel (rows get the shared stable
    // onSelect(id) callback, not a per-row closure).
    const closeBefore = await page.js(`[...document.querySelectorAll('[title="关闭"]')].filter(e => e.offsetParent !== null).length`)
    const clickedId = await page.js(`(() => {
      const rows = [...window.__evScroller.querySelectorAll('tr[data-evt-id]')]
      const row = rows[Math.min(2, rows.length - 1)]
      const id = row.getAttribute('data-evt-id')
      row.click()
      return id
    })()`)
    await page.wait(350)
    const detail = await page.js(`(() => ({
      selected: document.querySelector('tr.event-row.selected')?.getAttribute('data-evt-id') || null,
      closeAfter: [...document.querySelectorAll('[title="关闭"]')].filter(e => e.offsetParent !== null).length,
    }))()`)
    check(detail.selected === clickedId, 'clicking a row selects it', { clickedId, detail })
    check(detail.closeAfter > closeBefore, 'clicking a row opens the event detail panel', { before: closeBefore, after: detail.closeAfter })
  } finally {
    await page.close()
  }
}
