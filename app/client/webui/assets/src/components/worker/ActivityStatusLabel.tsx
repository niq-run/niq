import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, type Palette } from '../../theme'
import { useI18n } from '../../i18n'
import { fetchEventsByRequest } from '../../services/api'
import type { EventPayload, ScheduledTimer, TrackedTool, WorkerActivity } from '../../types'
import { formatDateTime, formatTime, getTypeColor, summaryText, toolContent } from '../talk/talk-utils'
import { useAnimatedWidth } from './useAnimatedWidth'

interface ActivityStatusLabelProps {
  workerId: string
  // Sidebar display name / type for the detail header.
  workerName?: string
  workerType?: string
  // Full status string shown on the pill (joined when several facts apply).
  label: string
  // Reason activity facts; absent for workers that only have scheduled timers.
  activity?: WorkerActivity
  // Future timer tasks scheduled by this worker on the timer worker.
  timers?: ScheduledTimer[]
  tools?: TrackedTool[]
  onOpenEvent?: (evt: EventPayload) => void
}

interface Rect {
  left: number
  right: number
  top: number
  bottom: number
}

interface PreviewState {
  callID: string
  tool: TrackedTool
  anchor: Rect
  loading: boolean
  event?: EventPayload
  eventCount?: number
  error?: string
}

interface ToolEventState {
  loading: boolean
  event?: EventPayload
  error?: string
}

// The popover sizes to its content (up to a viewport-safe cap): short facts
// stay compact, long tool names / descriptions get room instead of being
// squeezed into a fixed column. On a wide layout it opens just outside the
// sidebar's right edge, aligned to the row, so it never covers neighbouring
// worker rows; only when there is not enough room to the right does it fall
// back to the centred-above/below placement. `center` is the row's centre for
// that fallback once the measured width is known; `fixedLeft` is the
// right-side anchor.
const PANEL_MAX_WIDTH = 460
const PANEL_MARGIN = 8
const PANEL_RIGHT_MIN = 220
// Keep the panel mounted while its fade/slide-out runs; matches the CSS
// transition duration below (see .activity-status-popover).
const POPOVER_EXIT_MS = 210

interface PanelPos {
  center?: number
  fixedLeft?: number
  maxWidth: number
  top?: number
  bottom?: number
  maxHeight: number
  shiftX: number
  shiftY: number
}

// FadeSwap cross-fades live-updated popover content: when switchKey changes
// the old snapshot fades out, then the newest children fade in. Updates within
// the same key (e.g. a tool's event details arriving) render in place, so the
// same list does not blink on every poll.
function FadeSwap({ switchKey, ms = 130, style, children }: {
  switchKey: string
  ms?: number
  style?: React.CSSProperties
  children: ReactNode
}) {
  const [shownKey, setShownKey] = useState(switchKey)
  const [visible, setVisible] = useState(true)
  const currentRef = useRef<ReactNode>(children)
  const committedRef = useRef<ReactNode>(children)
  currentRef.current = children

  useEffect(() => {
    if (shownKey === switchKey) {
      setVisible(true)
      return
    }
    setVisible(false)
    const timer = window.setTimeout(() => {
      committedRef.current = currentRef.current
      setShownKey(switchKey)
      setVisible(true)
    }, ms)
    return () => window.clearTimeout(timer)
  }, [switchKey, shownKey, ms])

  useEffect(() => {
    if (shownKey === switchKey) committedRef.current = children
  }, [children, shownKey, switchKey])

  return (
    <div
      data-fade-swap=""
      style={{
        ...style,
        opacity: visible ? 1 : 0,
        transition: `opacity ${ms}ms ease`,
        pointerEvents: visible ? undefined : 'none',
      }}
    >
      {shownKey === switchKey ? children : committedRef.current}
    </div>
  )
}

function isReplyType(type: string): boolean {
  return type === 'request.completed' || type === 'request.failed' || type === 'request.rejected'
}

// The invocation event is the primary row for a tracked async call. Prefer the
// event type + target recorded by the tracker; fall back to the requesting
// worker's non-reply event, then anything persisted for the call id.
function pickPrimaryEvent(events: EventPayload[], tool: TrackedTool, workerId: string): EventPayload | undefined {
  if (!events.length) return undefined
  const nonReply = events.filter(e => !isReplyType(e.type))
  return (
    nonReply.find(e => !!tool.event && e.type === tool.event && (!tool.target_id || e.target_worker_id === tool.target_id)) ??
    nonReply.find(e => !!tool.event && e.type === tool.event) ??
    nonReply.find(e => e.worker_id === workerId) ??
    nonReply[0] ??
    events[0]
  )
}

function briefEventText(evt: EventPayload): string {
  const raw = (toolContent(evt, false) || summaryText(evt) || '').trim()
  if (raw.length <= 320) return raw
  return raw.slice(0, 320).trimEnd() + '…'
}

// One-line payload opening for a tracked tool row: enough to recognise what
// was sent without turning the row into a full JSON dump. Hovering the row
// opens the fuller event preview card, and clicking opens the detail drawer.
function inlineEventPayload(evt: EventPayload): string {
  const raw = (toolContent(evt, false) || summaryText(evt) || '').trim()
  if (!raw) return ''
  const oneLine = raw.replace(/\s+/g, ' ')
  if (oneLine.length <= 160) return oneLine
  return oneLine.slice(0, 160).trimEnd() + '…'
}

// EventPreviewCard is the lightweight hover card for one async task item: it
// shows the matched invocation event's type, endpoints, time and a short
// content preview. The full payload lives in the event detail drawer.
function EventPreviewCard({ preview }: { preview: PreviewState }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const margin = 8
    const gap = 8
    const rect = el.getBoundingClientRect()
    const a = preview.anchor
    let left = a.right + gap
    if (left + rect.width > window.innerWidth - margin) left = a.left - rect.width - gap
    left = Math.max(margin, Math.min(left, window.innerWidth - rect.width - margin))
    const top = Math.max(margin, Math.min(a.top - 4, window.innerHeight - rect.height - margin))
    setPos({ left, top })
  }, [preview])

  const evt = preview.event
  const typeName = evt?.type || preview.tool.event || (preview.tool.name && preview.tool.name !== 'request' ? preview.tool.name : '')
  const typeColor = getTypeColor(typeName || '', colors)
  const tag: React.CSSProperties = {
    display: 'inline-block', flexShrink: 0, padding: '0 6px', borderRadius: 4,
    fontSize: fontSizes.xs, lineHeight: '16px', color: typeColor,
    background: typeColor + '1f', border: '1px solid ' + typeColor + '55', whiteSpace: 'nowrap',
  }

  return (
    <div
      ref={ref}
      className="fade-in"
      data-popover="async-task-preview"
      style={{
        position: 'fixed',
        left: pos?.left ?? preview.anchor.right + 8,
        top: pos?.top ?? preview.anchor.top,
        width: 320,
        maxWidth: 'calc(100vw - 16px)',
        zIndex: 340,
        pointerEvents: 'none',
        visibility: pos ? 'visible' : 'hidden',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: 6,
        boxShadow: 'var(--niq-popup-shadow)',
        padding: '8px 10px',
        fontSize: fontSizes.sm,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0 }}>
        {typeName && <span style={tag}>{typeName}</span>}
        {evt && (
          <span style={{ color: colors.textDim, fontSize: fontSizes.xs, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {evt.worker_id}{evt.target_worker_id ? ' → ' + evt.target_worker_id : ''}
          </span>
        )}
      </div>
      <FadeSwap switchKey={preview.loading ? 'loading' : preview.error ? 'error' : evt ? `event:${evt.id || `${evt.type}:${evt.timestamp}`}` : 'empty'} ms={110}>
        {preview.loading ? (
          <div style={{ marginTop: 6, color: colors.textDim }}>{t('worker.async.loading')}</div>
        ) : preview.error ? (
          <div style={{ marginTop: 6, color: colors.toolFailed }}>{t('worker.async.error')}</div>
        ) : !evt ? (
          <div style={{ marginTop: 6, color: colors.textDim }}>{t('worker.async.empty')}</div>
        ) : (
          <>
            <div style={{ marginTop: 6, color: colors.textDimmed, fontSize: fontSizes.xs }}>
              {formatDateTime(evt.timestamp)}
            </div>
            {briefEventText(evt) && (
              <div style={{ marginTop: 6, color: colors.text, whiteSpace: 'pre-wrap', wordBreak: 'break-word', maxHeight: 110, overflow: 'hidden' }}>
                {briefEventText(evt)}
              </div>
            )}
          </>
        )}
      </FadeSwap>
    </div>
  )
}

// ActivityTag is the highlighted activity pill (working / compacting /
// rate-limit retry / background tasks). It measures its own label so text
// changes ease between widths, and can collapse to zero when the last activity
// clears while leaving the neutral timer tag in place.
function ActivityTag({ label, colors, open }: { label: string; colors: Palette; open: boolean }) {
  const { ref: contentRef, width } = useAnimatedWidth<HTMLSpanElement>()
  return (
    <span
      className="worker-activity-label"
      data-worker-activity-label=""
      style={{
        background: colors.sidebarAccent,
        color: colors.onAccent,
        borderRadius: 4,
        fontWeight: 500,
        width: open ? width : 0,
        overflow: 'hidden',
        flexShrink: 0,
      }}
    >
      <span
        ref={contentRef}
        style={{
          display: 'inline-flex', alignItems: 'center', flexShrink: 0,
          height: '100%', padding: '0 6px', whiteSpace: 'nowrap',
        }}
      >
        {label}
      </span>
    </span>
  )
}

// ActivityStatusLabel is the sidebar's activity pill for any active status
// (working, compacting, rate-limit retry, background async tasks, ...).
// Hovering/focusing it opens a detailed popover: the active activity facts and
// the still-relevant tracked tools (pending waits + parked async tasks).
// Hovering a tool item fetches that call's persisted events by call id and
// shows a brief preview; clicking opens the event detail drawer.
export default function ActivityStatusLabel({ workerId, workerName, workerType, label, activity, timers = [], tools = [], onOpenEvent }: ActivityStatusLabelProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  // Keep the activity pill mounted through its width collapse when the last
  // activity fact clears, so "工作中 + 定时" -> "定时" eases instead of the
  // highlighted tag vanishing in one frame.
  const [activityText, setActivityText] = useState(label)
  const [activityOpen, setActivityOpen] = useState(!!label)
  useEffect(() => {
    if (label) {
      setActivityText(label)
      setActivityOpen(true)
      return
    }
    if (!activityText) return
    setActivityOpen(false)
    const timer = window.setTimeout(() => setActivityText(''), 190)
    return () => window.clearTimeout(timer)
  }, [label, activityText])
  // present keeps the portal mounted through the exit transition; shown
  // drives the open state after the panel has been measured and centred, so
  // it first paints at opacity 0 / offset and then eases into place.
  const [present, setPresent] = useState(false)
  const [shown, setShown] = useState(false)
  const [pos, setPos] = useState<PanelPos | null>(null)
  const [left, setLeft] = useState<number | null>(null)
  const [preview, setPreview] = useState<PreviewState | null>(null)
  const [toolEvents, setToolEvents] = useState<Record<string, ToolEventState>>({})
  // Only outstanding work is worth listing in the detail popover: awaited
  // pending calls and background async tasks. Other parked causes are
  // preempted waits kept only for late-result matching.
  const visibleTools = tools.filter(tool => tool.status === 'pending' || tool.park_cause === 'async')
  const visibleToolKey = visibleTools.map(tool => `${tool.call_id}:${tool.event ?? ''}:${tool.name}`).join('|')
  const now = Date.now()
  const futureTimers = timers
    .filter(timer => {
      const at = Date.parse(timer.fire_at)
      return Number.isFinite(at) && at > now
    })
    .sort((a, b) => Date.parse(a.fire_at) - Date.parse(b.fire_at))
  const triggerRef = useRef<HTMLSpanElement>(null)
  const rowRef = useRef<HTMLElement | null>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const closeTimer = useRef<number | null>(null)
  const exitTimer = useRef<number | null>(null)
  const cacheRef = useRef(new Map<string, EventPayload[]>())
  const pendingRef = useRef(new Map<string, Promise<EventPayload[]>>())

  const cancelClose = useCallback(() => {
    if (closeTimer.current != null) {
      window.clearTimeout(closeTimer.current)
      closeTimer.current = null
    }
  }, [])

  const scheduleClose = useCallback(() => {
    cancelClose()
    closeTimer.current = window.setTimeout(() => {
      closeTimer.current = null
      setOpen(false)
      setPreview(null)
    }, 180)
  }, [cancelClose])

  useEffect(() => () => {
    cancelClose()
    if (exitTimer.current != null) window.clearTimeout(exitTimer.current)
  }, [cancelClose])

  // Trigger on the whole worker row rather than the small status pill: moving
  // the pointer anywhere over the row opens the overview, and the panel sits
  // outside the sidebar so it never blocks neighbouring rows.
  useEffect(() => {
    const row = triggerRef.current?.closest('[data-row-key]') as HTMLElement | null
    rowRef.current = row
    if (!row) return
    const enter = () => { cancelClose(); setOpen(true) }
    const leave = () => scheduleClose()
    row.addEventListener('mouseenter', enter)
    row.addEventListener('mouseleave', leave)
    return () => {
      row.removeEventListener('mouseenter', enter)
      row.removeEventListener('mouseleave', leave)
      if (rowRef.current === row) rowRef.current = null
    }
  }, [cancelClose, scheduleClose, workerId])

  const loadEvents = useCallback((callID: string): Promise<EventPayload[]> => {
    const cached = cacheRef.current.get(callID)
    if (cached) return Promise.resolve(cached)
    const pending = pendingRef.current.get(callID)
    if (pending) return pending
    const req = fetchEventsByRequest(callID).then(
      events => {
        cacheRef.current.set(callID, events)
        pendingRef.current.delete(callID)
        return events
      },
      err => {
        pendingRef.current.delete(callID)
        throw err
      },
    )
    pendingRef.current.set(callID, req)
    return req
  }, [])

  // Load the invocation event for every listed tool as soon as the popover
  // opens, so each row can show the real event type and a payload opening
  // instead of the generic "request" tool name. The same cache feeds the
  // hover preview card, so hovering is instant after this.
  useEffect(() => {
    if (!open || !present) return
    let cancelled = false
    for (const tool of visibleTools) {
      const callID = tool.call_id
      if (!callID) continue
      const cached = cacheRef.current.get(callID)
      if (cached) {
        const event = pickPrimaryEvent(cached, tool, workerId)
        setToolEvents(cur => {
          const prev = cur[callID]
          if (prev && !prev.loading && !prev.error && prev.event === event) return cur
          return { ...cur, [callID]: { loading: false, event } }
        })
        continue
      }
      setToolEvents(cur => (cur[callID]?.loading ? cur : { ...cur, [callID]: { loading: true } }))
      void loadEvents(callID).then(
        events => {
          if (cancelled) return
          setToolEvents(cur => ({
            ...cur,
            [callID]: { loading: false, event: pickPrimaryEvent(events, tool, workerId) },
          }))
        },
        err => {
          if (cancelled) return
          setToolEvents(cur => ({
            ...cur,
            [callID]: { loading: false, error: err instanceof Error ? err.message : String(err) },
          }))
        },
      )
    }
    return () => { cancelled = true }
    // visibleToolKey captures the listed calls; visibleTools itself is recreated each render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, present, visibleToolKey, workerId, loadEvents])

  const place = useCallback(() => {
    const el = triggerRef.current
    if (!el) return
    // Anchor to the whole sidebar item row (not the small status pill). Prefer
    // opening to the right of the sidebar so the panel stays clear of the
    // worker rows above and below; narrow/mobile layouts fall back to the
    // original centred placement below or above the row.
    const row = el.closest('[data-row-key]') as HTMLElement | null
    const r = (row ?? el).getBoundingClientRect()
    const sidebar = el.closest('[data-sidebar-root]') as HTMLElement | null
    const anchorRight = Math.max(r.right, sidebar?.getBoundingClientRect().right ?? r.right)
    const gap = 8
    const availRight = window.innerWidth - (anchorRight + gap) - PANEL_MARGIN
    if (availRight >= PANEL_RIGHT_MIN) {
      const spaceBelow = window.innerHeight - r.top - PANEL_MARGIN
      const spaceAbove = r.bottom - PANEL_MARGIN
      const below = spaceBelow >= 160 || spaceBelow >= spaceAbove
      // Align the panel's top border with the row's top edge, not a few
      // pixels above it.
      const top = below ? Math.max(PANEL_MARGIN, r.top) : undefined
      const bottom = below ? undefined : Math.max(PANEL_MARGIN, window.innerHeight - r.bottom + 4)
      const left = anchorRight + gap
      setPos({
        fixedLeft: left,
        maxWidth: Math.min(PANEL_MAX_WIDTH, availRight),
        top, bottom,
        maxHeight: Math.max(80, below ? spaceBelow : spaceAbove),
        shiftX: 10,
        shiftY: 0,
      })
      setLeft(left)
      return
    }
    const center = r.left + r.width / 2
    const maxWidth = Math.min(PANEL_MAX_WIDTH, window.innerWidth - PANEL_MARGIN * 2)
    const below = r.bottom + gap
    const spaceBelow = window.innerHeight - below - PANEL_MARGIN
    const spaceAbove = r.top - gap - PANEL_MARGIN
    setLeft(null)
    if (spaceBelow >= 140 || spaceBelow >= spaceAbove) {
      setPos({ center, maxWidth, top: below, maxHeight: Math.max(80, spaceBelow), shiftX: 0, shiftY: -6 })
    } else {
      setPos({ center, maxWidth, bottom: window.innerHeight - r.top + gap, maxHeight: Math.max(80, spaceAbove), shiftX: 0, shiftY: 6 })
    }
  }, [])

  useLayoutEffect(() => {
    if (open) place()
  }, [open, place, tools.length])

  // Drive the presence/exit phase. Opening cancels a pending exit so a quick
  // re-hover picks the transition up mid-flight; closing fades/slides the
  // panel out first, then drops the measured position so the next open starts
  // from a fresh measurement instead of a stale size/offset.
  useEffect(() => {
    if (open) {
      if (exitTimer.current != null) {
        window.clearTimeout(exitTimer.current)
        exitTimer.current = null
      }
      setPresent(true)
      return
    }
    setShown(false)
    if (!present) return
    if (exitTimer.current != null) window.clearTimeout(exitTimer.current)
    exitTimer.current = window.setTimeout(() => {
      exitTimer.current = null
      setPresent(false)
      setPos(null)
      setLeft(null)
      setPreview(null)
    }, POPOVER_EXIT_MS)
  }, [open, present])

  // Open the measured panel on the next frame. The CSS keyframe on the open
  // state starts from the faded/offset pose, so the entrance plays even when
  // the browser skips painting the closed frame after mounting.
  useEffect(() => {
    if (!open || !present || !pos || left === null) return
    const raf = requestAnimationFrame(() => setShown(true))
    return () => cancelAnimationFrame(raf)
  }, [open, present, pos, left])

  // Centre the content-sized panel on its row and keep it inside the viewport
  // in the narrow fallback mode. Re-measured through a ResizeObserver so a
  // content change (activity facts or tracked tools updating, a long
  // description wrapping) re-centres it. The right-side placement has a fixed
  // left anchor and needs no centring pass.
  useLayoutEffect(() => {
    if (!open || !pos || pos.fixedLeft !== undefined) return
    const el = panelRef.current
    if (!el) return
    const recenter = () => {
      const w = el.getBoundingClientRect().width
      const ideal = (pos.center ?? 0) - w / 2
      const next = Math.max(PANEL_MARGIN, Math.min(ideal, window.innerWidth - w - PANEL_MARGIN))
      setLeft((prev) => (prev !== null && Math.abs(prev - next) < 0.5 ? prev : next))
    }
    recenter()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(recenter)
    ro.observe(el)
    return () => ro.disconnect()
  }, [open, pos])

  useEffect(() => {
    if (!open) return
    const reposition = () => place()
    window.addEventListener('resize', reposition)
    window.addEventListener('scroll', reposition, true)
    return () => {
      window.removeEventListener('resize', reposition)
      window.removeEventListener('scroll', reposition, true)
    }
  }, [open, place])

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      const node = e.target as Node
      if (
        triggerRef.current?.contains(node)
        || rowRef.current?.contains(node)
        || panelRef.current?.contains(node)
      ) return
      setOpen(false)
      setPreview(null)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false)
        setPreview(null)
      }
    }
    document.addEventListener('mousedown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const showPreview = useCallback((tool: TrackedTool, rect: Rect) => {
    const callID = tool.call_id
    if (!callID) return
    const anchor = { left: rect.left, right: rect.right, top: rect.top, bottom: rect.bottom }
    const cached = cacheRef.current.get(callID)
    setPreview({
      callID,
      tool,
      anchor,
      loading: !cached,
      event: cached ? pickPrimaryEvent(cached, tool, workerId) : undefined,
      eventCount: cached?.length,
    })
    if (cached) return
    void loadEvents(callID).then(
      events => setPreview(cur => cur && cur.callID === callID
        ? { ...cur, loading: false, event: pickPrimaryEvent(events, tool, workerId), eventCount: events.length }
        : cur),
      err => setPreview(cur => cur && cur.callID === callID
        ? { ...cur, loading: false, error: err instanceof Error ? err.message : String(err) }
        : cur),
    )
  }, [loadEvents, workerId])

  const leavePreview = useCallback((callID: string) => {
    setPreview(cur => (cur && cur.callID === callID ? null : cur))
  }, [])

  // A live roster update can remove the call while its nested preview is still
  // open. Drop the preview instead of leaving it pinned to a vanished row.
  useEffect(() => {
    setPreview(cur => (cur && !visibleTools.some(tool => tool.call_id === cur.callID) ? null : cur))
    // visibleToolKey captures the listed calls; visibleTools is recreated each render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [visibleToolKey])

  const openTool = useCallback(async (tool: TrackedTool) => {
    if (!tool.call_id || !onOpenEvent) return
    try {
      const events = await loadEvents(tool.call_id)
      const evt = pickPrimaryEvent(events, tool, workerId)
      if (!evt) return
      setOpen(false)
      setPreview(null)
      onOpenEvent(evt)
    } catch {
      /* hover preview surfaces the error */
    }
  }, [loadEvents, onOpenEvent, workerId])

  const rectOf = (el: HTMLElement): Rect => {
    const r = el.getBoundingClientRect()
    return { left: r.left, right: r.right, top: r.top, bottom: r.bottom }
  }

  // Each fact is a small highlighted heading followed by its explanation on the
  // same line, so the popover can be scanned by heading instead of reading
  // every sentence.
  const details: { title: string; desc: string }[] = []
  if (activity?.reasoning) details.push({ title: t('worker.activity.detail.reasoning.title'), desc: t('worker.activity.detail.reasoning') })
  if (activity && activity.pending_tools > 0) details.push({ title: t('worker.activity.detail.tools.title'), desc: t('worker.activity.detail.tools', { n: activity.pending_tools }) })
  if (activity && activity.unhandled > 0) details.push({ title: t('worker.activity.detail.unhandled.title'), desc: t('worker.activity.detail.unhandled', { n: activity.unhandled }) })
  if (activity && activity.urgent > 0) details.push({ title: t('worker.activity.detail.urgent.title'), desc: t('worker.activity.detail.urgent', { n: activity.urgent }) })
  if (activity?.compacting) details.push({ title: t('worker.activity.detail.compacting.title'), desc: t('worker.activity.detail.compacting') })
  if (activity?.rate_limit_pending) details.push({ title: t('worker.activity.detail.rateLimit.title'), desc: t('worker.activity.detail.rateLimit', { n: activity.rate_limit_remaining }) })
  if (futureTimers.length > 0) details.push({ title: t('worker.activity.detail.timers.title'), desc: t('worker.activity.detail.timers', { n: futureTimers.length }) })
  const asyncCount = visibleTools.filter(tool => tool.park_cause === 'async').length
  if (asyncCount > 0) details.push({ title: t('worker.activity.detail.async.title'), desc: t('worker.activity.detail.async', { n: asyncCount }) })
  // The hovered panel stays open across roster polls; when the facts or the
  // tracked-tool list actually change, cross-fade the body instead of snapping.
  const detailsKey = details.map(item => `${item.title}\u0000${item.desc}`).join('\u0001')
  const toolsKey = visibleTools.map(tool => [
    tool.call_id, tool.name, tool.event ?? '', tool.target_id ?? '',
    tool.status, tool.park_cause ?? '', tool.issued_at ?? '',
  ].join('\u0000')).join('\u0001')
  const timersKey = futureTimers.map(timer => [
    timer.timer_id, timer.tick_type, timer.purpose ?? '', timer.fire_at,
    timer.duration_ms ?? '', timer.interval_ms ?? '',
  ].join('\u0000')).join('\u0001')
  const bodyKey = detailsKey + '\u0002' + timersKey + '\u0002' + toolsKey
  const mono = 'ui-monospace, SFMono-Regular, Menlo, monospace'
  // Plain highlighted heading: accent colour, semibold, no chip chrome. The
  // grid column is sized to the widest heading, so every heading stays left
  // aligned while all explanations start on one vertical line.
  const detailTitleStyle: React.CSSProperties = {
    color: colors.sidebarAccent, fontSize: fontSizes.xs, lineHeight: '16px',
    fontWeight: 600, whiteSpace: 'nowrap', textAlign: 'left',
  }

  return (
    <>
      <span
        ref={triggerRef}
        className="worker-status-tags"
        data-worker-status-tags=""
        role="button"
        tabIndex={0}
        title=""
        aria-label={[label, futureTimers.length > 0 ? t('worker.timer.tag') : ''].filter(Boolean).join(' · ')}
        aria-expanded={open}
        onFocus={() => { cancelClose(); setOpen(true) }}
        onBlur={scheduleClose}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            e.stopPropagation()
            setOpen(true)
          }
        }}
        style={{
          display: 'inline-flex', alignItems: 'center', gap: 4, flexShrink: 0,
          cursor: 'pointer', userSelect: 'none',
        }}
      >
        {activityText && <ActivityTag label={activityText} colors={colors} open={activityOpen} />}
        {futureTimers.length > 0 && (
          <span
            className="worker-timer-tag"
            data-worker-timer-tag=""
            style={{
              display: 'inline-flex', alignItems: 'center', flexShrink: 0,
              height: 18, padding: '0 6px', borderRadius: 4,
              fontSize: fontSizes.xs, lineHeight: '18px', whiteSpace: 'nowrap',
              color: colors.textDim, background: colors.bgLight,
              border: '1px solid ' + colors.borderLight,
            }}
          >
            {t('worker.timer.tag')}
          </span>
        )}
      </span>
      {present && pos && createPortal(
        <div
          ref={panelRef}
          className="activity-status-popover"
          data-popover="activity-status"
          data-state={shown ? 'open' : 'closed'}
          onMouseEnter={cancelClose}
          onMouseLeave={scheduleClose}
          onClick={(e) => e.stopPropagation()}
          onScroll={() => setPreview(null)}
          style={{
            position: 'fixed',
            left: left ?? 0,
            width: 'max-content',
            maxWidth: pos.maxWidth,
            // Hidden until the width is measured and the panel is centred.
            visibility: left === null ? 'hidden' : 'visible',
            top: pos.top,
            bottom: pos.bottom,
            maxHeight: pos.maxHeight,
            overflowY: 'auto',
            zIndex: 320,
            background: colors.overlayBg,
            border: '1px solid ' + colors.border,
            borderRadius: 6,
            boxShadow: 'var(--niq-popup-shadow)',
            // Right-side panels glide in from the right; the narrow fallback
            // keeps its vertical offset. The CSS class animates opacity +
            // transform toward this resting state.
            '--activity-popover-shift-x': `${pos.shiftX}px`,
            '--activity-popover-shift-y': `${pos.shiftY}px`,
          } as React.CSSProperties}
        >
          <div style={{ padding: '8px 10px', borderBottom: '1px solid ' + colors.borderLight, display: 'flex', alignItems: 'baseline', gap: 8, minWidth: 0 }}>
            <div style={{ minWidth: 0, display: 'flex', alignItems: 'baseline', gap: 6 }}>
              <span style={{ color: colors.text, fontSize: fontSizes.sm, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                {workerName || workerId}
              </span>
              {(workerName && workerName !== workerId) || workerType ? (
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap', fontFamily: mono }}>
                  {workerType ? `[${workerType}]` : ''}{workerName && workerName !== workerId ? ` ${workerId}` : ''}
                </span>
              ) : null}
            </div>
            <span style={{ marginLeft: 'auto', flexShrink: 0, color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('worker.activity.details')}</span>
          </div>
          <FadeSwap switchKey={bodyKey}>
            {details.length > 0 && (
              // Heading + explanation per row share one line; the heading column
              // is sized to the widest heading so every explanation starts at the
              // same x. A long explanation wraps in its own column.
              <div style={{
                padding: '8px 10px', display: 'grid',
                gridTemplateColumns: 'max-content minmax(0, 1fr)',
                columnGap: 6, rowGap: 5, alignItems: 'baseline',
                borderBottom: futureTimers.length > 0 || visibleTools.length > 0 ? '1px solid ' + colors.borderLight : undefined,
              }}>
                {details.map((item, idx) => (
                  <Fragment key={idx}>
                    <span data-activity-detail-title="" style={detailTitleStyle}>{item.title}</span>
                    <span data-activity-detail-desc="" style={{ color: colors.textDim, fontSize: fontSizes.xs, lineHeight: '16px', minWidth: 0, wordBreak: 'break-word' }}>{item.desc}</span>
                  </Fragment>
                ))}
              </div>
            )}
            {futureTimers.length > 0 && futureTimers.map((timer, idx) => {
              const fireMs = Date.parse(timer.fire_at)
              const tickLabel = timer.tick_type === 'tool_call_timeout'
                ? t('worker.timer.tick.timeout')
                : timer.tick_type === 'interval'
                  ? t('worker.timer.tick.interval')
                  : timer.tick_type === 'reminder'
                    ? t('worker.timer.tick.reminder')
                    : timer.tick_type
              const title = timer.purpose || timer.timer_id
              return (
                <div
                  key={timer.timer_id || idx}
                  data-scheduled-timer={timer.timer_id}
                  title={[title, Number.isFinite(fireMs) ? formatDateTime(fireMs) : timer.fire_at].filter(Boolean).join(' · ')}
                  style={{
                    // Offset the tag's own 5px horizontal padding so its text
                    // starts on the same left edge as the section title above
                    // (and as the purpose text under the heading column).
                    padding: '8px 10px 8px 5px',
                    borderBottom: idx === futureTimers.length - 1 && visibleTools.length === 0 ? undefined : '1px solid ' + colors.borderLight,
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0 }}>
                    <span style={{
                      display: 'inline-block', flexShrink: 0, padding: '0 5px', borderRadius: 4,
                      fontSize: fontSizes.xs, lineHeight: '16px', color: colors.sidebarAccent,
                      background: colors.sidebarAccent + '1f', border: '1px solid ' + colors.sidebarAccent + '55', whiteSpace: 'nowrap',
                    }}>
                      {tickLabel}
                    </span>
                    <span style={{ flex: '1 1 auto', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', color: colors.textDim, fontSize: fontSizes.xs }}>
                      {title}
                    </span>
                    <span style={{ marginLeft: 'auto', flexShrink: 0, color: colors.textDimmed, fontSize: fontSizes.xs }}>
                      {Number.isFinite(fireMs) ? formatTime(fireMs) : timer.fire_at}
                    </span>
                  </div>
                </div>
              )
            })}
            {visibleTools.length > 0 && visibleTools.map((tool, idx) => {
              const info = tool.call_id ? toolEvents[tool.call_id] : undefined
              const evt = info?.event
              // Prefer the persisted invocation's real type. Fall back to the
              // tracker's event, and only then to a meaningful non-generic tool
              // name (the generic "request" wrapper says nothing to a reader).
              const evtName = evt?.type || tool.event || (tool.name && tool.name !== 'request' ? tool.name : '')
              const tagColor = getTypeColor(evtName || tool.name || '', colors)
              const payloadPreview = evt ? inlineEventPayload(evt) : ''
              return (
                <div
                  key={tool.call_id || idx}
                  role="button"
                  tabIndex={0}
                  className="btn-hover"
                  data-tracked-tool={tool.call_id}
                  onMouseEnter={(e) => { cancelClose(); showPreview(tool, rectOf(e.currentTarget)) }}
                  onMouseLeave={() => leavePreview(tool.call_id)}
                  onFocus={(e) => { cancelClose(); showPreview(tool, rectOf(e.currentTarget)) }}
                  onBlur={() => leavePreview(tool.call_id)}
                  onClick={(e) => { e.stopPropagation(); void openTool(tool) }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault()
                      e.stopPropagation()
                      void openTool(tool)
                    }
                  }}
                  style={{
                    padding: '8px 10px',
                    borderBottom: idx === visibleTools.length - 1 ? undefined : '1px solid ' + colors.borderLight,
                    cursor: 'pointer',
                    userSelect: 'none',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0 }}>
                    {evtName && (
                      <span style={{
                        display: 'inline-block', flexShrink: 0, padding: '0 5px', borderRadius: 4,
                        fontSize: fontSizes.xs, lineHeight: '16px', color: tagColor,
                        background: tagColor + '1f', border: '1px solid ' + tagColor + '55', whiteSpace: 'nowrap',
                      }}>
                        {evtName}
                      </span>
                    )}
                    {tool.target_id && (
                      <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', color: colors.textDim, fontSize: fontSizes.xs }}>
                        {tool.target_id}
                      </span>
                    )}
                    {tool.issued_at ? (
                      <span style={{ marginLeft: 'auto', flexShrink: 0, color: colors.textDimmed, fontSize: fontSizes.xs }}>
                        {formatTime(tool.issued_at)}
                      </span>
                    ) : null}
                  </div>
                  <div style={{ marginTop: 4, display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0, fontSize: fontSizes.xs }}>
                    <FadeSwap
                      switchKey={info?.loading ? 'loading' : info?.error ? `error:${info.error}` : payloadPreview ? `payload:${payloadPreview}` : 'empty'}
                      ms={100}
                      style={{ flex: '1 1 auto', minWidth: 0 }}
                    >
                      <span
                        title={payloadPreview || undefined}
                        style={{
                          display: 'block', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                          color: info?.error ? colors.toolFailed : colors.textDimmed,
                          fontFamily: payloadPreview ? mono : undefined,
                        }}
                      >
                        {info?.loading
                          ? t('worker.async.loading')
                          : info?.error
                            ? t('worker.async.error')
                            : payloadPreview || (evt ? '' : t('worker.async.empty'))}
                      </span>
                    </FadeSwap>
                    <span style={{ marginLeft: 'auto', flexShrink: 0, color: colors.textDimmed }}>
                      {tool.park_cause === 'async' ? t('worker.activity.tool.async') : t('worker.activity.tool.pending')}
                    </span>
                  </div>
                </div>
              )
            })}
          </FadeSwap>
        </div>,
        document.body,
      )}
      {open && preview && createPortal(<EventPreviewCard key={preview.callID} preview={preview} />, document.body)}
    </>
  )
}
