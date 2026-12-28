// Talk view: history pagination. Covers the auto near-top prefetch (loading
// dots, anchor stability across chunk merges, one page per gesture), the hold
// latch after a page, a fresh wheel gesture re-arming it, repeated pages to
// history exhaustion (strictly older cursors, unique blocks, no stuck loading),
// and the explicit "load earlier" control on a viewport tall enough that the
// loaded timeline still fits (no scrollbar to page with).
//
// Requires a conversation with at least two full older history pages; skips
// (not fails) otherwise.
import {
  WORKER, TALK_DOTS, Skip, openBrowserPage, installHistoryLog, openTalk, requireOlderPages,
  talkSnap, startScrollSampler, stopScrollSampler, mouseMove,
} from '../lib/harness.mjs'

export const meta = { name: 'talk-pagination', description: 'history paging: near-top prefetch, anchor, hold latch, exhaustion, manual load' }

const TALK_BTN = `[...document.querySelectorAll('span')].find(e => e.textContent.trim() === '加载更早的事件')`

async function captureAnchor(page, top) {
  return page.js(`(() => {
    const sc = document.querySelector('.talk-scroll')
    sc.scrollTop = ${top}
    const sr = sc.getBoundingClientRect()
    const ms = [...sc.querySelectorAll('[data-block-key]')]
    const el = ms.find(m => m.getBoundingClientRect().bottom > sr.top + 1) || ms[ms.length - 1]
    return {
      anchor: { key: el.getAttribute('data-block-key'), offset: Math.round((el.getBoundingClientRect().top - sr.top) * 10) / 10 },
      top: Math.round(sc.scrollTop),
      max: Math.round(sc.scrollHeight - sc.clientHeight),
      blocks: ms.length,
      hist: window.__hist.length,
      allKeys: ms.map(m => m.getAttribute('data-block-key')),
    }
  })()`)
}

async function waitReqDone(page, minHist, timeout = 15000) {
  const end = Date.now() + timeout
  while (Date.now() < end) {
    const st = await page.js(`(() => {
      const sc = document.querySelector('.talk-scroll')
      const h = window.__hist[window.__hist.length - 1]
      return {
        hist: window.__hist.length, done: !!(h && h.done), status: h && h.status, limit: h && h.limit,
        dots: ${TALK_DOTS}, blocks: sc ? sc.querySelectorAll('[data-block-key]').length : 0,
        ids: h && h.ids ? h.ids.length : 0,
      }
    })()`)
    if (st.hist >= minHist && st.done && st.status === 200 && !st.dots) return st
    await page.wait(80)
  }
  throw new Error('history page did not settle (hist=' + minHist + ')')
}

async function sawDots(page) {
  for (let i = 0; i < 20; i++) {
    if (await page.js(TALK_DOTS)) return true
    await page.wait(15)
  }
  return false
}

async function dispatchWheelUp(page, x, y) {
  await mouseMove(page, x, y)
  await page.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x, y, deltaX: 0, deltaY: -120 })
}

async function testTalkPagination({ check, log }) {
  log('\n[1] talk timeline pagination')
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installHistoryLog(page)
    await openTalk(page, { settings: { streamingMode: true } })
    await page.wait(1200)
    await requireOlderPages(page, 2, 'talk pagination')

    const base = await talkSnap(page)
    log('  initial: ' + JSON.stringify({ top: base.top, max: base.max, blocks: base.blocks, hist: base.histCount, lastLimit: base.lastHist?.limit }))
    check(base.top >= base.max - 2 && base.jumpBtn === false, 'initial mount pinned to bottom without jump button', { top: base.top, max: base.max })
    check(base.blocks > 0 && base.uniqueBlocks === base.blocks && base.uniqueEvts === base.evts.length, 'initial blocks/rows rendered uniquely', { blocks: base.blocks, evts: base.evts.length })
    // The initial open may preload more than one history page (and dev
    // StrictMode can leave a discarded duplicate in the log), so the cursor
    // the next page starts from is checked against the union of everything
    // the initial pages delivered rather than one particular response.
    const initialIds = await page.js(`(() => {
      const s = new Set()
      for (const h of window.__hist) for (const id of (h.ids || [])) s.add(id)
      return [...s]
    })()`)
    check(initialIds.length > 0, 'initial history responses recorded', { hist: base.histCount, ids: initialIds.length })
    if (initialIds.length === 0) throw new Skip('initial history responses missing ids')

    await page.js(`window.__delayHist = 350`)

    // Fresh gesture re-arms paging after the initial backfill's hold, then a
    // near-top scroll auto-loads exactly one older page.
    const point = await page.js(`(() => { const r = document.querySelector('.talk-scroll').getBoundingClientRect(); return { x: r.left + 12, y: r.top + 200 } })()`)
    await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: point.x, y: point.y, button: 'left', clickCount: 1 })
    await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: point.x, y: point.y, button: 'left', clickCount: 1 })
    const pre1 = await captureAnchor(page, 120)
    check(pre1.top === 120, 'scrolled into near-top prefetch zone', pre1.top)
    await page.js(`document.querySelector('.talk-scroll').dispatchEvent(new Event('scroll', { bubbles: true }))`)
    await page.waitFor(`window.__hist.length > ${pre1.hist}`, 5000)
    const req1 = await page.js(`window.__hist[window.__hist.length - 1]`)
    check(req1.limit === 100 && initialIds.includes(req1.anchor), 'auto page requests limit=100 from an already-loaded older event', { anchor: req1.anchor, limit: req1.limit, initialIds: initialIds.length })
    const dots1 = await sawDots(page)
    check(dots1, 'header loading dots visible while paging')
    await startScrollSampler(page, `'[data-block-key="' + CSS.escape(${JSON.stringify(pre1.anchor.key)}) + '"]'`)
    const st1 = await waitReqDone(page, pre1.hist + 1)
    const samp1 = await stopScrollSampler(page)
    await page.wait(600)
    const s1 = await talkSnap(page)
    const anchor1 = s1.markers.find((m) => m.key === pre1.anchor.key)
    log('  page1: ' + JSON.stringify({ before: { blocks: pre1.blocks, top: pre1.top }, after: { blocks: s1.blocks, top: s1.top, sh: s1.sh }, anchor: { before: pre1.anchor.offset, after: anchor1 && anchor1.top }, sampler: samp1, hist: s1.histCount }))
    check(st1.limit === 100 && st1.ids === 100, 'first older page is a full page', st1)
    check(s1.blocks > pre1.blocks, 'page prepended blocks', { before: pre1.blocks, after: s1.blocks })
    check(s1.uniqueBlocks === s1.blocks && s1.uniqueEvts === s1.evts.length && pre1.allKeys.every((k) => s1.markers.some((m) => m.key === k)), 'page added blocks without duplicates or losses')
    check(!!anchor1 && Math.abs(anchor1.top - pre1.anchor.offset) <= 2, 'anchored block kept its viewport offset', { before: pre1.anchor.offset, after: anchor1 && anchor1.top })
    check(samp1.dev <= 2 && samp1.missing === 0, 'anchor stayed stable while chunks merged', samp1)
    check(s1.top > pre1.top + 1000, 'scrollTop advanced with the prepended height', { before: pre1.top, after: s1.top })
    check(!s1.dots && s1.jumpBtn, 'loading finished and jump-to-bottom is offered while scrolled up', { dots: s1.dots, jumpBtn: s1.jumpBtn })
    check(s1.histCount === pre1.hist + 1, 'no automatic chained page', { before: pre1.hist, after: s1.histCount })

    // Hold latch: a programmatic scroll back to the top without a fresh
    // reader gesture must not page (the viewport stays where it is).
    await page.js(`(() => { const sc = document.querySelector('.talk-scroll'); sc.scrollTop = 0; sc.dispatchEvent(new Event('scroll', { bubbles: true })) })()`)
    await page.wait(700)
    const hold = await talkSnap(page)
    check(hold.histCount === s1.histCount && hold.blocks === s1.blocks && !hold.dots && hold.top === 0, 'hold latch: no page without a fresh gesture', { hist: hold.histCount, blocks: hold.blocks, top: hold.top })

    // A fresh upward wheel at the top pages the next older page.
    const anchor2 = await page.js(`(() => {
      const sc = document.querySelector('.talk-scroll'); const sr = sc.getBoundingClientRect()
      const ms = [...sc.querySelectorAll('[data-block-key]')]
      const el = ms.find(m => m.getBoundingClientRect().bottom > sr.top + 1) || ms[ms.length - 1]
      return { key: el.getAttribute('data-block-key'), offset: Math.round((el.getBoundingClientRect().top - sr.top) * 10) / 10 }
    })()`)
    await dispatchWheelUp(page, point.x, point.y)
    await page.waitFor(`window.__hist.length > ${hold.histCount}`, 5000)
    const req2 = await page.js(`window.__hist[window.__hist.length - 1]`)
    check(req2.limit === 100 && req2.anchor < req1.anchor, 'fresh wheel gesture requests the next older page', { prev: req1.anchor, next: req2.anchor })
    const dots2 = await sawDots(page)
    await startScrollSampler(page, `'[data-block-key="' + CSS.escape(${JSON.stringify(anchor2.key)}) + '"]'`)
    const st2 = await waitReqDone(page, hold.histCount + 1)
    const samp2 = await stopScrollSampler(page)
    await page.wait(500)
    const s2 = await talkSnap(page)
    const anchor2After = s2.markers.find((m) => m.key === anchor2.key)
    log('  page2 (wheel): ' + JSON.stringify({ st: { ids: st2.ids }, blocks: s2.blocks, top: s2.top, anchor: { before: anchor2.offset, after: anchor2After && anchor2After.top }, sampler: samp2, dots2 }))
    check(dots2, 'wheel-triggered page shows loading dots')
    check(st2.ids === 100, 'second older page is a full page', st2)
    check(s2.blocks > hold.blocks && s2.uniqueBlocks === s2.blocks && s2.uniqueEvts === s2.evts.length, 'wheel page prepended unique blocks')
    check(!!anchor2After && Math.abs(anchor2After.top - anchor2.offset) <= 2 && samp2.dev <= 2 && samp2.missing === 0, 'wheel page kept its anchored block in place', { before: anchor2.offset, after: anchor2After && anchor2After.top, sampler: samp2 })
    check(s2.histCount === hold.histCount + 1, 'wheel page did not chain another page', s2.histCount)

    // Keep paging with fresh wheel gestures until history runs out (or a cap).
    let exhausted = false
    let lastPartial = false
    let pagesLoaded = 2
    for (let i = 0; i < 6; i++) {
      const pre = await captureAnchor(page, 0)
      await page.js(`document.querySelector('.talk-scroll').dispatchEvent(new Event('scroll', { bubbles: true }))`)
      await page.wait(120)
      const beforeCount = await page.js(`window.__hist.length`)
      await dispatchWheelUp(page, point.x, point.y)
      let advanced = false
      for (let k = 0; k < 10; k++) {
        if (await page.js(`window.__hist.length > ${beforeCount}`)) { advanced = true; break }
        await page.wait(100)
      }
      if (!advanced) {
        await page.wait(400)
        const fin = await talkSnap(page)
        check(fin.histCount === beforeCount && fin.blocks === pre.blocks && !fin.dots && !fin.manualBtn, 'exhausted pager stops requesting and shows no stuck loading', { hist: fin.histCount, blocks: fin.blocks, dots: fin.dots, manual: fin.manualBtn })
        exhausted = true
        break
      }
      const hist = await page.js(`window.__hist.slice(-2).map(h => ({ limit: h.limit, anchor: h.anchor }))`)
      const reqN = hist[1]
      check(reqN.limit === 100 && reqN.anchor < hist[0].anchor, `page ${pagesLoaded + 1} cursor moves strictly older`, { prev: hist[0].anchor, next: reqN.anchor })
      await sawDots(page)
      await startScrollSampler(page, `'[data-block-key="' + CSS.escape(${JSON.stringify(pre.anchor.key)}) + '"]'`)
      const stN = await waitReqDone(page, beforeCount + 1)
      const sampN = await stopScrollSampler(page)
      await page.wait(300)
      const sN = await talkSnap(page)
      if (sN.blocks <= pre.blocks) {
        // A full page whose events were all filtered/non-visible: the pager
        // reports nothing merged and marks the store exhausted.
        await page.wait(400)
        const fin = await talkSnap(page)
        check(stN.ids === 100 && !fin.dots && fin.histCount === beforeCount + 1, `page ${pagesLoaded + 1} empty merge ends paging cleanly`, { ids: stN.ids, fin: { hist: fin.histCount, dots: fin.dots } })
        exhausted = true
        break
      }
      const anchorN = sN.markers.find((m) => m.key === pre.anchor.key)
      log(`  page${pagesLoaded + 1}: ` + JSON.stringify({ ids: stN.ids, blocks: sN.blocks, top: sN.top, anchor: { before: pre.anchor.offset, after: anchorN && anchorN.top }, sampler: sampN }))
      check(sN.blocks > pre.blocks && sN.uniqueBlocks === sN.blocks && sN.uniqueEvts === sN.evts.length, `page ${pagesLoaded + 1} prepended unique blocks`, { before: pre.blocks, after: sN.blocks })
      check(!!anchorN && Math.abs(anchorN.top - pre.anchor.offset) <= 2 && sampN.dev <= 2 && sampN.missing === 0, `page ${pagesLoaded + 1} anchored block stayed in place`, { before: pre.anchor.offset, after: anchorN && anchorN.top, sampler: sampN })
      check(sN.histCount === beforeCount + 1, `page ${pagesLoaded + 1} did not chain`, sN.histCount)
      if (stN.ids < 100) lastPartial = true
      pagesLoaded++
    }
    if (!exhausted && !lastPartial) log(`  note: paging capped at ${pagesLoaded} pages before history ended`)

    // Audit every rendered block/row against the union of loaded history pages.
    const audit = await page.js(`(() => {
      const ids = new Set()
      for (const h of window.__hist) for (const id of (h.ids || [])) ids.add(id)
      const sc = document.querySelector('.talk-scroll')
      const markers = [...sc.querySelectorAll('[data-block-key]')].map(el => el.getAttribute('data-block-key'))
      const evts = [...sc.querySelectorAll('[data-evt-id]')].map(el => el.getAttribute('data-evt-id'))
      const tokenOf = (key) => { const m = /^(?:row|run):([^:]+)/.exec(key); return m ? m[1] : key }
      // An open tail run uses a synthetic 'run:end:...' key instead of an event id.
      const missingTokens = markers.map(tokenOf).filter(id => id !== 'end' && !ids.has(id))
      const missingEvts = evts.filter(id => !ids.has(id))
      const last = window.__hist[window.__hist.length - 1]
      return { pages: window.__hist.length, union: ids.size, missingTokens: missingTokens.slice(0, 5), missingEvts: missingEvts.slice(0, 5), lastCount: last && last.ids ? last.ids.length : null }
    })()`)
    const finalSnap = await talkSnap(page)
    log('  audit: ' + JSON.stringify(audit))
    check(finalSnap.uniqueBlocks === finalSnap.blocks && finalSnap.uniqueEvts === finalSnap.evts.length, 'final timeline has no duplicate blocks or rows', { blocks: finalSnap.blocks, evts: finalSnap.evts.length })
    check(audit.missingTokens.length === 0 && audit.missingEvts.length === 0, 'every rendered block/row came from a loaded history page', audit)

    if (exhausted) {
      // Another fresh wheel at the top must be a no-op.
      const beforeEx = await talkSnap(page)
      await captureAnchor(page, 0)
      await dispatchWheelUp(page, point.x, point.y)
      await page.wait(600)
      const afterEx = await talkSnap(page)
      check(afterEx.histCount === beforeEx.histCount && afterEx.blocks === beforeEx.blocks && !afterEx.dots && !afterEx.manualBtn, 'exhausted: wheel at the top is a no-op with no stuck loading', { hist: afterEx.histCount, blocks: afterEx.blocks })
    }

    // Jump back to the bottom after paging.
    await page.js(`document.querySelector('.scroll-bottom-primary')?.click()`)
    await page.wait(1000)
    const endSnap = await talkSnap(page)
    check(endSnap.max - endSnap.top <= 2 && !endSnap.jumpBtn, 'jump-to-bottom re-pins after paging', { top: endSnap.top, max: endSnap.max, btn: endSnap.jumpBtn })
  } finally {
    await page.close()
  }
}

async function testManualLoad({ check, log }) {
  log('\n[2] talk manual load-earlier control (viewport tall enough that the loaded timeline fits)')
  const page = await openBrowserPage({ width: 1440, height: 120000 })
  try {
    await installHistoryLog(page)
    await openTalk(page, { settings: { streamingMode: true } })
    await page.wait(1000)
    await requireOlderPages(page, 3, 'manual load-earlier')
    let btnShown = true
    try {
      await page.waitFor(`!!(${TALK_BTN})`, 10000)
    } catch { btnShown = false }
    if (!btnShown) throw new Skip('timeline does not fit the 120000px test viewport or the manual control is not offered by this data')
    await page.wait(300)
    const before = await talkSnap(page)
    log('  before: ' + JSON.stringify({ top: before.top, max: before.max, blocks: before.blocks, manualBtn: before.manualBtn, hist: before.histCount }))
    check(before.blocks > 0 && before.manualBtn, 'manual load-earlier control shown on a fitted timeline')
    check(before.top === 0 && before.max <= 1, 'fitted timeline has no scroll range', { top: before.top, max: before.max })
    const anchorBefore = await page.js(`(() => {
      const sc = document.querySelector('.talk-scroll'); const sr = sc.getBoundingClientRect()
      const el = sc.querySelector('[data-block-key]')
      return { key: el.getAttribute('data-block-key'), offset: Math.round((el.getBoundingClientRect().top - sr.top) * 10) / 10 }
    })()`)
    await page.js(`window.__delayHist = 250`)

    // Click the explicit control page by page. The control stays while the
    // loaded timeline still fits the tall viewport and hides as soon as a page
    // pushes it past the fold; each click loads exactly one page.
    let cur = before
    let clicks = 0
    for (let i = 0; i < 3; i++) {
      const btnPoint = await page.js(`(() => { const el = ${TALK_BTN}; const r = el.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
      if (!btnPoint || !btnPoint.x) break
      await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: btnPoint.x, y: btnPoint.y })
      await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: btnPoint.x, y: btnPoint.y, button: 'left', clickCount: 1 })
      await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: btnPoint.x, y: btnPoint.y, button: 'left', clickCount: 1 })
      await page.waitFor(`window.__hist.length > ${cur.histCount}`, 5000)
      const req = await page.js(`window.__hist[window.__hist.length - 1]`)
      const dots = await sawDots(page)
      const st = await waitReqDone(page, cur.histCount + 1)
      await page.wait(500)
      const after = await talkSnap(page)
      const anchorAfter = await page.js(`(() => {
        const sc = document.querySelector('.talk-scroll'); const sr = sc.getBoundingClientRect()
        const el = document.querySelector('[data-block-key="' + CSS.escape(${JSON.stringify(anchorBefore.key)}) + '"]')
        return el ? Math.round((el.getBoundingClientRect().top - sr.top) * 10) / 10 : null
      })()`)
      clicks++
      log(`  manual page${clicks}: ` + JSON.stringify({ before: { blocks: cur.blocks, max: cur.max }, after: { blocks: after.blocks, max: after.max, top: after.top, unique: after.uniqueBlocks }, manualBtn: after.manualBtn, dots, req: req.limit, st: st.limit, hist: after.histCount, anchor: { before: anchorBefore.offset, after: anchorAfter } }))
      check(dots, `manual page ${clicks} shows the loading dots`)
      check(req.limit === 100 && st.limit === 100, `manual page ${clicks} fetches limit=100`, req.limit)
      check(after.blocks > cur.blocks && after.uniqueBlocks === after.blocks && after.uniqueEvts === after.evts.length, `manual page ${clicks} prepended unique blocks`, { before: cur.blocks, after: after.blocks })
      check(after.blocks > 0 && anchorAfter !== null, `manual page ${clicks} kept the previously loaded blocks in the timeline`, { anchor: anchorAfter })
      check(!after.dots && after.histCount === cur.histCount + 1, `manual page ${clicks} settled without chaining`, { hist: after.histCount, dots: after.dots })
      check((after.manualBtn) === (after.max <= 1), `manual page ${clicks} control visibility matches whether the list still fits`, { manualBtn: after.manualBtn, max: after.max })
      cur = after
      if (!after.manualBtn) break
    }
    check(clicks >= 1, 'at least one manual page was loaded', clicks)
    if (cur.manualBtn) throw new Skip('manual paging did not overflow the fitted timeline within 3 older pages on this project')
    check(!cur.manualBtn && cur.max > 1, 'after manual paging pushed the list past the fold the control hides and the list scrolls', { manualBtn: cur.manualBtn, max: cur.max, clicks })
    // Once the list fits no more and scrolls, the manual control does not come back.
    await page.wait(500)
    const settled = await talkSnap(page)
    check(!settled.manualBtn && settled.max > 1, 'manual control stays hidden after the page settles', { manualBtn: settled.manualBtn, max: settled.max })
  } finally {
    await page.close()
  }
}

export default async function run(ctx) {
  await testTalkPagination(ctx)
  await testManualLoad(ctx)
}
