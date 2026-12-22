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
import { MODAL_RADIUS } from '../ui/Modal'
import { useI18n, type StringKey } from '../../i18n'
import { useIsMobile } from '../../hooks/useIsMobile'
import { formatCompact, formatElapsed, formatPercent, type TurnUsage } from './talk-utils'
import type { UsageAnchor } from './ContextUsagePanel'

interface TurnUsagePopoverProps {
  turnUsage: TurnUsage
  anchor: UsageAnchor
  onClose: () => void
}

// hhmmss renders a round's time of day: the list is almost always today, and a
// date would only add width.
function hhmmss(ts: number): string {
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export default function TurnUsagePopover({ turnUsage, anchor, onClose }: TurnUsagePopoverProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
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
  }, [onClose])

  const hit = turnUsage.input > 0 ? (turnUsage.cached / turnUsage.input) * 100 : 0
  const grid: React.CSSProperties = {
    display: 'grid',
    gridTemplateColumns: '26px 56px 1fr 1fr 1fr 1fr',
    columnGap: 8,
    alignItems: 'baseline',
  }

  const body = (
    <div
      ref={ref}
      onMouseDown={(e) => e.stopPropagation()}
      onClick={(e) => e.stopPropagation()}
      style={{ padding: isMobile ? '10px 14px 8px' : '14px 16px 12px', display: 'flex', flexDirection: 'column', gap: 10 }}
    >
      {/* Header */}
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
        <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>
          {t('turn.totalsLine', {
            input: formatCompact(turnUsage.input),
            cached: formatCompact(turnUsage.cached),
            pct: formatPercent(hit),
            output: formatCompact(turnUsage.output),
          })}
        </div>
      </div>

      {/* Per-round list */}
      <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 8, maxHeight: isMobile ? '48vh' : 320, overflowY: 'auto' }}>
        <div style={{ ...grid, paddingBottom: 4 }}>
          {(['turn.col.n', 'turn.col.time', 'turn.col.in', 'turn.col.cache', 'turn.col.out', 'turn.col.spent'] as StringKey[]).map(k => (
            <span key={k} style={{ fontSize: fontSizes.xs, color: colors.detailLabel }}>{t(k)}</span>
          ))}
        </div>
        {turnUsage.items.map((r, i) => (
          <div
            key={r.id}
            title={r.model ? t('turn.row.model', { model: r.model }) : undefined}
            style={{ ...grid, padding: '3px 0', borderTop: '1px solid ' + colors.detailBorder }}
          >
            <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>#{i + 1}</span>
            <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>{hhmmss(r.at)}</span>
            <span style={{ fontSize: fontSizes.xs, color: colors.textMuted, fontVariantNumeric: 'tabular-nums' }}>{formatCompact(r.input)}</span>
            <span
              title={t('turn.row.cachePct', { pct: formatPercent(r.cachePercent) })}
              style={{ fontSize: fontSizes.xs, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}
            >
              {formatCompact(r.cached)}
            </span>
            <span style={{ fontSize: fontSizes.xs, color: colors.textMuted, fontVariantNumeric: 'tabular-nums' }}>{formatCompact(r.output)}</span>
            <span style={{ fontSize: fontSizes.xs, color: colors.text, fontVariantNumeric: 'tabular-nums' }}>{formatCompact(r.spent)}</span>
          </div>
        ))}
      </div>
    </div>
  )

  const surface: React.CSSProperties = {
    background: colors.overlayBg,
    border: '1px solid ' + colors.border,
    boxShadow: 'var(--niq-popup-shadow)',
    borderRadius: POPUP_RADIUS,
  }

  if (isMobile) {
    return createPortal(
      <>
        <div onClick={onClose} style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.45)', zIndex: 400 }} />
        <div
          style={{
            ...surface, position: 'fixed', left: 0, right: 0, bottom: 0, zIndex: 401,
            borderRadius: `${MODAL_RADIUS}px ${MODAL_RADIUS}px 0 0`, maxHeight: '72vh', overflowY: 'auto',
            paddingBottom: 'env(safe-area-inset-bottom)',
          }}
        >
          <div style={{ height: 4, width: 44, background: colors.border, borderRadius: 4, margin: '8px auto 0' }} />
          {body}
        </div>
      </>,
      document.body,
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
