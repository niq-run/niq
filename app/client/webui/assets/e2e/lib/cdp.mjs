// Minimal Chrome DevTools Protocol client used by the WebUI end-to-end suites.
// It talks to an already-running Chrome with --remote-debugging-port (the
// runner starts a headless one when the port is not open). No dependencies.
export const CDP_PORT = Number(process.env.NIQ_CDP_PORT || 9333)

export async function openPage(url, opts = {}) {
  const res = await fetch(`http://127.0.0.1:${CDP_PORT}/json/new?${encodeURIComponent('about:blank')}`, { method: 'PUT' })
  if (!res.ok) throw new Error(`CDP /json/new failed: ${res.status} ${await res.text()}`)
  const target = await res.json()
  const ws = new WebSocket(target.webSocketDebuggerUrl)
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject })
  let seq = 0
  const pending = new Map()
  ws.onmessage = (ev) => {
    const msg = JSON.parse(ev.data)
    if (!msg.id) return
    const p = pending.get(msg.id)
    if (!p) return
    pending.delete(msg.id)
    if (msg.error) p.reject(new Error(JSON.stringify(msg.error)))
    else p.resolve(msg.result)
  }
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++seq
    pending.set(id, { resolve, reject })
    ws.send(JSON.stringify({ id, method, params }))
  })
  await send('Page.enable')
  await send('Runtime.enable')
  await send('Network.enable')
  await send('Network.setCacheDisabled', { cacheDisabled: true })
  // Make this tab the active one so requestAnimationFrame is not throttled by
  // a previously opened tab holding visibility (frame-sampled suites rely on it).
  try { await send('Page.bringToFront') } catch { /* older endpoints */ }
  if (opts.width && opts.height) {
    await send('Emulation.setDeviceMetricsOverride', { width: opts.width, height: opts.height, deviceScaleFactor: 1, mobile: false })
  }
  const js = async (expression) => {
    const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true })
    if (r.exceptionDetails) {
      throw new Error('JS exception: ' + (r.exceptionDetails.exception?.description || r.exceptionDetails.text))
    }
    return r.result?.value
  }
  const wait = (ms) => new Promise((r) => setTimeout(r, ms))
  const waitFor = async (expr, timeout = 8000, interval = 80) => {
    const end = Date.now() + timeout
    while (Date.now() < end) {
      try { if (await js(expr)) return true } catch { /* page may be navigating */ }
      await wait(interval)
    }
    throw new Error('waitFor timeout: ' + expr)
  }
  const navigate = async (u) => {
    await send('Page.navigate', { url: u })
    await wait(300)
    await waitFor(`document.readyState === 'complete'`)
  }
  const close = async () => {
    try { ws.close() } catch { /* already closed */ }
    try { await fetch(`http://127.0.0.1:${CDP_PORT}/json/close/${target.id}`) } catch { /* target gone */ }
  }
  if (url) await navigate(url)
  return { targetId: target.id, send, js, wait, waitFor, navigate, close }
}
