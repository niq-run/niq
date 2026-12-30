// Switching the watched worker from the sidebar rebuilds the timeline for the
// new subscription. The initial 40-event history page must be followed by the
// same automatic short-timeline backfill a full reload performs (the collapsed
// timeline still fits the viewport), and with the new worker's scope/anchor.
// Regression: a scroll event during the empty transition armed the one-page
// hold with no anchor, latching the hold and leaving only the first page.
import {
  BASE, WORKER, Skip, openBrowserPage, openTalk, installHistoryLog,
} from '../lib/harness.mjs'

export const meta = { name: 'worker-switch-backfill', description: 'sidebar worker switch auto-backfills history like a reload' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installHistoryLog(page)
    await openTalk(page, {
      clear: true,
      extra: { 'niq-sidebar-worker-select-mode': 'single' },
      settings: { collapseEvents: true, streamingMode: false, responseOnly: false },
    })
    await page.wait(1200)

    const target = await page.js(`(() => {
      const rows = [...document.querySelectorAll('[data-worker-list] [data-worker-row]')]
      for (const r of rows) {
        const id = r.getAttribute('data-worker-row') || ''
        if (id && id !== ${JSON.stringify(WORKER)}) return id
      }
      return ''
    })()`)
    if (!target) throw new Skip('sidebar has no second worker to switch to')
    log('switching to:', target)

    await page.js(`window.__hist = []`)
    const clicked = await page.js(`(() => {
      const row = [...document.querySelectorAll('[data-worker-list] [data-worker-row]')].find(r => r.getAttribute('data-worker-row') === ${JSON.stringify(target)})
      if (!row) return false
      row.click()
      return true
    })()`)
    check(clicked, 'clicked the other worker in the sidebar')
    await page.waitFor(`decodeURIComponent(location.search).includes('talk=${target}')`, 5000)
    await page.waitFor(`window.__hist.some(h => h.limit === 40 && h.done)`, 15000)
    await page.wait(1800)
    const hist = await page.js(`window.__hist.filter(h => h.ids).map(h => ({ limit: h.limit, url: h.url, n: h.ids.length }))`)
    log('history after switch:', JSON.stringify(hist))
    const first = hist.find(h => h.limit === 40)
    check(!!first && first.url.includes('worker=' + encodeURIComponent(target)), 'switch requests the first history page for the new worker scope', first)
    if (!first || first.n === 0) throw new Skip('chosen worker has no persisted history to backfill')
    const backfill = hist.find(h => h.limit === 100)
    check(!!backfill && backfill.url.includes('worker=' + encodeURIComponent(target)), 'switch auto-backfills the next page for the new worker (not latched on the empty transition)', hist)
    const switched = await page.js(`({
      blocks: document.querySelectorAll('.talk-scroll [data-block-key]').length,
      rows: document.querySelectorAll('.talk-scroll [data-evt-id]').length,
    })`)
    log('after switch:', JSON.stringify(switched))
    check(switched.blocks > 0, 'the switched conversation renders its loaded blocks', switched)

    // The same scope on a fresh reload backfills too, so the switch is no
    // shorter than a reload.
    await page.js(`window.__hist = []`)
    await page.navigate(BASE + '/?talk=' + encodeURIComponent(target))
    await page.waitFor(`!!document.querySelector('.talk-scroll [data-block-key]')`, 20000)
    await page.waitFor(`window.__hist.some(h => h.limit === 40 && h.done)`, 15000)
    await page.wait(1800)
    const reloadHist = await page.js(`window.__hist.filter(h => h.ids).map(h => ({ limit: h.limit, url: h.url, n: h.ids.length }))`)
    log('history after reload:', JSON.stringify(reloadHist))
    check(reloadHist.some(h => h.limit === 40) && reloadHist.some(h => h.limit === 100), 'reload of the same worker loads first page plus backfill', reloadHist)
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
