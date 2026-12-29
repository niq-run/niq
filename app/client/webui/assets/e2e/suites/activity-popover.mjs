// Sidebar activity popover: hovering the "working" status pill opens the
// activity details. Every fact item carries a plain highlighted small heading
// (sidebar accent colour, semibold, left aligned, no chip background/border)
// on the same line as its explanation; all explanations start at the same x
// because the heading column is sized to the widest heading. The popover
// width is content-driven (capped, viewport-safe) and centred on the row.
// Tracked waiting/background tools keep their colored event tag and row.
//
// The worker roster is patched on the fly so the popover is exercised with
// every activity fact set, independent of what the project's workers are
// actually doing.
import {
  WORKER, openBrowserPage, openTalk, mouseMove,
} from '../lib/harness.mjs'

export const meta = { name: 'activity-popover', description: 'working-status hover popover: plain accent headings, aligned description column, content-sized panel' }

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
              // A second, idle worker that is marked unread: its row must still
              // show the unread dot, unlike the working row above.
              if (!j.some(w => w.id === 'e2e-other')) j.push({ id: 'e2e-other', type: 'reason', label: 'E2E 其他', online: true })
              return new Response(JSON.stringify(j), { status: res.status, headers: { 'Content-Type': 'application/json' } })
            }
          } catch { /* keep the real response */ }
        }
        return res
      }
    })()` })

    await openTalk(page, { clear: true, extra: { 'niq-unread-workers': JSON.stringify([WORKER, 'e2e-other']) } })
    await page.waitFor(`!!document.querySelector('[data-worker-activity-label]')`, 15000)
    await page.wait(400)

    const pill = await page.js(`(() => {
      const el = document.querySelector('[data-worker-activity-label]')
      const r = el.getBoundingClientRect()
      return { x: r.left + r.width / 2, y: r.top + r.height / 2, text: el.textContent.trim(), bg: getComputedStyle(el).backgroundColor }
    })()`)
    log('pill:', JSON.stringify(pill))
    check(pill.text.includes('工作中') && pill.text.includes('限流重试中') && pill.text.includes('压缩中'), 'status pill shows the combined activity state', pill.text)

    // Record the popover's CSS transition lifecycle before hovering so the
    // enter and exit animations can be asserted without timing races.
    await page.js(`(() => {
      window.__popTransitions = []
      for (const type of ['transitionrun', 'transitionend', 'transitioncancel']) {
        document.addEventListener(type, (e) => {
          const t = e.target
          if (t && t.classList && t.classList.contains('activity-status-popover')) {
            window.__popTransitions.push(type + ':' + e.propertyName)
          }
        }, true)
      }
    })()`)

    await mouseMove(page, pill.x, pill.y)
    await page.waitFor(`!!document.querySelector('[data-popover="activity-status"]')`, 5000)
    await page.wait(250)

    const anim = await page.js(`(() => {
      const p = document.querySelector('[data-popover="activity-status"]')
      const cs = getComputedStyle(p)
      return {
        state: p.getAttribute('data-state'),
        opacity: cs.opacity,
        transform: cs.transform,
        property: cs.transitionProperty,
        duration: cs.transitionDuration,
        events: window.__popTransitions.slice(),
      }
    })()`)
    log('popover transition:', JSON.stringify(anim))
    check(anim.state === 'open' && anim.opacity === '1', 'hovering the pill settles the popover in its open state', { state: anim.state, opacity: anim.opacity })
    check(anim.property.includes('opacity') && anim.property.includes('transform') && anim.duration.split(',').every((d) => parseFloat(d) > 0), 'popover animates opacity and transform with a non-zero transition duration', { property: anim.property, duration: anim.duration })
    check(anim.events.includes('transitionrun:opacity') && anim.events.includes('transitionrun:transform'), 'opening the popover runs its fade/slide-in transition', anim.events)

    const info = await page.js(`(() => {
      const p = document.querySelector('[data-popover="activity-status"]')
      const titles = [...p.querySelectorAll('[data-activity-detail-title]')]
      const descs = [...p.querySelectorAll('[data-activity-detail-desc]')]
      const details = titles.map((title, i) => {
        const desc = descs[i]
        const ts = getComputedStyle(title)
        const ds = desc ? getComputedStyle(desc) : null
        const tr = title.getBoundingClientRect()
        const dr = desc ? desc.getBoundingClientRect() : null
        return {
          title: title.textContent.trim(),
          desc: desc ? desc.textContent.trim() : null,
          titleColor: ts.color,
          descColor: ds ? ds.color : null,
          weight: Number(ts.fontWeight),
          titleBg: ts.backgroundColor,
          titleBorder: ts.borderTopWidth,
          titleAlign: ts.textAlign,
          titleLeft: Math.round(tr.left * 10) / 10,
          titleRight: Math.round(tr.right * 10) / 10,
          titleTop: Math.round(tr.top * 10) / 10,
          descLeft: dr ? Math.round(dr.left * 10) / 10 : null,
          descTop: dr ? Math.round(dr.top * 10) / 10 : null,
          descHeight: dr ? Math.round(dr.height) : null,
          sameLine: !!dr && Math.abs(tr.top - dr.top) <= 3,
        }
      })
      const tools = [...p.querySelectorAll('[data-tracked-tool]')].map(t => ({
        call: t.getAttribute('data-tracked-tool'),
        tag: t.querySelector('span')?.textContent.trim() || null,
        tagColor: t.querySelector('span') ? getComputedStyle(t.querySelector('span')).color : null,
      }))
      const label = document.querySelector('[data-worker-activity-label]')
      const row = label?.closest('[data-row-key]')
      const pr = p.getBoundingClientRect()
      const rr = row ? row.getBoundingClientRect() : null
      return {
        rect: { left: pr.left, right: pr.right, top: pr.top, bottom: pr.bottom, width: pr.width, height: pr.height },
        scrollWidth: p.scrollWidth, clientWidth: p.clientWidth,
        rowCenter: rr ? rr.left + rr.width / 2 : null,
        panelCenter: pr.left + pr.width / 2,
        text: p.innerText, details, tools,
      }
    })()`)
    log('popover details:', JSON.stringify(info.details.map((d) => ({ title: d.title, desc: d.desc, titleLeft: d.titleLeft, descLeft: d.descLeft }))))
    log('popover geometry:', JSON.stringify({ width: Math.round(info.rect.width * 10) / 10, scrollWidth: info.scrollWidth, clientWidth: info.clientWidth, panelCenter: Math.round(info.panelCenter), rowCenter: info.rowCenter && Math.round(info.rowCenter) }))
    log('popover tools:', JSON.stringify(info.tools))

    check(info.details.length === EXPECT_TITLES.length, 'every active fact renders as a detail item', info.details.length)
    check(JSON.stringify(info.details.map((d) => d.title)) === JSON.stringify(EXPECT_TITLES), 'each detail item has its highlighted heading', info.details.map((d) => d.title))
    check(JSON.stringify(info.details.map((d) => d.desc)) === JSON.stringify(EXPECT_DESCS), 'each heading keeps its explanatory sentence', info.details.map((d) => d.desc))

    // Highlighted text only: accent colour, semibold, no chip background or border.
    check(info.details.every((d) => d.titleColor === pill.bg), 'heading text uses the sidebar highlight colour', { pillBg: pill.bg, colors: info.details.map((d) => d.titleColor) })
    check(info.details.every((d) => d.weight >= 600), 'headings are semibold small text', info.details.map((d) => d.weight))
    check(info.details.every((d) => d.titleColor !== d.descColor), 'headings stand out from their description text')
    check(info.details.every((d) => d.titleBg === 'rgba(0, 0, 0, 0)' && d.titleBorder === '0px'), 'headings are plain text (no background colour, no border)', info.details.map((d) => ({ bg: d.titleBg, border: d.titleBorder })))

    // Left aligned headings, one shared starting x for every description.
    const titleLefts = info.details.map((d) => d.titleLeft)
    const descLefts = info.details.map((d) => d.descLeft)
    check(Math.max(...titleLefts) - Math.min(...titleLefts) <= 0.5, 'all headings start at the same left edge', titleLefts)
    check(info.details.every((d) => d.titleAlign === 'left' || d.titleAlign === 'start'), 'heading text is left aligned', info.details.map((d) => d.titleAlign))
    check(Math.max(...descLefts) - Math.min(...descLefts) <= 0.5, 'all descriptions start at one aligned x position', descLefts)
    check(info.details.every((d) => d.descLeft >= d.titleRight + 4), 'aligned description column leaves a gap after the widest heading', info.details.map((d) => ({ titleRight: d.titleRight, descLeft: d.descLeft })))
    check(info.details.every((d) => d.sameLine && d.descHeight <= 22), 'heading and description share one line', info.details.map((d) => ({ sameLine: d.sameLine, h: d.descHeight })))

    // Content-driven width: fits the natural content (not a fixed column), is
    // capped, and the panel is centred on its sidebar row.
    check(info.rect.width <= 460 && info.rect.width >= 200, 'popover width is capped and compact', info.rect.width)
    check(Math.abs(info.rect.width - info.scrollWidth) <= 3 && Math.abs(info.rect.width - info.clientWidth) <= 3, 'popover width fits its content (max-content, no stretched or overflowing box)', { width: info.rect.width, scrollWidth: info.scrollWidth, clientWidth: info.clientWidth })
    check(info.rect.left >= 8 && info.rect.right <= 1440 - 8, 'popover stays inside the viewport', info.rect)
    // Centred on the row when there is room; a row close to a screen edge
    // clamps the panel to that edge's margin instead.
    const centeredOnRow = info.rowCenter !== null && Math.abs(info.panelCenter - info.rowCenter) <= 1.5
    const clampedLeft = Math.abs(info.rect.left - 8) <= 0.5
    const clampedRight = Math.abs(info.rect.right - (1440 - 8)) <= 0.5
    check(centeredOnRow || clampedLeft || clampedRight, 'popover is centred on the sidebar row or clamped to the viewport edge', { panelCenter: info.panelCenter, rowCenter: info.rowCenter, left: info.rect.left, right: info.rect.right })

    check(info.tools.length === 2 && info.tools[0].tag === 'bash' && info.tools[1].tag === 'program.run', 'tracked waiting/background tools still render with their colored event tags', info.tools)
    check(info.tools.every((t) => t.call && t.tagColor), 'tracked tool rows keep their call id and tag colour', info.tools)

    // Moving away dismisses the popover as before, and the exit transition
    // plays before the panel is removed from the DOM.
    const runsBeforeClose = await page.js(`window.__popTransitions.length`)
    await mouseMove(page, 1200, 500)
    await page.waitFor(`!document.querySelector('[data-popover="activity-status"]')`, 1500)
    check(!(await page.js(`!!document.querySelector('[data-popover="activity-status"]')`)), 'moving the pointer away closes the popover')
    const exitEvents = await page.js(`window.__popTransitions.slice(${runsBeforeClose})`)
    log('popover exit transition:', JSON.stringify(exitEvents))
    check(exitEvents.includes('transitionrun:opacity') && exitEvents.includes('transitionrun:transform'), 'closing the popover runs its fade/slide-out transition before unmounting', exitEvents)

    // A live activity pill replaces the unread completion dot; an idle worker
    // that still carries unread state keeps its dot.
    const dots = await page.js(`(() => ({
      working: {
        label: !!document.querySelector('[data-worker-row="${WORKER}"] [data-worker-activity-label]'),
        unread: !!document.querySelector('[data-worker-row="${WORKER}"] [data-worker-unread]'),
      },
      other: {
        label: !!document.querySelector('[data-worker-row="e2e-other"] [data-worker-activity-label]'),
        unread: !!document.querySelector('[data-worker-row="e2e-other"] [data-worker-unread]'),
      },
    }))()`)
    log('unread dots:', JSON.stringify(dots))
    check(dots.working.label && !dots.working.unread, 'a worker showing a working/activity status pill hides its unread dot', dots.working)
    check(dots.other.unread && !dots.other.label, 'an idle worker with unread state still shows the unread dot', dots.other)
  } finally {
    await page.close()
  }
}
