// Shared helpers for the WebUI end-to-end suites.
//
// The suites drive the real SPA in Chrome over CDP against a running project
// page (control plane + project + Vite dev server by default). Anything a
// suite cannot rely on — a particular worker id, a project with enough
// history — is read from the environment and guarded with Skip so the suite
// stays deterministic on any developer's project.
import { openPage, CDP_PORT } from './cdp.mjs'

export { CDP_PORT }
export const BASE = (process.env.NIQ_E2E_BASE || 'http://localhost:5173/p/niq-dev').replace(/\/+$/, '')
export const WORKER = process.env.NIQ_E2E_WORKER || 'cluster'
export const PROJECT = (() => {
  const m = BASE.match(/\/p\/([^/]+)/)
  return m ? decodeURIComponent(m[1]) : ''
})()

// Raised by a suite when its preconditions are not met on this project. The
// runner reports it as skipped, not failed.
export class Skip extends Error {}

// localStorage keys are project-scoped (services/projectStorage.ts).
export function storageKey(base) {
  return PROJECT ? `${base}:${PROJECT}` : base
}

export const TALK_DOTS = `!!document.querySelector('[role="status"][aria-label="正在加载…"]')`

export async function openBrowserPage(opts = {}) {
  return openPage(null, opts)
}

export async function mouseMove(page, x, y) {
  await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y, button: 'none' })
}

export async function clickAt(page, x, y) {
  await mouseMove(page, x, y)
  await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}

export async function pressKey(page, key, code, vk, extra = {}) {
  await page.send('Input.dispatchKeyEvent', { type: 'keyDown', key, code, windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk, ...extra })
  await page.send('Input.dispatchKeyEvent', { type: 'keyUp', key, code, windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk })
}

export async function pressEscape(page) {
  await pressKey(page, 'Escape', 'Escape', 27)
}

/**
 * Writes the project-scoped preferences a suite needs, then reloads. Starts
 * from the project root so the origin/localStorage are available even before
 * the first target page.
 */
export async function prepareApp(page, { clear = false, lang = 'zh', sidebarHidden = false, settings = {}, extra = {} } = {}) {
  await page.navigate(BASE + '/')
  await page.wait(250)
  const entries = {
    [storageKey('niq-lang')]: lang,
    [storageKey('niq-sidebar-hidden')]: sidebarHidden ? '1' : '0',
    ...Object.fromEntries(Object.entries(extra).map(([k, v]) => [storageKey(k), v])),
  }
  await page.js(`(() => {
    ${clear ? 'localStorage.clear()' : ''}
    const entries = ${JSON.stringify(entries)}
    for (const [k, v] of Object.entries(entries)) localStorage.setItem(k, v)
    const vsKey = ${JSON.stringify(storageKey('niq.view-settings'))}
    let vs = {}
    try { vs = JSON.parse(localStorage.getItem(vsKey) || '{}') || {} } catch { vs = {} }
    Object.assign(vs, ${JSON.stringify(settings)})
    localStorage.setItem(vsKey, JSON.stringify(vs))
  })()`)
}

/**
 * Opens the talk view for a worker and waits until the timeline has rendered
 * at least one block and the initial loading state is gone.
 */
export async function openTalk(page, { worker = WORKER, ...prep } = {}) {
  await prepareApp(page, prep)
  await page.navigate(BASE + '/?talk=' + encodeURIComponent(worker))
  await waitTalkReady(page)
}

export async function waitTalkReady(page, timeout = 20000) {
  await page.waitFor(`(() => {
    const sc = document.querySelector('.talk-scroll')
    if (!sc) return false
    if (!sc.querySelector('[data-block-key]')) return false
    if (${TALK_DOTS}) return false
    return true
  })()`, timeout)
  await page.wait(350)
  return page.waitFor(`!${TALK_DOTS}`, 10000)
}

/** Records the main history-page requests (limit 40/100, no type/trace filter). */
export async function installHistoryLog(page) {
  await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
    window.__hist = []
    const orig = window.fetch.bind(window)
    window.fetch = async (input, init) => {
      const u = typeof input === 'string' ? input : (input && input.url) || ''
      let rec = null
      if (u.includes('/api/events/before/')) {
        try {
          const url = new URL(u, location.origin)
          const sp = url.searchParams
          const lim = sp.get('limit')
          if ((lim === '40' || lim === '100') && sp.getAll('type').length === 0 && !sp.get('trace')) {
            rec = {
              url: url.pathname + url.search,
              limit: Number(lim),
              anchor: decodeURIComponent(url.pathname.split('/before/')[1] || ''),
              t: performance.now(), done: null, status: null, ids: null,
            }
            window.__hist.push(rec)
            const delay = window.__delayHist || 0
            if (delay > 0) await new Promise(r => setTimeout(r, delay))
          }
        } catch { /* not a history page */ }
      }
      const res = await orig(input, init)
      if (rec) {
        rec.status = res.status
        rec.done = performance.now()
        try { res.clone().json().then(j => { if (Array.isArray(j)) rec.ids = j.map(e => e.id || e.payload?.id || e) }).catch(() => {}) } catch { /* clone failed */ }
      }
      return res
    }
  })()` })
}

/**
 * Wraps EventSource so a suite can push synthetic events into the app exactly
 * as the server would (onmessage with a JSON envelope).
 */
export async function installSseInjection(page) {
  await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
    const Native = window.EventSource
    window.__esList = []
    window.EventSource = class extends Native {
      constructor(...a) { super(...a); window.__esList.push(this) }
    }
    window.__injectEvt = (evt) => {
      for (const es of window.__esList) {
        if (typeof es.onmessage === 'function') es.onmessage(new MessageEvent('message', { data: JSON.stringify(evt) }))
      }
    }
  })()` })
}

export function eventFactory() {
  const baseT = Date.now()
  let n = 0
  return (id, type, worker_id, extra = {}) => ({
    id, type, worker_id, target_worker_id: '', timestamp: baseT + (++n), trace_id: 'trace-e2e', payload: {}, ...extra,
  })
}

/**
 * Probes how many FULL older history pages exist beyond the timeline's oldest
 * loaded event. Requires installHistoryLog. Returns a Skip when the project's
 * conversation does not have enough history for the calling suite.
 */
export async function requireOlderPages(page, pages, what = 'history pagination') {
  const res = await page.js(`(async () => {
    const hist = (window.__hist || []).filter(h => h.ids && h.ids.length)
    if (hist.length === 0) return { ok: false, reason: 'no initial history response recorded' }
    const first = hist.find(h => h.limit === 40) || hist[0]
    let anchor = first.ids[first.ids.length - 1]
    if (!anchor) return { ok: false, reason: 'initial history response empty' }
    const base = location.pathname.replace(/\\/+$/, '') + '/api/events/before/'
    let full = 0
    for (let i = 0; i < ${pages}; i++) {
      const params = new URLSearchParams()
      params.set('limit', '100')
      params.append('worker', ${JSON.stringify(WORKER)})
      for (const ex of ['reason.thinking_delta', 'reason.text_delta', 'request.progressed']) params.append('exclude', ex)
      const r = await fetch(base + encodeURIComponent(anchor) + '?' + params.toString())
      if (!r.ok) return { ok: false, reason: 'history probe HTTP ' + r.status }
      const list = await r.json()
      if (!Array.isArray(list) || list.length < 100) return { ok: false, full, total: full + (Array.isArray(list) ? list.length : 0) }
      full++
      anchor = list[list.length - 1].id
    }
    return { ok: true, full }
  })()`)
  if (!res || !res.ok) {
    throw new Skip(`${what}: needs at least ${pages} full older history page(s) for worker "${WORKER}" (found ${res?.full ?? 0}; ${res?.reason || 'shorter history'})`)
  }
  return res
}

/** The talk scroller's geometry and timeline markers. */
export async function talkSnap(page) {
  return page.js(`(() => {
    const sc = document.querySelector('.talk-scroll')
    if (!sc) return null
    const sr = sc.getBoundingClientRect()
    const markers = [...sc.querySelectorAll('[data-block-key]')].map(el => ({
      key: el.getAttribute('data-block-key'),
      top: Math.round((el.getBoundingClientRect().top - sr.top) * 10) / 10,
    }))
    const evts = [...sc.querySelectorAll('[data-evt-id]')].map(el => el.getAttribute('data-evt-id'))
    const btn = [...document.querySelectorAll('span')].find(e => e.textContent.trim() === '加载更早的事件')
    return {
      top: Math.round(sc.scrollTop),
      max: Math.round(sc.scrollHeight - sc.clientHeight),
      sh: sc.scrollHeight,
      ch: sc.clientHeight,
      markers, blocks: markers.length,
      uniqueBlocks: new Set(markers.map(m => m.key)).size,
      evts, uniqueEvts: new Set(evts).size,
      histCount: window.__hist ? window.__hist.length : 0,
      lastHist: window.__hist ? window.__hist[window.__hist.length - 1] : null,
      dots: ${TALK_DOTS},
      jumpBtn: !!document.querySelector('.scroll-bottom-primary'),
      manualBtn: !!btn,
    }
  })()`)
}

/** Distance of the viewport bottom from the scrollable end, in px. */
export async function talkGap(page) {
  return page.js(`(() => {
    const sc = document.querySelector('.talk-scroll')
    return +(sc.scrollHeight - sc.scrollTop - sc.clientHeight).toFixed(1)
  })()`)
}

export async function startScrollSampler(page, selectorExpr, scopeExpr = `document.querySelector('.talk-scroll')`) {
  await page.js(`(() => {
    const sc = ${scopeExpr}
    const sel = ${selectorExpr}
    const first = document.querySelector(sel)
    window.__sampler = { active: true, base: first ? first.getBoundingClientRect().top - sc.getBoundingClientRect().top : null, dev: 0, samples: 0, missing: 0 }
    const tick = () => {
      if (!window.__sampler.active) return
      const el = document.querySelector(sel)
      if (el && el.isConnected) {
        const off = el.getBoundingClientRect().top - sc.getBoundingClientRect().top
        if (window.__sampler.base !== null) {
          const d = Math.abs(off - window.__sampler.base)
          if (d > window.__sampler.dev) window.__sampler.dev = d
        }
        window.__sampler.samples++
      } else window.__sampler.missing++
      requestAnimationFrame(tick)
    }
    requestAnimationFrame(tick)
  })()`)
}

export async function stopScrollSampler(page) {
  return page.js(`(() => {
    window.__sampler.active = false
    return { dev: +window.__sampler.dev.toFixed(2), samples: window.__sampler.samples, missing: window.__sampler.missing }
  })()`)
}
