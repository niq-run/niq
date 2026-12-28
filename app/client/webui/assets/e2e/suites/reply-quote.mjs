// Reply quote block (the input message quoted above a response):
// 1. the quoted input is rendered as normal upright text, not italic;
// 2. picking a different message in 切换消息 updates the quote block above the
//    reply (body + sender + jump target) to that message, and choosing 自动
//    restores the default trigger.
import {
  WORKER, openBrowserPage, installSseInjection, openTalk, eventFactory,
} from '../lib/harness.mjs'

export const meta = { name: 'reply-quote', description: 'reply quote block upright text; switching the start message updates the quote' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installSseInjection(page)
    await openTalk(page, { settings: { streamingMode: true } })
    const mk = eventFactory()
    const input = (id, trace, text) => mk(id, 'worker.input', 'user', {
      trace_id: trace, target_worker_id: WORKER, recipients: [WORKER],
      payload: { content: [{ type: 'text', text }], input_mode: 'append' },
    })
    // A deterministic turn at the tail: two earlier human inputs (甲, 乙), then
    // a terminal reply whose default trace trigger is 乙. The picker therefore
    // offers 甲 as an earlier message that can be switched to.
    const events = [
      input('q-a', 'trace-qa', '引用起点甲-A'),
      input('q-b', 'trace-qb', '引用起点乙-B'),
      mk('q-start', 'reason.start', WORKER, { trace_id: 'trace-qb', payload: {} }),
      mk('q-resp', 'reason.response', WORKER, {
        trace_id: 'trace-qb',
        payload: { content: ['引用测试回复正文'], meta: { duration_ms: 200, ttft_ms: 50, tool_calls: 0 } },
      }),
      mk('q-end', 'reason.end', WORKER, {
        trace_id: 'trace-qb',
        payload: {
          stop_reason: 'stop', worker_id: WORKER,
          meta: { usage: { input_tokens: 1000, output_tokens: 200, total_tokens: 1200, cache_read_tokens: 500, cache_hit_percent: 50, model: 'test-model', context_window: 10000 } },
        },
      }),
    ]
    await page.js(`(() => { for (const e of ${JSON.stringify(events)}) window.__injectEvt(e) })()`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="q-resp"] [data-response-quote]')`, 8000)
    await page.wait(500)

    const quote = () => page.js(`(() => {
      const row = document.querySelector('[data-evt-id="q-resp"]')
      const q = row ? row.querySelector('[data-response-quote]') : null
      if (!q) return null
      const cs = getComputedStyle(q)
      const pick = [...q.querySelectorAll('span')].find(e => e.textContent.trim() === '切换消息')
      const italicDescendant = [...q.querySelectorAll('*')].some(e => getComputedStyle(e).fontStyle === 'italic')
      return {
        evtId: q.getAttribute('data-quote-evt-id'),
        text: (q.innerText || '').replace(/\\s+/g, ' ').trim(),
        fontStyle: cs.fontStyle,
        italicDescendant,
        canPick: !!pick,
        hasJump: [...q.querySelectorAll('[role="button"]')].some(e => e.textContent.trim() === '回到消息'),
      }
    })()`)

    const openPicker = async () => {
      const clicked = await page.js(`(() => {
        const q = document.querySelector('[data-evt-id="q-resp"] [data-response-quote]')
        const el = [...q.querySelectorAll('span')].find(e => e.textContent.trim() === '切换消息')
        if (!el) return false
        el.click()
        return true
      })()`)
      if (!clicked) return null
      await page.wait(300)
      return page.js(`[...document.querySelectorAll('[role="listbox"] [role="option"]')].map(e => e.textContent.replace(/\\s+/g, ' ').trim())`)
    }
    const pickOption = async (needle) => {
      const done = await page.js(`(() => {
        const opt = [...document.querySelectorAll('[role="listbox"] [role="option"]')].find(e => (e.textContent || '').includes(${JSON.stringify(needle)}))
        if (!opt) return false
        opt.click()
        return true
      })()`)
      if (done) await page.wait(500)
      return done
    }

    // 1. Default quote: the trace's trigger (乙), rendered upright (no italics
    // anywhere in the block).
    const q0 = await quote()
    log('default quote:', JSON.stringify(q0))
    check(!!q0 && q0.evtId === 'q-b', 'default quote points at the trace trigger', q0)
    check(!!q0 && q0.text.includes('引用起点乙-B') && q0.text.includes('@user'), 'default quote shows the trigger sender and body', q0 && q0.text)
    check(!!q0 && q0.fontStyle === 'normal' && !q0.italicDescendant, 'quote block text is upright (not italic)', q0 && { fontStyle: q0.fontStyle, italicDescendant: q0.italicDescendant })
    check(!!q0 && q0.canPick && q0.hasJump, 'a switchable quote offers 切换消息 and 回到消息', q0 && { canPick: q0.canPick, hasJump: q0.hasJump })

    // 2. Switch to the earlier message 甲: the quote block must show 甲.
    const opts = await openPicker()
    log('picker options:', JSON.stringify(opts))
    check(!!opts && opts.length >= 2 && opts[0].includes('自动') && opts.some((o) => o.includes('引用起点甲-A')), '切换消息 lists 自动 and the earlier message', opts)
    check(await pickOption('引用起点甲-A'), 'picked the earlier message 甲')
    const q1 = await quote()
    log('after switch to 甲:', JSON.stringify(q1))
    check(!!q1 && q1.evtId === 'q-a', 'quote jump target follows the switched message', q1 && q1.evtId)
    check(!!q1 && q1.text.includes('引用起点甲-A') && !q1.text.includes('引用起点乙-B'), 'quote block shows the switched message body instead of the default trigger', q1 && q1.text)
    check(!!q1 && q1.fontStyle === 'normal' && !q1.italicDescendant, 'switched quote is still upright text', q1 && { fontStyle: q1.fontStyle, italicDescendant: q1.italicDescendant })

    // 3. Back to 自动: the default trigger (乙) returns.
    const opts2 = await openPicker()
    check(!!opts2 && opts2.length >= 2, 'picker reopens after a switch', opts2)
    check(await pickOption('自动'), 'picked 自动')
    const q2 = await quote()
    log('after back to 自动:', JSON.stringify(q2))
    check(!!q2 && q2.evtId === 'q-b' && q2.text.includes('引用起点乙-B') && !q2.text.includes('引用起点甲-A'), 'choosing 自动 restores the default trigger quote', q2 && q2.text)
  } finally {
    await page.close()
  }
}
