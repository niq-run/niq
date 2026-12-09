// UsageLabel: the small, dim context-usage line that opens ContextUsagePanel.
//
// Two places share it: the trailing marker under a response (a round's whole
// label: window · occupancy · model, then the token halves), and the header of
// a tool card (compact: just the occupancy), because the calls a round
// dispatched came from that same LLM call — the round's accounting is reported
// on reason.end, right before those calls on the same trace.
import { useRef, useState } from 'react'
import { fontSizes, useTheme } from '../theme'
import { useI18n } from '../i18n'
import { formatCompact, formatPercent, type UsageParts } from './talk-utils'
import ContextUsagePanel, { type UsageAnchor } from './ContextUsagePanel'
import type { WorkerDetailTab } from '../types'

interface UsageLabelProps {
  usage: UsageParts
  // Phones trim the full label to its occupancy half (the token breakdown is a
  // tap away in the panel); the compact form is a single short link either way.
  isMobile: boolean
  compact?: boolean
  // The worker this round belongs to, and the detail opener. Both are needed for
  // the panel's jump into the worker's model tab; a label rendered outside a
  // conversation (a tool header) simply omits them.
  workerId?: string
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void
}

export default function UsageLabel({ usage, isMobile, compact = false, workerId, onOpenDetail }: UsageLabelProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const meta = usage.meta
  const canOpen = !!meta?.breakdown?.length
  const [anchor, setAnchor] = useState<UsageAnchor | null>(null)
  const ref = useRef<HTMLSpanElement>(null)

  const open = () => {
    const r = ref.current?.getBoundingClientRect()
    if (!r || !canOpen) return
    setAnchor({ left: r.left, right: r.right, top: r.top, bottom: r.bottom })
  }

  if (!usage.left && !usage.right) return null

  const hasLeft = !!usage.left
  const hasRight = !!usage.right
  // Compact: one short "context N%" link, the token halves left to the panel.
  const compactText = !meta ? ''
    : meta.contextWindow > 0
      ? t('talk.usage.short', { pct: formatPercent(meta.contextPercent) })
      : t('talk.usage.shortTokens', { n: formatCompact(meta.total) })

  return (
    <>
      <span
        ref={ref}
        // Marks the opener so the panel's outside-click handler does not treat
        // a tap on it as "dismiss" (that would close then immediately reopen).
        data-usage-label=""
        title={canOpen ? t('talk.usage.tooltip') : t('talk.usage.tooltipPlain')}
        className={canOpen ? 'btn-hover' : undefined}
        role={canOpen ? 'button' : undefined}
        onClick={canOpen ? (e) => { e.stopPropagation(); if (anchor) setAnchor(null); else open() } : undefined}
        style={{
          display: 'inline-flex', flexWrap: 'wrap', justifyContent: 'flex-end', alignItems: 'center',
          columnGap: 12, rowGap: 2,
          fontSize: fontSizes.xs, color: colors.textDimmed, userSelect: 'none',
          cursor: canOpen ? 'pointer' : undefined, borderRadius: 4, padding: '1px 4px',
          minWidth: 0, flexShrink: 1,
          ...(compact ? { whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' } : null),
        }}
      >
        {compact ? (
          <span style={{ whiteSpace: 'nowrap' }}>{compactText}</span>
        ) : (
          <>
            {hasLeft && (
              <span style={{ minWidth: 0, flexShrink: 1, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                {usage.left}
              </span>
            )}
            {hasRight && !isMobile && (
              <span style={{ minWidth: 0, flexShrink: 1, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                {usage.right}
              </span>
            )}
            {hasRight && isMobile && !hasLeft && (
              <span style={{ minWidth: 0, flexShrink: 1, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                {usage.right}
              </span>
            )}
          </>
        )}
      </span>
      {anchor && meta && (
        <ContextUsagePanel
          meta={meta}
          anchor={anchor}
          onClose={() => setAnchor(null)}
          workerId={workerId}
          onOpenDetail={onOpenDetail}
        />
      )}
    </>
  )
}
