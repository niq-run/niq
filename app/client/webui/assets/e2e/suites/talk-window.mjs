// Talk view live-window trim (the "裁切" cap in useTimelineStream).
//
// 1. While following, durable overflow past the window (600) trims the oldest
//    events down to ~300, still pinned at the bottom, without auto-fetching
//    history.
// 2. A burst of live stream deltas (which render as one live block, not rows)
//    must NOT count toward the window and must not push durable history out.
// 3. When the terminal response lands the live block hands off to the
//    committed row, and late deltas for the finalized trace are dead on
//    arrival (no visible change).
// 4. Durable overflow still trims afterwards, so the cap itself keeps working.
// Synthetic durable rows are `timer.timeout` cards (visible, cheap, no
// markdown), stamped after the loaded history.
import {
  WORKER, openBrowserPage, installSseInjection, installHistoryLog, openTalk, talkSnap, talkGap,
} from '../lib/harness.mjs'

export const meta = { name: 'talk-window', description: 'live-window trim: delta frames never push durable history out; durable overflow still trims' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installSseInjection(page)
    await installHistoryLog(page)
    await openTalk(page, { settings: { streamingMode: true } })
    await page.wait(1000)
    const base = await talkSnap(page)
    check(base.top >= base.max - 2 && !base.jumpBtn, 'initial view is pinned to the bottom', { top: base.top, max: base.max })
    const histBase = base.histCount
    log('base:', JSON.stringify({ blocks: base.blocks, evts: base.evts.length, hist: histBase }))

    const keysNow = () => page.js(`[...document.querySelectorAll('.talk-scroll [data-block-key]')].map(e => e.getAttribute('data-block-key'))`)
    const inject = (evts) => page.js(`(() => { for (const e of ${JSON.stringify(evts)}) window.__injectEvt(e) })()`)

    // ── 1. Durable overflow trims while following ──
    const t0 = Date.now() + 60000
    const durable = Array.from({ length: 640 }, (_, i) => ({
      id: 'win-' + String(i).padStart(4, '0'), type: 'timer.timeout', worker_id: WORKER, target_worker_id: '',
      timestamp: t0 + i, trace_id: '', payload: { caller_id: WORKER },
    }))
    await inject(durable)
    await page.waitFor(`(() => {
      const keys = [...document.querySelectorAll('.talk-scroll [data-block-key]')].map(e => e.getAttribute('data-block-key'))
      return keys.includes('row:win-0639') && !keys.includes('row:win-0000')
    })()`, 20000)
    await page.wait(900)
    const trimmed = await talkSnap(page)
    const gapTrimmed = await talkGap(page)
    const keptKeys = trimmed.markers.map((m) => m.key)
    const winKept = keptKeys.filter((k) => k.startsWith('row:win-')).length
    log('after durable overflow:', JSON.stringify({ blocks: trimmed.blocks, winKept, top: trimmed.top, max: trimmed.max, gap: gapTrimmed, hist: trimmed.histCount }))
    check(trimmed.blocks < base.blocks + 640 - 150 && trimmed.blocks > 200, 'durable overflow past the cap trims the oldest events', { before: base.blocks, wouldBe: base.blocks + 640, after: trimmed.blocks })
    check(keptKeys.includes('row:win-0639') && !keptKeys.includes('row:win-0000') && !keptKeys.includes('row:win-0100'), 'trim keeps the newest durable rows and drops the oldest', { winKept })
    check(winKept >= 300 && winKept < 600, 'trimmed durable window is near trimLow, not trimHigh', winKept)
    check(gapTrimmed <= 2 && !trimmed.jumpBtn, 'trim while following stays pinned at the bottom', { gap: gapTrimmed, jumpBtn: trimmed.jumpBtn })
    check(trimmed.histCount === histBase, 'trim does not auto-fetch older history back', { before: histBase, after: trimmed.histCount })
    const firstKept = keptKeys[0]

    // ── 2. A long live stream of deltas must not trim durable history ──
    const D = 360
    const trace = 'win-trace'
    const startEvt = { id: 'win-start', type: 'reason.start', worker_id: WORKER, target_worker_id: '', timestamp: t0 + 1000, trace_id: trace, payload: {} }
    const deltas = Array.from({ length: D }, (_, i) => ({
      id: 'win-d' + String(i).padStart(4, '0'), type: 'reason.text_delta', worker_id: WORKER, target_worker_id: '',
      timestamp: t0 + 1001 + i, trace_id: trace, payload: { delta: '窗口增量' + i + ' ' },
    }))
    await inject([startEvt, ...deltas])
    await page.wait(900)
    const live = await talkSnap(page)
    const keptSet = new Set(keptKeys)
    const liveKeys = new Set(live.markers.map((m) => m.key))
    const missingWhileLive = [...keptSet].filter((k) => !liveKeys.has(k))
    const liveTail = await page.js(`[...document.querySelectorAll('.stream-text-content')].some(el => (el.innerText || '').includes('窗口增量${D - 1}'))`)
    log('while streaming deltas:', JSON.stringify({ blocks: live.blocks, before: trimmed.blocks, missing: missingWhileLive.length, liveTail, hist: live.histCount }))
    check(missingWhileLive.length === 0, 'delta burst did not push any durable row out of the window', { missing: missingWhileLive.slice(0, 5) })
    check(liveKeys.has('row:stream-response-' + trace), 'live answer occupies its provisional block')
    check(liveTail, 'live streamed text is rendered during the burst')
    // A live project can interleave real events, so assert no durable block
    // was lost (and the block count did not shrink) rather than an exact +2.
    check(live.blocks >= trimmed.blocks && live.blocks <= trimmed.blocks + 4, 'delta burst added only the run/live blocks (no trim)', { before: trimmed.blocks, after: live.blocks })
    check((await talkGap(page)) <= 2 && !live.jumpBtn, 'still pinned at the bottom while the deltas stream', { gap: await talkGap(page) })

    // ── 3. Terminal response retires the live block and its deltas ──
    const respEvt = {
      id: 'win-resp', type: 'reason.response', worker_id: WORKER, target_worker_id: '', timestamp: t0 + 2000, trace_id: trace,
      payload: { content: ['窗口测试最终回复'], meta: { duration_ms: 500, tool_calls: 0 } },
    }
    await inject([respEvt])
    await page.wait(900)
    const done = await talkSnap(page)
    const doneKeys = new Set(done.markers.map((m) => m.key))
    const missingAfter = [...keptSet].filter((k) => !doneKeys.has(k))
    const doneInfo = await page.js(`(() => ({
      finalText: document.body.innerText.includes('窗口测试最终回复'),
      liveDeltaGone: !document.body.innerText.includes('窗口增量'),
    }))()`)
    log('after terminal:', JSON.stringify({ blocks: done.blocks, missing: missingAfter.length, doneInfo, hist: done.histCount }))
    check(missingAfter.length === 0, 'finalizing the reply did not trim durable rows', { missing: missingAfter.slice(0, 5) })
    check(doneKeys.has('row:win-resp') && !doneKeys.has('row:stream-response-' + trace), 'committed response replaces the provisional live block', { hasResp: doneKeys.has('row:win-resp') })
    check(doneInfo.finalText && doneInfo.liveDeltaGone, 'committed answer shown and live delta text retired', doneInfo)
    check(done.blocks >= trimmed.blocks && done.blocks <= trimmed.blocks + 4, 'finalize keeps the durable window (no trim) and swaps in the response row', { before: trimmed.blocks, after: done.blocks })
    check((await talkGap(page)) <= 2 && !done.jumpBtn, 'stays pinned after the terminal response')
    check(done.histCount === histBase, 'no history backfill was triggered by the stream or trim', { before: histBase, after: done.histCount })

    // ── 3b. Late deltas for the finalized trace are dead on arrival ──
    const lateDeltas = Array.from({ length: 50 }, (_, i) => ({
      id: 'win-late' + i, type: 'reason.text_delta', worker_id: WORKER, target_worker_id: '',
      timestamp: t0 + 2100 + i, trace_id: trace, payload: { delta: '死帧增量' + i + ' ' },
    }))
    await inject(lateDeltas)
    await page.wait(500)
    const late = await talkSnap(page)
    const lateKeys = new Set(late.markers.map((m) => m.key))
    const lateText = await page.js(`document.body.innerText.includes('死帧增量')`)
    check(late.blocks >= done.blocks && [...doneKeys].every((k) => lateKeys.has(k)), 'late deltas after the terminal add no live block and remove nothing', { before: done.blocks, after: late.blocks })
    check(!lateText, 'late deltas after the terminal render no live text')

    // ── 4. Durable overflow trims again (the cap still works) ──
    const durable2 = Array.from({ length: 160 }, (_, i) => ({
      id: 'win2-' + String(i).padStart(4, '0'), type: 'timer.timeout', worker_id: WORKER, target_worker_id: '',
      timestamp: t0 + 3000 + i, trace_id: '', payload: { caller_id: WORKER },
    }))
    await inject(durable2)
    await page.waitFor(`(() => {
      const keys = [...document.querySelectorAll('.talk-scroll [data-block-key]')].map(e => e.getAttribute('data-block-key'))
      return keys.includes('row:win2-0159') && !keys.includes(${JSON.stringify(firstKept)})
    })()`, 20000)
    await page.wait(900)
    const trimmed2 = await talkSnap(page)
    const keys2 = new Set(trimmed2.markers.map((m) => m.key))
    log('after second durable overflow:', JSON.stringify({ blocks: trimmed2.blocks, top: trimmed2.top, max: trimmed2.max, hist: trimmed2.histCount }))
    check(keys2.has('row:win2-0159') && !keys2.has(firstKept), 'second durable overflow trims the oldest durable window again', { firstKept, blocks: trimmed2.blocks })
    check(keys2.has('row:win-resp') && keys2.has('row:stream-response-win-trace') === false, 'recent committed response survives the second trim', { hasResp: keys2.has('row:win-resp') })
    check(trimmed2.blocks > 200 && trimmed2.blocks < 420, 'second trim lands near trimLow durable rows', trimmed2.blocks)
    check((await talkGap(page)) <= 2 && !trimmed2.jumpBtn && trimmed2.histCount === histBase, 'second trim stays pinned and does not auto-fetch history', { gap: await talkGap(page), hist: trimmed2.histCount, before: histBase })
  } finally {
    await page.close()
  }
}
