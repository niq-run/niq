// UsageLabel: the small, dim context-usage line under a response (model ·
// occupancy · cache hit) and, in its compact form, a tool card's header.
//
// The model name is history, not a control: it records the model the round
// actually ran on, so switching lives in the composer's target chip instead.
// The occupancy and cache-hits part opens ContextUsagePanel, the breakdown
// behind the numbers.
import { useEffect, useState } from 'react'
import { fontSizes, POPUP_RADIUS, useTheme } from '../theme'
import { useI18n } from '../i18n'
import { formatCompact, formatPercent, type UsageParts } from './talk-utils'
import ContextUsagePanel, { type UsageAnchor } from './ContextUsagePanel'
import TextButton from './TextButton'
import type { ProviderSelection, WorkerDetailTab } from '../types'
import { fetchWorkerProviders } from '../services/api'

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
  // The model line's hover tip. A round records only its model, so the
  // provider and thinking effort come from the worker itself, asked while the
  // tip is up (and dropped when it leaves).
  const [tip, setTip] = useState(false)
  const [tipSel, setTipSel] = useState<ProviderSelection | null>(null)
  useEffect(() => {
    if (!tip || !workerId) return
    const ac = new AbortController()
    fetchWorkerProviders(workerId, ac.signal)
      .then((res) => { if (!ac.signal.aborted) setTipSel(res.current) })
      .catch(() => { /* the tip keeps what it knows */ })
    return () => ac.abort()
  }, [tip, workerId])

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
                onMouseEnter={() => setTip(true)}
                onMouseLeave={() => setTip(false)}
                style={{
                  position: 'relative', display: 'inline-flex', alignItems: 'center',
                  height: 24, padding: '0 8px', minWidth: 0,
                }}
              >
                <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {meta.model}
                </span>
                {tip && (
                  <div style={{
                    position: 'absolute', top: '100%', left: 0, marginTop: 2, zIndex: 30,
                    background: colors.overlayBg, border: '1px solid ' + colors.border,
                    borderRadius: POPUP_RADIUS, boxShadow: '0 6px 20px rgba(0,0,0,0.28)',
                    padding: '6px 10px', pointerEvents: 'none',
                    display: 'grid', gridTemplateColumns: 'auto auto', columnGap: 10, rowGap: 2,
                    fontSize: fontSizes.xs, color: colors.text, whiteSpace: 'nowrap', textAlign: 'left',
                  }}>
                    {tipSel?.provider && (<>
                      <span style={{ color: colors.textDimmed }}>{t('wd.provider')}</span>
                      <span>{tipSel.provider}</span>
                    </>)}
                    <span style={{ color: colors.textDimmed }}>{t('wd.model')}</span>
                    <span>{meta.model}</span>
                    {tipSel?.effort && (<>
                      <span style={{ color: colors.textDimmed }}>{t('wd.effort')}</span>
                      <span>{tipSel.effort}</span>
                    </>)}
                  </div>
                )}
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
