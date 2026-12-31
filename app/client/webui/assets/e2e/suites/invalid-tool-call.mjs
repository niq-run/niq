// reason.invalid_tool_call renders as its own terminal failed-call card inside
// the folded process run: standard block border + red badge (not the yellow
// pending tool card), no elapsed timer, no request_id result pairing; expanding
// shows the full validation error and copyable raw arguments; the event detail
// drawer opens from the card; responseOnly hides the process row entirely.
import {
  WORKER, openBrowserPage, openTalk, installSseInjection, eventFactory,
} from '../lib/harness.mjs'

export const meta = { name: 'invalid-tool-call', description: 'reason.invalid_tool_call failed card, fold, detail drawer, responseOnly' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await installSseInjection(page)
    await openTalk(page, { clear: true, settings: { collapseEvents: true, responseOnly: false } })

    const mk = eventFactory()
    const trace = 'trace-invalid-e2e'
    const callId = 'call_invalid_e2e_7f3a'
    const marker = 'INVALID_E2E_ERROR_MARKER_7f3a'
    const longError = marker + ': invalid tool call arguments — expected a JSON object with fields target, event and payload, but the raw arguments ended before the object was closed. This is a deliberately long diagnostic sentence that must remain completely visible when the card is expanded instead of getting clipped or shortened.'
    const rawArgs = '{"target":"workspace","event":"read","payload":{"path":"/tmp/example.txt"'
    const events = [
      mk('inv-start', 'reason.start', WORKER, { trace_id: trace }),
      mk('inv-bad', 'reason.invalid_tool_call', WORKER, {
        trace_id: trace,
        request_id: callId,
        payload: { call_id: callId, name: 'request', status: 'invalid', error: longError, raw_arguments: rawArgs },
      }),
      // Decoy answer with the same request_id: an invalid call is terminal and
      // must never pair with a request.* result via resultByRequestId.
      mk('inv-decoy-result', 'request.failed', WORKER, {
        trace_id: trace,
        request_id: callId,
        payload: { error: 'DECOY_RESULT_MUST_NOT_PAIR' },
      }),
      mk('inv-resp', 'reason.response', WORKER, {
        trace_id: trace,
        payload: { content: ['无效调用测试结束'], meta: { duration_ms: 100, tool_calls: 0 } },
      }),
    ]
    await page.js(`(() => { for (const e of ${JSON.stringify(events)}) window.__injectEvt(e) })()`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="inv-resp"]')`, 8000)
    await page.wait(450)

    // Folded by default (collapseEvents): the run chip counts the invalid call
    // as a tool, while the card itself is not mounted until the run is opened.
    const chip = await page.js(`(() => {
      const chips = [...document.querySelectorAll('.talk-scroll [role="button"]')].filter(e => (e.textContent || '').includes('过程事件') && (e.textContent || '').includes('工具 1'))
      const chip = chips[chips.length - 1]
      return chip ? { text: (chip.innerText || '').replace(/\\s+/g, ' ').trim(), rowMounted: !!document.querySelector('[data-evt-id="inv-bad"]') } : null
    })()`)
    log('run chip:', JSON.stringify(chip))
    check(!!chip && /工具 1/.test(chip.text) && !chip.rowMounted, 'invalid tool call folds into the process run and is not mounted while the run is collapsed', chip)

    await page.js(`(() => {
      const chips = [...document.querySelectorAll('.talk-scroll [role="button"]')].filter(e => (e.textContent || '').includes('过程事件') && (e.textContent || '').includes('工具 1'))
      chips[chips.length - 1].click()
      return true
    })()`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="inv-bad"] [data-invalid-tool-call]')`, 5000)
    await page.wait(300)

    const collapsed = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="inv-bad"]')
      const card = row.querySelector('[data-invalid-tool-call]')
      const badge = row.querySelector('[data-invalid-tool-call-badge]')
      const dot = row.querySelector('[data-invalid-tool-call-dot]')
      const cs = getComputedStyle(card)
      const bs = getComputedStyle(badge)
      const ds = getComputedStyle(dot)
      const preview = row.querySelector('[data-invalid-tool-call-preview]')
      const rgb = (cs.borderLeftColor.match(/\\d+/g) || []).map(Number)
      return {
        found: !!card,
        borderLeftWidth: cs.borderLeftWidth,
        borderTopWidth: cs.borderTopWidth,
        borderLeftColor: cs.borderLeftColor,
        borderTopColor: cs.borderTopColor,
        redDominant: rgb.length >= 3 && rgb[0] > rgb[1] && rgb[0] > rgb[2],
        badgeColor: bs.color,
        badgeBg: bs.backgroundColor,
        badgeBorderWidth: bs.borderTopWidth,
        badgeText: (badge.innerText || '').trim(),
        titleText: (row.querySelector('.tool-head-title')?.innerText || '').trim(),
        badgeClipped: badge.scrollWidth > badge.clientWidth + 1,
        dotColor: ds.backgroundColor,
        dotRedDominant: (() => { const c = (ds.backgroundColor.match(/\\d+/g) || []).map(Number); return c.length >= 3 && c[0] > c[1] && c[0] > c[2] })(),
        dotWidth: ds.width,
        dotHeight: ds.height,
        dotRadius: ds.borderRadius,
        hasName: !!row.querySelector('[data-invalid-tool-call-name]'),
        hasPreview: !!preview,
        headerText: (row.querySelector('[data-invalid-tool-call-head]')?.innerText || '').trim(),
        time: (row.querySelector('[data-invalid-tool-call-time]')?.innerText || '').trim(),
        cardHeight: card.getBoundingClientRect().height,
        headHeight: row.querySelector('[data-invalid-tool-call-head]').getBoundingClientRect().height,
        cardPadding: parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom) + parseFloat(cs.borderTopWidth) + parseFloat(cs.borderBottomWidth),
        errorBlock: !!row.querySelector('[data-invalid-tool-call-error]'),
        hasDetail: !!row.querySelector('[title="在详情抽屉里查看这个事件"]'),
        decoy: row.innerText.includes('DECOY_RESULT_MUST_NOT_PAIR'),
        timer: /已用|耗时/.test(row.innerText),
      }
    })()`)
    log('collapsed card:', JSON.stringify(collapsed))
    check(collapsed.found && collapsed.borderLeftWidth === '1px' && collapsed.borderTopWidth === '1px' && collapsed.borderLeftColor === collapsed.borderTopColor && !collapsed.redDominant, 'invalid call card uses the same 1px block border as other process cards', { borderLeftWidth: collapsed.borderLeftWidth, borderTopWidth: collapsed.borderTopWidth, borderLeftColor: collapsed.borderLeftColor, borderTopColor: collapsed.borderTopColor })
    check(collapsed.badgeBg === 'rgba(0, 0, 0, 0)' && collapsed.badgeBorderWidth === '0px' && collapsed.badgeText === '无效工具调用' && collapsed.titleText === '无效工具调用' && !collapsed.badgeClipped, 'card shows only the plain invalid label in the collapsed header without clipping it', { badgeText: collapsed.badgeText, titleText: collapsed.titleText, badgeClipped: collapsed.badgeClipped, badgeBg: collapsed.badgeBg, badgeBorderWidth: collapsed.badgeBorderWidth })
    check(collapsed.dotRedDominant && collapsed.dotWidth === '8px' && collapsed.dotHeight === '8px' && collapsed.dotRadius === '4px', 'card uses the unified dot with the red toolFailed colour', { dotColor: collapsed.dotColor, dotWidth: collapsed.dotWidth, dotHeight: collapsed.dotHeight, dotRadius: collapsed.dotRadius })
    check(!!collapsed.time && collapsed.hasDetail, 'card shows event time and the detail action', { time: collapsed.time, hasDetail: collapsed.hasDetail })
    check(!collapsed.errorBlock && !collapsed.hasName && !collapsed.hasPreview && !collapsed.headerText.includes(marker) && Math.abs(collapsed.cardHeight - collapsed.headHeight - collapsed.cardPadding) <= 1, 'collapsed card is a single line with no error or argument details', { titleText: collapsed.titleText, hasName: collapsed.hasName, hasPreview: collapsed.hasPreview, cardHeight: collapsed.cardHeight, headHeight: collapsed.headHeight, cardPadding: collapsed.cardPadding })
    check(!collapsed.decoy && !collapsed.timer, 'card ignores same-request_id results and has no elapsed timer', { decoy: collapsed.decoy, timer: collapsed.timer })

    await page.js(`document.querySelector('[data-evt-id="inv-bad"] [data-invalid-tool-call-head]').click()`)
    await page.wait(250)

    const expanded = await page.js(`(() => {
      const row = document.querySelector('[data-evt-id="inv-bad"]')
      const err = row.querySelector('[data-invalid-tool-call-error]')
      const raw = row.querySelector('[data-invalid-tool-call-raw]')
      const codeEl = raw?.querySelector('code, pre') || raw
      const copyBtn = [...row.querySelectorAll('[role="button"]')].find(e => (e.innerText || '').trim() === '复制')
      return {
        errorText: (err?.innerText || '').trim(),
        errorColor: err ? getComputedStyle(err).color : '',
        rawText: raw?.textContent || '',
        rawFont: codeEl ? getComputedStyle(codeEl).fontFamily : '',
        callId: (row.querySelector('[data-invalid-tool-call-id]')?.innerText || '').trim(),
        hasCopy: !!copyBtn,
        noCollapsedPreview: !row.querySelector('[data-invalid-tool-call-preview]'),
        rowText: row.innerText,
        decoy: row.innerText.includes('DECOY_RESULT_MUST_NOT_PAIR'),
        timer: /已用|耗时/.test(row.innerText),
      }
    })()`)
    log('expanded card:', JSON.stringify({ errorLen: expanded.errorText.length, errorColor: expanded.errorColor, rawLen: expanded.rawText.length, rawFont: expanded.rawFont, callId: expanded.callId, hasCopy: expanded.hasCopy, previewGone: expanded.previewGone }))
    check(expanded.errorText === longError && expanded.errorText.length > 200, 'expanded card shows the full error text', { got: expanded.errorText.length, want: longError.length })
    check(expanded.rawText.includes(rawArgs) && expanded.rawFont.toLowerCase().includes('mono'), 'expanded card shows raw arguments in a monospace code block', { rawLen: expanded.rawText.length, rawFont: expanded.rawFont })
    check(expanded.callId === callId && expanded.rowText.includes('request'), 'expanded card shows call id and tool name', { callId: expanded.callId })
    check(expanded.hasCopy && expanded.noCollapsedPreview, 'expanded card offers copy and no lingering collapsed preview', { hasCopy: expanded.hasCopy, noCollapsedPreview: expanded.noCollapsedPreview })
    check(!expanded.decoy && !expanded.timer, 'expanded card still has no paired result and no elapsed timer', { decoy: expanded.decoy, timer: expanded.timer })

    await page.js(`(() => {
      window.__copiedText = null
      try {
        Object.defineProperty(navigator, 'clipboard', {
          configurable: true,
          value: { writeText: async (t) => { window.__copiedText = t } },
        })
      } catch {}
    })()`)
    const copied = await page.js(`(async () => {
      const row = document.querySelector('[data-evt-id="inv-bad"]')
      const copyBtn = [...row.querySelectorAll('[role="button"]')].find(e => (e.innerText || '').trim() === '复制')
      copyBtn.click()
      await new Promise(r => setTimeout(r, 200))
      const label = [...row.querySelectorAll('[role="button"]')].map(e => (e.innerText || '').trim()).find(t => t === '已复制') || ''
      return { text: window.__copiedText, label }
    })()`)
    log('copy:', JSON.stringify({ text: copied.text, label: copied.label }))
    check(copied.text === rawArgs && copied.label === '已复制', 'copy action copies the exact raw arguments and shows feedback', copied)

    // Detail action opens the event drawer without folding the expanded card.
    await page.js(`document.querySelector('[data-evt-id="inv-bad"] [title="在详情抽屉里查看这个事件"]').click()`)
    await page.wait(350)
    const detail = await page.js(`(() => {
      const visible = (el) => el && el.offsetParent !== null
      const typeTag = [...document.querySelectorAll('span')].some(e => visible(e) && (e.innerText || '').trim() === 'reason.invalid_tool_call')
      const bodyText = document.body.innerText
      const close = [...document.querySelectorAll('[title="关闭"]')].filter(visible).pop()
      return {
        open: typeTag,
        hasCallId: bodyText.includes(${JSON.stringify(callId)}),
        hasRaw: bodyText.includes('raw_arguments'),
        hasFindPair: bodyText.includes('查找关联请求/响应'),
        cardStillOpen: !!document.querySelector('[data-evt-id="inv-bad"] [data-invalid-tool-call-error]'),
        close: !!close,
      }
    })()`)
    log('detail:', JSON.stringify(detail))
    check(detail.open && detail.hasCallId && detail.hasRaw, 'detail action opens the EventDetail drawer for the invalid call event', detail)
    check(!detail.hasFindPair, 'invalid call detail offers no request/response pair jump', { hasFindPair: detail.hasFindPair })
    check(detail.cardStillOpen, 'clicking the detail action does not fold or close the expanded card', { cardStillOpen: detail.cardStillOpen })
    await page.js(`(() => {
      const visible = (el) => el && el.offsetParent !== null
      const close = [...document.querySelectorAll('[title="关闭"]')].filter(visible).pop()
      if (close) close.click()
      return true
    })()`)
    await page.wait(250)

    // responseOnly hides the whole process run, including the invalid call.
    await openTalk(page, { settings: { responseOnly: true } })
    const events2 = [
      mk('inv2-start', 'reason.start', WORKER, { trace_id: trace + '-ro' }),
      mk('inv2-bad', 'reason.invalid_tool_call', WORKER, {
        trace_id: trace + '-ro',
        request_id: callId,
        payload: { call_id: callId, name: 'request', status: 'invalid', error: longError, raw_arguments: rawArgs },
      }),
      mk('inv2-resp', 'reason.response', WORKER, {
        trace_id: trace + '-ro',
        payload: { content: ['仅回复模式测试结束'], meta: { duration_ms: 100, tool_calls: 0 } },
      }),
    ]
    await page.js(`(() => { for (const e of ${JSON.stringify(events2)}) window.__injectEvt(e) })()`)
    await page.waitFor(`!!document.querySelector('[data-evt-id="inv2-resp"]')`, 8000)
    await page.wait(500)
    const ro = await page.js(`(() => ({
      response: !!document.querySelector('[data-evt-id="inv2-resp"]'),
      invalidRow: !!document.querySelector('[data-evt-id="inv2-bad"]'),
      invalidCards: document.querySelectorAll('[data-invalid-tool-call]').length,
      errorMarker: document.body.innerText.includes(${JSON.stringify(marker)}),
    }))()`)
    log('responseOnly:', JSON.stringify(ro))
    check(ro.response && !ro.invalidRow && ro.invalidCards === 0 && !ro.errorMarker, 'responseOnly hides the invalid tool call with the rest of the process run', ro)
  } finally {
    // The responseOnly pass above persists a view setting; clear it so a later
    // suite in the same Chrome profile starts from the defaults.
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
