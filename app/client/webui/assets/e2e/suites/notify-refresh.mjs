// Worker roster polling: a working worker no longer keeps the sidebar on a
// 1 s poll. The roster polls slowly at rest, and a notification (a finished
// turn or a waiting approval, i.e. the moment its chime would play) refreshes
// the roster once right away.
import {
  WORKER, openBrowserPage, openTalk, installSseInjection,
} from '../lib/harness.mjs'

export const meta = { name: 'notify-refresh', description: 'working state keeps slow roster polling; a notification triggers one immediate roster refresh' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `(() => {
      window.__workerPolls = []
      window.__notifications = []
      class FakeNotification {
        static permission = 'granted'
        static requestPermission = async () => 'granted'
        constructor(title, opts) { window.__notifications.push({ title, opts }); this.close = () => {} }
      }
      Object.defineProperty(window, 'Notification', { value: FakeNotification, configurable: true })
      const orig = window.fetch.bind(window)
      window.fetch = async (input, init) => {
        const u = typeof input === 'string' ? input : (input && input.url) || ''
        const method = (init && init.method) || (input && input.method) || 'GET'
        if (String(method).toUpperCase() === 'GET' && /\\/api\\/workers(?:\\?|$)/.test(u)) {
          window.__workerPolls.push(Date.now())
          const res = await orig(input, init)
          try {
            const j = await res.clone().json()
            if (Array.isArray(j)) {
              for (const w of j) if (w.id === ${JSON.stringify(WORKER)}) {
                w.activity = { reasoning: true }
                w.online = true
              }
              return new Response(JSON.stringify(j), { status: 200, headers: { 'Content-Type': 'application/json' } })
            }
          } catch { /* keep the real response */ }
          return res
        }
        return orig(input, init)
      }
    })()` })
    await installSseInjection(page)
    await openTalk(page, {
      clear: true,
      extra: { 'niq-approval-notify': '1', 'niq-approval-notify-sound': '1' },
    })
    await page.waitFor(`!!document.querySelector('[data-worker-activity-label]')`, 10000)
    await page.wait(1500)

    // A working worker must not turn the roster into a 1 s poll (~6 hits in
    // this window); the slow 5 s interval yields one (occasionally two).
    const p0 = await page.js('window.__workerPolls.length')
    await page.wait(6000)
    const p1 = await page.js('window.__workerPolls.length')
    log('working worker roster polls over 6 s:', p1 - p0)
    check(p1 - p0 <= 2, 'working state keeps slow roster polling instead of a 1 s loop', { polls: p1 - p0 })

    // A terminal response announces itself (and plays the chime when enabled);
    // at that moment the roster is refreshed once, without waiting for the
    // next slow tick.
    const before = await page.js('({ polls: window.__workerPolls.length, notes: window.__notifications.length })')
    const t = await page.js('Date.now()')
    await page.js(`window.__injectEvt({
      id: 'notify-refresh-resp-1',
      type: 'reason.response',
      worker_id: ${JSON.stringify(WORKER)},
      target_worker_id: '',
      timestamp: ${t},
      trace_id: 'notify-refresh-trace',
      payload: { content: ['done'], meta: { duration_ms: 100, tool_calls: 0 } },
    })`)
    await page.waitFor(`window.__notifications.length > ${before.notes}`, 3000)
    await page.wait(400)
    const after = await page.js('({ polls: window.__workerPolls.length, notes: window.__notifications.length, titles: window.__notifications.map(n => n.title) })')
    log('notification refresh:', JSON.stringify({ before, after }))
    check(after.notes === before.notes + 1, 'a terminal reply triggers one notification', { before: before.notes, after: after.notes, titles: after.titles })
    check(after.polls === before.polls + 1, 'the notification triggers one immediate roster refresh', { before: before.polls, after: after.polls })
  } finally {
    await page.close()
  }
}
