import { memo, useMemo, useCallback, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import ViewHeader from '../components/shell/ViewHeader'
import PaneViewTitle, { type PaneViewKind, type PaneViewSwitch } from '../components/shell/PaneViewTitle'
import ViewSettingsControl from '../components/theme/ViewSettingsControl'
import TalkTitle from '../components/talk/TalkTitle'
import ApprovalPopover from '../components/worker/ApprovalPopover'
import { useTheme, fontSizes, FontScaleProvider } from '../theme'
import { useI18n } from '../i18n'
import { isToolResult, mentionSpellings as buildMentionSpellings } from '../components/talk/talk-utils'
import { isReasonFamilyType, isTalkPartnerType, isTalkVisibleType, USER_WORKER_ID, type ApprovalEntry, type EventPayload, type WorkerDetailTab, type WorkerInfo, type ViewSettings, type ViewSettingKey } from '../types'
import { useChatScroll, TALK_SCROLL_CLASS } from './talk/useChatScroll'
import { isEditableTarget, isModifierKeyDown } from '../shortcuts'
import { useFocusOwner } from '../keyboard/focus'
import TalkRows from './talk/TalkRows'
import ScrollToBottomButton from './talk/ScrollToBottomButton'
import { FullscreenLiveContext } from '../components/talk/fullscreenLive'
import { ViewShownContext } from '../components/talk/fullscreen'
import LoadingDots from '../components/ui/LoadingDots'
import PopupMenu from '../components/ui/PopupMenu'
import { computeStreamingTraces, computeToolPartials, isStreamDelta, type StreamTrace } from './talk/streaming'
import { useTurnBackfill } from './talk/useTurnBackfill'
import { useQuoteBackfill } from './talk/useQuoteBackfill'
import { resolveLiveQuotes, resolveQuotes, type QuotedTrigger } from './talk/quotes'
import { talkColumnMax } from './talk/column'
import type { RowCtx } from './talk/RowCtx'
import type { ScrollRestore } from './talk/scrollAnchor'

// Lifecycle presence: kept on the wire (the worker detail derives its watch
// contract from worker.ready) but never rendered as conversation rows. This is
// a blacklist, not "worker.* except …", so a new capability event shows up by
// default.
const TALK_HIDDEN = new Set(['worker.ready', 'worker.gone', 'worker.health'])
const EMPTY_QUOTES: Map<string, QuotedTrigger> = new Map()

interface TalkViewProps {
  events: EventPayload[]
  talkWorkers: Set<string>
  onTraceClick: (traceId: string) => void
  // Opens one event in the detail drawer.
  onShowEvent?: (evt: EventPayload) => void
  onLoadMore?: () => void | Promise<boolean>
  // False once the store has nothing older for the current paging scope. The
  // "load earlier" control hides and the top-of-list wheel stops asking, so an
  // exhausted history cannot keep re-triggering a page (which flickered the
  // button and jittered the scroll position).
  hasOlder?: boolean
  onMention?: (workerId: string) => void
  // Right-clicking a worker badge opens its detail page (optionally on a tab).
  onOpenDetail?: (workerId: string, tab?: WorkerDetailTab) => void
  // Talk-avatar context-menu actions: add a worker to the watched set, or focus
  // it as the only watched worker.
  onAddFilter?: (workerId: string) => void
  onFocusWorker?: (workerId: string) => void
  deliveries: Record<string, string[]>
  humanId?: string
  workerTypes?: Record<string, string>
  // Declared display names (备注名): shown in place of a worker id when set.
  workerLabels?: Record<string, string>
  // Full roster entries for mention chip hover details (description / tags /
  // type); workerLabels/workerTypes still drive the lightweight row lookups.
  workers?: WorkerInfo[]
  // Workers currently working (the sidebar's "工作中" set). The jump-to-bottom
  // button animates its activity ring while any worker in this pane is here.
  workingWorkers?: Set<string>
  thinkingExpanded: boolean
  collapseEvents: boolean
  streamingMode: boolean
  responseOnly: boolean
  // Talk view settings move into the header popover; the four flags above are
  // read from the same settings object that the popover toggles.
  viewSettings: ViewSettings
  onToggleViewSetting: (k: ViewSettingKey) => void
  // The conversation text-size choice (a multiplier; see ViewSettings.fontScale).
  onFontScale: (n: number) => void
  // The conversation column width (a percentage; see ViewSettings.talkWidth).
  onTalkWidth: (n: number) => void
  // Split view: two independent conversations side by side. The header offers
  // the toggle; App lays the panes out and routes the controls to the active one.
  split?: boolean
  onToggleSplit?: () => void
  // Right-clicking the split button in the single view opens a menu that
  // creates the new split with a chosen pane view straight away.
  onSplitWithView?: (kind: PaneViewKind, workspaceId?: string) => void
  // Mobile changes bubble widths and the tool title layout; desktop keeps the
  // original look.
  isMobile: boolean
  // Inline quick-approve for approval.request cards: forwards the human's
  // verdict to the HIW (App wires it to the decisions API).
  onDecide?: (id: string, approved: boolean, note?: string) => void
  onCancelRequest?: (requestId: string) => void
  // Pending approval requests, shown as a pill in the header. Clicking it
  // opens a compact list; each item can jump to the full approvals view
  // focused on that request, and onOpenApprovals opens the whole inbox.
  pendingApprovals?: ApprovalEntry[]
  onOpenApproval?: (id: string) => void
  onOpenApprovals?: () => void
  // Bumped by App each time the user sends a message. Sending is a strong
  // "return to the live bottom" signal: even if the user had scrolled up to
  // read, we re-engage the follow and scroll to the newest content.
  scrollToBottomSignal?: number
  // Force-pin this pane to the latest message (used when a split action opens
  // this pane's worker view to watch new activity).
  pinToLatestSignal?: number
  // Initial scrolled-up reading position after a pane remount (single -> split).
  restoreScroll?: ScrollRestore | null
  // Right-click / Cmd+click on the jump-to-bottom button: open this pane's
  // worker view in a split while keeping the current pane where it is.
  onOpenInSplit?: () => void
  // The pane currently receiving keyboard/control focus (in split view);
  // false for a cached but hidden view in single mode.
  active?: boolean
  // Whether this view is actually on screen. Both split panes are visible
  // even though only one is active, so overlays follow visibility rather than
  // focus and a pane's full-screen reader must survive focusing the other pane.
  visible?: boolean
  // Which pane this view is (0 | 1), for the global keyboard-focus owner.
  paneIndex?: 0 | 1
  // Per-pane back/forward buttons shown immediately after the title.
  paneNav?: ReactNode
  // View-switch menu shown when the header title is clicked.
  viewSwitch?: PaneViewSwitch
  // Fresh talk view waiting for the sidebar worker selector instead of
  // showing any conversation (never copies another pane's selection).
  awaitingWorker?: boolean
  // Reports the sticky follow-to-bottom switch state (true = pinned/following)
  // whenever it changes, so App can e.g. only trim the event cache while the
  // live tail is being followed.
  onFollowChange?: (following: boolean) => void
  // One page of older talk events, fetched without touching the rendered list.
  // Used only to find the trigger of a turn that starts above the window (see
  // useTurnBackfill).
  fetchOlder?: (beforeId: string) => Promise<EventPayload[]>
  // Resolves the trigger of a terminal response whose input is outside the
  // loaded window, by trace (see useQuoteBackfill). Optional so callers that
  // do not wire it keep the scroll-driven loading placeholder.
  fetchTrigger?: (responseId: string, traceId: string) => Promise<EventPayload[]>
  // Sends a message from the full-screen reader's quick input (see RowCtx).
  onQuickSend?: (text: string) => Promise<boolean>
  // Set on the right pane of a split: the "show sidebar" button lives in the
  // left pane's header only (it is a global control, not a per-pane one).
  hideSidebarReveal?: boolean
  // The first history page for this pane has not arrived yet: show the
  // centred loading dots instead of the "no messages yet" line.
  loading?: boolean
  // Bumped when this pane's timeline is rebuilt for a new subscription: the
  // conversation fades in on each bump.
  scopeSeq?: number
}

function TalkView({ events, talkWorkers, onTraceClick, onShowEvent, onLoadMore, hasOlder = true, onMention, onOpenDetail, onAddFilter, onFocusWorker, deliveries, humanId = USER_WORKER_ID, workerTypes = {}, workerLabels, workers = [], thinkingExpanded, collapseEvents, streamingMode, responseOnly, viewSettings, onToggleViewSetting, onFontScale, onTalkWidth, isMobile, onDecide, onCancelRequest, scrollToBottomSignal, pinToLatestSignal, restoreScroll, onOpenInSplit, onFollowChange, workingWorkers, pendingApprovals = [], onOpenApproval, onOpenApprovals, fetchOlder, fetchTrigger, split, onToggleSplit, onSplitWithView, onQuickSend, hideSidebarReveal = false, active = true, visible = true, paneIndex = 0, paneNav, viewSwitch, awaitingWorker = false, loading = false, scopeSeq = 0 }: TalkViewProps) {
  const [splitMenu, setSplitMenu] = useState<{ x: number; y: number } | null>(null)
  const [splitPickingWorkspace, setSplitPickingWorkspace] = useState(false)
  const { dark, colors, contentBg, contentInputBg } = useTheme()
  const { t } = useI18n()
  const { owner: focusOwner } = useFocusOwner()
  // The conversation column's cap, shared with the header and the composer.
  // Centered layout puts both sides in one centered column; the avatar's side
  // is what tells them apart, and the cap still follows the width setting.
  const centered = !!viewSettings.centered
  const columnMax = talkColumnMax(viewSettings)
  // Only reason workers (the conversation partners) get a standalone avatar
  // row; other workers' events carry their worker ID inline in the block title.
  // A reason-FAMILY check: the reason worker (and any future reason-family
  // worker) produces the reason.* stream and left-side bubbles. Comparing to
  // 'reason' exactly would drop the others' avatars, so their replies would
  // inherit the previous speaker's.
  const isReason = useCallback((wid: string) => isReasonFamilyType(workerTypes[wid]), [workerTypes])
  // A talk-partner check (reason / niq) gates single-click avatar
  // mention: any partner's badge can be clicked to @mention it into the input.
  const isPartner = useCallback((wid: string) => isTalkPartnerType(workerTypes[wid]), [workerTypes])
  // Everyone whose traffic this view can show: partners plus agent bridges.
  const isVisible = useCallback((wid: string) => isTalkVisibleType(workerTypes[wid]), [workerTypes])
  // The human's own worker displays as a plain role word (用户 / User): the id
  // and transport behind it are noise in the conversation.
  const displayName = useCallback(
    (wid?: string) => {
      if (!wid) return ''
      if (wid === humanId) return t('talk.user')
      return workerLabels?.[wid] || wid
    },
    [humanId, t, workerLabels],
  )
  const workerById = useMemo(() => new Map(workers.map((w) => [w.id, w])), [workers])
  // @-mention spellings for transcript chips: same labels/ids the composer
  // and mentionsIn resolve. Use the full roster when it has arrived so a sent
  // worker token (including non-partner mentions) resolves its display name
  // and hover details; fall back to the partner list while the roster loads.
  const mentionSpellingList = useMemo(() => {
    if (workers.length > 0) return buildMentionSpellings(workers)
    return buildMentionSpellings(
      Object.keys(workerTypes)
        .filter((id) => isTalkPartnerType(workerTypes[id]))
        .map((id) => {
          const w = workerById.get(id)
          return {
            id,
            label: workerLabels?.[id] ?? w?.label,
            type: w?.type ?? workerTypes[id],
            description: w?.description,
            tags: w?.tags,
          }
        }),
    )
  }, [workers, workerTypes, workerLabels, workerById])
  // Who an event went to. A REQUEST carries no target_worker_id — the bus
  // delivers it to whichever worker serves it — so its single recipient is the
  // address: a tool call, or the request.cancel that stops one. An ANSWER
  // (request.completed/failed/rejected) lists delivery doors instead of an
  // addressee, so it names nobody. A fan-out has no single address either.
  const addressee = useCallback((evt: EventPayload): string => {
    if (evt.target_worker_id) return evt.target_worker_id
    if (!evt.request_id || isToolResult(evt.type)) return ''
    const recipients = (evt.recipients || []).filter((r) => r !== evt.worker_id && r !== humanId)
    return recipients.length === 1 ? recipients[0] : ''
  }, [humanId])

  // Direction of the worker identity in a block title. Left-aligned blocks
  // read from the reason worker's side ("to X" = it sends, "from: X" =
  // someone sent it in). Right-aligned blocks sit visually as outgoing
  // toward the reason worker, so they always read "to <reason worker>" —
  // regardless of who the sender was.
  const directionOf = useCallback((evt: EventPayload, alignRight?: boolean): string => {
    const to = addressee(evt)
    if (alignRight && to) {
      return `to ${displayName(to)}`
    }
    if (isReason(evt.worker_id)) {
      return to ? `to ${displayName(to)}` : ''
    }
    return evt.worker_id ? `from: ${displayName(evt.worker_id)}` : ''
  }, [displayName, isReason, addressee])

  const [expandedContent, setExpandedContent] = useState<Set<string>>(new Set())
  // Tool/request cards are an accordion: at most one open, so only one code
  // body is rendered/highlighted at a time (a perf win on code-heavy chats).
  const [openToolId, setOpenToolId] = useState<string | null>(null)

  const toggleExpanded = useCallback((key: string) => {
    setExpandedContent(prev => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }, [])
  const toggleTool = useCallback((key: string) => {
    setOpenToolId(prev => (prev === key ? null : key))
  }, [])

  // Talk is the selected partners' conversation: what a reason/niq worker sent,
  // and what was sent to it — from HIW or any worker alike. When nothing is
  // selected the scope is every talk-partner worker. Events whose envelope
  // involves no talk partner at all (the human UI driving a workspace directly,
  // and that worker's replies to the UI) are simply outside this conversation —
  // scope does the filtering, no blacklist needed.
  const inReasonScope = (id?: string): boolean => {
    if (!id) return false
    if (talkWorkers.size > 0) return talkWorkers.has(id)
    return isTalkPartnerType(workerTypes[id])
  }
  // Defers scope filtering until the worker types are known, so the timeline
  // doesn't start empty on first paint (the workers poll fills it instantly).
  const workerTypesLoaded = Object.keys(workerTypes).length > 0

  // Everything except transient streaming deltas. Keeping this array identity
  // stable across deltas (content unchanged) means quote/request lookups and the
  // scoped timeline are not recomputed for every streaming chunk.
  const durableEventsRef = useRef<EventPayload[]>([])
  const durableEvents = useMemo(() => {
    const next = events.filter(evt => !isStreamDelta(evt))
    const prev = durableEventsRef.current
    if (next.length === prev.length && next.every((evt, i) => evt === prev[i])) return prev
    durableEventsRef.current = next
    return next
  }, [events])

  // Panel housekeeping: readme / provider queries are asked by the interface
  // worker to fill a detail panel, not to converse. Their request id is on the
  // query itself and echoed by the reply, so one set drops both from the talk
  // timeline. The events view keeps them for debugging.
  const uiQueryIds = useMemo(() => new Set(
    durableEvents
      .filter(evt => evt.worker_id === humanId &&
        (evt.transient === true || evt.type === 'worker.readme'))
      .map(evt => evt.id)
  ), [durableEvents, humanId])

  // Filter events by selected workers. Keep the previous array when the kept
  // event objects are unchanged (a delivery receipt or an out-of-scope event
  // can otherwise replace the array and re-run the whole row pipeline).
  const relevantEventsRef = useRef<EventPayload[]>([])
  const relevantEvents = useMemo(() => {
    const next = durableEvents.filter(evt => {
      if (uiQueryIds.has(evt.request_id ?? '')) return false
      // Preload's internal discover calls (and their replies) are mechanism
      // setup, not conversation: they must not read as agentic tool calls.
      if ((evt.request_id ?? '').startsWith('preload:')) return false
      if (TALK_HIDDEN.has(evt.type)) return false
      // The detail panel's own discover fetch (UI -> worker) is housekeeping
      // and stays out, like its readme.
      if (evt.type === 'worker.discover' && evt.worker_id === humanId) return false
      // The detail panel's own readme fetch (UI → worker) is UI housekeeping,
      // not a conversation row; an agent reading a peer's readme is kept. Keyed
      // on the human's id, not its type: the type label ("user") is shared
      // by any other interface worker, and keying on a type string is what let
      // this filter go stale when the worker was renamed.
      if (evt.type === 'worker.readme' && evt.worker_id === humanId) return false
      // Delta events are never rendered as standalone rows. When streaming
      // mode is on they're consumed to build the streaming UI; when off they're
      // dropped entirely — the terminal events carry the aggregated content.
      if (evt.type === 'reason.thinking_delta' || evt.type === 'reason.text_delta') return false
      // Approval chains ride on the originating caller, not the envelope
      // (workspace → approver): include when that caller is in scope. UI-
      // initiated chains (caller = the human UI) are outside the reason
      // conversation; the Approvals view owns them.
      if (evt.type === 'approval.request' || evt.type === 'elicitation.request') {
        // The human's own requests always belong to the conversation they are
        // sitting in (this is the send-event form / an inline approval they
        // raised), whatever the origin field says. Worker-raised chains ride on
        // the originating caller instead: origin is the current field name,
        // worker_id the pre-rename spelling still present in persisted history.
        if (evt.worker_id === humanId) return true
        const ctx = evt.type === 'elicitation.request' && evt.payload?.context && typeof evt.payload.context === 'object'
          ? evt.payload.context
          : undefined
        const caller = evt.origin_worker_id ?? ctx?.origin ?? evt.payload?.origin ?? ctx?.worker_id ?? evt.payload?.worker_id
        return typeof caller === 'string' && inReasonScope(caller)
      }
      if (talkWorkers.size === 0 && !workerTypesLoaded) return true
      const recipients = deliveries[evt.id] || evt.recipients
      return inReasonScope(evt.worker_id) ||
        inReasonScope(evt.target_worker_id) ||
        // A delegated event (e.g. program.run's sub-calls) belongs to the
        // delegator it was issued for, so it joins that worker's conversation
        // even though the envelope's sender is the executor.
        inReasonScope(evt.delegator_id) ||
        // Indirect work (approvals, delegated calls) is attributed to the
        // conversation that caused it without treating its sender as speaker.
        inReasonScope(evt.origin_worker_id) ||
        (recipients || []).some(inReasonScope)
    })
    const prev = relevantEventsRef.current
    if (next.length === prev.length && next.every((evt, i) => evt === prev[i])) return prev
    relevantEventsRef.current = next
    return next
  }, [durableEvents, talkWorkers, deliveries, workerTypes, humanId, uiQueryIds])

  // Turn totals for a window that starts mid-turn: the missing trigger is paged
  // in on the side, without adding those events to the timeline.
  const turnUsageExtra = useTurnBackfill(relevantEvents, fetchOlder)
  // Trigger quotes resolved once per event list and shared by the committed
  // rows and the backfill lookup, so each page is scanned once not twice.
  const resolvedQuotes = useMemo(() => resolveQuotes(durableEvents), [durableEvents])
  // Trigger quotes for replies whose input sits above the loaded window: looked
  // up by trace so the row shows its quote without the reader scrolling up.
  const quoteExtra = useQuoteBackfill(relevantEvents, resolvedQuotes, fetchTrigger)

  // One pass over the events builds both request-pairing lookups: request_id →
  // the terminal result event (so a card can show its answer), and
  // request_id → the approval decision event (for inline approve/reject state).
  // Kept as a single scan rather than two so the per-render work stays small.
  const requestMaps = useMemo(() => {
    const results: Record<string, EventPayload> = {}
    const decisions: Record<string, EventPayload> = {}
    for (const evt of durableEvents) {
      if (evt.request_id) {
        if (isToolResult(evt.type)) results[evt.request_id] = evt
        else if (evt.type === 'approval.decision' || evt.type === 'elicitation.response') decisions[evt.request_id] = evt
      }
    }
    return { results, decisions }
  }, [durableEvents])
  const { results: resultByRequestId, decisions: decisionByRequestId } = requestMaps

  // Streaming text/thinking deltas recomputed directly whenever inputs change;
  // empty when streamingMode is off. The backend throttles delta bursts, so no
  // client-side coalescing interval.
  const streamingTracesRef = useRef<StreamTrace[]>([])
  const streamingTraces = useMemo<StreamTrace[]>(() => {
    const next = streamingMode ? computeStreamingTraces(events, talkWorkers, deliveries) : []
    const prev = streamingTracesRef.current
    if (next.length === prev.length && next.every((tr, i) => {
      const p = prev[i]
      return p.traceId === tr.traceId && p.thinking === tr.thinking && p.text === tr.text &&
        p.workerId === tr.workerId && p.lastTs === tr.lastTs &&
        p.thinkingDone === tr.thinkingDone && p.textDone === tr.textDone
    })) return prev
    streamingTracesRef.current = next
    return next
  }, [events, talkWorkers, deliveries, streamingMode])
  // request.progressed is durable process info, so fold it into tool cards in
  // both normal and streaming modes (not just the live-stream toggle).
  const toolPartialsRef = useRef<Record<string, string>>({})
  const toolPartials = useMemo<Record<string, string>>(() => {
    const next = computeToolPartials(durableEvents, talkWorkers, deliveries)
    const prev = toolPartialsRef.current
    const keys = Object.keys(next)
    if (keys.length === Object.keys(prev).length && keys.every(k => prev[k] === next[k])) return prev
    toolPartialsRef.current = next
    return next
  }, [durableEvents, talkWorkers, deliveries])
  // Live trigger quotes are only rendered for the streaming tail, so skip the
  // full-list scan whenever no tail is on screen. The map only depends on
  // durable inputs, not on the changing streaming text, so it stays stable
  // across deltas.
  const hasLiveTail = !responseOnly && streamingTraces.length > 0
  const liveQuotes = useMemo(() => (
    hasLiveTail ? resolveLiveQuotes(durableEvents) : EMPTY_QUOTES
  ), [durableEvents, hasLiveTail])

  const { scrollRef, contentRef, atBottom, unread, hasBlocks, handleScroll, markManual, scrollToBottom, deactivateFollow, scrollToEvent, loadEarlier, loadingEarlier, manualLoad } = useChatScroll({
    relevantEvents, events, onLoadMore, hasOlder, scrollToBottomSignal, pinToLatestSignal, onFollowChange, scopeSeq, restoreScroll,
  })

  // Live activity for this pane: same "工作中" predicate as the sidebar, scoped
  // to the conversation's workers (all talk partners when nothing is selected).
  const paneWorking = useMemo(() => {
    if (!workingWorkers || workingWorkers.size === 0) return false
    if (talkWorkers.size > 0) {
      for (const id of talkWorkers) if (workingWorkers.has(id)) return true
      return false
    }
    for (const id of workingWorkers) {
      if (isTalkPartnerType(workerTypes[id])) return true
    }
    return false
  }, [workingWorkers, talkWorkers, workerTypes])

  // Live state for a mounted full-screen reader: the same working verdict as
  // the jump-to-bottom cue, the existing unread flag, and the relevant tail id
  // so a reader opened before a quick send/response can flag arrivals itself.
  const liveTailId = relevantEvents[relevantEvents.length - 1]?.id
  const fullscreenLive = useMemo(() => ({
    active: paneWorking,
    unread,
    tailId: liveTailId,
    returnToLatest: scrollToBottom,
  }), [paneWorking, unread, liveTailId, scrollToBottom])

  // A rebuilt timeline (switching the selected worker, changing the filter)
  // enters with an animation rather than snapping. The scroller is not
  // remounted, so its scroll position and the rows' own state survive.
  //
  // The animation is CSS, not a hard-coded fade: styles.css defines the
  // default, and a scheme's own CSS may replace it for the same class (the
  // Terminal scheme plays a CRT power-on). The class is removed and re-added
  // with a forced reflow so a second switch restarts it.
  // The first value is adopted quietly: the initial load has its own dots.
  // The animation goes on the wrapper, not on the scroller: the scroller also
  // carries the mount fade-in, and swapping its `animation` property for ours
  // (then back) restarts that fade -- a visible blink right after the entry.
  const scopeBoxRef = useRef<HTMLDivElement>(null)
  const lastScopeSeqRef = useRef(scopeSeq)
  useEffect(() => {
    if (scopeSeq === lastScopeSeqRef.current) return
    lastScopeSeqRef.current = scopeSeq
    const el = scopeBoxRef.current
    if (!el) return
    el.classList.remove('talk-scope-enter')
    void el.offsetWidth
    el.classList.add('talk-scope-enter')
    let timer = 0
    const done = () => {
      el.classList.remove('talk-scope-enter')
      el.removeEventListener('animationend', onEnd)
      window.clearTimeout(timer)
    }
    // A descendant's animation must not end the entry early.
    const onEnd = (e: AnimationEvent) => { if (e.target === el) done() }
    el.addEventListener('animationend', onEnd)
    // Fallback: no animation defined (or animations disabled).
    timer = window.setTimeout(done, 800)
    return done
  }, [scopeSeq, scrollRef])

  // Shared box metrics for tool-style blocks (also read by the row components).
  const tPad = '6px 12px'
  // Tool/process cards keep their designed size: the font-size setting is about
  // the conversation's reading text, not the UI around it.
  const tFontSize = fontSizes.base
  // Message bodies (a response, and a human's own input on either side) follow
  // the view's text size. Handed to the rows as a multiplier.
  const fontScale = viewSettings.fontScale || 1
  // Separator between title segments: a left border on each segment (instead
  // of a standalone "|"), so a wrapped line never ends with a dangling bar.
  // Memoized: this object is a ctx dependency, so a fresh literal every render
  // would give ctx a new identity each time and silently defeat every row's
  // memo. The response rows would then re-resolve their quote against the
  // volatile allEvents on every event — the quote flickering in late (a height
  // jump right after the reply settles) or away. Its only input is the (stable)
  // theme colours, so it is stable across renders.
  const itemSep: CSSProperties = useMemo(
    () => ({ borderLeft: '1px solid ' + colors.textDimmed, paddingLeft: 8 }),
    [colors],
  )

  // Shared context handed to every row component. Memoized so its reference is
  // stable across live events (the derived helper closures are useCallback'd),
  // which is what lets the memoized rows skip re-rendering when only the
  // volatile per-row data changed. The per-event volatile lookups (result/
  // decision/partial/allEvents) are deliberately NOT in ctx — they're resolved
  // per-row in TalkRows so each row re-renders only when its own data changes.
  const ctx = useMemo<RowCtx>(() => ({
    dark, colors, contentBg, contentInputBg, t, isMobile, collapseEvents, thinkingExpanded, columnMax,
    tPad, tFontSize, fontScale, centered, itemSep, humanId, displayName, mentionSpellings: mentionSpellingList, isReason, isPartner, isVisible, directionOf, addressee,
    onMention, onOpenDetail, onAddFilter, onFocusWorker, onTraceClick, onDecide, onCancelRequest, onShowEvent,
    scrollToEvent, deactivateFollow, onQuickSend, viewShown: visible,
  }), [
    dark, colors, contentBg, contentInputBg, t, isMobile, collapseEvents, thinkingExpanded, columnMax,
    tPad, tFontSize, fontScale, centered, itemSep, humanId, displayName, mentionSpellingList, isReason, isPartner, isVisible, directionOf, addressee,
    onMention, onOpenDetail, onAddFilter, onFocusWorker, onTraceClick, onDecide, onCancelRequest, onShowEvent,
    scrollToEvent, deactivateFollow, onQuickSend, visible,
  ])

  // Approval pill, rendered in the header right after the title (no shadow —
  // the header row is flat like the rest of the chrome). It opens a compact
  // approve/reject list in place; the full view is one more click away.
  const approvalPill = pendingApprovals.length > 0 && onOpenApprovals ? (
    <ApprovalPopover approvals={pendingApprovals} onDecide={onDecide} onOpenApproval={onOpenApproval} onOpenApprovals={onOpenApprovals} />
  ) : null

  // The gap left above a row the arrows land on. Back-to-top uses 0 instead
  // (scrollToEvent's gap argument): it must not reveal the block above.
  const GAP = 12
  // Jump the conversation to the nearest previous/next marked row: the
  // human's own messages (right-aligned inputs, for the plain arrows) or the
  // replies (data-response-row, for cmd+click). Rows are measured by their
  // content offset rather than re-derived from events, so a folded run or a
  // quote above the reply does not shift the target.
  const jumpToMarked = useCallback(async (selector: string, dir: -1 | 1) => {
    const sc = scrollRef.current
    if (!sc) return
    // Rebuilt on demand: paging (below) lands older rows asynchronously, so the
    // nearest previous/next is recomputed after each page.
    const targetFor = (): number | null => {
      const rows = Array.from(sc.querySelectorAll(selector)) as HTMLElement[]
      if (rows.length === 0) return null
      const scRect = sc.getBoundingClientRect()
      const items = rows
        .map(el => ({ top: el.getBoundingClientRect().top - scRect.top + sc.scrollTop }))
        .sort((a, b) => a.top - b.top)
      const cur = sc.scrollTop
      const EPS = 4
      // A row this close to the viewport top counts as "here": the jump lands
      // one gap above its top (see GAP), so an exact match never happens and a
      // strict test would keep re-targeting the row we just left.
      const AT_TOP = 16
      if (dir < 0) {
        // Messages whose top is at/above the viewport top (a prefix of the
        // sorted list). The nearest one above is the last of these.
        const above = items.filter(it => it.top <= cur + EPS)
        if (above.length === 0) {
          // Viewport sits above every message: go to the first.
          return items[0].top
        }
        const li = above.length - 1
        // If we are sitting ON that message (top ~= viewport top), step to the
        // one before it; if it is merely the nearest one ABOVE (we are scrolled
        // below it, possibly past the last message), jump straight to it.
        const onIt = cur - items[li].top <= AT_TOP
        const idx = onIt ? Math.max(0, li - 1) : li
        return items[idx].top
      }
      // The next message strictly below the viewport top; if we are sitting on
      // it (within the gap), step past it so "next" keeps moving.
      const ni = items.findIndex(it => it.top > cur + EPS)
      if (ni === -1) return null
      const onIt = items[ni].top - cur <= AT_TOP
      return items[onIt && ni+1 < items.length ? ni+1 : ni].top
    }
    let target = targetFor()
    if (dir < 0) {
      // The header arrows only see rows already rendered, so paging back used to
      // dead-end at the oldest loaded message. Pull earlier history in until
      // prev has an older one to land on (or the store is exhausted), then jump.
      for (let guard = 0; guard < 15; guard++) {
        if (target != null && target < sc.scrollTop - 4) break
        const loaded = await loadEarlier()
        if (!loaded) break
        // Wait for the paged rows to mount before re-reading the DOM.
        await new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))
        target = targetFor()
      }
    }
    if (target == null) return
    // Land a little above the row, the same breathing room scrollToEvent leaves
    // when it jumps to a quote: the message never starts flush with the header.
    sc.scrollTo({ top: Math.max(0, target - GAP), behavior: 'smooth' })
  }, [scrollRef, loadEarlier])

  const jumpToInput = useCallback((dir: -1 | 1) => {
    void jumpToMarked('[data-align="right"][data-evt-id]', dir)
  }, [jumpToMarked])

  // Cmd+click on the same arrows: walk the replies instead of the inputs.
  const jumpToResponse = useCallback((dir: -1 | 1) => {
    void jumpToMarked('[data-response-row]', dir)
  }, [jumpToMarked])

  // g's jump to the oldest end is the one pager move the prepend anchor would
  // undo: a history page landing above keeps the reader's row in place, which
  // from the top reads as being pulled back down by exactly one page. While a
  // jump is fresh, hold the top; a wheel or click hands control back at once.
  const holdTopRef = useRef(0)
  useEffect(() => {
    const sc = scrollRef.current
    if (!sc) return
    const onScroll = () => {
      if (Date.now() > holdTopRef.current) return
      if (sc.scrollTop > 0) sc.scrollTop = 0
    }
    const cancel = () => { holdTopRef.current = 0 }
    sc.addEventListener('scroll', onScroll)
    sc.addEventListener('wheel', cancel, { passive: true })
    sc.addEventListener('pointerdown', cancel)
    return () => {
      sc.removeEventListener('scroll', onScroll)
      sc.removeEventListener('wheel', cancel)
      sc.removeEventListener('pointerdown', cancel)
    }
  }, [scrollRef])

  // The conversation's pager keys, the WebUI half of the TUI's normal-mode set.
  // They only act while this pane is the active one, no dialog owns the
  // keyboard and the focus is not in a field (single letters like j/k would
  // otherwise eat typing):
  //
  //	pageup / pagedown, ctrl+u / ctrl+d   page up / down
  //	ctrl+y / ctrl+e, k / j               line up / down
  //	g / G                               oldest / newest
  //	p / n                               previous / next message of mine
  //
  // markManual tells the scroll owner this is a reader gesture, so a history
  // page landing mid-scroll does not pin the view back to the bottom.
  useEffect(() => {
    if (!active) return
    const onKey = (e: KeyboardEvent) => {
      if (focusOwner !== paneIndex) return
      if (e.defaultPrevented || e.isComposing || e.metaKey || e.altKey) return
      if (isEditableTarget(e.target)) return
      if (document.querySelector('[role="dialog"]')) return
      const sc = scrollRef.current
      if (!sc) return
      const key = e.key
      const lower = key.toLowerCase()
      const ctrl = e.ctrlKey && !e.metaKey
      const page = Math.max(120, sc.clientHeight - 64)
      const line = 48
      let handled = true
      if (key === 'PageDown' || (ctrl && lower === 'd')) {
        markManual(); sc.scrollBy({ top: page, behavior: 'smooth' })
      } else if (key === 'PageUp' || (ctrl && lower === 'u')) {
        markManual(); sc.scrollBy({ top: -page, behavior: 'smooth' })
      } else if (ctrl && lower === 'e') {
        markManual(); sc.scrollBy({ top: line, behavior: 'smooth' })
      } else if (ctrl && lower === 'y') {
        markManual(); sc.scrollBy({ top: -line, behavior: 'smooth' })
      } else if (!ctrl && !e.shiftKey && lower === 'j') {
        markManual(); sc.scrollBy({ top: line, behavior: 'smooth' })
      } else if (!ctrl && !e.shiftKey && lower === 'k') {
        markManual(); sc.scrollBy({ top: -line, behavior: 'smooth' })
      } else if (!ctrl && lower === 'g') {
        // Top / bottom of what is loaded. Paging history in here would fight
        // the jump: a prepend anchors the reader to their old content, so the
        // view drifts back down by the page it just added.
        markManual()
        if (key === 'G') {
          holdTopRef.current = 0
          scrollToBottom()
        } else {
          holdTopRef.current = Date.now() + 2500
          sc.scrollTop = 0
        }
      } else if (!ctrl && !e.shiftKey && lower === 'n') {
        jumpToInput(1)
      } else if (!ctrl && !e.shiftKey && lower === 'p') {
        jumpToInput(-1)
      } else {
        handled = false
      }
      if (handled) e.preventDefault()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [active, focusOwner, paneIndex, markManual, scrollRef, scrollToBottom, jumpToInput])

  // Overflow menu for the header actions when the pane is too narrow to show
  // them inline. `settingsFromMore` drives the view-settings popover when its
  // trigger lives inside that menu instead of the header itself.
  const [moreMenu, setMoreMenu] = useState<{ x: number; y: number } | null>(null)
  const [settingsFromMore, setSettingsFromMore] = useState(false)
  const [settingsAnchor, setSettingsAnchor] = useState<{ cx: number; top: number } | null>(null)
  const moreBtnRef = useRef<HTMLSpanElement>(null)

  const [blankMenu, setBlankMenu] = useState<{ x: number; y: number } | null>(null)
  // Hides only the conversation stream (messages), never the header or the
  // composer, so the wallpaper shows behind where the messages were. Works in
  // both single and split panes; click or Escape restores the stream.
  const [contentHidden, setContentHidden] = useState(false)
  useEffect(() => {
    if (!contentHidden) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setContentHidden(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [contentHidden])
  const hideContent = () => {
    setBlankMenu(null)
    setContentHidden(true)
  }
  const isBlankConversationTarget = (target: EventTarget | null): boolean => {
    const el = target instanceof Element ? target : null
    // Only truly empty space counts: messages, cards, controls, text and
    // selections keep their own click/double-click/context-menu behaviour.
    if (el?.closest?.('[data-block], [data-response-card], .md-content, button, a, input, textarea, select, [role="button"], .btn-hover, span, p, strong, em, code, pre, table, img, svg, li, h1, h2, h3, h4, blockquote')) return false
    if (window.getSelection()?.toString().trim()) return false
    return true
  }

  // Header: always visible, not in scroll area — shown even when empty. On
  // mobile the app-level top bar (hamburger + view label) already heads the
  // page, so this in-view header is skipped to avoid a double header.
  // Hollow chevrons (two thin angled bars), not filled triangles: lighter and
  // flatter, so the two nav buttons recede next to the view-settings control.
  // Borderless chrome for the show-sidebar control (its icon is the whole
  // affordance).
  const navBtn: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    padding: '4px 10px', borderRadius: 4,
  }
  // Prev/next input jumps: the same hover-only text button as the view settings
  // control beside them (and the sidebar's own text buttons) — one height, one
  // horizontal inset, no surface until hovered.
  const arrowBtn: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    height: 24, padding: '0 8px', borderRadius: 4, color: colors.textMuted,
  }
  // A drawn chevron, matching the sidebar's row marks, instead of a filled
  // triangle. Sized against the split controls beside it: a slightly wider,
  // heavier stroke keeps the two nav buttons from reading smaller than the
  // outlined split glyph.
  const arrow = (up: boolean) => (
    <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
      <path
        d={up ? 'M2.5 9.25 7 4.75l4.5 4.5' : 'M2.5 4.75 7 9.25l4.5-4.5'}
        stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"
      />
    </svg>
  )
  const detailWorkerId = talkWorkers.size === 1 ? [...talkWorkers][0] : ''
  const canViewDetail = !!onOpenDetail && !!detailWorkerId

  const header = !isMobile ? (
    <ViewHeader
      // Which workers this conversation is about, not a generic "Talk": in a
      // split, the two headers are then telling the panes apart.
      title={(
        <PaneViewTitle
          current="talk"
          viewSwitch={viewSwitch}
          accent={split && active && focusOwner === paneIndex}
          onOpenDetail={canViewDetail ? () => onOpenDetail?.(detailWorkerId) : undefined}
        >
          {awaitingWorker ? (
            <span style={{ color: split && active && focusOwner === paneIndex ? colors.sidebarAccent : undefined }}>
              {t('emptyPane.talk')}
            </span>
          ) : (
            <TalkTitle ids={[...talkWorkers]} labels={workerLabels} accent={split && active && focusOwner === paneIndex} />
          )}
        </PaneViewTitle>
      )}
      after={<>{paneNav}{approvalPill}</>}
      // Loading older history lives in the header's middle (overlaid, no
      // height change): a folded run can load with no free space at the top of
      // the list, so a top-of-list indicator would sit under the header or
      // scroll out of view.
      center={loadingEarlier ? <LoadingDots label={t('talk.loadEarlier.loading')} /> : undefined}
      hideSidebarReveal={hideSidebarReveal}
      // Centered layout shares one centered column with the messages. In the
      // default (non-centered) layout the messages fill the pane between the
      // 24px gutters, so the header spans that full width too: title on the
      // left edge, view settings on the right edge.
      contentWidth={centered ? columnMax : undefined}
      right={(rowWidth) => {
        // Below this the full row would squeeze the title and collide with the
        // pane controls; fold the right-side actions into the ... menu.
        const showAll = rowWidth >= 640
        return (
          <div style={{ display: 'inline-flex', alignItems: 'center', gap: 4, minWidth: 0 }}>
            {showAll && (
              <>
                {/* Plain click walks the human's messages; cmd+click walks the
                    replies (the tooltips say so). */}
                <span
                  className="btn-hover"
                  onClick={(e) => { if (isModifierKeyDown(e)) jumpToResponse(-1); else jumpToInput(-1) }}
                  title={t('talk.nav.prev') + ' · ' + t('talk.nav.cmdHint')}
                  style={arrowBtn}
                >
                  {arrow(true)}
                </span>
                <span
                  className="btn-hover"
                  onClick={(e) => { if (isModifierKeyDown(e)) jumpToResponse(1); else jumpToInput(1) }}
                  title={t('talk.nav.next') + ' · ' + t('talk.nav.cmdHint')}
                  style={arrowBtn}
                >
                  {arrow(false)}
                </span>
                {onToggleSplit && (
                  // Two panes to open the split; once it is open the same button is
                  // the way out, so it turns into a close mark.
                  <span
                    className="btn-hover"
                    data-context-menu-trigger=""
                    onClick={() => {
                      setSplitMenu(null)
                      setSplitPickingWorkspace(false)
                      onToggleSplit?.()
                    }}
                    onContextMenu={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                      if (split || !onSplitWithView) return
                      const r = e.currentTarget.getBoundingClientRect()
                      setSplitPickingWorkspace(false)
                      setSplitMenu(prev => (prev ? null : { x: r.left + r.width / 2, y: r.bottom }))
                    }}
                    title={split ? t('talk.unsplit') : t('talk.split')}
                    // The close mark sits beside the jump arrows, so it takes a
                    // smaller glyph: an X reads heavier than a chevron at the same
                    // size. The padding keeps the button's hover band the same 30px
                    // as the arrows despite the smaller icon.
                    style={split ? { ...arrowBtn, padding: '0 10px' } : arrowBtn}
                  >
                    {split ? (
                      <svg width="10" height="10" viewBox="0 0 10 10" fill="none" aria-hidden="true">
                        <path d="M1.5 1.5l7 7M8.5 1.5l-7 7" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                      </svg>
                    ) : (
                      <svg width="14" height="12" viewBox="0 0 14 12" fill="none" aria-hidden="true">
                        <rect x="0.65" y="0.65" width="12.7" height="10.7" rx="1.4" stroke="currentColor" strokeWidth="1.3" />
                        <line x1="7" y1="0.65" x2="7" y2="11.35" stroke="currentColor" strokeWidth="1.3" />
                      </svg>
                    )}
                  </span>
                )}
              </>
            )}
            <ViewSettingsControl
              settings={viewSettings}
              onToggle={onToggleViewSetting}
              onFontScale={onFontScale}
              onWidth={onTalkWidth}
              flushRight={showAll}
              hideTrigger={!showAll}
              externalOpen={!showAll ? settingsFromMore : undefined}
              externalAnchor={!showAll ? settingsAnchor : undefined}
              onExternalOpenChange={(open) => {
                setSettingsFromMore(open)
                if (!open) setSettingsAnchor(null)
              }}
            />
            {!showAll && (
              <span
                ref={moreBtnRef}
                role="button"
                aria-label={t('talk.header.more')}
                title={t('talk.header.more')}
                aria-haspopup="menu"
                aria-expanded={!!moreMenu}
                data-talk-more=""
                className={'btn-hover' + (moreMenu ? ' is-active' : '')}
                onClick={(e) => {
                  setSplitMenu(null)
                  setSplitPickingWorkspace(false)
                  if (moreMenu) { setMoreMenu(null); return }
                  const r = e.currentTarget.getBoundingClientRect()
                  setMoreMenu({ x: r.right, y: r.bottom })
                }}
                style={{ ...arrowBtn, padding: '0 8px', gap: 2 }}
              >
                <span aria-hidden="true" style={{ display: 'inline-flex', alignItems: 'center', gap: 2 }}>
                  {[0, 1, 2].map((i) => (
                    <span key={i} style={{ width: 2.5, height: 2.5, borderRadius: '50%', background: 'currentColor' }} />
                  ))}
                </span>
              </span>
            )}
          </div>
        )
      }}
    />
  ) : null

  const headerMoreItems = [
    { key: 'prev', label: t('talk.nav.prev'), onSelect: () => { void jumpToInput(-1) } },
    { key: 'next', label: t('talk.nav.next'), onSelect: () => { void jumpToInput(1) } },
    ...(onToggleSplit
      ? [{
          key: 'split',
          label: split ? t('talk.unsplit') : t('talk.split'),
          onSelect: () => {
            setSplitMenu(null)
            setSplitPickingWorkspace(false)
            onToggleSplit()
          },
        }]
      : []),
    {
      key: 'settings',
      label: t('talk.viewSettings'),
      onSelect: () => {
        const r = moreBtnRef.current?.getBoundingClientRect()
        if (!r) return
        setSettingsAnchor({ cx: r.left + r.width / 2, top: r.bottom + 6 })
        setSettingsFromMore(true)
      },
    },
  ]

  // The conversation's name for the empty state ("watching X"). Computed here
  // because the list can be non-empty and still render nothing visible.
  const emptyLabel = talkWorkers.size > 0
    ? [...talkWorkers].join(', ')
    : t('talk.allWorkers')
  // Nothing to show: no visible block in the timeline and no live stream to
  // stand in for one. This replaces the old "relevantEvents is empty" test,
  // which let a timeline of kept-but-invisible events render a blank list with
  // a stray "load earlier" control over it.
  const showEmpty = !hasBlocks && streamingTraces.length === 0

  return (
    <ViewShownContext.Provider value={visible}>
    <>
      {header}
      {awaitingWorker ? (
        <div
          data-talk-awaiting-worker=""
          style={{
            flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column',
            alignItems: 'center', justifyContent: 'center', gap: 10, padding: 24, textAlign: 'center',
          }}
        >
          <div style={{ fontSize: fontSizes.lg, fontWeight: 600, color: colors.text }}>
            {t('talk.awaiting.title')}
          </div>
          <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, maxWidth: 360, lineHeight: 1.6 }}>
            {t('talk.awaiting.hint')}
          </div>
        </div>
      ) : (
      <>
      {/* Relative wrapper hosts the floating scroll-to-bottom button just
          above the input box (the input is the next sibling in App's column). */}
      <div ref={scopeBoxRef} style={{ flex: 1, position: 'relative', display: 'flex', minHeight: 0, minWidth: 0 }}>
        {/* Phone gutters shrink to 12px (desktop keeps 24px) so the full-width
            bubbles really span the screen instead of losing width twice. */}
        {/* The list alone fades in when the view remounts on a conversation
            switch: the header and the composer sit outside this scroller and
            must stay rock-steady while the messages change. */}
        <div
          ref={scrollRef}
          className={TALK_SCROLL_CLASS + ' fade-in'}
          data-font-zoom=""
          onScroll={handleScroll}
          onWheel={(e) => {
            markManual()
            // A folded timeline can be one row tall; there is no scrollbar to
            // reach the prefetch zone, so an upward wheel at the top pages it.
            // Stop once the store is exhausted (and while a page is in flight):
            // otherwise every wheel tick re-entered the loader, flickering the
            // control and jittering the anchor for a page that cannot arrive.
            if (e.deltaY < 0 && e.currentTarget.scrollTop <= 1 && hasOlder && !loadingEarlier) loadEarlier()
          }}
          onPointerDown={markManual}
          onTouchStart={markManual}
          onClick={(e) => {
            // Any click outside a block closes the open ones: tool cards are a
            // single-open accordion, approvals their own set. A "block" is
            // anything that owns its clicks — cards, and a folded run's chip
            // (data-block) — so folding a run never wipes the card the reader
            // had open. Everything else is background: to the right of a
            // bubble, between rows, the padding.
            if (expandedContent.size === 0 && openToolId === null) return
            const el = e.target as Element
            if (el?.closest?.('[data-block]')) return
            setExpandedContent(new Set())
            setOpenToolId(null)
          }}
          onDoubleClick={(e) => {
            if (!isBlankConversationTarget(e.target)) return
            e.preventDefault()
            hideContent()
          }}
          onContextMenu={(e) => {
            if (!isBlankConversationTarget(e.target)) return
            e.preventDefault()
            e.stopPropagation()
            setBlankMenu({ x: e.clientX, y: e.clientY })
          }}
          aria-hidden={contentHidden || undefined}
          style={{
            flex: 1, minWidth: 0, overflowY: 'auto', overflowX: 'hidden',
            padding: isMobile ? '0 12px 60px' : '0 24px 32px', overflowAnchor: 'none',
            visibility: contentHidden ? 'hidden' : 'visible',
            pointerEvents: contentHidden ? 'none' : undefined,
          }}
        >
          {/* A little top inset so the first message and the very top of the
              conversation aren't jammed against the header rule. A spacer
              element, NOT scroller padding: padding on the scroll container
              offsets the sticky run chip's top edge from the header rule (a
              gap when it sticks), while a spacer just scrolls away above it.
              On mobile there is no in-view header to carry the older-history
              dots, so the fixed-height inset doubles as their slot. */}
          <div ref={contentRef}>
          <div style={{ height: isMobile ? 10 : 12, flexShrink: 0 }} />
          {manualLoad && hasBlocks && hasOlder && onLoadMore && (
            // Automatic short-list backfill stopped at its cap. A folded
            // timeline can still fit in one chip, so the explicit control is
            // the only way to ask for another page; it sits at the very top.
            // Its loading state keeps the label's box height (the animation
            // plays in the header) so the list never changes height.
            <div style={{ display: 'flex', justifyContent: 'center', padding: '2px 0 8px' }}>
              <span
                onClick={loadingEarlier ? undefined : loadEarlier}
                className="btn-hover"
                style={{
                  cursor: loadingEarlier ? 'default' : 'pointer', userSelect: 'none',
                  color: colors.textDimmed, fontSize: fontSizes.xs, lineHeight: '18px',
                  height: 24, boxSizing: 'border-box', minWidth: 72,
                  display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                  padding: '0 10px', borderRadius: 4, border: '1px solid ' + colors.borderLight,
                }}
              >
                {/* The in-flight state is shown by the header's dots, so the
                    pill keeps its label (and its height) instead of swapping
                    in a loading text. */}
                {t('talk.loadEarlier')}
              </span>
            </div>
          )}
          <FullscreenLiveContext.Provider value={fullscreenLive}>
          <FontScaleProvider scale={fontScale}>
            <TalkRows
              relevantEvents={relevantEvents}
              resolvedQuotes={resolvedQuotes}
              liveQuotes={liveQuotes}
              responseOnly={responseOnly}
              talkWorkers={talkWorkers}
              resultByRequestId={resultByRequestId}
              decisionByRequestId={decisionByRequestId}
              toolPartials={toolPartials}
              turnUsageExtra={turnUsageExtra}
              quoteExtra={quoteExtra}
              mayHaveOlder={hasOlder}
              streamingTraces={streamingTraces}
              revealNewProcess={atBottom && visible}
              expandedContent={expandedContent}
              toggleExpanded={toggleExpanded}
              openToolId={openToolId}
              toggleTool={toggleTool}
              ctx={ctx}
            />
          </FontScaleProvider>
          </FullscreenLiveContext.Provider>
          </div>
        </div>
        {/* Empty state, drawn over the scroller rather than replacing it: the
            list keeps its ref and scroll bookkeeping while there is nothing in
            it, so the moment the first row lands the overlay simply goes away.
            This is what keeps the "no messages yet" line from flashing on a
            conversation switch. */}
        {showEmpty && !contentHidden && (
          <div style={{ position: 'absolute', inset: 0, display: 'flex', alignItems: 'center', justifyContent: 'center', padding: '0 24px', textAlign: 'center', color: colors.textDimmed, pointerEvents: 'none' }}>
            {loading
              ? <LoadingDots label={t('app.loading')} style={{ transform: 'scale(1.25)' }} />
              : <p style={{ fontSize: fontSizes.md }}>{t('talk.empty', { label: emptyLabel })}</p>}
          </div>
        )}
        {/* Mobile has no in-pane header for the loading dots, and while a
            near-top page is loading the very top of the list can already be
            just above the viewport. A non-layout overlay pill keeps the
            progress visible without shifting the list. */}
        {isMobile && loadingEarlier && !contentHidden && (
          <div style={{ position: 'absolute', top: 8, left: 0, right: 0, display: 'flex', justifyContent: 'center', pointerEvents: 'none', zIndex: 4 }}>
            <div style={{ display: 'inline-flex', alignItems: 'center', padding: '4px 10px', borderRadius: 4, background: colors.bgLight, border: '1px solid ' + colors.border }}>
              <LoadingDots label={t('talk.loadEarlier.loading')} />
            </div>
          </div>
        )}
        {/* Floating jump-to-bottom: shown while the conversation isn't pinned
            to the bottom. Clicking re-pins so live updates follow again. */}
        {/* Following at the bottom means neither cue applies: the button is
            hidden, and even if this list is reused for another pane the
            breathing glow and unread dot stay gated on being scrolled away. */}
        {!atBottom && !contentHidden && (() => {
          const baseTitle = unread ? t('app.scrollToBottom.unread') : paneWorking ? t('app.scrollToBottom.active') : t('app.scrollToBottom')
          return (
            <ScrollToBottomButton
              onClick={scrollToBottom}
              onSplitOpen={onOpenInSplit}
              splitOpenLabel={t('app.scrollToBottom.split')}
              title={onOpenInSplit ? baseTitle + ' · ' + t('app.scrollToBottom.splitHint') : baseTitle}
              colors={colors}
              active={paneWorking}
              unread={unread}
            />
          )
        })()}
        {contentHidden && (
          <div
            data-conversation-peek=""
            role="button"
            aria-label={t('talk.peek.restore')}
            title={t('talk.peek.restore')}
            onClick={() => setContentHidden(false)}
            onDoubleClick={(e) => { e.preventDefault(); e.stopPropagation(); setContentHidden(false) }}
            style={{ position: 'absolute', inset: 0, zIndex: 10, cursor: 'default' }}
          />
        )}
      </div>
      {blankMenu && (
        <PopupMenu
          x={blankMenu.x}
          y={blankMenu.y}
          align="left"
          radius={0}
          zIndex={810}
          items={[{ label: t('talk.blankMenu.hide'), onSelect: hideContent }]}
          onClose={() => setBlankMenu(null)}
        />
      )}
      {moreMenu && (
        <PopupMenu
          x={moreMenu.x}
          y={moreMenu.y}
          align="right"
          items={headerMoreItems}
          onClose={() => setMoreMenu(null)}
        />
      )}
      {splitMenu && onSplitWithView && (
        <PopupMenu
          x={splitMenu.x}
          y={splitMenu.y}
          heading={splitPickingWorkspace ? t('emptyPane.detailPick') : t('talk.split.viewTitle')}
          items={splitPickingWorkspace
            ? (() => {
                const spaces = workers
                  .filter(w => w.type === 'workspace')
                  .slice()
                  .sort((a, b) => (a.label || a.id).localeCompare(b.label || b.id))
                return spaces.length === 0
                  ? [{ label: t('emptyPane.noWorkers'), disabled: true }]
                  : spaces.map(w => ({
                      label: w.label || w.id,
                      value: w.label ? w.id : undefined,
                      title: w.id,
                      onSelect: () => onSplitWithView('detail', w.id),
                    }))
              })()
            : [
                { label: t('emptyPane.detail'), keepOpen: true, onSelect: () => setSplitPickingWorkspace(true) },
                { label: t('emptyPane.filesShort'), onSelect: () => onSplitWithView('files') },
                { label: t('emptyPane.talk'), onSelect: () => onSplitWithView('talk') },
              ]}
          onClose={() => { setSplitMenu(null); setSplitPickingWorkspace(false) }}
        />
      )}
      </>
      )}
    </>
    </ViewShownContext.Provider>
  )
}

// The conversation view is memoized so App-level composer/draft updates (each
// keystroke changes App state) do not enter the timeline render at all. All
// callbacks and pane-scoped objects passed by App are stable across those
// renders; changing conversation state (events, selection, view settings,
// split, focus) still flows through normal prop changes.
export default memo(TalkView)
