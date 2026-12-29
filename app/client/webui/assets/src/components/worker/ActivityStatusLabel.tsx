import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { fetchEventsByRequest } from '../../services/api'
import type { EventPayload, TrackedTool, WorkerActivity } from '../../types'
import { formatDateTime, formatTime, getTypeColor, summaryText, toolContent } from '../talk/talk-utils'

interface ActivityStatusLabelProps {
  workerId: string
  // Sidebar display name / type for the detail header.
  workerName?: string
  workerType?: string
  // Full status string shown on the pill (joined when several facts apply).
  label: string
  activity: WorkerActivity
  tools: TrackedTool[]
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

// The popover sizes to its content (up to a viewport-safe cap): short facts
// stay compact, long tool names / descriptions get room instead of being
// squeezed into a fixed column. `center` is the row's centre the panel is
// aligned to once its measured width is known.
const PANEL_MAX_WIDTH = 460
const PANEL_MARGIN = 8
// Keep the panel mounted while its fade/slide-out runs; matches the CSS
// transition duration below (see .activity-status-popover).
const POPOVER_EXIT_MS = 140

interface PanelPos {
  center: number
  maxWidth: number
  top?: number
  bottom?: number
  maxHeight: number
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

// EventPreviewCard is the lightweight hover card for one async task item: it
// shows the matched invocation event's type, endpoints, time, request id and a
// short content preview. The full payload lives in the event detail drawer.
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
  const typeName = evt?.type || preview.tool.event || preview.tool.name
  const typeColor = getTypeColor(typeName, colors)
  const tag: React.CSSProperties = {
    display: 'inline-block', flexShrink: 0, padding: '0 6px', borderRadius: 4,
    fontSize: fontSizes.xs, lineHeight: '16px', color: typeColor,
    background: typeColor + '1f', border: '1px solid ' + typeColor + '55', whiteSpace: 'nowrap',
  }
  const mono = 'ui-monospace, SFMono-Regular, Menlo, monospace'

  return (
    <div
      ref={ref}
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
        <span style={tag}>{typeName}</span>
        {evt && (
          <span style={{ color: colors.textDim, fontSize: fontSizes.xs, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {evt.worker_id}{evt.target_worker_id ? ' → ' + evt.target_worker_id : ''}
          </span>
        )}
      </div>
      {preview.loading ? (
        <div style={{ marginTop: 6, color: colors.textDim }}>{t('worker.async.loading')}</div>
      ) : preview.error ? (
        <div style={{ marginTop: 6, color: colors.toolFailed }}>{t('worker.async.error')}</div>
      ) : !evt ? (
        <div style={{ marginTop: 6, color: colors.textDim }}>{t('worker.async.empty')}</div>
      ) : (
        <>
          <div style={{ marginTop: 6, display: 'flex', gap: 8, color: colors.textDimmed, fontSize: fontSizes.xs, minWidth: 0 }}>
            <span style={{ flexShrink: 0 }}>{formatDateTime(evt.timestamp)}</span>
            {evt.request_id && (
              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', fontFamily: mono }}>
                id {evt.request_id}
              </span>
            )}
          </div>
          {briefEventText(evt) && (
            <div style={{ marginTop: 6, color: colors.text, whiteSpace: 'pre-wrap', wordBreak: 'break-word', maxHeight: 110, overflow: 'hidden' }}>
              {briefEventText(evt)}
            </div>
          )}
        </>
      )}
    </div>
  )
}

// ActivityStatusLabel is the sidebar's activity pill for any active status
// (working, compacting, rate-limit retry, background async tasks, ...).
// Hovering/focusing it opens a detailed popover: the active activity facts and
// the still-relevant tracked tools (pending waits + parked async tasks).
// Hovering a tool item fetches that call's persisted events by call id and
// shows a brief preview; clicking opens the event detail drawer.
export default function ActivityStatusLabel({ workerId, workerName, workerType, label, activity, tools, onOpenEvent }: ActivityStatusLabelProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  // present keeps the portal mounted through the exit transition; shown
  // drives the open state after the panel has been measured and centred, so
  // it first paints at opacity 0 / offset and then eases into place.
  const [present, setPresent] = useState(false)
  const [shown, setShown] = useState(false)
  const [pos, setPos] = useState<PanelPos | null>(null)
  const [left, setLeft] = useState<number | null>(null)
  const [preview, setPreview] = useState<PreviewState | null>(null)
  const triggerRef = useRef<HTMLSpanElement>(null)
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

  const place = useCallback(() => {
    const el = triggerRef.current
    if (!el) return
    // Anchor to the whole sidebar item row (not the small status pill), centre
    // horizontally on the row, and prefer downward expansion; flip above only
    // when there is not enough room below. The width itself is content-driven
    // (see the measurement effect below); only the cap is fixed here.
    const row = el.closest('[data-row-key]') as HTMLElement | null
    const r = (row ?? el).getBoundingClientRect()
    const gap = 6
    const center = r.left + r.width / 2
    const maxWidth = Math.min(PANEL_MAX_WIDTH, window.innerWidth - PANEL_MARGIN * 2)
    const below = r.bottom + gap
    const spaceBelow = window.innerHeight - below - PANEL_MARGIN
    const spaceAbove = r.top - gap - PANEL_MARGIN
    if (spaceBelow >= 140 || spaceBelow >= spaceAbove) {
      setPos({ center, maxWidth, top: below, maxHeight: Math.max(80, spaceBelow) })
    } else {
      setPos({ center, maxWidth, bottom: window.innerHeight - r.top + gap, maxHeight: Math.max(80, spaceAbove) })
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

  // Enter transition: wait one frame after the panel is mounted and centred
  // so the closed state (opacity 0, slight offset toward the row) is painted
  // before switching to the open state.
  useEffect(() => {
    if (!open || !present || !pos || left === null) return
    const raf = requestAnimationFrame(() => setShown(true))
    return () => cancelAnimationFrame(raf)
  }, [open, present, pos, left])

  // Centre the content-sized panel on its row and keep it inside the viewport.
  // Re-measured through a ResizeObserver so a content change (activity facts
  // or tracked tools updating, a long description wrapping) re-centres it.
  useLayoutEffect(() => {
    if (!open || !pos) return
    const el = panelRef.current
    if (!el) return
    const recenter = () => {
      const w = el.getBoundingClientRect().width
      const ideal = pos.center - w / 2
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
      if (triggerRef.current?.contains(node) || panelRef.current?.contains(node)) return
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

  // Only outstanding work is worth listing in the detail popover: awaited
  // pending calls and background async tasks. Other parked causes are
  // preempted waits kept only for late-result matching.
  const visibleTools = tools.filter(tool => tool.status === 'pending' || tool.park_cause === 'async')
  // Each fact is a small highlighted heading followed by its explanation on the
  // same line, so the popover can be scanned by heading instead of reading
  // every sentence.
  const details: { title: string; desc: string }[] = []
  if (activity.reasoning) details.push({ title: t('worker.activity.detail.reasoning.title'), desc: t('worker.activity.detail.reasoning') })
  if (activity.pending_tools > 0) details.push({ title: t('worker.activity.detail.tools.title'), desc: t('worker.activity.detail.tools', { n: activity.pending_tools }) })
  if (activity.unhandled > 0) details.push({ title: t('worker.activity.detail.unhandled.title'), desc: t('worker.activity.detail.unhandled', { n: activity.unhandled }) })
  if (activity.urgent > 0) details.push({ title: t('worker.activity.detail.urgent.title'), desc: t('worker.activity.detail.urgent', { n: activity.urgent }) })
  if (activity.compacting) details.push({ title: t('worker.activity.detail.compacting.title'), desc: t('worker.activity.detail.compacting') })
  if (activity.rate_limit_pending) details.push({ title: t('worker.activity.detail.rateLimit.title'), desc: t('worker.activity.detail.rateLimit', { n: activity.rate_limit_remaining }) })
  const asyncCount = visibleTools.filter(tool => tool.park_cause === 'async').length
  if (asyncCount > 0) details.push({ title: t('worker.activity.detail.async.title'), desc: t('worker.activity.detail.async', { n: asyncCount }) })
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
        className="worker-activity-label"
        data-worker-activity-label=""
        role="button"
        tabIndex={0}
        title=""
        aria-label={label}
        aria-expanded={open}
        onMouseEnter={() => { cancelClose(); setOpen(true) }}
        onMouseLeave={scheduleClose}
        onClick={(e) => { e.stopPropagation(); cancelClose(); setOpen(true) }}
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
          background: colors.sidebarAccent,
          color: colors.onAccent,
          padding: '0 6px',
          borderRadius: 4,
          fontWeight: 500,
          cursor: 'pointer',
          userSelect: 'none',
        }}
      >
        {label}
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
            // An opening below the row rises from slightly closer to it; an
            // opening above slides from slightly below. The CSS class animates
            // opacity + transform toward this resting state.
            '--activity-popover-shift': pos.top !== undefined ? '-4px' : '4px',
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
          {details.length > 0 && (
            // Heading + explanation per row share one line; the heading column
            // is sized to the widest heading so every explanation starts at the
            // same x. A long explanation wraps in its own column.
            <div style={{
              padding: '8px 10px', display: 'grid',
              gridTemplateColumns: 'max-content minmax(0, 1fr)',
              columnGap: 6, rowGap: 5, alignItems: 'baseline',
              borderBottom: visibleTools.length > 0 ? '1px solid ' + colors.borderLight : undefined,
            }}>
              {details.map((item, idx) => (
                <Fragment key={idx}>
                  <span data-activity-detail-title="" style={detailTitleStyle}>{item.title}</span>
                  <span data-activity-detail-desc="" style={{ color: colors.textDim, fontSize: fontSizes.xs, lineHeight: '16px', minWidth: 0, wordBreak: 'break-word' }}>{item.desc}</span>
                </Fragment>
              ))}
            </div>
          )}
          {visibleTools.length > 0 && (
            <>
              <div style={{ padding: '6px 10px 4px', color: colors.textDimmed, fontSize: fontSizes.xs }}>
                {t('worker.activity.trackedTools', { n: visibleTools.length })}
              </div>
              {visibleTools.map((tool, idx) => {
            const evtName = tool.event || tool.name
            const tagColor = getTypeColor(evtName, colors)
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
                  <span style={{
                    display: 'inline-block', flexShrink: 0, padding: '0 5px', borderRadius: 4,
                    fontSize: fontSizes.xs, lineHeight: '16px', color: tagColor,
                    background: tagColor + '1f', border: '1px solid ' + tagColor + '55', whiteSpace: 'nowrap',
                  }}>
                    {evtName}
                  </span>
                  {tool.name && tool.name !== evtName && (
                    <span style={{ color: colors.textDim, fontSize: fontSizes.xs, flexShrink: 0 }}>{tool.name}</span>
                  )}
                  {tool.issued_at ? (
                    <span style={{ marginLeft: 'auto', flexShrink: 0, color: colors.textDimmed, fontSize: fontSizes.xs }}>
                      {formatTime(tool.issued_at)}
                    </span>
                  ) : null}
                </div>
                <div style={{ marginTop: 4, display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0, color: colors.textDimmed, fontSize: fontSizes.xs }}>
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', fontFamily: mono }}>
                    {tool.call_id}{tool.target_id ? ' → ' + tool.target_id : ''}
                  </span>
                  <span style={{ marginLeft: 'auto', flexShrink: 0, color: colors.textDimmed }}>
                    {tool.park_cause === 'async' ? t('worker.activity.tool.async') : t('worker.activity.tool.pending')}
                  </span>
                </div>
              </div>
            )
          })}
            </>
          )}
          {visibleTools.length > 0 && (
            <div style={{ padding: '6px 10px', borderTop: '1px solid ' + colors.borderLight, color: colors.textDimmed, fontSize: fontSizes.xs }}>
              {t('worker.activity.toolHint')}
            </div>
          )}
        </div>,
        document.body,
      )}
      {open && preview && createPortal(<EventPreviewCard preview={preview} />, document.body)}
    </>
  )
}
