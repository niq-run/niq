// Sidebar activity popover: hovering the "working" status pill opens the
// activity details. Every fact item carries a highlighted small heading (in
// the sidebar accent colour, semibold) next to its explanation on the same
// line, so the popover can be scanned by heading; tracked waiting/background
// tools keep their colored event tag and row.
//
// The worker roster is patched on the fly so the popover is exercised with
// every activity fact set, independent of what the project's workers are
// actually doing.
import {
  WORKER, openBrowserPage, openTalk, mouseMove,
} from '../lib/harness.mjs'

export const meta = { name: 'activity-popover', description: 'working-status hover popover: highlighted detail headings, facts and tracked tools' }

const EXPECT_TITLES = ['生成回复', '等待工具', '待处理', '抢占等待', '压缩上下文', '限流重试', '后台任务']
const EXPECT_DESCS = [
  '模型正在生成回复',
  '正在等待 2 个工具调用返回',
  '还有 3 条新消息或结果待处理',
  '其中 1 条会抢占当前等待',
  '正在后台压缩上下文',
  '触发限流，正在等待自动重试（剩余 4 次）',
  '有 1 个后台异步任务仍在运行',
]

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
      const orig = window.fetch.bind(window)
      const now = Date.now()
      window.__mockActivity = {
        reasoning: true, unhandled: 3, urgent: 1, pending_tools: 2,
        compacting: true, rate_limit_pending: true, rate_limit_remaining: 4,
        tracked_tools: [
          { call_id: 'call_pending_1', name: 'bash', event: 'bash', target_id: 'bash-1', status: 'pending', park_cause: 'pending', issued_at: now - 30000 },
          { call_id: 'call_async_2', name: 'delegate', event: 'program.run', target_id: 'tui', status: 'pending', park_cause: 'async', issued_at: now - 120000 },
        ],
      }
      window.fetch = async (input, init) => {
        const res = await orig(input, init)
        const u = typeof input === 'string' ? input : (input && input.url) || ''
        if (/\\/api\\/workers$/.test(u)) {
          try {
            const j = await res.clone().json()
            if (Array.isArray(j)) {
              for (const w of j) if (w.id === ${JSON.stringify(WORKER)}) w.activity = window.__mockActivity
              return new Response(JSON.stringify(j), { status: res.status, headers: { 'Content-Type': 'application/json' } })
            }
          } catch { /* keep the real response */ }
        }
        return res
      }
    })()` })

    await openTalk(page, { clear: true })
    await page.waitFor(`!!document.querySelector('[data-worker-activity-label]')`, 15000)
    await page.wait(400)

    const pill = await page.js(`(() => {
      const el = document.querySelector('[data-worker-activity-label]')
      const r = el.getBoundingClientRect()
      return { x: r.left + r.width / 2, y: r.top + r.height / 2, text: el.textContent.trim(), bg: getComputedStyle(el).backgroundColor }
    })()`)
    log('pill:', JSON.stringify(pill))
    check(pill.text.includes('工作中') && pill.text.includes('限流重试中') && pill.text.includes('压缩中'), 'status pill shows the combined activity state', pill.text)

    await mouseMove(page, pill.x, pill.y)
    await page.waitFor(`!!document.querySelector('[data-popover="activity-status"]')`, 5000)
    await page.wait(250)

    const info = await page.js(`(() => {
      const p = document.querySelector('[data-popover="activity-status"]')
      const details = [...p.querySelectorAll('[data-activity-detail]')].map(d => {
        const title = d.querySelector('[data-activity-detail-title]')
        const desc = d.querySelector('[data-activity-detail-desc]')
        const ts = title ? getComputedStyle(title) : null
        const ds = desc ? getComputedStyle(desc) : null
        const tr = title ? title.getBoundingClientRect() : null
        const dr = desc ? desc.getBoundingClientRect() : null
        return {
          title: title ? title.textContent.trim() : null,
          desc: desc ? desc.textContent.trim() : null,
          titleColor: ts ? ts.color : null,
          descColor: ds ? ds.color : null,
          weight: ts ? Number(ts.fontWeight) : null,
          titleFont: ts ? parseFloat(ts.fontSize) : null,
          descFont: ds ? parseFloat(ds.fontSize) : null,
          titleBg: ts ? ts.backgroundColor : null,
          lines: d.children.length,
          // Same visual line: headings and description tops agree and the
          // description starts to the right of the heading.
          sameLine: !!(tr && dr) && Math.abs(tr.top - dr.top) <= 3 && dr.left >= tr.right - 0.5,
          rowHeight: Math.round(d.getBoundingClientRect().height),
        }
      })
      const tools = [...p.querySelectorAll('[data-tracked-tool]')].map(t => ({
        call: t.getAttribute('data-tracked-tool'),
        tag: t.querySelector('span')?.textContent.trim() || null,
        tagColor: t.querySelector('span') ? getComputedStyle(t.querySelector('span')).color : null,
      }))
      return { rect: p.getBoundingClientRect().toJSON(), text: p.innerText, details, tools }
    })()`)
    log('popover details:', JSON.stringify(info.details.map((d) => ({ title: d.title, desc: d.desc }))))
    log('popover tools:', JSON.stringify(info.tools))

    check(info.details.length === EXPECT_TITLES.length, 'every active fact renders as a detail item', info.details.length)
    check(JSON.stringify(info.details.map((d) => d.title)) === JSON.stringify(EXPECT_TITLES), 'each detail item has its highlighted heading', info.details.map((d) => d.title))
    check(JSON.stringify(info.details.map((d) => d.desc)) === JSON.stringify(EXPECT_DESCS), 'each heading keeps its explanatory sentence', info.details.map((d) => d.desc))

    // Highlighted: title shares the sidebar accent (the pill background), is
    // semibold, and is visually distinct from the plain description text.
    const allTitlesAccent = info.details.every((d) => d.titleColor === pill.bg)
    const allSemibold = info.details.every((d) => d.weight >= 600)
    const allDistinct = info.details.every((d) => d.titleColor !== d.descColor)
    check(allTitlesAccent, 'detail headings use the sidebar highlight colour', { pillBg: pill.bg, colors: info.details.map((d) => d.titleColor) })
    check(allSemibold, 'detail headings are semibold small text', info.details.map((d) => d.weight))
    check(allDistinct, 'headings stand out from their description text', info.details.map((d) => [d.titleColor, d.descColor]))
    check(info.details.every((d) => d.lines === 2 && d.sameLine && d.rowHeight <= 22), 'heading and description share one line (no stacked two-line item)', info.details.map((d) => ({ sameLine: d.sameLine, h: d.rowHeight })))

    check(info.tools.length === 2 && info.tools[0].tag === 'bash' && info.tools[1].tag === 'program.run', 'tracked waiting/background tools still render with their colored event tags', info.tools)
    check(info.tools.every((t) => t.call && t.tagColor), 'tracked tool rows keep their call id and tag colour', info.tools)

    // Moving away dismisses the popover as before.
    await mouseMove(page, 1200, 500)
    await page.wait(450)
    check(!(await page.js(`!!document.querySelector('[data-popover="activity-status"]')`)), 'moving the pointer away closes the popover')
  } finally {
    await page.close()
  }
}
