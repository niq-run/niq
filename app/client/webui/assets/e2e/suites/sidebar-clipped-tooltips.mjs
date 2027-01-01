// Sidebar clipped text: when a narrow sidebar hides part of a workspace title,
// worker name, worker id/aux line, etc., hovering the clipped element shows
// the full string in a compact content-sized floating card.
import {
  WORKER, openBrowserPage, openTalk, mouseMove,
} from '../lib/harness.mjs'

export const meta = {
  name: 'sidebar-clipped-tooltips',
  description: 'clipped sidebar text reveals its full value in a content-sized hover card',
}

const WS_LABEL = '这是一个非常非常长的工作区标题用来测试窄侧边栏下的省略和悬浮完整显示效果'
const WORKER_LABEL = '这是一个很长的推理工作单元名称'
const LONG_WORKER_ID = 'worker-with-an-extremely-long-id-that-will-be-clipped-in-the-second-line-1234567890'

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1320, height: 960 })
  try {
    // Keep the real project/history (so openTalk stays deterministic) and just
    // lengthen the visible identity fields on the selected worker, a workspace
    // header, and one extra row with a long id.
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
      const WORKER = ${JSON.stringify(WORKER)}
      const WS_LABEL = ${JSON.stringify(WS_LABEL)}
      const WORKER_LABEL = ${JSON.stringify(WORKER_LABEL)}
      const LONG_WORKER_ID = ${JSON.stringify(LONG_WORKER_ID)}
      const orig = window.fetch.bind(window)
      window.fetch = async (input, init) => {
        const res = await orig(input, init)
        const raw = typeof input === 'string' ? input : (input && input.url) || ''
        const u = new URL(raw, location.origin)
        const method = String(((init && init.method) || (input && input.method) || 'GET')).toUpperCase()
        if (u.pathname.endsWith('/api/workers') && method === 'GET') {
          try {
            const list = await res.clone().json()
            if (!Array.isArray(list)) return res
            const ws = list.find((w) => w && w.type === 'workspace')
            if (!ws) return res
            ws.label = WS_LABEL
            const target = list.find((w) => w && w.id === WORKER)
            if (target) {
              target.label = WORKER_LABEL
              target.params = { ...(target.params || {}), workspaces: [ws.id] }
              target.tags = ['webui/resident']
              target.online = true
              target.activity = { reasoning: false, unhandled: 0, urgent: 0, pending_tools: 0, compacting: false, rate_limit_pending: false, rate_limit_remaining: 0 }
            }
            if (!list.some((w) => w && w.id === LONG_WORKER_ID)) {
              list.push({
                id: LONG_WORKER_ID, type: 'reason', label: '长 ID 工作单元', online: true,
                placement: 'in-process', managed: true, state: 'running',
                params: { allow_label_update: true, workspaces: [ws.id] }, tags: ['webui/resident'],
                publish_allow: [], subscribe_allow: [],
                last_active_at: new Date(Date.now() - 5 * 60 * 1000).toISOString(),
                activity: { reasoning: false, unhandled: 0, urgent: 0, pending_tools: 0, compacting: false, rate_limit_pending: false, rate_limit_remaining: 0 },
              })
            }
            return new Response(JSON.stringify(list), { status: 200, headers: { 'Content-Type': 'application/json' } })
          } catch { return res }
        }
        return res
      }
    })()` })
    await openTalk(page, {
      worker: WORKER,
      clear: true,
      extra: {
        'niq-sidebar-worker-select-mode': 'single',
        'niq-sidebar-worker-filter': JSON.stringify({ groupBy: 'workspace' }),
      },
    })
    await page.waitFor(`!!document.querySelector('.workspace-group-title') && !!document.querySelector('[data-worker-row="${WORKER}"]') && !!document.querySelector('[data-worker-row="${LONG_WORKER_ID}"]')`, 10000)
    await page.wait(300)

    const tipOf = async () => {
      await page.waitFor(`!!document.querySelector('[data-fade-tooltip]')`, 3000)
      return page.js(`(() => {
        const el = document.querySelector('[data-fade-tooltip]')
        const r = el.getBoundingClientRect()
        return { text: el.textContent, width: Math.round(r.width * 10) / 10 }
      })()`)
    }
    const leave = async () => {
      await mouseMove(page, 20, 900)
      await page.waitFor(`!document.querySelector('[data-fade-tooltip]')`, 3000)
    }

    // 1) Clipped workspace title (long enough to hit the 280px cap).
    const ws = await page.js(`(() => {
      const el = document.querySelector('.workspace-group-title')
      const r = el.getBoundingClientRect()
      return { clipped: el.scrollWidth > el.clientWidth + 1, x: r.left + r.width / 2, y: r.top + r.height / 2 }
    })()`)
    await mouseMove(page, ws.x, ws.y)
    const wsTip = await tipOf()
    log('workspace title tip:', JSON.stringify({ ws, tip: wsTip }))
    check(ws.clipped && wsTip.text === WS_LABEL && wsTip.width <= 480, 'hovering a clipped workspace title shows its full text in a capped content-sized card', { ws, tip: wsTip })
    await leave()

    // 2) Clipped second-line worker id.
    const aux = await page.js(`(() => {
      const el = document.querySelector('[data-worker-row="${LONG_WORKER_ID}"] [data-worker-aux-row] > span')
      if (!el) return null
      const r = el.getBoundingClientRect()
      return { clipped: el.scrollWidth > el.clientWidth + 1, x: r.left + r.width / 2, y: r.top + r.height / 2 }
    })()`)
    await mouseMove(page, aux.x, aux.y)
    const auxTip = await tipOf()
    log('worker id tip:', JSON.stringify({ aux, tip: auxTip }))
    check(!!aux && aux.clipped && auxTip.text === LONG_WORKER_ID && auxTip.width <= 480, 'hovering a clipped second-line worker id shows the full id', { aux, tip: auxTip })
    await leave()

    // 3) Clipped first-line worker name; the card sizes to the content instead
    // of always taking the full 280px cap.
    const name = await page.js(`(() => {
      const el = document.querySelector('[data-worker-row="${WORKER}"] [data-worker-block="name"]')
      if (!el) return null
      const r = el.getBoundingClientRect()
      return { clipped: el.scrollWidth > el.clientWidth + 1, x: r.left + Math.min(r.width / 2, 40), y: r.top + r.height / 2 }
    })()`)
    await mouseMove(page, name.x, name.y)
    await page.wait(350)
    const nameTip = await tipOf()
    log('worker name tip:', JSON.stringify({ name, tip: nameTip }))
    check(!!name && name.clipped && nameTip.text === WORKER_LABEL && nameTip.width > 0 && nameTip.width < 280, 'hovering a clipped worker name shows the full label in a card sized to its content', { name, tip: nameTip })
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
