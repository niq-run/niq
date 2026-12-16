// UsageLabel: the small, dim context-usage line under a response (model ·
// occupancy · cache hit) and, in its compact form, a tool card's header.
//
// The model name is history, not a control: it records the model the round
// actually ran on, so switching lives in the composer's target chip instead.
// The occupancy and cache-hits part opens ContextUsagePanel, the breakdown
// behind the numbers.
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, useTheme } from '../theme'
import { useI18n } from '../i18n'
import { formatCompact, formatPercent, type UsageParts } from './talk-utils'
import ContextUsagePanel, { type UsageAnchor } from './ContextUsagePanel'
import TextButton from './TextButton'
import type { ProviderSelection, WorkerDetailTab } from '../types'
import { fetchWorkerProviders } from '../services/api'

// The worker's provider/model/effort answer, kept for the page's lifetime: the
// tip is a read-only glance, so one bus round trip per worker is enough (a
// provider switch shows on the next reload).
const providerCache = new Map<string, ProviderSelection>()

interface UsageLabelProps {
  usage: UsageParts
  // Phones trim the full label to its occupancy half (the token breakdown is a
  // tap away in the panel); the compact form is a single short link either way.
  isMobile: boolean
  compact?: boolean
  // The worker this round belongs to, and the detail opener. Both are needed for
  // the panel's jump into the worker's context tab; a label rendered outside a
  // conversation (a tool header) simply omits them.
  workerId?: string
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void
}

export default function UsageLabel({ usage, compact = false, workerId, onOpenDetail }: UsageLabelProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const meta = usage.meta
  const canOpen = !!meta?.breakdown?.length
  const [anchor, setAnchor] = useState<UsageAnchor | null>(null)
  // The model line's hover tip: where it is pinned (the name's bottom-left)
  // and what the worker answered. A round records only its model, so the
  // provider and thinking effort are asked of the worker; the tip opens with
  // all three rows already reserved and fills them in, so it never changes
  // height under the pointer.
  const [tipAt, setTipAt] = useState<{ left: number; top: number } | null>(null)
  // Faded in on open and out before unmount (the avatar hint's own timing), so
  // the tip reads as a transition rather than a pop.
  const [tipVisible, setTipVisible] = useState(false)
  const tipTimer = useRef(0)
  useEffect(() => () => window.clearTimeout(tipTimer.current), [])
  const [tipSel, setTipSel] = useState<ProviderSelection | null>(null)
  const [tipFailed, setTipFailed] = useState(false)
  useEffect(() => {
    if (!tipAt || !workerId) return
    const cached = providerCache.get(workerId)
    if (cached) { setTipSel(cached); return }
    const ac = new AbortController()
    fetchWorkerProviders(workerId, ac.signal)
      .then((res) => {
        if (ac.signal.aborted) return
        providerCache.set(workerId, res.current)
        setTipSel(res.current)
      })
      .catch(() => { if (!ac.signal.aborted) setTipFailed(true) })
    return () => ac.abort()
  }, [tipAt, workerId])
  // The tip is fixed to the viewport, so it closes as soon as the page moves
  // under it (scroll is captured: the talk scroller's own events do not
  // bubble).
  useEffect(() => {
    if (!tipAt) return
    const close = () => { setTipVisible(false); setTipAt(null) }
    window.addEventListener('wheel', close, { passive: true })
    window.addEventListener('scroll', close, true)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('wheel', close)
      window.removeEventListener('scroll', close, true)
      window.removeEventListener('resize', close)
    }
  }, [tipAt])

  const openContext = (e: React.MouseEvent<HTMLElement>) => {
    if (!canOpen) return
    e.stopPropagation()
    if (anchor) { setAnchor(null); return }
    const r = e.currentTarget.getBoundingClientRect()
    setAnchor({ left: r.left, right: r.right, top: r.top, bottom: r.bottom })
  }

  if (!usage.left && !usage.right) return null

  // Compact: one short "context N%" link, everything else in the panel.
  const compactText = !meta ? ''
    : meta.contextWindow > 0
      ? t('talk.usage.short', { pct: formatPercent(meta.contextPercent) })
      : t('talk.usage.shortTokens', { n: formatCompact(meta.total) })

  const ctxText = meta && meta.contextWindow > 0 ? formatPercent(meta.contextPercent) + '%' : ''
  const cacheText = meta?.cacheReported ? t('talk.usage.cacheRate', { pct: formatPercent(meta.cacheHitPercent) }) : ''

  return (
    <>
      <span
        // Marks the opener so the panel's outside-click handler does not treat
        // a tap on it as "dismiss" (that would close then immediately reopen).
        data-usage-label=""
        style={{
          display: 'inline-flex', flexWrap: 'wrap', justifyContent: 'flex-end', alignItems: 'center',
          columnGap: 8, rowGap: 2,
          fontSize: compact ? fontSizes.xs : fontSizes.sm, color: colors.textDimmed, userSelect: 'none',
          borderRadius: 4, padding: '1px 4px',
          minWidth: 0, flexShrink: 1,
          ...(compact ? { whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' } : null),
        }}
      >
        {compact ? (
          <span style={{ whiteSpace: 'nowrap' }}>{compactText}</span>
        ) : (
          <>
            {meta?.model && (
              // Same footprint as the TextButton bands around it, but inert:
              // this name is what the round ran on, not a switch. Hovering it
              // opens a small tip underneath with the provider, the model and
              // the thinking effort -- the model is the round's own record,
              // the other two are the worker's current answer.
              <span
                onMouseEnter={(e) => {
                  window.clearTimeout(tipTimer.current)
                  const r = e.currentTarget.getBoundingClientRect()
                  setTipSel(workerId ? providerCache.get(workerId) ?? null : null)
                  setTipFailed(false)
                  setTipAt({ left: r.left, top: r.bottom + 2 })
                  requestAnimationFrame(() => setTipVisible(true))
                }}
                onMouseLeave={() => {
                  setTipVisible(false)
                  tipTimer.current = window.setTimeout(() => setTipAt(null), 160)
                }}
                style={{
                  display: 'inline-flex', alignItems: 'center',
                  height: 24, padding: '0 8px', minWidth: 0,
                }}
              >
                <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {meta.model}
                </span>
              </span>
            )}
            {(ctxText || cacheText) && (
              <TextButton
                band
                disabled={!canOpen}
                onClick={openContext}
                title={canOpen ? t('talk.usage.tooltip') : t('talk.usage.tooltipPlain')}
                style={{ fontVariantNumeric: 'tabular-nums' }}
              >
                {[ctxText ? t('talk.usage.title') + ' ' + ctxText : '', cacheText].filter(Boolean).join(' \u00b7 ')}
              </TextButton>
            )}
          </>
        )}
      </span>
      {/* Portalled and pinned to the viewport: the tip must clear the composer
          and every other surface the card lives under, and a card low in the
          scroller would otherwise clip it. Values it does not have yet are
          reserved rows, never a later growth. */}
      {tipAt && meta && createPortal(
        <div style={{
          position: 'fixed', left: tipAt.left, top: tipAt.top, zIndex: 500,
          // The same surface as the avatar's hover hint: one tip language.
          background: colors.overlayBg, border: '1px solid ' + colors.border,
          borderRadius: 4, boxShadow: '0 6px 18px rgba(0,0,0,0.3)',
          padding: '5px 9px', pointerEvents: 'none',
          opacity: tipVisible ? 1 : 0, transition: 'opacity 0.15s ease',
          display: 'grid', gridTemplateColumns: 'auto auto', columnGap: 10, rowGap: 2,
          fontSize: fontSizes.xs, color: colors.textDim, whiteSpace: 'nowrap', textAlign: 'left',
        }}>
          {workerId && (<>
            <span style={{ color: colors.textDimmed }}>{t('wd.provider')}</span>
            <span>{tipSel?.provider || (tipFailed ? '\u2014' : '\u2026')}</span>
          </>)}
          <span style={{ color: colors.textDimmed }}>{t('wd.model')}</span>
          <span>{meta.model}</span>
          {workerId && (<>
            <span style={{ color: colors.textDimmed }}>{t('wd.effort')}</span>
            <span>{tipSel?.effort || (tipFailed ? '\u2014' : '\u2026')}</span>
          </>)}
        </div>,
        document.body,
      )}
      {anchor && meta && (
        <ContextUsagePanel
          meta={meta}
          anchor={anchor}
          align="center"
          onClose={() => setAnchor(null)}
          workerId={workerId}
          onOpenDetail={onOpenDetail}
        />
      )}
    </>
  )
}
