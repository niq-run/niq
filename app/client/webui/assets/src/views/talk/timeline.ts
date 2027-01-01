// The visible timeline: the unit the list lays out, the scroller anchors on,
// and history loading counts. One block is either a single visible row or one
// folded run — never a raw event list.
//
// A block key must survive both ends growing: live events extend the tail of a
// run, and an older page extends its head. The key is therefore the id of the
// visible event that opened the run (a response/input/approval...), not the
// run's first process event. That keeps the block's DOM node, open state, and
// scroll anchor stable while its member events change.
import type { EventPayload } from '../../types'
import { getRoundMeta, isAgentResponseType } from '../../components/talk/talk-utils'

export interface BlockRowFact {
  evt: EventPayload
  alignRight: boolean
  // The worker the row is attributed to for run folding / avatars. Defaults to
  // the envelope's worker_id; correlated progress and async results inherit the
  // caller invocation's worker so a callee's lifecycle event does not split the
  // surrounding process run.
  workerId?: string
  // Provisional streaming row (see TalkRows). It participates in folding like
  // its terminal row will, but must not end the preceding run's key: the run
  // keeps its identity while an answer is only streaming and changes once,
  // when the committed response row lands (matching the pre-unified behaviour).
  live?: unknown
}

// Rows that stay visible and therefore close a folded run: the conversation's
// content (human input, model response) plus the process signals a reader must
// not lose inside a chip (approvals, aborts, timeouts).
export const KEEP_VISIBLE = new Set([
  'worker.input', 'reason.response', 'elicitation.request', 'approval.request', 'worker.abort', 'timer.timeout',
])

// keepsVisible decides whether an event renders as its own row or folds into the
// surrounding process run. reason.response is the one type with a data-driven
// answer: a round that dispatched tool calls (meta.tool_calls != 0) is an
// intermediate reply inside a turn, so it folds with the process that produced
// it; only a terminal round (tool_calls == 0) stays visible. Events without the
// marker (historical data, or any non-reason response) fall back to the static
// rule, so old conversations keep their exact previous layout.
function keepsVisible(evt: EventPayload): boolean {
  if (evt.type === 'reason.response') {
    const round = getRoundMeta(evt)
    return !round || round.toolCalls === 0
  }
  // A coding agent's answer is conversation content, like reason.response: it
  // never folds into the process run (its thinking and tool calls still do).
  if (isAgentResponseType(evt.type)) return true
  return KEEP_VISIBLE.has(evt.type)
}

// isVisibleRow reports whether an event renders as its own (non-folded) row — a
// block boundary. Exported for the live-window trim, which must not cut a folded
// run in half (splitting one dropped its head and shrank its event count).
export function isVisibleRow(evt: EventPayload): boolean {
  return keepsVisible(evt)
}

export interface RowRun {
  // Stable across prepends; assigned after the whole block list is built from
  // the next visible row (see the key pass below).
  key: string
  rows: number[]
  ids: string[]
  workerId: string
  alignRight: boolean
  tools: number
  thinking: number
  replies: number
  other: number
  // Span of the work shown in the run, in event milliseconds (normalized).
  // Elapsed on the folded chip is lastAt - firstAt (live while ongoing). A
  // process event is stamped when it is emitted, which for a thinking block is
  // the END of the thinking, so firstAt reaches back by a row's own duration:
  // the chip can then never read shorter than one of its children's badges.
  firstAt: number
  lastAt: number
}

export type TimelineBlock =
  | { kind: 'row'; key: string; rowIndex: number }
  | { kind: 'run'; key: string; run: RowRun }

// Runs with the same next visible row and speaker can alternate (worker A,
// worker B, worker A again) without a visible row between them. A per-base
// occurrence keeps their keys unique while still surviving the common head/tail
// growth of one run.
function runKeyMaker() {
  const seen = new Map<string, number>()
  return (nextRowId: string, workerId: string, alignRight: boolean): string => {
    const base = `${nextRowId}:${workerId}:${alignRight ? 'right' : 'left'}`
    const n = (seen.get(base) ?? 0) + 1
    seen.set(base, n)
    return `run:${base}:${n}`
  }
}

export function buildBlocks(rowFacts: BlockRowFact[], isNested?: (i: number) => boolean): TimelineBlock[] {
  const blocks: TimelineBlock[] = []
  let run: RowRun | null = null
  const makeRunKey = runKeyMaker()

  const flush = () => {
    if (!run) return
    blocks.push({ kind: 'run', key: run.key, run })
    run = null
  }

  for (let i = 0; i < rowFacts.length; i++) {
    const fact = rowFacts[i]
    const ts = fact.evt.timestamp || 0
    // When the row's work began: a thinking/response row carries its own
    // duration and is stamped at its end, so the span it contributes starts
    // earlier than its timestamp.
    const round = getRoundMeta(fact.evt)
    const startAt = ts > 0 && round && round.durationMs > 0 ? Math.max(0, ts - round.durationMs) : ts
    // Nested rows (a delegated program.run's sub-calls) are not laid out at the
    // top level: they render inside their parent card (see TalkRows). Skipping
    // them here keeps the timeline a flat sequence of top-level blocks while the
    // avatar/streak pass already ignores them.
    if (isNested && isNested(i)) continue
    // Process rows always fold into a run, so the summary chip is present
    // whether the run is expanded or folded; the setting only picks its default
    // open state (see TalkRows).
    const fold = !keepsVisible(fact.evt)
    if (!fold) {
      flush()
      blocks.push({ kind: 'row', key: 'row:' + fact.evt.id, rowIndex: i })
      continue
    }
    const workerId = fact.workerId ?? fact.evt.worker_id
    // A folded run cannot straddle a speaker or side change: its chip shows one
    // badge and one edge. The key is assigned later from the next visible row.
    if (run && (run.alignRight !== fact.alignRight || run.workerId !== workerId)) flush()
    if (!run) {
      run = {
        key: '',
        rows: [],
        ids: [],
        workerId,
        alignRight: fact.alignRight,
        tools: 0,
        thinking: 0,
        replies: 0,
        other: 0,
        firstAt: startAt,
        lastAt: ts,
      }
    }
    run.rows.push(i)
    run.ids.push(fact.evt.id)
    if (startAt < run.firstAt) run.firstAt = startAt
    if (ts > run.lastAt) run.lastAt = ts
    if (fact.evt.type === 'reason.thinking') run.thinking++
    else if (fact.evt.type === 'reason.response') run.replies++
    else if (
      fact.evt.type === 'reason.start' ||
      fact.evt.type === 'reason.interrupted' || fact.evt.type === 'request.cancel'
    ) run.other++
    else run.tools++
  }
  flush()

  // Assign keys after the whole list exists. A run is identified by the next
  // visible row after it, not by its start boundary: older pages can keep
  // joining at the run's head (or insert a content row before it) without
  // changing that later response/input id. The key only changes when a visible
  // row arrives at the run's tail, i.e. when the run has actually ended.
  let nextRowId = 'end'
  for (let i = blocks.length - 1; i >= 0; i--) {
    const block = blocks[i]
    if (block.kind === 'row') {
      if (!rowFacts[block.rowIndex].live) nextRowId = rowFacts[block.rowIndex].evt.id
      continue
    }
    const run = block.run
    run.key = makeRunKey(nextRowId, run.workerId, run.alignRight)
    block.key = run.key
  }
  return blocks
}
