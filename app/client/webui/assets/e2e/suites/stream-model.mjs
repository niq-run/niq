// Streaming model (pure functions in views/talk/streaming.ts), exercised
// through the Vite dev server's served module. Locks down the invariant behind
// live-window pruning: dropping delta frames whose phase already finalized
// never changes the accumulated live traces or tool partials, and a delta that
// can never accumulate is dead on arrival.
// Dev-server only: the built bundle has no /src/* modules.
import { Skip, openBrowserPage, openTalk } from '../lib/harness.mjs'

export const meta = { name: 'stream-model', description: 'delta pruning invariant + stream finalizer (Vite dev only)' }

export default async function run({ check, log }) {
  const page = await openBrowserPage({ width: 1440, height: 1000 })
  try {
    await openTalk(page, { worker: process.env.NIQ_E2E_WORKER || 'cluster' })
    const res = await page.js(`(async () => {
      try {
        const mod = await import('/src/views/talk/streaming.ts')
        let ts = 1000
        const ev = (id, type, extra = {}) => ({ id, type, worker_id: 'cluster', target_worker_id: '', timestamp: ++ts, trace_id: '', payload: {}, ...extra })
        const all = [
          ev('t1-td1', 'reason.text_delta', { trace_id: 't1', payload: { delta: 'Hel' } }),
          ev('t1-th1', 'reason.thinking_delta', { trace_id: 't1', payload: { delta: 'Th' } }),
          ev('t1-thv', 'reason.thinking', { trace_id: 't1', payload: { content: ['Think'] } }),
          ev('t1-late-th', 'reason.thinking_delta', { trace_id: 't1', payload: { delta: 'late-think' } }),
          ev('t1-td2', 'reason.text_delta', { trace_id: 't1', payload: { delta: 'lo' } }),
          ev('t1-resp', 'reason.response', { trace_id: 't1', payload: { content: ['Hello'], meta: { duration_ms: 90, tool_calls: 0 } } }),
          ev('t1-late-td', 'reason.text_delta', { trace_id: 't1', payload: { delta: 'after' } }),
          ev('t2-th1', 'reason.thinking_delta', { trace_id: 't2', payload: { delta: 'T2think' } }),
          ev('t2-td1', 'reason.text_delta', { trace_id: 't2', payload: { delta: 'T2text' } }),
          ev('r1-pa', 'request.progressed', { request_id: 'r1', payload: { partial: 'pa' } }),
          ev('r1-pr', 'request.progressed', { request_id: 'r1', payload: { partial: 'rt' } }),
          ev('r1-done', 'request.completed', { request_id: 'r1', payload: {} }),
          ev('r1-late', 'request.progressed', { request_id: 'r1', payload: { partial: 'late' } }),
          ev('r2-p1', 'request.progressed', { request_id: 'r2', payload: { partial: 'run' } }),
          ev('orphan-p', 'request.progressed', { payload: { partial: 'nope' } }),
          ev('orphan-td', 'reason.text_delta', { payload: { delta: 'nope' } }),
          ev('durable-in', 'worker.input', { payload: { content: [{ type: 'text', text: 'hi' }] } }),
        ]
        const fullTraces = mod.computeStreamingTraces(all, new Set(), {})
        const fullPartials = mod.computeToolPartials(all, new Set(), {})
        // Seeded finalizer sees every terminal up front: every already-dead
        // frame is identified, and pruning leaves the live result identical.
        const seeded = mod.createStreamFinalizer(all)
        const deadIds = all.filter(e => seeded.isDeadDelta(e)).map(e => e.id)
        const pruned = all.filter(e => !seeded.isDeadDelta(e))
        const prunedTraces = mod.computeStreamingTraces(pruned, new Set(), {})
        const prunedPartials = mod.computeToolPartials(pruned, new Set(), {})
        // Sequential simulation of the live handler: drop dead-on-arrival
        // frames, append, then on a new terminal filter the retired deltas.
        let live = []
        const fin = mod.createStreamFinalizer()
        for (const e of all) {
          if (fin.isDeadDelta(e)) continue
          live.push(e)
          if (fin.finalizeFrom(e)) live = live.filter(x => !fin.isDeadDelta(x))
        }
        const liveTraces = mod.computeStreamingTraces(live, new Set(), {})
        const livePartials = mod.computeToolPartials(live, new Set(), {})
        // Live state after the whole sequence: only durable events, the open
        // t2 deltas and the open r2 partial survive.
        const liveIds = live.map(e => e.id)
        const isDelta = {}
        for (const ty of ['reason.thinking_delta', 'reason.text_delta', 'request.progressed', 'reason.start', 'reason.thinking', 'reason.response', 'worker.input', 'request.completed']) {
          isDelta[ty] = mod.isStreamDelta({ type: ty })
        }
        // Finalizer transitions on a fresh instance.
        const f2 = mod.createStreamFinalizer()
        const step = (e) => ({ dead: f2.isDeadDelta(e), fin: f2.finalizeFrom(e) })
        const steps = {
          textBefore: f2.isDeadDelta(ev('x1', 'reason.text_delta', { trace_id: 'x', payload: { delta: 'a' } })),
          thinkingTerminal: step(ev('x2', 'reason.thinking', { trace_id: 'x', payload: { content: ['t'] } })),
          thinkingDeltaAfter: f2.isDeadDelta(ev('x3', 'reason.thinking_delta', { trace_id: 'x', payload: { delta: 'b' } })),
          textDeltaStillLive: f2.isDeadDelta(ev('x4', 'reason.text_delta', { trace_id: 'x', payload: { delta: 'c' } })),
          otherTraceLive: f2.isDeadDelta(ev('x5', 'reason.thinking_delta', { trace_id: 'y', payload: { delta: 'd' } })),
          responseTerminal: step(ev('x6', 'reason.response', { trace_id: 'x', payload: { content: ['c'], meta: { duration_ms: 1, tool_calls: 0 } } })),
          textDeltaAfter: f2.isDeadDelta(ev('x7', 'reason.text_delta', { trace_id: 'x', payload: { delta: 'e' } })),
          secondThinkingTerminal: step(ev('x8', 'reason.thinking', { trace_id: 'x', payload: { content: ['t2'] } })),
          callBefore: f2.isDeadDelta(ev('x9', 'request.progressed', { request_id: 'c9', payload: { partial: 'p' } })),
          callCancelTerminal: step(ev('x10', 'request.cancel', { request_id: 'c9', payload: {} })),
          callAfter: f2.isDeadDelta(ev('x11', 'request.progressed', { request_id: 'c9', payload: { partial: 'q' } })),
          otherCallLive: f2.isDeadDelta(ev('x12', 'request.progressed', { request_id: 'c10', payload: { partial: 'r' } })),
          orphanCallDead: f2.isDeadDelta(ev('x13', 'request.progressed', { payload: { partial: 's' } })),
          orphanTraceDead: f2.isDeadDelta(ev('x14', 'reason.thinking_delta', { payload: { delta: 's' } })),
        }
        return {
          fullTraces, fullPartials, deadIds, prunedIds: pruned.map(e => e.id), prunedTraces, prunedPartials,
          liveIds, liveTraces, livePartials, isDelta, steps,
        }
      } catch (e) {
        return { error: String(e && e.stack || e) }
      }
    })()`)
    if (res.error) throw new Skip('stream-model needs the Vite dev server (/src/views/talk/streaming.ts): ' + res.error)
    log('model:', JSON.stringify({ deadIds: res.deadIds, liveIds: res.liveIds, traces: res.fullTraces, partials: res.fullPartials }))

    // 1. Pruning invariant: the live accumulators produce the same result with
    //    or without the dead frames.
    check(JSON.stringify(res.fullTraces) === JSON.stringify(res.prunedTraces), 'pruning dead deltas does not change computeStreamingTraces')
    check(JSON.stringify(res.fullPartials) === JSON.stringify(res.prunedPartials), 'pruning dead partials does not change computeToolPartials')
    check(JSON.stringify(res.fullTraces) === JSON.stringify(res.liveTraces) && JSON.stringify(res.fullPartials) === JSON.stringify(res.livePartials), 'sequential live finalization converges to the same live state', { liveTraces: res.liveTraces, livePartials: res.livePartials })

    // 2. Which frames are dead: both phases of the finalized trace, late
    //    stragglers, finalized tool partials, and orphan frames.
    const dead = new Set(res.deadIds)
    const expectDead = ['t1-td1', 't1-th1', 't1-late-th', 't1-td2', 't1-late-td', 'r1-pa', 'r1-pr', 'r1-late', 'orphan-p', 'orphan-td']
    check(expectDead.every((id) => dead.has(id)), 'all frames retired by terminals or lacking a key are detected', { dead: [...dead] })
    check(!dead.has('t2-th1') && !dead.has('t2-td1') && !dead.has('r2-p1') && !dead.has('durable-in') && !dead.has('t1-resp') && !dead.has('r1-done'), 'live deltas and durable events are never treated as dead', { dead: [...dead] })

    // 3. Sequential live list: after the whole sequence only durable events,
    //    the open t2 deltas and the open r2 partial remain.
    const live = new Set(res.liveIds)
    check(['t2-th1', 't2-td1', 'r2-p1', 'durable-in', 't1-resp', 't1-thv', 'r1-done'].every((id) => live.has(id)), 'live list keeps durable events and open trace/request frames', res.liveIds)
    check(expectDead.every((id) => !live.has(id)), 'live list dropped every retired frame', res.liveIds)

    // 4. The delta predicate covers exactly the three transient frame types.
    check(res.isDelta['reason.thinking_delta'] && res.isDelta['reason.text_delta'] && res.isDelta['request.progressed'], 'isStreamDelta matches deltas and tool partials')
    check(!res.isDelta['reason.start'] && !res.isDelta['reason.thinking'] && !res.isDelta['reason.response'] && !res.isDelta['worker.input'] && !res.isDelta['request.completed'], 'isStreamDelta excludes durable event types')

    // 5. Finalizer state machine on a fresh instance.
    const s = res.steps
    check(s.textBefore === false && s.thinkingDeltaAfter === true && s.textDeltaStillLive === false && s.otherTraceLive === false, 'thinking terminal retires only its own thinking phase', s)
    check(s.thinkingTerminal.fin === true && s.responseTerminal.fin === true && s.secondThinkingTerminal.fin === false, 'terminals finalize a phase once', { th: s.thinkingTerminal, resp: s.responseTerminal, again: s.secondThinkingTerminal })
    check(s.textDeltaAfter === true, 'response terminal retires the trace\'s text deltas', s)
    check(s.callBefore === false && s.callCancelTerminal.fin === true && s.callAfter === true && s.otherCallLive === false, 'tool terminal retires only its own call partials', s)
    check(s.orphanCallDead === true && s.orphanTraceDead === true, 'frames missing their trace/request id are dead on arrival', s)
  } finally {
    await page.close()
  }
}
