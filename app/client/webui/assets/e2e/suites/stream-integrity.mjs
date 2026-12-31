// Talk view: live-stream event integrity. Synthetic SSE events verify the
// client's merge rules end-to-end: duplicate ids are ignored (even if the same
// frame is redelivered), housekeeping noise and delivery receipts never become
// rows, a genuinely out-of-order event is inserted by (timestamp, id), and a
// live trace hands off cleanly to its committed rows when the terminal events
// arrive (no duplicated or orphaned live blocks).
import {
  WORKER, openBrowserPage, installSseInjection, openTalk,
} from '../lib/harness.mjs'

export const meta = { name: 'stream-integrity', description: 'live merge rules: dedupe, ordering, noise filtering, live→committed handoff' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installSseInjection(page)
    await openTalk(page, { settings: { streamingMode: true } })
    const baseT = Date.now() + 5000
    // Sends one envelope through every live EventSource's onmessage handler.
    const send = (evt) => page.js(`window.__injectEvt(${JSON.stringify(evt)})`)
    const env = (id, type, ts, extra = {}) => ({
      id, type, worker_id: WORKER, target_worker_id: '', timestamp: ts, trace_id: 'trace-int', payload: {}, ...extra,
    })
    const countText = (text) => page.js(`(() => document.body.innerText.split(${JSON.stringify(text)}).length - 1)()`)
    const rowCount = (id) => page.js(`document.querySelectorAll('[data-evt-id="' + CSS.escape(${JSON.stringify(id)}) + '"]').length`)
    const blocks = () => page.js(`[...document.querySelectorAll('[data-block-key]')].map(e => e.getAttribute('data-block-key'))`)

    const baseBlocks = await blocks()
    const baseStreams = await page.js(`document.querySelectorAll('.stream-text-content').length`)
    log('baseline:', JSON.stringify({ blocks: baseBlocks.length, streamTexts: baseStreams }))

    // 1. Duplicate event id: the second delivery is dropped by the seen-set.
    const dupEvt = env('dup-in', 'worker.input', baseT + 1, {
      worker_id: 'user', target_worker_id: WORKER, trace_id: 'trace-dup', payload: { content: [{ type: 'text', text: '去重测试文本' }] },
    })
    await send(dupEvt)
    await page.wait(350)
    check((await rowCount('dup-in')) === 1 && (await blocks()).includes('row:dup-in'), 'targeted input renders as one row')
    check((await countText('去重测试文本')) === 1, 'targeted input text is shown once')
    await send(dupEvt)
    await send({ ...dupEvt, payload: { content: [{ type: 'text', text: '去重测试文本' }] } })
    await page.wait(350)
    check((await rowCount('dup-in')) === 1 && (await countText('去重测试文本')) === 1, 'redelivered event id is ignored (no duplicate row or text)', { rows: await rowCount('dup-in'), texts: await countText('去重测试文本') })
    check((await blocks()).filter((k) => k === 'row:dup-in').length === 1, 'duplicate delivery adds no second block marker')

    // 2. Housekeeping noise and delivery receipts never become rows.
    await send(env('wd-1', 'worker.input', baseT + 2, {
      request_id: 'niq_wd_watchdog', trace_id: 'trace-wd', payload: { content: [{ type: 'text', text: '看门狗噪声不应出现' }] },
    }))
    await send(env('wd-2', 'reason.start', baseT + 3, { request_id: 'niq_wd_watchdog', trace_id: 'trace-wd' }))
    await send({ id: 'ev-del-1', type: 'event.delivered', worker_id: 'bus', target_worker_id: '', timestamp: baseT + 4, trace_id: '', payload: { event_id: 'dup-in', recipients: [WORKER] } })
    await page.wait(350)
    check((await rowCount('wd-1')) === 0 && (await countText('看门狗噪声不应出现')) === 0, 'watchdog noise events are not rendered')
    check((await rowCount('ev-del-1')) === 0, 'event.delivered receipts are not rendered as rows')
    const noiseMarkers = await blocks()
    check(!noiseMarkers.some((k) => k.includes('wd-1') || k.includes('wd-2') || k.includes('ev-del-1')), 'noise and receipts add no block markers', noiseMarkers.slice(-5))

    // 3. Out-of-order arrival is merged by (timestamp, id).
    //    Sent: input at T+30, then a response stamped T+20 — the response must
    //    sort before the input even though it arrived last.
    await send(env('oo-in', 'worker.input', baseT + 30, {
      worker_id: 'user', target_worker_id: WORKER, trace_id: 'trace-oo-in', payload: { content: [{ type: 'text', text: '乱序输入-乙' }] },
    }))
    await page.wait(200)
    await send(env('oo-resp', 'reason.response', baseT + 20, {
      trace_id: 'trace-oo-resp', payload: { content: ['乱序回复-甲'], meta: { duration_ms: 10, tool_calls: 0 } },
    }))
    await page.wait(450)
    const order = await page.js(`(() => {
      const a = document.querySelector('[data-evt-id="oo-resp"]')
      const b = document.querySelector('[data-evt-id="oo-in"]')
      if (!a || !b) return { found: false }
      return { found: true, respBeforeInput: !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) }
    })()`)
    log('out-of-order:', JSON.stringify(order))
    check(order.found && order.respBeforeInput, 'out-of-order event is inserted at its sorted position', order)
    check((await countText('乱序输入-乙')) === 1 && (await countText('乱序回复-甲')) === 1, 'both out-of-order rows rendered exactly once')

    // 4. Live trace → committed rows handoff: thinking and text deltas stream
    //    as provisional blocks, then terminal events replace them with the
    //    committed thinking/response rows without leaving a live duplicate.
    const streamsBefore = await page.js(`document.querySelectorAll('.stream-text-content').length`)
    const tr = 'trace-int-handoff'
    await send(env('ho-start', 'reason.start', baseT + 40, { trace_id: tr }))
    await send(env('ho-th-d', 'reason.thinking_delta', baseT + 41, { trace_id: tr, payload: { delta: '正在思考-int-流式中' } }))
    await send(env('ho-tx-d', 'reason.text_delta', baseT + 42, { trace_id: tr, payload: { delta: '正在回答-int-流式中' } }))
    await page.wait(400)
    const liveMid = await page.js(`(() => ({
      thinking: document.body.innerText.includes('正在思考-int-流式中'),
      answer: document.body.innerText.includes('正在回答-int-流式中'),
      streams: document.querySelectorAll('.stream-text-content').length,
      liveRespBlock: [...document.querySelectorAll('[data-block-key]')].some(e => e.getAttribute('data-block-key') === 'row:stream-response-${tr}'),
    }))()`)
    log('live mid-stream:', JSON.stringify(liveMid))
    check(liveMid.thinking && liveMid.answer, 'live thinking and answer deltas render while streaming', liveMid)
    check(liveMid.liveRespBlock, 'live answer has a provisional block', liveMid)
    // The live project may receive real events concurrently, so only assert at
    // least the two synthetic live blocks (>=) rather than an exact total.
    check(liveMid.streams >= streamsBefore + 2, 'live thinking and answer mount two provisional streaming text blocks', { before: streamsBefore, live: liveMid.streams })

    await send(env('ho-th', 'reason.thinking', baseT + 43, {
      trace_id: tr, payload: { content: ['正在思考-int-流式中（完整）'] },
    }))
    await send(env('ho-resp', 'reason.response', baseT + 44, {
      trace_id: tr, payload: { content: ['最终回答-int-完整'], meta: { duration_ms: 500, tool_calls: 0 } },
    }))
    await page.wait(700)
    const liveAfter = await page.js(`(() => {
      const texts = [...document.querySelectorAll('.stream-text-content')].map(el => el.innerText || '')
      return {
        liveRespBlock: [...document.querySelectorAll('[data-block-key]')].some(e => e.getAttribute('data-block-key') === 'row:stream-response-${tr}'),
        committedResp: document.querySelectorAll('[data-evt-id="ho-resp"]').length,
        finalText: document.body.innerText.includes('最终回答-int-完整'),
        thinkingText: document.body.innerText.includes('正在思考-int-流式中（完整）'),
        partialBlocks: texts.filter(x => x.includes('正在回答-int-流式中')).length,
        finalBlocks: texts.filter(x => x.includes('最终回答-int-完整')).length,
        committedThinkingBlocks: texts.filter(x => x.includes('正在思考-int-流式中（完整）')).length,
      }
    })()`)
    log('after handoff:', JSON.stringify(liveAfter))
    check(!liveAfter.liveRespBlock && liveAfter.committedResp === 1, 'terminal events replace the live rows with the committed response row', liveAfter)
    check(liveAfter.finalText && liveAfter.thinkingText, 'committed thinking and final answer are rendered')
    check(liveAfter.partialBlocks === 0, 'stale live streaming text is gone after finalization (live block removed)', liveAfter)
    check(liveAfter.finalBlocks === 1 && liveAfter.committedThinkingBlocks === 1, 'committed thinking and answer each render in exactly one streaming block (no live duplicate)', liveAfter)
    const finalMarkers = await blocks()
    check(finalMarkers.includes('row:ho-resp') && !finalMarkers.includes('row:stream-response-' + tr), 'block markers reflect committed rows only', { hasResp: finalMarkers.includes('row:ho-resp') })
  } finally {
    await page.close()
  }
}
