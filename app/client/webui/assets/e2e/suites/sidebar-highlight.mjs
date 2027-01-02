// Sidebar worker highlight: the selected and hovered backgrounds are single
// sliding bands behind the list, so switching the selection (by click or by
// focusing the other split pane) glides from row to row, and the hover band
// glides between hovered rows too. Uses a deterministic mocked roster/history.
import {
  BASE, openBrowserPage, openTalk, mouseMove,
} from '../lib/harness.mjs'

export const meta = {
  name: 'sidebar-highlight',
  description: 'sidebar worker selected/hover highlight slides between rows, including cross-pane focus changes',
}

const IDS = ['hl-a', 'hl-b', 'hl-c', 'hl-d']

const MOCK = `(() => {
  const IDS = ${JSON.stringify(IDS)}
  const TOTAL = 6
  const json = (body) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
  const workers = IDS.map((id, i) => ({
    id, type: 'reason', label: 'Worker ' + id.toUpperCase(),
    params: { allow_label_update: true, workspaces: ['niq-project'] },
    publish_allow: [], subscribe_allow: [],
    online: true, placement: 'in-process', managed: true, state: 'running',
    tags: ['webui/resident'], workspaces: ['niq-project'],
    last_active_at: '2026-12-31T12:0' + i + ':00Z',
    activity: { reasoning: false, unhandled: 0, urgent: 0, pending_tools: 0, compacting: false, rate_limit_pending: false, rate_limit_remaining: 0 },
  }))
  const eventsFor = (worker) => {
    const list = []
    for (let i = 0; i < TOTAL; i++) {
      list.push({
        id: 'hl-' + worker + '-' + String(i).padStart(4, '0'),
        type: 'reason.start',
        worker_id: worker,
        target_worker_id: '',
        timestamp: Date.now() - (TOTAL - i) * 1000,
        trace_id: 'hl-trace-' + i,
        payload: {},
      })
    }
    return list
  }
  const origFetch = window.fetch.bind(window)
  window.fetch = async (input, init) => {
    const raw = typeof input === 'string' ? input : (input && input.url) || ''
    const u = new URL(raw, location.origin)
    const method = String(((init && init.method) || (input && input.method) || 'GET')).toUpperCase()
    if (u.pathname === '/p/niq-dev/api/workers' && method === 'GET') return json(workers)
    if (u.pathname.includes('/api/events/before/')) {
      if (u.searchParams.getAll('type').length > 0) return json([])
      const worker = u.searchParams.get('worker') || ''
      const limit = Number(u.searchParams.get('limit') || '0')
      const all = eventsFor(worker)
      const anchor = decodeURIComponent(u.pathname.split('/before/')[1] || '')
      const m = /^hl-.+-(\\d+)$/.exec(anchor)
      const end = m ? Math.max(0, Math.min(all.length, Number(m[1]))) : all.length
      const start = Math.max(0, end - limit)
      return json(all.slice(start, end))
    }
    const wm = /\\/api\\/workers\\/(hl-[a-z])\\/(providers|context|skills)$/.exec(u.pathname)
    if (wm && method === 'GET') {
      if (wm[2] === 'skills') return json({ skills: [] })
      if (wm[2] === 'context') return json({ context_window: 200000, model_context_window: 200000, context_window_cap: 0, transcript_tokens: 1000, messages: 1, budget_soft: 0, budget_hard: 0, rounds: 0 })
      const details = [{ id: 'mock-model', name: 'mock-model', provider: 'mock', context_window: 200000, max_output: 0, input_types: null, output_types: null, reasoning: true, tool_calling: false, pricing: { input_per_million: 0, output_per_million: 0 } }]
      return json({
        providers: [{ name: 'mock', default: 'mock-model', models: ['mock-model'], model_details: details }],
        current: { provider: 'mock', model: 'mock-model', effort: 'medium', context_window: 200000, context_window_cap: 0, model_context_window: 200000, model_detail: details[0] },
      })
    }
    if (/\\/api\\/workers\\/hl-[a-z]\\/provider$/.test(u.pathname) && method === 'POST') {
      return json({ done: true, provider: 'mock', model: 'mock-model', effort: 'medium', context_window: 200000 })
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
      const worker = u.searchParams.get('worker') || ''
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

const bandInfo = (page) => page.js(`(() => {
  const list = document.querySelector('[data-worker-list]')
  const sel = document.querySelector('[data-worker-highlight="selected"]')
  const hov = document.querySelector('[data-worker-highlight="hover"]')
  if (!list || !sel || !hov) return null
  const row = (id) => {
    const el = [...list.querySelectorAll('[data-worker-row]')].find((r) => r.getAttribute('data-worker-row') === id)
    if (!el) return null
    const r = el.getBoundingClientRect(), lr = list.getBoundingClientRect()
    return {
      top: Math.round((r.top - lr.top + list.scrollTop) * 100) / 100,
      height: Math.round(r.height * 100) / 100,
      radius: getComputedStyle(el).borderTopLeftRadius,
      bg: getComputedStyle(el).backgroundColor,
      rect: { t: r.top, b: r.bottom, l: r.left, r: r.right },
    }
  }
  const rect = (el) => {
    const r = el.getBoundingClientRect(), cs = getComputedStyle(el)
    return {
      rect: { t: r.top, b: r.bottom, l: r.left, r: r.right, h: r.height },
      opacity: cs.opacity, background: cs.backgroundColor,
      transition: cs.transition, duration: cs.transitionDuration,
      transform: cs.transform,
    }
  }
  const groupEl = list.querySelector('[data-worker-group-header]') || list.querySelector('[data-group-id]')
  return {
    list: { rect: (() => { const r = list.getBoundingClientRect(); return { t: r.top, b: r.bottom, l: r.left, r: r.right } })(), scrollTop: list.scrollTop },
    rows: Object.fromEntries(${JSON.stringify(IDS)}.map((id) => [id, row(id)])),
    selected: rect(sel), hover: rect(hov),
    group: groupEl ? { ...rect(groupEl), bg: getComputedStyle(groupEl).backgroundColor } : null,
  }
})()`)

const rowPoint = (page, id) => page.js(`(() => {
  const row = [...document.querySelectorAll('[data-worker-list] [data-worker-row]')].find((r) => r.getAttribute('data-worker-row') === ${JSON.stringify(id)})
  if (!row) return null
  const r = row.getBoundingClientRect()
  return { x: r.left + 12, y: r.top + r.height / 2, top: r.top, bottom: r.bottom, height: r.height }
})()`)

const aligned = (band, row) => !!band && !!row &&
  Math.abs(band.rect.t - row.rect.t) <= 1.5 && Math.abs(band.rect.b - row.rect.b) <= 1.5

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1320, height: 960 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: MOCK })
    await openTalk(page, {
      worker: IDS[0],
      clear: true,
      extra: {
        'niq-sidebar-worker-select-mode': 'single',
        'niq-sidebar-worker-filter': JSON.stringify({ groupBy: 'workspace' }),
      },
    })
    await page.waitFor(`document.querySelectorAll('[data-worker-list] [data-worker-row]').length === ${IDS.length}`, 10000)
    await page.waitFor(`document.querySelector('[data-worker-highlight="selected"]')?.style.opacity === '1'`, 4000)
    await page.wait(200)

    const initial = await bandInfo(page)
    log('initial:', JSON.stringify(initial))
    check(!!initial && aligned(initial.selected, initial.rows[IDS[0]]) && initial.hover.opacity === '0',
      'initial selection paints one band exactly behind the selected row and no hover band', initial)
    check(!!initial && initial.rows[IDS[0]].bg === 'rgba(0, 0, 0, 0)' && initial.selected.background !== 'rgba(0, 0, 0, 0)',
      'the selected row itself paints no background (the band owns the fill)', initial && { rowBg: initial.rows[IDS[0]].bg, bandBg: initial.selected.background })
    check(!!initial && initial.selected.duration.split(',').map((d) => parseFloat(d)).some((d) => d >= 0.16) && initial.selected.transition.includes('transform') && initial.selected.transition.includes('height') && initial.selected.transition.includes('opacity'),
      'the selection band transitions transform/height/opacity in CSS', initial && initial.selected)
    check(!!initial && Math.abs(initial.selected.rect.l - initial.list.rect.l) <= 1 && Math.abs(initial.selected.rect.r - initial.list.rect.r) <= 1,
      'the band spans the full worker-list width', initial && { band: initial.selected.rect, list: initial.list.rect })

    // 1) Click another worker: the selected band glides from A to B and ends
    // aligned with B. Sample its geometry across frames to catch the motion.
    const clickB = await page.js(`(async () => {
      const list = document.querySelector('[data-worker-list]')
      const layer = document.querySelector('[data-worker-highlight="selected"]')
      const rowB = [...list.querySelectorAll('[data-worker-row]')].find((r) => r.getAttribute('data-worker-row') === ${JSON.stringify(IDS[1])})
      const lr = list.getBoundingClientRect()
      const rowTop = (el) => el.getBoundingClientRect().top - lr.top + list.scrollTop
      const yOf = () => { const t = getComputedStyle(layer).transform; return t && t !== 'none' ? new DOMMatrixReadOnly(t).m42 : 0 }
      const heightOf = () => layer.getBoundingClientRect().height
      const start = { y: yOf(), h: heightOf(), rowTop: rowTop(rowB) }
      rowB.click()
      const samples = []
      const t0 = performance.now()
      await new Promise((resolve) => {
        const tick = () => {
          const t = performance.now() - t0
          samples.push({ t, y: yOf(), h: heightOf() })
          if (t < 280) requestAnimationFrame(tick)
          else resolve()
        }
        requestAnimationFrame(tick)
      })
      return { start, samples }
    })()`)
    await page.wait(120)
    const afterB = await bandInfo(page)
    log('after click B:', JSON.stringify({ start: clickB.start, end: afterB && afterB.selected, rowB: afterB && afterB.rows[IDS[1]] }))
    check(!!afterB && aligned(afterB.selected, afterB.rows[IDS[1]]) && afterB.selected.opacity === '1',
      'clicking worker B ends with the selected band aligned on B', afterB && { band: afterB.selected.rect, row: afterB.rows[IDS[1]].rect })
    const intermediateB = clickB.samples.some((s) => s.y > clickB.start.y + 1 && s.y < clickB.start.rowTop - 1)
    check(intermediateB, 'the selected band is mid-slide on intermediate frames (A to B)', {
      start: clickB.start, samples: clickB.samples.slice(0, 12),
    })

    // 2) Hover another row: the hover band appears behind it; moving to another
    // row glides the hover band across as well.
    const ptB = await rowPoint(page, IDS[1])
    const ptC = await rowPoint(page, IDS[2])
    await mouseMove(page, ptB.x, ptB.y)
    await page.waitFor(`document.querySelector('[data-worker-highlight="hover"]')?.style.opacity === '1'`, 3000)
    await page.wait(220)
    const hoverB = await bandInfo(page)
    check(!!hoverB && aligned(hoverB.hover, hoverB.rows[IDS[1]]) && hoverB.hover.background !== 'rgba(0, 0, 0, 0)',
      'hovering a row shows the hover band behind it', hoverB && { hover: hoverB.hover.rect, row: hoverB.rows[IDS[1]].rect })
    // Start frame sampling, then move the pointer onto row C.
    await page.js(`(() => {
      window.__hoverSamples = []
      window.__sampleHover = true
      const layer = document.querySelector('[data-worker-highlight="hover"]')
      const yOf = () => { const t = getComputedStyle(layer).transform; return t && t !== 'none' ? new DOMMatrixReadOnly(t).m42 : 0 }
      const t0 = performance.now()
      const tick = () => {
        window.__hoverSamples.push({ t: performance.now() - t0, y: yOf(), o: +getComputedStyle(layer).opacity })
        if (window.__sampleHover) requestAnimationFrame(tick)
      }
      requestAnimationFrame(tick)
    })()`)
    const beforeMoveY = await page.js(`(() => { const t = getComputedStyle(document.querySelector('[data-worker-highlight="hover"]')).transform; return new DOMMatrixReadOnly(t).m42 })()`)
    await mouseMove(page, ptC.x, ptC.y)
    await page.wait(340)
    const hoverSamples = await page.js(`(() => { window.__sampleHover = false; return window.__hoverSamples })()`)
    const afterC = await bandInfo(page)
    log('hover samples:', JSON.stringify(hoverSamples.slice(0, 12)))
    check(!!afterC && aligned(afterC.hover, afterC.rows[IDS[2]]) && afterC.hover.opacity === '1',
      'moving the pointer to row C ends with the hover band aligned on C', afterC && { hover: afterC.hover.rect, row: afterC.rows[IDS[2]].rect })
    const targetCY = afterC ? (await page.js(`(() => { const t = getComputedStyle(document.querySelector('[data-worker-highlight="hover"]')).transform; return new DOMMatrixReadOnly(t).m42 })()`)) : 0
    const intermediateC = hoverSamples.some((s) => s.y > beforeMoveY + 1 && s.y < targetCY - 1 && s.o > 0.2)
    check(intermediateC, 'the hover band slides between hovered rows (not just pops)', { beforeMoveY, targetCY, samples: hoverSamples.slice(0, 16) })
    // Hovering a workspace group header uses the same sliding hover band:
    // the band glides onto the header's full height, while the sticky header
    // keeps an opaque hover-colour background so rows beneath cannot bleed.
    const groupPoint = await page.js(`(() => {
      const el = document.querySelector('[data-worker-list] [data-group-id]')
      if (!el) return null
      const r = el.getBoundingClientRect()
      return { x: r.left + 40, y: r.top + r.height / 2 }
    })()`)
    const beforeGroupY = await page.js(`(() => { const t = getComputedStyle(document.querySelector('[data-worker-highlight="hover"]')).transform; return new DOMMatrixReadOnly(t).m42 })()`)
    await page.js(`(() => {
      window.__groupSamples = []
      window.__sampleGroup = true
      const layer = document.querySelector('[data-worker-highlight="hover"]')
      const yOf = () => { const t = getComputedStyle(layer).transform; return t && t !== 'none' ? new DOMMatrixReadOnly(t).m42 : 0 }
      const t0 = performance.now()
      const tick = () => {
        window.__groupSamples.push({ t: performance.now() - t0, y: yOf() })
        if (window.__sampleGroup) requestAnimationFrame(tick)
      }
      requestAnimationFrame(tick)
    })()`)
    await mouseMove(page, groupPoint.x, groupPoint.y)
    await page.wait(340)
    const groupSamples = await page.js(`(() => { window.__sampleGroup = false; return window.__groupSamples })()`)
    const onGroup = await bandInfo(page)
    log('group hover:', JSON.stringify({ group: onGroup && onGroup.group, hover: onGroup && onGroup.hover, samples: groupSamples.slice(0, 10) }))
    check(!!onGroup && aligned(onGroup.hover, onGroup.group) && onGroup.hover.opacity === '1'
      && onGroup.group.bg !== 'rgba(0, 0, 0, 0)' && onGroup.group.bg === onGroup.hover.background,
      'hovering a workspace group header shows the sliding band behind an opaque header', onGroup && { group: onGroup.group, hover: onGroup.hover })
    const groupTargetY = onGroup ? (await page.js(`(() => { const t = getComputedStyle(document.querySelector('[data-worker-highlight="hover"]')).transform; return new DOMMatrixReadOnly(t).m42 })()`)) : 0
    check(groupSamples.some((x) => x.y > groupTargetY + 1 && x.y < beforeGroupY - 1), 'the hover band slides from the worker row onto the workspace group header', { beforeGroupY, groupTargetY, samples: groupSamples.slice(0, 12) })

    // Leaving the list fades the hover band out.
    await mouseMove(page, 20, 800)
    await page.wait(260)
    const away = await bandInfo(page)
    check(!!away && parseFloat(away.hover.opacity) < 0.05, 'moving the pointer off the rows hides the hover band', away && away.hover.opacity)

    // 3) Cross-pane focus: seed a split with A on the left and B on the right.
    // Activating the right pane switches the sidebar selection A -> B, and the
    // same selected band slides across.
    const splitKey = 'niq-talk-split:' + new URL(BASE).pathname.replace(/\/+$/, '')
    await page.js(`(() => {
      localStorage.setItem(${JSON.stringify(splitKey)}, JSON.stringify({
        split: true, activePane: 0, ratio: 0.5,
        left: { kind: 'talk', workers: [${JSON.stringify(IDS[0])}] },
        right: { kind: 'talk', workers: [${JSON.stringify(IDS[1])}] },
      }))
    })()`)
    await page.navigate(BASE + '/?talk=' + encodeURIComponent(IDS[0]))
    await page.waitFor(`!!document.querySelector('[data-pane="1"]') && document.querySelectorAll('[data-worker-list] [data-worker-row]').length === ${IDS.length}`, 12000)
    await page.waitFor(`document.querySelector('[data-worker-highlight="selected"]')?.style.opacity === '1'`, 4000)
    await page.wait(250)
    const splitInitial = await bandInfo(page)
    check(!!splitInitial && aligned(splitInitial.selected, splitInitial.rows[IDS[0]]),
      'in the seeded split the sidebar starts with the left pane worker (A) selected', splitInitial && { band: splitInitial.selected.rect, row: splitInitial.rows[IDS[0]].rect })

    // Focus the right pane (its composer triggers focusPane(1)) and sample the
    // selected band's motion from A to B.
    const focusRight = await page.js(`(async () => {
      const list = document.querySelector('[data-worker-list]')
      const layer = document.querySelector('[data-worker-highlight="selected"]')
      const rowB = [...list.querySelectorAll('[data-worker-row]')].find((r) => r.getAttribute('data-worker-row') === ${JSON.stringify(IDS[1])})
      const lr = list.getBoundingClientRect()
      const rowTop = (el) => el.getBoundingClientRect().top - lr.top + list.scrollTop
      const yOf = () => { const t = getComputedStyle(layer).transform; return t && t !== 'none' ? new DOMMatrixReadOnly(t).m42 : 0 }
      const start = { y: yOf(), rowTop: rowTop(rowB) }
      const pane = document.querySelector('[data-pane="1"]')
      const target = pane?.querySelector('[contenteditable="true"], textarea, input') || pane
      if (!target) return { start, clicked: false, samples: [] }
      target.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 0 }))
      target.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, cancelable: true, button: 0 }))
      target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }))
      target.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      const samples = []
      const t0 = performance.now()
      await new Promise((resolve) => {
        const tick = () => {
          const t = performance.now() - t0
          samples.push({ t, y: yOf() })
          if (t < 300) requestAnimationFrame(tick)
          else resolve()
        }
        requestAnimationFrame(tick)
      })
      return { start, clicked: true, samples }
    })()`)
    await page.wait(150)
    const splitAfter = await bandInfo(page)
    log('split focus right:', JSON.stringify({ start: focusRight.start, clicked: focusRight.clicked, end: splitAfter && splitAfter.selected, rowB: splitAfter && splitAfter.rows[IDS[1]], samples: focusRight.samples.slice(0, 10) }))
    check(!!splitAfter && aligned(splitAfter.selected, splitAfter.rows[IDS[1]]) && splitAfter.selected.opacity === '1',
      'focusing the right split pane selects its worker B in the sidebar, with the band ending on B', splitAfter && { band: splitAfter.selected.rect, rowB: splitAfter.rows[IDS[1]].rect })
    const midSplit = focusRight.samples.some((s) => s.y > focusRight.start.y + 1 && s.y < focusRight.start.rowTop - 1)
    check(midSplit, 'the cross-pane selection change uses the same sliding transition (A to B)', {
      start: focusRight.start, samples: focusRight.samples.slice(0, 14),
    })
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
