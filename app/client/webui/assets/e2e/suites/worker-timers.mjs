// Sidebar timer markers: the backend roster maps future timer-worker tasks
// onto their calling worker. A worker with a future timer shows a timer pill
// even without reason activity; hovering the row opens the activity popover
// with the timer list, and the panel updates (with a fade) while hovered.
import {
  WORKER, openBrowserPage, openTalk, mouseMove,
} from '../lib/harness.mjs'

export const meta = { name: 'worker-timers', description: 'sidebar timer marker and hover popover details' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
      const mkTimers = () => {
        const now = Date.now()
        return [
          { timer_id: 'timer_e2e_1', tick_type: 'tool_call_timeout', purpose: 'wait for bash', fire_at: new Date(now + 10 * 60 * 1000).toISOString() },
          { timer_id: 'timer_e2e_2', tick_type: 'reminder', purpose: 'standup reminder', fire_at: new Date(now + 60 * 60 * 1000).toISOString() },
        ]
      }
      window.__mockTimers = mkTimers()
      window.__mockActivity = {
        reasoning: true, unhandled: 0, urgent: 0, pending_tools: 0,
        tracked_tools: [], compacting: false, rate_limit_pending: false, rate_limit_remaining: 0,
      }
      const orig = window.fetch.bind(window)
      window.fetch = async (input, init) => {
        const res = await orig(input, init)
        const u = typeof input === 'string' ? input : (input && input.url) || ''
        if (/\\/api\\/workers$/.test(u)) {
          try {
            const j = await res.clone().json()
            if (Array.isArray(j)) {
              for (const w of j) if (w.id === ${JSON.stringify(WORKER)}) {
                if (window.__mockActivity) w.activity = window.__mockActivity
                else delete w.activity
                w.online = true
                w.timers = window.__mockTimers
              }
              if (!j.some(w => w.id === 'e2e-timer-unread')) {
                j.push({
                  id: 'e2e-timer-unread', type: 'reason', label: '定时未读', online: true,
                  timers: [{ timer_id: 'timer_e2e_unread', tick_type: 'reminder', purpose: 'unread timer', fire_at: new Date(Date.now() + 20 * 60 * 1000).toISOString() }],
                })
              }
              if (!j.some(w => w.id === 'e2e-long-worker-id-that-keeps-going-and-going-1234567890')) {
                j.push({
                  id: 'e2e-long-worker-id-that-keeps-going-and-going-1234567890', type: 'reason',
                  online: true, last_active_at: new Date(Date.now() - 5 * 60 * 1000).toISOString(),
                })
              }
              return new Response(JSON.stringify(j), { status: res.status, headers: { 'Content-Type': 'application/json' } })
            }
          } catch { /* keep the real response */ }
        }
        return res
      }
    })()` })

    await openTalk(page, { clear: true, extra: { 'niq-unread-workers': JSON.stringify(['e2e-timer-unread']) } })
    await page.waitFor(`!!document.querySelector('[data-worker-row="${WORKER}"] [data-worker-activity-label]')`, 15000)
    await page.wait(300)

    const marker = await page.js(`(() => {
      const row = document.querySelector('[data-worker-row="${WORKER}"]')
      const activity = row?.querySelector('[data-worker-activity-label]')
      const timer = row?.querySelector('[data-worker-timer-tag]')
      const wrap = row?.querySelector('[data-worker-status-tags]')
      if (!activity || !timer || !wrap) return null
      const r = wrap.getBoundingClientRect()
      const acs = getComputedStyle(activity)
      const tcs = getComputedStyle(timer)
      return {
        activityText: (activity.innerText || '').trim(),
        timerText: (timer.innerText || '').trim(),
        x: r.left + r.width / 2,
        y: r.top + r.height / 2,
        activityBg: acs.backgroundColor,
        timerBg: tcs.backgroundColor,
        timerBorder: tcs.borderTopWidth,
        activityTransition: { property: acs.transitionProperty, duration: acs.transitionDuration },
      }
    })()`)
    log('timer marker:', JSON.stringify(marker))

    await page.waitFor(`!!document.querySelector('[data-worker-row="e2e-timer-unread"] [data-worker-timer-tag]')`, 10000)
    const unreadGap = await page.js(`(() => {
      const row = document.querySelector('[data-worker-row="e2e-timer-unread"]')
      const tag = row?.querySelector('[data-worker-timer-tag]')
      const dot = row?.querySelector('[data-worker-unread]')
      if (!tag || !dot) return null
      return { tagRight: tag.getBoundingClientRect().right, dotLeft: dot.getBoundingClientRect().left }
    })()`)
    log('timer tag / unread gap:', JSON.stringify(unreadGap))
    const unreadTagStyle = await page.js(`(() => {
      const tag = document.querySelector('[data-worker-row="e2e-timer-unread"] [data-worker-timer-tag]')
      if (!tag) return null
      const cs = getComputedStyle(tag)
      return { text: (tag.innerText || '').trim(), bg: cs.backgroundColor, border: cs.borderTopWidth }
    })()`)
    check(!!unreadGap && unreadGap.dotLeft - unreadGap.tagRight >= 5, 'a timer tag keeps clear spacing from the unread dot', unreadGap)
    check(!!unreadTagStyle && unreadTagStyle.text === '定时' && unreadTagStyle.border === '1px' && unreadTagStyle.bg !== marker.activityBg, 'the neutral timer tag shows only its label without the highlighted accent', unreadTagStyle)
    check(!!marker && marker.activityText === '工作中' && marker.timerText === '定时' && marker.timerBorder === '1px' && marker.timerBg !== marker.activityBg, 'the non-watchdog timer tag stays visible beside an activity pill', marker)

    await page.waitFor(`!!document.querySelector('[data-worker-row="e2e-long-worker-id-that-keeps-going-and-going-1234567890"] [data-worker-aux-row]')`, 10000)
    const longAux = await page.js(`(() => {
      const row = document.querySelector('[data-worker-row="e2e-long-worker-id-that-keeps-going-and-going-1234567890"]')
      const aux = row?.querySelector('[data-worker-aux-row]')
      const spans = aux ? [...aux.children] : []
      if (!aux || spans.length < 2) return null
      const id = spans[0]
      const active = spans[1]
      const ir = id.getBoundingClientRect()
      const ar = active.getBoundingClientRect()
      return {
        idEllipsized: id.scrollWidth > id.clientWidth + 1,
        activeText: (active.innerText || '').trim(),
        activeClipped: active.scrollWidth > active.clientWidth + 1,
        activeRight: ar.right,
        auxRight: aux.getBoundingClientRect().right,
        gap: ar.left - ir.right,
      }
    })()`)
    log('long id aux row:', JSON.stringify(longAux))
    check(!!longAux && longAux.idEllipsized && /分钟前/.test(longAux.activeText) && !longAux.activeClipped && longAux.gap >= 6 && longAux.activeRight <= longAux.auxRight + 0.5, 'a long worker id ellipsizes without covering or clipping the last-active time', longAux)

    await mouseMove(page, marker.x, marker.y)
    await page.waitFor(`!!document.querySelector('[data-popover="activity-status"]')`, 5000)
    await page.wait(280)

    const panel = await page.js(`(() => {
      const p = document.querySelector('[data-popover="activity-status"]')
      const titles = [...p.querySelectorAll('[data-activity-detail-title]')].map(e => e.innerText.trim())
      const descs = [...p.querySelectorAll('[data-activity-detail-desc]')].map(e => e.innerText.trim())
      const titleLeft = p.querySelector('[data-activity-detail-title]')?.getBoundingClientRect().left ?? null
      const timers = [...p.querySelectorAll('[data-scheduled-timer]')].map(e => {
        const tag = e.firstElementChild?.firstElementChild
        let tagTextLeft = null
        if (tag) {
          const range = document.createRange()
          range.selectNodeContents(tag)
          tagTextLeft = range.getBoundingClientRect().left
        }
        return {
          id: e.getAttribute('data-scheduled-timer'),
          text: (e.innerText || '').replace(/\\s+/g, ' ').trim(),
          title: e.getAttribute('title') || '',
          tagTextLeft,
        }
      })
      return { header: (p.innerText || '').split('\\n')[0], titles, descs, timers, titleLeft }
    })()`)
    log('timer popover:', JSON.stringify(panel))
    check(panel.titles.includes('定时任务') && panel.descs.some(d => d.includes('2 个未来将触发的定时任务')), 'the hover popover explains the scheduled timer count', { titles: panel.titles, descs: panel.descs })
    check(panel.timers.length === 2 && panel.timers[0].id === 'timer_e2e_1' && panel.timers[0].text.includes('超时') && panel.timers[0].text.includes('wait for bash'), 'the first scheduled timer shows its type, purpose and fire time', panel.timers[0])
    check(panel.timers[1].id === 'timer_e2e_2' && panel.timers[1].text.includes('提醒') && panel.timers[1].text.includes('standup reminder'), 'the second scheduled timer is listed too', panel.timers[1])
    check(panel.timers[0].title.includes('wait for bash') && /\d{4}-\d{2}-\d{2}/.test(panel.timers[0].title), 'timer rows carry the full date in their hover title', panel.timers[0].title)
    check(panel.timers.every(t => t.tagTextLeft !== null && Math.abs(t.tagTextLeft - panel.titleLeft) <= 1), 'timer tag text is left-aligned with the section title', { titleLeft: panel.titleLeft, tagTextLeft: panel.timers.map(t => t.tagTextLeft) })

    // Live update while the pointer stays over the row: the next roster poll
    // replaces the timer list, the pill and open popover follow, and the body
    // cross-fades instead of snapping.
    await page.js(`(() => {
      window.__fadeEvents = []
      window.__pillTransitions = []
      document.addEventListener('transitionrun', (e) => {
        const t = e.target
        if (t && t.hasAttribute && t.hasAttribute('data-fade-swap')) window.__fadeEvents.push(e.propertyName)
        if (t && t.classList && t.classList.contains('worker-activity-label')) window.__pillTransitions.push(e.propertyName)
      }, true)
      window.__mockActivity = null
      window.__mockTimers = [
        { timer_id: 'timer_e2e_3', tick_type: 'interval', purpose: 'health ping', fire_at: new Date(Date.now() + 15 * 60 * 1000).toISOString(), interval_ms: 900000 },
      ]
    })()`)
    await page.waitFor(`(() => {
      const row = document.querySelector('[data-worker-row="${WORKER}"]')
      return !!row && !row.querySelector('[data-worker-activity-label]') && !!row.querySelector('[data-worker-timer-tag]')
    })()`, 8000)
    await page.wait(450)
    const updated = await page.js(`(() => ({
      activityGone: !document.querySelector('[data-worker-row="${WORKER}"] [data-worker-activity-label]'),
      timerText: (document.querySelector('[data-worker-row="${WORKER}"] [data-worker-timer-tag]')?.innerText || '').trim(),
      timerNeutral: (() => {
        const tag = document.querySelector('[data-worker-row="${WORKER}"] [data-worker-timer-tag]')
        if (!tag) return null
        const cs = getComputedStyle(tag)
        return { bg: cs.backgroundColor, color: cs.color, border: cs.borderTopWidth }
      })(),
      rowText: (document.querySelector('[data-worker-row="${WORKER}"] [data-worker-status-tags]')?.innerText || '').replace(/\\s+/g, ' ').trim(),
      open: !!document.querySelector('[data-popover="activity-status"][data-state="open"]'),
      timers: [...document.querySelectorAll('[data-popover="activity-status"] [data-scheduled-timer]')].map(e => ({
        id: e.getAttribute('data-scheduled-timer'),
        text: (e.innerText || '').replace(/\\s+/g, ' ').trim(),
      })),
      fades: window.__fadeEvents.slice(),
      pillTransitions: window.__pillTransitions.slice(),
    }))()`)
    log('live timer update:', JSON.stringify(updated))
    check(updated.activityGone && updated.timerText === '定时' && updated.rowText === '定时', 'the activity pill clears and only the neutral timer tag remains', { rowText: updated.rowText, timerText: updated.timerText })
    check(!!updated.timerNeutral && updated.timerNeutral.border === '1px' && updated.timerNeutral.bg !== marker.activityBg, 'the neutral timer tag uses normal styling instead of the highlighted accent', updated.timerNeutral)
    check(updated.open && updated.timers.length === 1 && updated.timers[0].id === 'timer_e2e_3' && updated.timers[0].text.includes('周期') && updated.timers[0].text.includes('health ping'), 'the open popover updates its timer list without re-hovering', updated)
    check(updated.fades.includes('opacity'), 'live timer updates cross-fade through the opacity transition', updated.fades)
    check(updated.pillTransitions.includes('width') && marker.activityTransition.property.includes('width') && parseFloat(marker.activityTransition.duration) > 0, 'the activity tag width eases as it collapses beside the timer tag', { events: updated.pillTransitions, transition: marker.activityTransition })

    await mouseMove(page, 1200, 500)
    await page.waitFor(`!document.querySelector('[data-popover="activity-status"]')`, 1500)
    check(!(await page.js(`!!document.querySelector('[data-popover="activity-status"]')`)), 'moving the pointer away still closes the popover')
  } finally {
    await page.js(`localStorage.clear()`).catch(() => { })
    await page.close()
  }
}
