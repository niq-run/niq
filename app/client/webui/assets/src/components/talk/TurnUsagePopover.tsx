// TurnUsagePopover: the detail behind a turn's cost summary. Opening it lists
// one row per reasoning round — the LLM calls the trigger actually paid for —
// instead of only the turn's totals.
//
// The data comes from computeTurnUsage (see talk-utils): every row is a
// reason.end event's own usage, so the numbers are the provider's, not an
// estimate. Chrome mirrors ContextUsagePanel: a portal popover on desktop
// anchored to the chip, a bottom sheet on phones.
import { useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import {fontSizes, useTheme, POPUP_RADIUS } from '../../theme'
import Modal from '../ui/Modal'
import Dropdown, { type DropdownOption } from '../ui/Dropdown'
import { useI18n, type StringKey } from '../../i18n'
import { useIsMobile } from '../../hooks/useIsMobile'
import { formatCompact, formatElapsed, formatPercent, formatTime, type TurnUsage, type TurnInput } from './talk-utils'
import type { UsageAnchor } from './ContextUsagePanel'

interface TurnUsagePopoverProps {
  turnUsage: TurnUsage
  anchor: UsageAnchor
  onClose: () => void
}

function inputText(input: TurnInput, t: (k: any, vars?: Record<string, string | number>) => string): string {
  if (input.text) return input.text
  return input.hasAttachments ? t('turn.start.attachmentOnly') : t('turn.start.empty')
}

// hhmmss renders a round's time of day: the list is almost always today, and a
// date would only add width.
function hhmmss(ts: number): string {
  const d = new Date(ts)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export default function TurnUsagePopover({ turnUsage, anchor, onClose }: TurnUsagePopoverProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (isMobile) return
    const onDown = (e: MouseEvent) => {
      const target = e.target as Element | null
      // The chip that opened this toggles it itself; dismissing on its mousedown
      // would close it only for the click to reopen it.
      if (target?.closest?.('[data-turn-usage]')) return
      if (ref.current && !ref.current.contains(target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [onClose, isMobile])

  const hit = turnUsage.input > 0 ? (turnUsage.cached / turnUsage.input) * 100 : 0
  const grid: React.CSSProperties = {
    display: 'grid',
    gridTemplateColumns: isMobile ? '30px 62px repeat(4, minmax(42px, 1fr))' : '26px 56px 1fr 1fr 1fr 1fr',
    columnGap: isMobile ? 5 : 8,
    alignItems: 'baseline',
  }
  const cellSize = isMobile ? fontSizes.sm : fontSizes.xs

  const content = (
    <div
      ref={ref}
      onMouseDown={(e) => e.stopPropagation()}
      onClick={(e) => e.stopPropagation()}
      style={{ padding: isMobile ? '12px 16px 16px' : '14px 16px 12px', display: 'flex', flexDirection: 'column', gap: 10 }}
    >
      {/* Totals: token consumption and wall clock as two balanced stats — each
          a large value over a small caption — so neither label floats loose. */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
        <div style={{ display: 'flex', alignItems: 'flex-start', gap: 28 }}>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
            <span style={{ fontSize: isMobile ? 20 : 22, fontWeight: 600, color: colors.text, lineHeight: 1.1 }}>
              {formatCompact(turnUsage.spent)}
            </span>
            <span style={{ fontSize: fontSizes.sm, color: colors.textDim }}>
              {t('turn.total', { n: turnUsage.rounds })}
            </span>
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
            <span style={{ fontSize: isMobile ? 20 : 22, fontWeight: 600, color: colors.text, lineHeight: 1.1, fontVariantNumeric: 'tabular-nums' }}>
              {formatElapsed(turnUsage.elapsed)}
            </span>
            <span style={{ fontSize: fontSizes.sm, color: colors.textDim }}>{t('turn.elapsed')}</span>
          </div>
        </div>
        <div style={{ fontSize: cellSize, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>
          {t('turn.totalsLine', {
            input: formatCompact(turnUsage.input),
            cached: formatCompact(turnUsage.cached),
            pct: formatPercent(hit),
            output: formatCompact(turnUsage.output),
          })}
        </div>
      </div>

      {/* Per-round list */}
      <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 8, maxHeight: isMobile ? undefined : 320, overflowY: 'auto' }}>
        <div style={{ ...grid, paddingBottom: 4 }}>
          {(['turn.col.n', 'turn.col.time', 'turn.col.in', 'turn.col.cache', 'turn.col.out', 'turn.col.spent'] as StringKey[]).map(k => (
            <span key={k} style={{ fontSize: cellSize, color: colors.detailLabel }}>{t(k)}</span>
          ))}
        </div>
        {turnUsage.items.map((r, i) => (
          <div
            key={r.id}
            title={r.model ? t('turn.row.model', { model: r.model }) : undefined}
            style={{ ...grid, padding: '3px 0', borderTop: '1px solid ' + colors.detailBorder }}
          >
            <span style={{ fontSize: cellSize, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>#{i + 1}</span>
            <span style={{ fontSize: cellSize, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>{hhmmss(r.at)}</span>
            <span style={{ fontSize: cellSize, color: colors.textMuted, fontVariantNumeric: 'tabular-nums' }}>{formatCompact(r.input)}</span>
            <span
              title={t('turn.row.cachePct', { pct: formatPercent(r.cachePercent) })}
              style={{ fontSize: cellSize, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}
            >
              {formatCompact(r.cached)}
            </span>
            <span style={{ fontSize: cellSize, color: colors.textMuted, fontVariantNumeric: 'tabular-nums' }}>{formatCompact(r.output)}</span>
            <span style={{ fontSize: cellSize, color: colors.text, fontVariantNumeric: 'tabular-nums' }}>{formatCompact(r.spent)}</span>
          </div>
        ))}
      </div>
    </div>
  )

  const header = (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
      <span style={{ fontSize: fontSizes.base, color: colors.text }}>{t('turn.title')}</span>
      <button
        onClick={onClose}
        aria-label={t('talk.usage.close')}
        title={t('talk.usage.close')}
        style={{
          marginLeft: 'auto', background: 'transparent', border: 'none', cursor: 'pointer',
          color: colors.textDim, fontSize: fontSizes.lg, lineHeight: 1, padding: '2px 4px', borderRadius: 4,
        }}
      >
        {'\u00d7'}
      </button>
    </div>
  )
  const body = (
    <div ref={ref} onMouseDown={(e) => e.stopPropagation()} onClick={(e) => e.stopPropagation()} style={{ display: 'flex', flexDirection: 'column' }}>
      <div style={{ padding: '14px 16px 0' }}>{header}</div>
      {content}
    </div>
  )

  const surface: React.CSSProperties = {
    background: colors.overlayBg,
    border: '1px solid ' + colors.border,
    boxShadow: 'var(--niq-popup-shadow)',
    borderRadius: POPUP_RADIUS,
  }

  if (isMobile) {
    return (
      <Modal
        onClose={onClose}
        title={t('turn.title')}
        headerBorder
        width={520}
        maxHeight="82vh"
        padded={false}
        zIndex={400}
        bodyStyle={{ paddingBottom: 'env(safe-area-inset-bottom)' }}
      >
        {content}
      </Modal>
    )
  }

  // Desktop: above the chip when there is room, otherwise below it; height capped
  // to the space so a short window scrolls the list instead of pushing it off.
  const vw = typeof window !== 'undefined' ? window.innerWidth : 0
  const vh = typeof window !== 'undefined' ? window.innerHeight : 0
  const width = 380
  const right = Math.max(8, Math.min(vw - anchor.right, vw - width - 8))
  const spaceAbove = Math.max(0, anchor.top - 8)
  const spaceBelow = Math.max(0, vh - anchor.bottom - 8)
  const openAbove = spaceAbove >= spaceBelow
  const maxHeight = Math.min(Math.max(openAbove ? spaceAbove : spaceBelow, 180), Math.round(vh * 0.75))
  return createPortal(
    <div
      style={{
        ...surface, position: 'fixed', width, right, zIndex: 300, maxHeight, overflowY: 'auto',
        ...(openAbove ? { bottom: vh - anchor.top + 8 } : { top: anchor.bottom + 8 }),
      }}
    >
      {body}
    </div>,
    document.body,
  )
}

// TurnStartPicker is the timing-start dropdown, built on the app's shared
// Dropdown component. Each option leads with a fixed-width timestamp chip so
// the message previews all start on one vertical line; the final option pages
// history ten messages at a time without touching the rendered timeline.
export function TurnStartPicker({ turnInputs, turnInputCount = 0, olderInputs, loadingOlder = false, olderDone = false, olderError = false, onLoadOlder, turnStartId = '', defaultStartAt, defaultStartId, defaultStartType, onPickStart }: {
  turnInputs?: TurnInput[]
  turnInputCount?: number
  olderInputs?: TurnInput[]
  loadingOlder?: boolean
  olderDone?: boolean
  olderError?: boolean
  onLoadOlder?: () => void
  turnStartId?: string
  defaultStartAt?: number
  defaultStartId?: string
  defaultStartType?: string
  onPickStart: (startId: string) => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const initialEarlier = turnInputs && turnInputCount > 0 ? turnInputs.slice(0, turnInputCount).reverse() : []
  const seen = new Set<string>()
  const earlierInputs = [...initialEarlier, ...(olderInputs ?? [])].filter(inp => {
    if (seen.has(inp.id)) return false
    seen.add(inp.id)
    return true
  })
  const defaultInput = defaultStartId && turnInputs ? turnInputs.find(inp => inp.id === defaultStartId) : undefined
  const defaultPreview = defaultInput
    ? inputText(defaultInput, t)
    : defaultStartType === 'timer.timeout' ? t('turn.start.timer')
      : defaultStartType === 'worker.input' ? t('turn.start.input')
        : t('turn.start.trigger')
  const defaultTime = defaultStartAt ? formatTime(defaultStartAt) : ''
  const autoText = t('turn.start.auto') + (defaultPreview ? ' · ' + defaultPreview : '')
  const loadLabel = loadingOlder
    ? t('turn.start.loading')
    : olderError
      ? t('turn.start.loadError')
      : olderDone
        ? t('turn.start.loadDone')
        : t('turn.start.loadMore')
  const canLoad = !!onLoadOlder && !loadingOlder && !olderDone
  const visibleLabel = loadingOlder ? t('turn.start.loading') : t('turn.start.menuPick')

  // The timestamp occupies a fixed-width tinted slot so rows stay aligned, but
  // sized to the longest clock string actually present: plain HH:MM:SS rows do
  // not reserve the room needed only by older dated timestamps.
  const clockSamples = [defaultTime, ...earlierInputs.map(inp => formatTime(inp.timestamp))].filter(Boolean)
  const longestClock = Math.max(8, ...clockSamples.map(s => s.length))
  const timeWidth = Math.max(72, Math.round(longestClock * 6.4 + 12))
  const rowLabel = (time: string, text: string) => (
    <span style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, width: '100%' }}>
      <span style={{
        flex: '0 0 auto', width: timeWidth, boxSizing: 'border-box',
        display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
        padding: '1px 5px', borderRadius: 3, background: colors.bgLight,
        color: colors.textDim, fontSize: fontSizes.xs, lineHeight: 1.5,
        fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap',
      }}>
        {time || '\u00a0'}
      </span>
      <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
        {text}
      </span>
    </span>
  )

  const options: DropdownOption[] = [
    { value: '', label: rowLabel(defaultTime, autoText), title: `${defaultTime} ${autoText}`.trim() },
    ...earlierInputs.map((inp) => ({
      value: inp.id,
      label: rowLabel(formatTime(inp.timestamp), inputText(inp, t)),
      title: `${formatTime(inp.timestamp)} · ${inputText(inp, t)}`,
    })),
    ...(onLoadOlder ? [{
      value: '__load_more__',
      label: <span style={{ color: colors.textDimmed }}>{loadLabel}</span>,
      title: loadLabel,
      disabled: !canLoad,
      align: 'center' as const,
    }] : []),
  ]

  return (
    <Dropdown
      options={options}
      value={turnStartId || ''}
      onChange={(v) => {
        if (v === '__load_more__') {
          if (canLoad) onLoadOlder?.()
          return
        }
        onPickStart(v)
      }}
      renderTrigger={() => (
        // Match TextButton (the "回到消息" control beside it) exactly; the
        // Dropdown trigger itself becomes an invisible hit box around it.
        <span
          className="btn-hover"
          style={{
            display: 'inline-flex', alignItems: 'center', gap: 4,
            padding: '1px 6px', borderRadius: 4, cursor: 'pointer', userSelect: 'none',
            whiteSpace: 'nowrap', fontSize: fontSizes.xs, lineHeight: 1.5, color: colors.textDimmed,
          }}
        >
          {visibleLabel}
        </span>
      )}
      hideChevron
      size="compact"
      panelWidth={420}
      maxHeight={300}
      ariaLabel={t('turn.start.menuPick')}
      title={t('turn.start.triggerTitle')}
      containerStyle={{ width: 'auto', flexShrink: 0 }}
      style={{
        width: 'max-content', border: 'none', background: 'transparent', height: 'auto',
        padding: 0, gap: 0, fontSize: fontSizes.xs, lineHeight: 1.5, color: colors.textDim,
      }}
    />
  )
}
