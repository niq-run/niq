// TalkRows owns the per-row pipeline: the avatar-streak prepass, the
// right-alignment rule, the trailing run markers, and the per-event-type
// dispatch to the row components. TalkView hands it the scoped events plus the
// resolved per-request lookups; this module turns them into the row list.
import { Fragment, memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { fontSizes } from '../../theme'
import {
  isToolEvent, isToolInvocation, isToolResult, toolCallId,
  getUsageParts, computeTurnUsage, buildTurnInputScan, computeTurnUsageFromInput, formatElapsed,
  isAgentNarrativeType, getContentText, TURN_USAGE_EVENT_TYPES,
  type TurnUsage, type UsageParts, type TurnInput,
} from '../../components/talk/talk-utils'
import { TALK_PARTNER_TYPES, type EventPayload } from '../../types'
import { loadEventsBefore } from '../../services/api'
import type { StringKey } from '../../i18n'
import RollingNumber from '../../components/ui/RollingNumber'
import WorkerBadge from './WorkerBadge'
import UsageLabel from '../../components/talk/UsageLabel'
import type { RowCtx } from './RowCtx'
import { TALK_SCROLL_CLASS } from './useChatScroll'
import { buildBlocks, type RowRun } from './timeline'
import BlockReveal from '../../components/talk/BlockReveal'
import { useStreamSweep } from '../../services/streamSweep'
import { normalizeAgentEvents } from './agentEvents'
import type { QuotedTrigger, ResolvedQuotes } from './quotes'
import type { StreamTrace } from './streaming'
import {
  InputRow, AbortRow, RetryRequestRow, TimeoutRow,
  CancelRow, ReasonStartRow, InterruptedRow, RateLimitedRow, ThinkingRow, ResponseRow, ApprovalRow, ToolRow,
  ProgressRow, AsyncResultRow, InvalidToolCallRow, RowBadge,
} from './rows'

export interface TalkRowsProps {
  // Events already scoped to the current talk filter (TalkView's memo).
  relevantEvents: EventPayload[]
  // Full-list quote pairing and live trigger lookups, resolved once in
  // TalkView and shared with useQuoteBackfill so each event page is scanned
  // once rather than once per consumer.
  resolvedQuotes: ResolvedQuotes
  liveQuotes: Map<string, QuotedTrigger>
  responseOnly: boolean
  talkWorkers: Set<string>
  resultByRequestId: Record<string, EventPayload>
  decisionByRequestId: Record<string, EventPayload>
  toolPartials: Record<string, string>
  // Turn totals recovered by paging above the window (useTurnBackfill). These
  // override the local computation, which has no trigger for those turns.
  turnUsageExtra?: Record<string, TurnUsage>
  // Trigger quotes recovered by trace lookup for replies whose input sits
  // above the loaded window (useQuoteBackfill). Present-but-null means the
  // lookup finished and the trace has no input to quote.
  quoteExtra?: Record<string, QuotedTrigger | null>
  // Whether older history may still be fetched. A terminal response whose
  // quoted trigger has not loaded yet reserves the quote box (loading) only
  // while this is true; once the store is exhausted a missing trigger is final.
  mayHaveOlder?: boolean
  // Live traces (accumulated deltas). They enter rowFacts as provisional
  // reason.thinking / reason.response rows, so the same timeline folding,
  // badges, trails and block keys handle them as their terminal rows will.
  streamingTraces?: StreamTrace[]
  // True while the pane is pinned at the bottom: newly appended process-event
  // rows/groups ease their height in instead of snapping the whole page up.
  revealNewProcess?: boolean
  // Accordion state passed per-row rather than through ctx, so a single card
  // toggle does not invalidate every memoized row in the timeline.
  expandedContent: Set<string>
  toggleExpanded: (key: string) => void
  openToolId: string | null
  toggleTool: (key: string) => void
  ctx: RowCtx
}

// Unified rule for which message bubbles sit on the right. The right side is
// reserved for messages addressed to a specific reason worker:
//   (b) the human (the interface worker) -> that reason worker
//   (a) a system worker (non-reason, non-human) -> that reason worker
//   (c) another reason worker -> that reason worker, but only when that
//       worker is the SINGLE currently selected talk worker
// Self-directed envelopes are the worker's own actions and stay left: the
// request convention sends a worker's own tool calls (send_message,
// context.compress, ...) to the worker itself, so worker_id == target.
// Everything else — reason<->reason outside the single-select case, or a
// message with no (non-reason) target — goes to the left.
function isRightAligned(evt: EventPayload, ctx: RowCtx, talkWorkers: Set<string>): boolean {
  // The current user's own messages always sit on the right, whether they
  // were directed at a reason worker or broadcast (e.g. a lone "@").
  if (evt.worker_id === ctx.humanId) return true
  // Notifications (the timer's timeout, and a reminder — which is delivered as a
  // plain worker.input) are sent without a target: the bus stamps
  // target_worker_id only for request/reply pairs. Their payload names the
  // caller, and the engine records the single recipient, so either identifies
  // who was addressed. Without this the card fell to the left as if nobody had.
  const target = evt.target_worker_id ||
    (typeof evt.payload?.caller_id === 'string' ? evt.payload.caller_id : '') ||
    (evt.recipients && evt.recipients.length === 1 ? evt.recipients[0] : '')
  if (!target || !ctx.isReason(target)) return false
  if (target === evt.worker_id) return false // self-directed: own tool call
  if (!ctx.isReason(evt.worker_id)) return true // (a) system -> reason
  return talkWorkers.size === 1 && talkWorkers.has(target) // (c)
}

// Trailing avatar stamped at the end of every left-side speaker run: a small
// avatar on the block's right edge — plus the context-usage label when the run
// ended on a reason.response carrying usage. Reuses WorkerBadge so the marker
// has the same click (details), ⌘-click (mention) and right-click (menu)
// affordances as the top badge.
// Memoized like the rows: TalkRows re-renders on every live event, but a
// trailer only changes when its own usage (now a cached, stable object) or the
// shared ctx changes. Without this, every streamed delta re-rendered each
// trailing marker and re-measured its usage label on a canvas.
const TrailMarker = memo(function TrailMarker({ workerId, usage, ctx }: { workerId: string; usage?: UsageParts; ctx: RowCtx }) {
  const { humanId, isReason, isPartner, onMention, onOpenDetail, onFocusWorker, displayName, columnMax, isMobile, centered } = ctx
  // The usage label shares this row with the badge. Measure what is left for
  // it (row width minus badge minus the row gap) so a narrow pane folds it
  // into the "…" menu instead of letting it wrap or squeeze the badge.
  const rowRef = useRef<HTMLDivElement>(null)
  const badgeRef = useRef<HTMLSpanElement>(null)
  const [available, setAvailable] = useState<number | undefined>(undefined)
  useLayoutEffect(() => {
    const row = rowRef.current
    if (!row) return
    const measure = () => {
      const badgeWidth = badgeRef.current?.offsetWidth ?? 0
      const next = Math.max(0, row.clientWidth - badgeWidth - 8)
      setAvailable((prev) => (prev === next ? prev : next))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(row)
    if (badgeRef.current) ro.observe(badgeRef.current)
    return () => ro.disconnect()
    // usage gets a fresh object per row rebuild; only its rendered values (and
    // the mobile variant) affect the measurement, so key on those.
  }, [usage?.left, usage?.right, isMobile])
  return (
    // Keep one constant row height whether or not a usage label is present:
    // the live streaming tail shows the same trailing marker without usage
    // metadata, and the committed response adds it — without a reserved height
    // the response card would shift up by the label height when the terminal
    // event lands.
    <div ref={rowRef} style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-end', gap: 8, width: '100%', maxWidth: columnMax, minHeight: 26, margin: '0 0 16px', ...(ctx.centered ? { marginLeft: 'auto', marginRight: 'auto' } : null) }}>
      {usage && <UsageLabel usage={usage} isMobile={isMobile} availableWidth={available} workerId={workerId} />}
      <span ref={badgeRef} style={{ display: 'inline-flex', flexShrink: 0 }}>
        <WorkerBadge
          id={workerId}
          show={true}
          small
          humanId={humanId}
          isReason={isReason}
          isPartner={isPartner}
          onMention={onMention}
          onOpenDetail={onOpenDetail}
          onFocusWorker={onFocusWorker}
          displayName={displayName}
        />
      </span>
    </div>
  )
})

// ProcessGroup is the folded stand-in for a run: one chip naming what was
// folded, expandable in place. Because a run is one speaker on one side, the
// chip's badge and its edge are unambiguous; the run's trailing marker still
// renders below the chip when folded, so the block keeps its speaker hint.
function ProcessGroup({ run, open, badge, onToggle, children, ctx, blockKey, elapsedStart, elapsedEnd, elapsedLive = false, revealChrome = false, revealSpeed = 2, revealDuration = 600 }: {
  run: RowRun
  open: boolean
  blockKey: string
  elapsedStart: number
  elapsedEnd: number
  elapsedLive?: boolean
  // The run's opening speaker badge, shown only while folded: expanded, the
  // first row renders its own.
  badge: React.ReactNode
  onToggle: (chip: HTMLElement) => void
  children: React.ReactNode
  ctx: RowCtx
  // A live thinking row handoff keeps its own height, so the group itself must
  // not collapse to 0 — only the newly inserted chip + its 6px row gap ease in.
  revealChrome?: boolean
  revealSpeed?: number
  revealDuration?: number
}) {
  const { colors, t, centered, columnMax } = ctx
  // Keep the one-second counter local to the folded chip instead of ticking
  // TalkRows: a parent-level timer would rebuild every block/row on each tick.
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!elapsedLive) return
    setNow(Date.now())
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [elapsedLive])
  const endAt = elapsedLive ? now : elapsedEnd
  const elapsedMs = elapsedStart > 0 && endAt > 0 ? Math.max(0, endAt - elapsedStart) : 0
  const elapsed = elapsedMs > 0 ? formatElapsed(elapsedMs / 1000) : ''
  // A label whose {n} is a rolling number: the words around it stay still.
  // The template is queried with a sentinel to find where the number sits in
  // each translation.
  const withCount = (key: StringKey, n: number) => {
    const [pre, post] = t(key, { n: '\u0001' }).split('\u0001')
    return <>{pre}<RollingNumber value={n} />{post}</>
  }
  const detailCounts: { key: StringKey; n: number }[] = []
  if (run.tools > 0) detailCounts.push({ key: 'talk.processGroup.tools', n: run.tools })
  if (run.replies > 0) detailCounts.push({ key: 'talk.processGroup.replies', n: run.replies })
  if (run.thinking > 0) detailCounts.push({ key: 'talk.processGroup.thinking', n: run.thinking })
  if (run.other > 0) detailCounts.push({ key: 'talk.processGroup.other', n: run.other })
  return (
    // Full-width wrapper, NOT capped at columnMax: the rows inside carry their
    // own maxWidth (a percentage), so capping the parent would shrink them to a
    // percentage of a percentage. Only the chip itself is capped.
    <div style={{ marginBottom: 6, width: '100%', minWidth: 0 }}>
      {/* The badge belongs to the same column as the chip. In centred mode the
          wrapper above is full-width, so the badge needs its own centred cap —
          otherwise it sits at the screen edge while the chip sits in the
          middle. */}
      <div style={centered ? { width: '100%', maxWidth: columnMax, marginLeft: 'auto', marginRight: 'auto' } : undefined}>
        {badge}
      </div>
      <BlockReveal animate={revealChrome} speed={revealSpeed} durationMs={revealDuration} unwrapWhenSettled>
      <div
        // A block, not background: the timeline's click-away rule leaves
        // anything inside [data-block] alone, so folding a run never wipes the
        // tool card the reader had open.
        data-block=""
        data-anchor-key={blockKey}
        onClick={(e) => onToggle(e.currentTarget)}
        role="button"
        className="btn-hover"
        title={open ? t('talk.processGroup.collapse') : t('talk.processGroup.expand')}
        style={{
          display: 'flex', alignItems: 'center', gap: 8, width: '100%', maxWidth: columnMax, boxSizing: 'border-box',
          // A right-side run's chip sits on the right, where its rows would be.
          // Centered shares one column, so the chip centres with it.
          marginLeft: centered ? 'auto' : run.alignRight ? 'auto' : undefined,
          marginRight: centered ? 'auto' : undefined,
          cursor: 'pointer', userSelect: 'none',
          // Sticky: while an expanded run is scrolled through, the chip pins to
          // the top of the scroller and rides along until the run's last row
          // slides off the top, then it scrolls away with the group. zIndex lifts
          // it above the rows passing underneath; its opaque surface hides them.
          position: 'sticky', top: -1, zIndex: 3, // -1 merges its top line with the header's bottom rule
          background: colors.bgLight, border: '1px solid ' + colors.border,
          padding: '4px 10px', fontSize: fontSizes.xs, lineHeight: '18px', color: colors.textDim,
        }}
      >
        {/* Drawn caret: the ▸/▾ glyphs sit off the text's optical centre in most
            UI fonts, which made the row look low. A border triangle is centred
            by construction. */}
        <span
          aria-hidden
          style={{
            flexShrink: 0, width: 0, height: 0,
            borderTop: '4px solid transparent', borderBottom: '4px solid transparent',
            borderLeft: '5px solid ' + colors.textDimmed,
            transform: open ? 'rotate(90deg)' : 'none',
            transition: 'transform 0.12s',
          }}
        />
        <span style={{ flexShrink: 0 }}>{withCount('talk.processGroup', run.rows.length)}</span>
        {elapsed && (
          <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{'\u00b7'} {t('response.duration', { duration: elapsed })}</span>
        )}
        {detailCounts.length > 0 && (
          <span style={{ color: colors.textDimmed, marginLeft: 'auto', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
            {detailCounts.map((d, i) => (
              <Fragment key={d.key}>
                {i > 0 && ' · '}
                {withCount(d.key, d.n)}
              </Fragment>
            ))}
          </span>
        )}
      </div>
      {revealChrome && <div style={{ height: 6 }} />}
      </BlockReveal>
      {open && <div style={{ marginTop: revealChrome ? 0 : 6 }}>{children}</div>}
    </div>
  )
}

function TalkRows({ relevantEvents, resolvedQuotes, liveQuotes, responseOnly, talkWorkers, resultByRequestId, decisionByRequestId, toolPartials, turnUsageExtra, quoteExtra, mayHaveOlder = false, streamingTraces, revealNewProcess = false, expandedContent, toggleExpanded, openToolId, toggleTool, ctx }: TalkRowsProps) {
  const hasLiveTraces = !responseOnly && !!streamingTraces && streamingTraces.length > 0
  const [sweep] = useStreamSweep()
  const growthSpeed = sweep.followSpeed
  const growthDuration = sweep.durationMs
  // Each run's explicit open/closed choice, keyed by the stable visible-block id
  // (absent = the default). The summary chip is always shown; this only tracks
  // whether the reader flipped a run from its default. A run keeps its key as
  // events grow at either end, so the choice survives a prepend/append.
  const [openState, setOpenState] = useState<Record<string, boolean>>({})
  // A toggle must leave the run's header where the reader sees it. Capture the
  // header's on-screen Y at click, then after the commit scroll so it returns to
  // that Y (the header's layout content-position is invariant across a toggle, so
  // this holds whether the run expanded or collapsed).
  const keepChipRef = useRef<{ scroller: HTMLElement; chip: HTMLElement; y0: number } | null>(null)
  const blockCacheRef = useRef<{ deps: unknown[]; nodes: Map<string, React.ReactNode> } | null>(null)
  useLayoutEffect(() => {
    const p = keepChipRef.current
    if (!p) return
    keepChipRef.current = null
    const sc = p.scroller
    const st = sc.getBoundingClientRect().top
    const chipContentTop = p.chip.getBoundingClientRect().top - st + sc.scrollTop
    sc.scrollTop = chipContentTop - p.y0
  })
  // Track the last DISPLAYED avatar's worker id. Avatars render for reason
  // workers and the human; hidden workers (workspace, timer, ...) don't reset
  // the streak, so a single speaker's avatar stays until the speaker switches.
  // Provisional live rows (streaming thinking / answer) travel through this
  // same row-fact list as committed events. buildBlocks therefore folds live
  // thinking into the surrounding process run and keeps a live answer visible,
  // with no separate tail renderer or placement special cases. They carry no
  // request/accounting shape and are replaced by their terminal event as soon
  // as it lands.
  const rowFacts: { evt: EventPayload; alignRight: boolean; workerId: string; showBadge: boolean; roundUsage?: UsageParts; live?: { kind: 'thinking' | 'response'; traceId: string } }[] = []
  // Agent-bridge events (pi / codex) are reshaped into the vocabulary the rows
  // already render; reason events pass through untouched. See agentEvents.ts.
  const displayEvents = useMemo(() => normalizeAgentEvents(relevantEvents), [relevantEvents])
  // Resolve each invocation by request_id once: async results use this to
  // decide that they also warrant a standalone row at their real timestamp.
  const callByRequestId = useMemo(() => {
    const out: Record<string, EventPayload> = {}
    for (const evt of displayEvents) {
      if (evt.request_id && isToolInvocation(evt.type) && !out[evt.request_id]) out[evt.request_id] = evt
    }
    return out
  }, [displayEvents])
  const asyncRequestIds = useMemo(() => {
    const ids = new Set<string>()
    for (const [rid, evt] of Object.entries(callByRequestId)) {
      if (evt.async === true) ids.add(rid)
    }
    return ids
  }, [callByRequestId])
  // The synthetic tool results of that reshaping pair with their invocations
  // through the same request-id lookup the bus replies use.
  const resultsForRows = useMemo(() => {
    const merged: Record<string, EventPayload> = { ...resultByRequestId }
    for (const evt of displayEvents) {
      if (isToolResult(evt.type) && evt.request_id) merged[evt.request_id] = evt
    }
    return merged
  }, [displayEvents, resultByRequestId])
  // Failed rounds that may offer a retry button: only the latest reason.response
  // of a worker, when the failure is classified retryable and no newer round
  // has started. The bit rides on reason.response meta (and on the paired
  // reason.end meta for lifecycle-only consumers); an older error above a newer
  // answer is history, not a prompt.
  const retryableResponseIds = useMemo(() => {
    const ids = new Set<string>()
    const retryableTraces = new Set<string>()
    const latestResponseByWorker = new Map<string, { evt: EventPayload; idx: number }>()
    const lastStartIdxByWorker = new Map<string, number>()
    displayEvents.forEach((evt, i) => {
      const wid = evt.worker_id || ''
      if (evt.type === 'reason.start') lastStartIdxByWorker.set(wid, i)
      if (evt.type === 'reason.end' && evt.payload?.stop_reason === 'error') {
        const meta = evt.payload?.meta as Record<string, unknown> | undefined
        if (meta?.retryable === true && evt.trace_id) retryableTraces.add(evt.trace_id)
      }
      if (evt.type === 'reason.response') latestResponseByWorker.set(wid, { evt, idx: i })
    })
    for (const [wid, { evt, idx }] of latestResponseByWorker) {
      if (evt.payload?.stop_reason !== 'error') continue
      const meta = evt.payload?.meta as Record<string, unknown> | undefined
      if (!(meta?.retryable === true || (evt.trace_id && retryableTraces.has(evt.trace_id)))) continue
      if ((lastStartIdxByWorker.get(wid) ?? -1) > idx) continue
      ids.add(evt.id)
    }
    return ids
  }, [displayEvents])
  // The same rule for the 429 waiting notice (a reason.end with
  // stop_reason=rate_limited, which has no reason.response): latest end of the
  // worker, meta.retryable=true, and no newer round started.
  const retryableRateLimitedEndIds = useMemo(() => {
    const ids = new Set<string>()
    const latestEndByWorker = new Map<string, { evt: EventPayload; idx: number }>()
    const lastStartIdxByWorker = new Map<string, number>()
    displayEvents.forEach((evt, i) => {
      const wid = evt.worker_id || ''
      if (evt.type === 'reason.start') lastStartIdxByWorker.set(wid, i)
      if (evt.type === 'reason.end') latestEndByWorker.set(wid, { evt, idx: i })
    })
    for (const [wid, { evt, idx }] of latestEndByWorker) {
      if (evt.payload?.stop_reason !== 'rate_limited') continue
      const meta = evt.payload?.meta as Record<string, unknown> | undefined
      if (meta?.retryable !== true) continue
      if ((lastStartIdxByWorker.get(wid) ?? -1) > idx) continue
      ids.add(evt.id)
    }
    return ids
  }, [displayEvents])
  // Per-trigger totals, keyed by the response that displays them (see
  // computeTurnUsage). Computed once per committed timeline change; a turn
  // whose trigger is above the window comes from the backfill instead.
  const turnUsage = useMemo(
    () => ({ ...computeTurnUsage(displayEvents), ...turnUsageExtra }),
    [displayEvents, turnUsageExtra],
  )
  // Explicit timing-start overrides, keyed by the response whose chip the
  // reader changed. Absent = the default trigger found by computeTurnUsage.
  const [turnStarts, setTurnStarts] = useState<Record<string, string>>({})
  // Accounting events paged in on the side for a start that sits above the
  // rendered window, keyed by `${responseId}\0${startId}`. Never merged into
  // the timeline.
  const [turnFetchedEvents, setTurnFetchedEvents] = useState<Record<string, EventPayload[]>>({})
  const turnReqSeqRef = useRef<Record<string, number>>({})
  const turnScopeKey = useMemo(() => [...talkWorkers].sort().join('\u0000'), [talkWorkers])
  const fetchScopedOlder = useCallback(async (beforeId: string, limit: number, types: string[]): Promise<EventPayload[]> => {
    const workers = turnScopeKey ? turnScopeKey.split('\u0000') : []
    const page = await loadEventsBefore(beforeId, limit, {
      workers,
      workerTypes: workers.length === 0 ? [...TALK_PARTNER_TYPES] : undefined,
      types,
    })
    return Array.isArray(page) ? page as EventPayload[] : []
  }, [turnScopeKey])
  // The timing-start picker pages input messages directly from the history
  // endpoint, ten at a time, rather than asking the main timeline to load.
  const loadOlderInputs = useCallback(async (beforeId: string): Promise<TurnInput[]> => {
    const page = await fetchScopedOlder(beforeId, 10, ['worker.input'])
    // The history endpoint returns newest first; TurnInputScan preserves order.
    return buildTurnInputScan(page).inputs
  }, [fetchScopedOlder])
  // Selecting a start above the loaded window pages the compact accounting
  // event slice needed to compute it, independently of the rendered stream.
  const loadOlderUsage = useCallback(
    (beforeId: string) => fetchScopedOlder(beforeId, 200, TURN_USAGE_EVENT_TYPES),
    [fetchScopedOlder],
  )
  const displayEventsRef = useRef(displayEvents)
  displayEventsRef.current = displayEvents
  const relevantEventsRef = useRef(relevantEvents)
  relevantEventsRef.current = relevantEvents
  const onPickTurnStart = useCallback((responseId: string, startId: string) => {
    const seq = (turnReqSeqRef.current[responseId] ?? 0) + 1
    turnReqSeqRef.current[responseId] = seq
    setTurnStarts((prev) => {
      if (!startId) {
        if (!(responseId in prev)) return prev
        const next = { ...prev }
        delete next[responseId]
        return next
      }
      if (prev[responseId] === startId) return prev
      return { ...prev, [responseId]: startId }
    })
    if (!startId) return
    if (computeTurnUsageFromInput(displayEventsRef.current, responseId, startId)) return
    const firstId = relevantEventsRef.current[0]?.id
    if (!firstId) return
    void (async () => {
      try {
        const collected: EventPayload[] = []
        let anchor = firstId
        let found = false
        for (let pages = 0; pages < 25; pages++) {
          const page = await loadOlderUsage(anchor)
          if (page.length === 0) break
          collected.push(...page)
          if (page.some((e) => e.id === startId)) { found = true; break }
          let oldest = page[0]
          for (const e of page) {
            if (e.timestamp < oldest.timestamp || (e.timestamp === oldest.timestamp && e.id < oldest.id)) oldest = e
          }
          if (oldest.id === anchor) break
          anchor = oldest.id
        }
        if (turnReqSeqRef.current[responseId] !== seq) return
        if (found) {
          setTurnFetchedEvents((prev) => ({ ...prev, [responseId + '\u0000' + startId]: collected }))
        } else {
          // The chosen start could not be reached from the loaded window; fall
          // back to auto rather than leaving a selection with no computation.
          setTurnStarts((prev) => {
            if (prev[responseId] !== startId) return prev
            const next = { ...prev }
            delete next[responseId]
            return next
          })
        }
      } catch {
        if (turnReqSeqRef.current[responseId] !== seq) return
        setTurnStarts((prev) => {
          if (prev[responseId] !== startId) return prev
          const next = { ...prev }
          delete next[responseId]
          return next
        })
      }
    })()
  }, [loadOlderUsage])
  const turnInputScan = useMemo(() => buildTurnInputScan(displayEvents), [displayEvents])
  const customTurnUsage = useMemo(() => {
    const out: Record<string, TurnUsage> = {}
    for (const [responseId, startId] of Object.entries(turnStarts)) {
      let u = computeTurnUsageFromInput(displayEvents, responseId, startId)
      if (!u) {
        const older = turnFetchedEvents[responseId + '\u0000' + startId]
        if (older) {
          // Merge the side-paged accounting slice with the visible timeline,
          // deduped by event id and ordered the way the timeline is ordered.
          const byId = new Map<string, EventPayload>()
          for (const e of older) byId.set(e.id, e)
          for (const e of displayEvents) byId.set(e.id, e)
          const combined = [...byId.values()].sort((a, b) =>
            a.timestamp !== b.timestamp ? a.timestamp - b.timestamp : (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
          u = computeTurnUsageFromInput(combined, responseId, startId)
        }
      }
      if (u) out[responseId] = u
    }
    return out
  }, [displayEvents, turnStarts, turnFetchedEvents])
  // The quoted trigger for each response, resolved in one forward pass: at the
  // moment a response is reached, the map holds the last input of its trace.
  // Rows are memoized by this quote's identity, so a trigger that only arrives
  // with an older page makes the response re-render and finally show it — the
  // quote used to be computed once, on first render, and stayed missing.
  //
  // Only the LAST terminal response of a trace is quoted. A no-tool-call
  // response means the model stopped, so a turn should produce exactly one;
  // when a trace does hold several (a new input resumed it, or old events with
  // no round meta), quoting each one repeats the same input above every reply.
  const { lastTerminalByTrace, quoteByResponse } = resolvedQuotes
  // A round's accounting arrives on reason.end, immediately before the tool
  // calls that round dispatched (same trace). Keep the latest value per trace,
  // so a tool card can show the LLM call that produced it.
  const roundUsage = new Map<string, UsageParts>()
  for (const evt of displayEvents) {
    if (evt.type === 'reason.end') {
      const key = evt.trace_id || ''
      const u = getUsageParts(evt, ctx.t)
      if (u.left || u.right) roundUsage.set(key, u)
      else roundUsage.delete(key)
      // reason.end normally only closes the round's accounting, not a row. The
      // rate-limited pause is the exception: it has no reason.response, so its
      // notice row (with the retry action) is rendered from this end event.
      if (evt.payload?.stop_reason !== 'rate_limited') continue
    } else {
      // Response-only mode hides the intermediate process — reasoning start,
      // thinking, reasoning interruptions, tool invocations (the domain-typed
      // request starters) and the request.* lifecycle (cancels). The
      // reason.response / worker.input terminal content is the only thing left
      // visible.
      if (responseOnly && (evt.type === 'reason.start' || evt.type === 'reason.thinking' || evt.type === 'reason.interrupted' || isToolEvent(evt.type) || isToolInvocation(evt.type))) continue
    }
    // A sync terminal result answers an invocation and is merged into that
    // invocation's card; async results additionally keep a standalone row at
    // their real completion timestamp (the caller already moved on). Skipping
    // sync results before avatar bookkeeping avoids their callee worker id
    // advancing the streak invisibly. Approval decisions likewise feed the
    // inline state in decisionByRequestId, not a standalone card.
    if (isToolResult(evt.type) && evt.request_id && !asyncRequestIds.has(evt.request_id)) continue
    if (evt.type === 'elicitation.response' || evt.type === 'approval.decision') continue
    // A metadata-only thinking block (Responses ReasoningID / Anthropic
    // signature with no text) has nothing to show; older logs may still carry
    // one as reason.thinking.
    if (evt.type === 'reason.thinking' && !getContentText(evt).trim()) continue
    // Sync call progress is merged into its invocation card via
    // computeToolPartials, so it does not get a standalone row. Async progress
    // (the caller already moved on) and unmatched progress keep their rows at
    // their real timestamps.
    if (evt.type === 'request.progressed' && evt.request_id) {
      const invocation = callByRequestId[evt.request_id]
      if (invocation && invocation.async !== true) continue
    }
    let alignRight = isRightAligned(evt, ctx, talkWorkers)
    let workerId = evt.worker_id
    if ((evt.type === 'request.progressed' || isToolResult(evt.type)) && evt.request_id) {
      const invocation = callByRequestId[evt.request_id]
      if (invocation) {
        alignRight = isRightAligned(invocation, ctx, talkWorkers)
        // Progress/async replies are published by the executor (workspace),
        // but belong to the caller's process run; otherwise each callee event
        // breaks the folded run into alternating fragments.
        if (invocation.worker_id) workerId = invocation.worker_id
      }
    }
    rowFacts.push({ evt, alignRight, workerId, showBadge: false, roundUsage: roundUsage.get(evt.trace_id || '') })
  }

  // Append the live streaming phases after the committed rows. The phase
  // accumulators drop a phase as soon as its terminal event commits, so the
  // same turn is never shown twice.
  if (hasLiveTraces && streamingTraces) {
    for (const tr of streamingTraces) {
      const addLive = (kind: 'thinking' | 'response', content: string) => {
        const evt: EventPayload = {
          id: `stream-${kind}-${tr.traceId}`,
          type: kind === 'thinking' ? 'reason.thinking' : 'reason.response',
          worker_id: tr.workerId,
          target_worker_id: '',
          timestamp: tr.lastTs,
          trace_id: tr.traceId,
          payload: { content: [content] },
        }
        rowFacts.push({
          evt,
          alignRight: isRightAligned(evt, ctx, talkWorkers),
          workerId: evt.worker_id,
          showBadge: false,
          live: { kind, traceId: tr.traceId },
        })
      }
      if (tr.thinking && !tr.thinkingDone) addLive('thinking', tr.thinking)
      if (tr.text && !tr.textDone) addLive('response', tr.text)
    }
  }

  // Delegated sub-calls (what a program.run script invoked) fold under the call
  // that spawned them, keyed by parent_request_id → the parent invocation's
  // request_id. A child nests only when its parent is itself present as a
  // visible invocation row; otherwise (the parent sits outside the window) it
  // stays a top-level row, so nothing is silently dropped.
  const invocationByReqId = new Map<string, number>()
  rowFacts.forEach((f, i) => {
    if (f.evt.request_id && isToolInvocation(f.evt.type)) invocationByReqId.set(f.evt.request_id, i)
  })
  const childrenOfParent = new Map<number, number[]>()
  const nestedChild = new Set<number>()
  rowFacts.forEach((f, i) => {
    const parentReqId = f.evt.parent_request_id
    if (!parentReqId) return
    const pi = invocationByReqId.get(parentReqId)
    if (pi === undefined || pi === i) return
    const list = childrenOfParent.get(pi) ?? []
    list.push(i)
    childrenOfParent.set(pi, list)
    nestedChild.add(i)
  })
  // Visible rows (everything but nested children): the units the avatar streak,
  // the trailing markers, and the timeline blocks are computed over. Children
  // render inside their parent card with no badge of their own.
  const visibleIdx: number[] = []
  for (let i = 0; i < rowFacts.length; i++) {
    if (!nestedChild.has(i)) visibleIdx.push(i)
  }

  // Track the last DISPLAYED avatar's worker id across the visible rows. Avatars
  // render for reason workers and the human; hidden workers (workspace, timer,
  // ...) don't reset the streak, so a single speaker's avatar stays until the
  // speaker switches.
  let lastAvatarId = ''
  for (const i of visibleIdx) {
    const f = rowFacts[i]
    const shouldShowAvatar = ctx.isReason(f.workerId) || ctx.isVisible(f.workerId) || f.workerId === ctx.humanId || f.alignRight
    // No type is exempt from the avatar any more: a request.cancel or an
    // interrupted run is published by the worker that owns the turn, and
    // without its badge the row looked like it belonged to the message above it
    // (the human's abort). The streak check is what keeps one speaker's avatar
    // from repeating.
    f.showBadge = shouldShowAvatar && f.workerId !== lastAvatarId
    if (f.showBadge) lastAvatarId = f.workerId
  }

  // Trailing avatar: at the end of every speaker run (the last visible row
  // sharing one display avatar) stamp a small avatar — on the block's right
  // edge — so the reader always knows whose output this is without scrolling
  // back to the top badge. When the run ends on a reason.response that carries
  // context usage, that usage label rides along next to the trailing avatar.
  const trails: Record<number, string> = {}
  const trailUsage: Record<number, UsageParts> = {}
  {
    let runAvatar = ''
    let runUsage: UsageParts | null = null
    for (let v = 0; v < visibleIdx.length; v++) {
      const i = visibleIdx[v]
      const f = rowFacts[i]
      if (f.showBadge) {
        runAvatar = f.workerId
        runUsage = null // new speaker: reset the run's usage label
      }
      if (f.evt.type === 'reason.response') runUsage = getUsageParts(f.evt, ctx.t)
      const runEnds = (v === visibleIdx.length - 1) || rowFacts[visibleIdx[v + 1]].showBadge
      if (runEnds && runAvatar) {
        trails[i] = runAvatar
        if (runUsage && (runUsage.left || runUsage.right)) trailUsage[i] = runUsage
      }
    }
  }

  // Where the timeline stopped talking about open work. A tool card that never
  // got a reply is only "running" until the turn is cut: after an abort, a
  // cancel or an interrupt below it, no reply is coming, so its elapsed badge
  // must stop rather than count seconds forever in an old transcript.
  let stoppedAt = -1
  // The same stop signals, with the workers they involve: a folded run is over
  // once one of them lands inside its own range, so its chip stops counting.
  // The event's own worker and its target both count — an abort is published by
  // whoever pressed stop, naming the worker it stops.
  const stopSignals: Array<{ at: number; workers: Set<string> }> = []
  for (let i = 0; i < rowFacts.length; i++) {
    const evt = rowFacts[i].evt
    const ty = evt.type
    if (ty === 'request.cancel' || ty === 'reason.interrupted' || ty === 'worker.abort') {
      stoppedAt = i
      const workers = new Set<string>()
      if (evt.worker_id) workers.add(evt.worker_id)
      if (evt.target_worker_id) workers.add(evt.target_worker_id)
      stopSignals.push({ at: i, workers })
    }
  }

  // Newly appended tail rows: compare the previous rendered row ids with the
  // current ones. The previous tail id still marks the old end, so only rows
  // after it are genuinely appended live events (history prepends and scope
  // rebuilds are ignored), and only when the pane was following at the bottom.
  // Live rows use stable per-trace ids, so their deltas never count as newly
  // appended rows; replacing one with its terminal event likewise skips the
  // reveal because the old synthetic tail id is gone.
  const prevRowIdsRef = useRef<string[] | null>(null)
  const prevRowIds = prevRowIdsRef.current
  // Thinking phases that were visible in the live streaming tail on the
  // previous render. When their terminal reason.thinking event lands, the
  // committed row inherits that live block's height through StreamingText's
  // handoff; wrapping it in BlockReveal would collapse and re-grow content the
  // reader can already see.
  const prevLiveThinkingRef = useRef<Set<string>>(new Set())
  const prevLiveThinking = prevLiveThinkingRef.current
  const liveThinking = new Set<string>()
  if (streamingTraces) {
    for (const tr of streamingTraces) {
      if (tr.thinking && !tr.thinkingDone && tr.traceId) liveThinking.add(tr.traceId)
    }
  }
  let newFrom = -1
  if (revealNewProcess && !responseOnly && prevRowIds && prevRowIds.length > 0 && rowFacts.length > 0) {
    const prevTail = prevRowIds[prevRowIds.length - 1]
    const tailIdx = rowFacts.findIndex(f => f.evt.id === prevTail)
    if (tailIdx >= 0 && tailIdx < rowFacts.length - 1) newFrom = tailIdx + 1
  }
  const revealOn = newFrom >= 0
  const canRevealRow = (j: number) => {
    if (!revealOn || j < newFrom) return false
    // Live rows are already on screen and grow in place; height-revealing them
    // would animate every delta instead of only newly committed process rows.
    if (rowFacts[j].live) return false
    const evt = rowFacts[j].evt
    if (evt.type === 'reason.thinking' && evt.trace_id && prevLiveThinking.has(evt.trace_id)) return false
    return true
  }
  useLayoutEffect(() => {
    prevRowIdsRef.current = rowFacts.map(f => f.evt.id)
    prevLiveThinkingRef.current = liveThinking
  })

  const renderRowBody = (i: number, suppressBadge: boolean, segmented: boolean, divider: boolean, inRun = false): React.ReactNode => {
    const { evt, alignRight } = rowFacts[i]
    const showBadge = rowFacts[i].showBadge && !suppressBadge
    // Agent-bridge narrative, reshaped by agentEvents.ts: reuse the thinking
    // and answer blocks without teaching the generic dispatch new types.
    if (isAgentNarrativeType(evt.type)) {
      return evt.type.endsWith('.thinking')
        ? <ThinkingRow key={evt.id} evt={evt} showBadge={showBadge} ctx={ctx} />
        : <ResponseRow key={evt.id} evt={evt} showBadge={showBadge} ctx={ctx} />
    }
    switch (evt.type) {
      case 'worker.input':
        return <InputRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} ctx={ctx} />
      case 'worker.abort':
        return <AbortRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} ctx={ctx} />
      case 'worker.retry':
        return <RetryRequestRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} ctx={ctx} />
      case 'timer.timeout':
        return <TimeoutRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} ctx={ctx} />
      case 'request.cancel':
        return <CancelRow key={evt.id} evt={evt} ctx={ctx} />
      case 'request.progressed': {
        const active = !resultsForRows[toolCallId(evt)]
        return (
          <ProgressRow key={evt.id} evt={evt} workerId={rowFacts[i].workerId} callEvt={callByRequestId[toolCallId(evt)]} alignRight={alignRight} showBadge={showBadge} segmented={segmented} divider={divider} open={openToolId === evt.id} active={active} toggleTool={toggleTool} ctx={ctx} />
        )
      }
      case 'request.completed':
      case 'request.failed':
      case 'request.rejected':
      case 'request.canceled':
        return (
          <AsyncResultRow key={evt.id} evt={evt} workerId={rowFacts[i].workerId} callEvt={callByRequestId[toolCallId(evt)]} alignRight={alignRight} showBadge={showBadge} segmented={segmented} divider={divider} open={openToolId === evt.id} toggleTool={toggleTool} ctx={ctx} />
        )
      case 'reason.interrupted':
        return <InterruptedRow key={evt.id} evt={evt} ctx={ctx} />
      case 'reason.end':
        return <RateLimitedRow key={evt.id} evt={evt} showBadge={showBadge} ctx={ctx} retryable={retryableRateLimitedEndIds.has(evt.id)} />
      case 'reason.start':
        return <ReasonStartRow key={evt.id} evt={evt} ctx={ctx} />
      case 'reason.thinking':
        return <ThinkingRow key={evt.id} evt={evt} showBadge={showBadge} ctx={ctx} streaming={rowFacts[i].live?.kind === 'thinking'} />
      case 'reason.response': {
        const live = rowFacts[i].live?.kind === 'response'
        const lookedUp = quoteExtra && Object.prototype.hasOwnProperty.call(quoteExtra, evt.id)
        const extra = lookedUp ? quoteExtra![evt.id] : undefined
        const quote = live
          ? liveQuotes?.get(evt.trace_id || '')
          : quoteByResponse.get(evt.id) ?? extra ?? undefined
        // The turn's terminal response is known but its trigger is above the
        // loaded window: reserve the quote box while an older page or the
        // targeted trace lookup can still supply it, so filling it in does not
        // shift the rows below. A completed lookup with no trigger drops the
        // placeholder instead of leaving it pending forever.
        const quotePending = !live && !quote && !lookedUp && mayHaveOlder && lastTerminalByTrace.get(evt.trace_id || '') === evt.id
        const baseTurnUsage = turnUsage[evt.id]
        const pickedStart = turnStarts[evt.id] || ''
        const overrideUsage = pickedStart ? customTurnUsage[evt.id] : undefined
        return (
          <ResponseRow
            key={evt.id} evt={evt} showBadge={showBadge} ctx={ctx} quote={quote} quotePending={quotePending}
            turnUsage={overrideUsage ?? baseTurnUsage}
            turnInputs={baseTurnUsage ? turnInputScan.inputs : undefined}
            turnInputCount={baseTurnUsage ? (turnInputScan.earlierCountByResponse[evt.id] ?? 0) : 0}
            turnStartId={overrideUsage ? pickedStart : ''}
            turnDefaultStartAt={baseTurnUsage?.startAt}
            turnDefaultStartId={baseTurnUsage?.startId}
            turnDefaultStartType={baseTurnUsage?.startType}
            onPickTurnStart={baseTurnUsage ? onPickTurnStart : undefined}
            fetchOlderInputs={baseTurnUsage ? loadOlderInputs : undefined}
            retryable={!live && retryableResponseIds.has(evt.id)}
            streaming={live}
            showTimestamp={!live}
            stickyTop={inRun ? 27 : 0}
          />
        )
      }
      case 'approval.request':
      case 'elicitation.request': {
        if (evt.type === 'approval.request' || evt.payload?.mode === 'decision') {
          const decision = decisionByRequestId[toolCallId(evt)]
          return <ApprovalRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} decision={decision} segmented={segmented} divider={divider} flipped={expandedContent.has(evt.id)} toggleExpanded={toggleExpanded} ctx={ctx} />
        }
        const callId = toolCallId(evt)
        const resultEvt = resultsForRows[callId]
        const partial = toolPartials[callId] || ''
        const interrupted = !resultEvt && (stoppedAt > i || rowFacts[i].evt.worker_id === ctx.humanId)
        return <ToolRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} resultEvt={resultEvt} partial={partial} usage={rowFacts[i].roundUsage} interrupted={interrupted} segmented={segmented} divider={divider} open={openToolId === evt.id} toggleTool={toggleTool} ctx={ctx} />
      }
      case 'reason.invalid_tool_call':
        // Deliberately does not consult resultsForRows/resultByRequestId: this
        // event is terminal on its own, and its request_id is just the rejected
        // call's id (there is no request.* answer to pair with).
        return <InvalidToolCallRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} segmented={segmented} divider={divider} open={openToolId === evt.id} toggleTool={toggleTool} ctx={ctx} />
      default: {
        const callId = toolCallId(evt)
        const resultEvt = resultsForRows[callId]
        const partial = toolPartials[callId] || ''
        // See stoppedAt: a dropped call has no reply coming. A human/UI
        // change action (workspace.attach, program.attach, …) is one-shot too:
        // with no reply in the timeline it must not show an elapsed badge that
        // counts up forever.
        const interrupted = !resultEvt && (stoppedAt > i || rowFacts[i].evt.worker_id === ctx.humanId)
        return <ToolRow key={evt.id} evt={evt} alignRight={alignRight} showBadge={showBadge} resultEvt={resultEvt} partial={partial} usage={rowFacts[i].roundUsage} interrupted={interrupted} segmented={segmented} divider={divider} open={openToolId === evt.id} toggleTool={toggleTool} ctx={ctx} />
      }
    }
  }

  // renderRow is the visible row plus, when the row is a program.run-style call
  // that delegated sub-calls, one box holding the run block and its sub-calls:
  // a solid outer frame, rows stacked with no gap, each internal edge drawn as a
  // lighter divider (the shared/overlapping border collapses to one line). The
  // last segment has no bottom divider — the frame closes it. Children render
  // whenever the parent row is rendered (the folded run chip hides the whole
  // group when collapsed), not gated on the parent card's own accordion — else
  // opening a child card (which switches the single openToolId) would collapse
  // the parent and unmount the child just clicked.
  const renderRow = (i: number, suppressBadge = false, inRun = false): React.ReactNode => {
    const kids = childrenOfParent.get(i)
    if (!kids) return renderRowBody(i, suppressBadge, false, false, inRun)
    const wrap: CSSProperties = ctx.centered
      ? { width: '100%', maxWidth: ctx.columnMax, marginLeft: 'auto', marginRight: 'auto' }
      : { width: '100%', maxWidth: ctx.columnMax }
    // A group containing an approval is the approval's frame: highlight the
    // whole parent+approval box, not just the nested approval card.
    const hasApproval = kids.some((ci) => {
      const evt = rowFacts[ci].evt
      return evt.type === 'approval.request' || (evt.type === 'elicitation.request' && evt.payload?.mode === 'decision')
    })
    return (
      <div style={{ ...wrap, marginBottom: 6, boxSizing: 'border-box', border: '1px solid ' + (hasApproval ? ctx.colors.accent : ctx.colors.border), overflow: 'hidden' }}>
        {renderRowBody(i, suppressBadge, true, true, inRun)}
        {kids.map((ci, k) => (
          <Fragment key={rowFacts[ci].evt.id}>{renderRowBody(ci, true, true, k < kids.length - 1, inRun)}</Fragment>
        ))}
      </div>
    )
  }

  // The speaker marker closes a run; it travels with whatever ends the run, so
  // a collapsed run keeps it too (below the chip) rather than swallowing it.
  const trailFor = (i: number): React.ReactNode => {
    const trail = trails[i]
    if (!trail || rowFacts[i].alignRight) return null
    return <TrailMarker key={rowFacts[i].evt.id + '-trail'} workerId={trail} usage={trailUsage[i]} ctx={ctx} />
  }

  // The visible timeline: rows and folded runs, with stable keys. This is the
  // same unit the scroller counts and anchors on (see timeline.ts).
  const blocks = buildBlocks(rowFacts, i => nestedChild.has(i))

  // A folded run at the very TAIL is still growing (the turn has not produced its
  // terminal response yet): its chip elapsed counts up live. A terminal reply is
  // a visible row, so a trailing run means "in progress".
  //
  // Exception: runs owned by the human/UI are one-shot change actions (mounting
  // a workspace, attaching a program, switching a provider, …), not a turn
  // waiting for a reply. Their trailing run freezes at its own last event even
  // when no reply follows, instead of counting up forever.
  const lastBlock = blocks[blocks.length - 1]
  const lastRun = lastBlock && lastBlock.kind === 'run' ? lastBlock.run : null
  const tailRunKey = lastRun && lastRun.workerId !== ctx.humanId ? lastRun.key : null

  // A run starts folded when the style setting asks for collapsed-by-default
  // (collapseEvents), and open otherwise; the summary chip exists either way and
  // the reader can flip each run.
  const defaultOpen = !ctx.collapseEvents
  const runOpen = (run: RowRun) => openState[run.key] ?? defaultOpen
  const toggleRun = (run: RowRun) => setOpenState(prev => ({ ...prev, [run.key]: !(prev[run.key] ?? defaultOpen) }))

  // The committed rows are by far the largest part of the tree. During a
  // streaming phase only the live tail (and possibly the trailing open run it
  // folds into) changes; every other block is identical. Cache those rendered
  // block elements by key while the committed inputs and the live layout shape
  // are unchanged, so each text/thinking delta only creates the live tail
  // instead of rebuilding hundreds of React elements for React to skip.
  const liveLayoutKey = hasLiveTraces && streamingTraces
    ? streamingTraces.map(tr => `${tr.traceId}:${tr.workerId}:${tr.thinking && !tr.thinkingDone ? 't' : ''}${tr.text && !tr.textDone ? 'r' : ''}`).join('|')
    : ''
  const cacheDeps = [
    ctx, relevantEvents, resolvedQuotes, responseOnly, talkWorkers, resultByRequestId,
    decisionByRequestId, toolPartials, turnUsageExtra, quoteExtra, mayHaveOlder,
    revealNewProcess, expandedContent, toggleExpanded, openToolId, toggleTool,
    openState, turnStarts, turnFetchedEvents, growthSpeed, growthDuration,
    liveLayoutKey, loadOlderInputs, onPickTurnStart,
  ]
  const priorCache = blockCacheRef.current
  const cacheValid = !!priorCache && priorCache.deps.length === cacheDeps.length &&
    priorCache.deps.every((dep, i) => Object.is(dep, cacheDeps[i]))
  const blockCache = cacheValid && priorCache
    ? priorCache
    : { deps: cacheDeps, nodes: new Map<string, React.ReactNode>() }
  blockCacheRef.current = blockCache

  const nodes: React.ReactNode[] = []
  for (let bi = 0; bi < blocks.length; bi++) {
    const block = blocks[bi]
    const hasLive = block.kind === 'row'
      ? !!rowFacts[block.rowIndex].live
      : block.run.rows.some(j => !!rowFacts[j].live)
    const cached = !hasLive ? blockCache.nodes.get(block.key) : undefined
    if (cached !== undefined) {
      nodes.push(cached)
      continue
    }
    // One zero-height marker per visible block: the scroller counts these and
    // anchors on them, so a folded run stays one layout unit even while its
    // events grow at either end.
    const marker = <div data-block-key={block.key} aria-hidden style={{ height: 0, overflow: 'hidden' }} />
    if (block.kind === 'row') {
      const node = (
        <Fragment key={block.key}>
          {marker}
          {renderRow(block.rowIndex)}
          {trailFor(block.rowIndex)}
        </Fragment>
      )
      if (!hasLive) blockCache.nodes.set(block.key, node)
      nodes.push(node)
      continue
    }
    const { run } = block
    const head = run.rows[0]
    const open = runOpen(run)
    // A brand-new run group (all its rows just arrived) reveals as one block
    // (chip + rows); rows appended to an existing run reveal individually.
    const animateGroup = revealOn && run.rows.length > 0 && run.rows.every(canRevealRow)
    const animateChrome = revealOn && run.rows.length > 0 && run.rows.every(j => j >= newFrom) && !animateGroup
    const rowReveal = (j: number) => !animateGroup && canRevealRow(j)
    // Elapsed on the chip: the span of the folded events. The tail run normally
    // keeps growing, so measure to "now" instead of its last event — unless the
    // turn was cut after that run started (an abort, a cancelled request or an
    // interrupt involving this worker at or after its first event): then no more
    // events are coming, the span is final, and the chip must stop counting.
    //
    // Any newer visible block (a reply, an approval card, the next user
    // message) ends the tail, so the chip freezes there: the run is no longer
    // the edge of the conversation, and its wait is somebody else's time.
    const runStart = run.rows.length > 0 ? run.rows[0] : -1
    const runStopped = runStart >= 0 && stopSignals.some((s) => s.at >= runStart && s.workers.has(run.workerId))
    const ongoing = block.key === tailRunKey && !runStopped
    const node = (
      <Fragment key={block.key}>
        {marker}
        <BlockReveal animate={animateGroup} speed={growthSpeed} durationMs={growthDuration}>
        <ProcessGroup
        run={run}
        open={open}
        ctx={ctx}
        blockKey={block.key}
        elapsedStart={run.firstAt}
        elapsedEnd={run.lastAt}
        elapsedLive={ongoing}
        revealChrome={animateChrome}
        revealSpeed={growthSpeed}
        revealDuration={growthDuration}
        badge={<RowBadge ctx={ctx} workerId={run.workerId} showBadge={rowFacts[head].showBadge} alignRight={run.alignRight} extraPad />}
        onToggle={(chip) => {
          const scroller = chip.closest('.' + TALK_SCROLL_CLASS) as HTMLElement | null
          // Keep the header still: stop follow so the follow loop does not repin to
          // the bottom on the height change, and capture the header's on-screen Y
          // so the commit can re-place it.
          ctx.deactivateFollow?.()
          keepChipRef.current = scroller
            ? { scroller, chip, y0: chip.getBoundingClientRect().top - scroller.getBoundingClientRect().top }
            : null
          toggleRun(run)
        }}
      >
        {open && run.rows.map(j => (
          <Fragment key={rowFacts[j].evt.id}>
            {/* Expanded rows are their own visible blocks for counting and
                anchoring; folded, only the run's chip marker exists. */}
            <div data-sub-block={'row:' + rowFacts[j].evt.id} aria-hidden style={{ height: 0, overflow: 'hidden' }} />
            <BlockReveal animate={rowReveal(j)} speed={growthSpeed} durationMs={growthDuration}>
              {renderRow(j, j === head, true)}
            </BlockReveal>
            {/* The trailing avatar stays outside the clipped reveal: when a
                row is appended the marker simply moves from the previous row
                to this one at the same place, so hiding it inside a height-0
                wrapper would make the page twitch before the row grows. */}
            {trailFor(j)}
          </Fragment>
        ))}
        </ProcessGroup>
        {!open && trailFor(run.rows[run.rows.length - 1])}
        </BlockReveal>
      </Fragment>
    )
    if (!hasLive) blockCache.nodes.set(block.key, node)
    nodes.push(node)
  }
  return <>{nodes}</>
}

// The row pipeline scans all visible events and rebuilds the element tree on
// every render. Parent state unrelated to the timeline (typing, send pending,
// worker activity polls) leaves every prop below identical, so bail out there
// instead of rebuilding hundreds of memoized row elements for React to skip.
export default memo(TalkRows)
