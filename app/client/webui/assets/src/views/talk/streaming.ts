// Streaming-content accumulation for the talk view: reason.*_delta traces and
// durable request.progressed tool progress. Pure functions over the event list,
// so TalkView can memoize them on their inputs.
import type { EventPayload } from '../../types'

// isStreamDelta reports whether an event is a transient streaming frame (a
// text/thinking delta) rather than a durable timeline event. Deltas never
// render as standalone rows: they fold into a live block while their trace is
// in flight, and are dead weight once it finalizes. request.progressed is NOT
// a transient delta: it is durable process info folded into its tool card.
export function isStreamDelta(evt: EventPayload): boolean {
  const t = evt.type
  return t === 'reason.thinking_delta' || t === 'reason.text_delta'
}

// StreamFinalizer tracks which streaming phases have published their terminal
// event, so the live stream handler can drop delta frames that can never render
// again (the accumulators ignore deltas after a phase's terminal, and kept
// deltas would otherwise bloat the timeline and its per-render scans until the
// live-window cap cuts them). Seeding with an existing timeline makes the
// verdict survive reconnects / kept-across-scope subscriptions.
export interface StreamFinalizer {
  // True when `e` is a delta for a phase that is already finalized (or a delta
  // that can never accumulate: missing its trace/request id).
  isDeadDelta(e: EventPayload): boolean
  // Records the terminal carried by `e`; true when it finalizes a new phase.
  finalizeFrom(e: EventPayload): boolean
}

export function createStreamFinalizer(seed: readonly EventPayload[] = []): StreamFinalizer {
  const thinking = new Set<string>()
  const text = new Set<string>()
  const finishRound = (traceId: string): boolean => {
    let changed = false
    if (!thinking.has(traceId)) { thinking.add(traceId); changed = true }
    if (!text.has(traceId)) { text.add(traceId); changed = true }
    return changed
  }
  const finalizeFrom = (e: EventPayload): boolean => {
    if (!e.trace_id) return false
    const tid = e.trace_id
    // A new round on the same conversation trace starts fresh live phases; the
    // trace id is the turn's, not the round's, so a terminal in round 1 must not
    // retire round 2's deltas.
    if (e.type === 'reason.start') {
      thinking.delete(tid)
      text.delete(tid)
      return false
    }
    if (e.type === 'reason.thinking') {
      if (thinking.has(tid)) return false
      thinking.add(tid)
      return true
    }
    // reason.response closes the whole LLM round (thinking is emitted before
    // it), so any still-streaming thinking belongs to a terminal that never
    // arrived; drop it with the response. A round with no response (pure tool
    // call / error / interrupt) closes on reason.end. Otherwise a live thinking
    // or answer frame can linger past the reply as an empty trailing process
    // run until the page is refreshed.
    if (e.type === 'reason.response' || e.type === 'reason.end' || e.type === 'reason.interrupted') {
      return finishRound(tid)
    }
    return false
  }
  const isDeadDelta = (e: EventPayload): boolean => {
    const t = e.type
    if (t === 'reason.thinking_delta') return !e.trace_id || thinking.has(e.trace_id)
    if (t === 'reason.text_delta') return !e.trace_id || text.has(e.trace_id)
    return false
  }
  for (const e of seed) finalizeFrom(e)
  return { isDeadDelta, finalizeFrom }
}

// StreamTrace is one in-flight reason trace being accumulated from
// reason.*_delta events. Thinking and text are tracked (and finalized)
// independently: a trace is only dropped from the live view once BOTH its
// terminal reason.thinking AND reason.response have arrived. Finalizing the
// whole trace on the first terminal (reason.thinking fires before
// reason.response) would drop the response-text deltas that stream between the
// two, so the answer would appear only at the very end instead of live.
export type StreamTrace = { traceId: string; thinking: string; text: string; workerId: string; lastTs: number; thinkingDone: boolean; textDone: boolean }

// matchesSelectedWorker reports whether an event's envelope involves one of the
// currently selected talk workers (sender, target, or a recipient). With no
// selection every event passes; the caller separately handles the "all reason
// workers" scope. Shared by relevantEvents and the streaming accumulators so
// the scope rule stays in exactly one place.
export function matchesSelectedWorker(evt: EventPayload, talkWorkers: Set<string>, deliveries: Record<string, string[]>): boolean {
  if (talkWorkers.size === 0) return true
  if (talkWorkers.has(evt.worker_id) || talkWorkers.has(evt.target_worker_id)) return true
  const recipients = deliveries[evt.id] || evt.recipients
  return !!recipients && recipients.some(r => talkWorkers.has(r))
}

// computeStreamingTraces accumulates reason.*_delta by trace_id. Each phase
// (thinking / text) is dropped once its own terminal event arrives, and the
// trace is removed from the list only when nothing live is left — so thinking
// streams until reason.thinking, then the response text keeps streaming until
// reason.response.
export function computeStreamingTraces(events: EventPayload[], talkWorkers: Set<string>, deliveries: Record<string, string[]>): StreamTrace[] {
  const map: Record<string, { thinking: string; text: string; workerId: string; lastTs: number; thinkingDone: boolean; textDone: boolean }> = {}
  for (const evt of events) {
    const t = evt.type
    if (t !== 'reason.start' && t !== 'reason.thinking_delta' && t !== 'reason.text_delta' &&
        t !== 'reason.thinking' && t !== 'reason.response' &&
        t !== 'reason.end' && t !== 'reason.interrupted') continue
    const tid = evt.trace_id
    if (!tid) continue
    // Respect the same talkWorkers scope as relevantEvents.
    if (!matchesSelectedWorker(evt, talkWorkers, deliveries)) continue
    if (t === 'reason.start') {
      // The trace id spans the whole turn; each round starts new live phases.
      map[tid] = { thinking: '', text: '', workerId: evt.worker_id, lastTs: evt.timestamp, thinkingDone: false, textDone: false }
      continue
    }
    const entry = map[tid]
    if (!entry) {
      map[tid] = { thinking: '', text: '', workerId: evt.worker_id, lastTs: evt.timestamp, thinkingDone: false, textDone: false }
    } else {
      entry.lastTs = evt.timestamp
    }
    const cur = map[tid]
    // thinking settles on its own terminal, while reason.response / reason.end
    // close the entire round (any still-live peer phase is stale). Don't return
    // early on reason.thinking: response text can still stream after it.
    if (t === 'reason.thinking') { cur.thinkingDone = true; continue }
    if (t === 'reason.response' || t === 'reason.end' || t === 'reason.interrupted') {
      cur.thinkingDone = true
      cur.textDone = true
      continue
    }
    // A phase never resumes after its terminal: later stray deltas (possible
    // across eventbus reordering) are ignored.
    if (t === 'reason.thinking_delta' && !cur.thinkingDone) cur.thinking += (evt.payload?.delta as string) || ''
    else if (t === 'reason.text_delta' && !cur.textDone) cur.text += (evt.payload?.delta as string) || ''
  }
  // Keep a trace only while a live (not-yet-finalized and non-empty) portion
  // still needs streaming; drop it once there is nothing left to show.
  return Object.entries(map)
    .filter(([, v]) => (!v.thinkingDone && v.thinking !== '') || (!v.textDone && v.text !== ''))
    .map(([traceId, v]) => ({ traceId, thinking: v.thinking, text: v.text, workerId: v.workerId, lastTs: v.lastTs, thinkingDone: v.thinkingDone, textDone: v.textDone }))
}

// progressDelta extracts the text carried by a request.progressed event. Older
// partial-streaming tools used `partial`; current stage progress (workspace bash
// windows, etc.) uses `text`, with `message` as a generic fallback.
function progressDelta(payload: Record<string, any> | undefined): { text: string; joinLines: boolean } {
  if (!payload) return { text: '', joinLines: false }
  if (typeof payload.partial === 'string') return { text: payload.partial, joinLines: false }
  if (typeof payload.text === 'string') return { text: payload.text, joinLines: true }
  if (typeof payload.message === 'string') return { text: payload.message, joinLines: true }
  return { text: '', joinLines: false }
}

// computeToolPartials accumulates durable request.progressed stage output by
// request_id, and clears a call's partial once it reaches a terminal event.
export function computeToolPartials(events: EventPayload[], talkWorkers: Set<string>, deliveries: Record<string, string[]>): Record<string, string> {
  const map: Record<string, string> = {}
  for (const evt of events) {
    if (evt.type !== 'request.progressed') continue
    const callId = (evt.request_id as string) || ''
    if (!callId) continue
    // Respect the same talkWorkers scope as relevantEvents.
    if (!matchesSelectedWorker(evt, talkWorkers, deliveries)) continue
    const { text, joinLines } = progressDelta(evt.payload)
    if (!text) continue
    const prev = map[callId] || ''
    // Stage-progress windows are line-oriented chunks from separate flushes;
    // preserve the line break the backend did not include at the chunk edge.
    const sep = joinLines && prev && !prev.endsWith('\n') && !text.startsWith('\n') ? '\n' : ''
    map[callId] = prev + sep + text
  }
  return map
}
