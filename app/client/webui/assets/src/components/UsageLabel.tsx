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
  // The room this label may take in its row. When the model + occupancy text
  // does not fit, the whole line folds into one "…" button that opens the same
  // information as a small menu (model, context usage, cache hits). Omit it
  // where the label is not in a squeezed row (a tool header's compact form).
  availableWidth?: number
  // The worker this round belongs to, and the detail opener. Both are needed for
  // the panel's jump into the worker's context tab; a label rendered outside a
  // conversation (a tool header) simply omits them.
  workerId?: string
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void
}

// measureTextWidth is the canvas estimate behind the fold decision: the label's
// own text at the palette's fonts, so a long model name folds earlier than a
// short one instead of at a fixed breakpoint.
function measureTextWidth(text: string, size: number): number {
  if (!text) return 0
  if (typeof document === 'undefined') return text.length * size * 0.6
  const canvas = measureCanvas ?? (measureCanvas = document.createElement('canvas'))
  const ctx2d = canvas.getContext('2d')
  if (!ctx2d) return text.length * size * 0.6
  const family = getComputedStyle(document.body).fontFamily || 'system-ui, sans-serif'
  ctx2d.font = `${size}px ${family}`
  return ctx2d.measureText(text).width
}
let measureCanvas: HTMLCanvasElement | null = null

export default function UsageLabel({ usage, compact = false, availableWidth, workerId, onOpenDetail }: UsageLabelProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const meta = usage.meta
  const canOpen = !!meta?.breakdown?.length
  const [anchor, setAnchor] = useState<UsageAnchor | null>(null)
  const moreRef = useRef<HTMLSpanElement>(null)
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
  const ctxAction = [ctxText ? t('talk.usage.title') + ' ' + ctxText : '', cacheText].filter(Boolean).join(' \u00b7 ')

  // Fold the trailing metadata one item at a time as the row narrows, in
  // order of how little each earns its space: the cache figure first, then the
  // occupancy link, and the model name last. Whatever is folded moves into the
  // dots menu -- it never stays on the line -- and hovering the dots reveals
  // the folded values again (clicking pins the menu so the context row can be
  // opened).
  const dotsWidth = 28
  const modelWidth = meta?.model ? measureTextWidth(meta.model, fontSizes.sm) + 16 : 0
  const ctxFullWidth = ctxAction ? measureTextWidth(ctxAction, fontSizes.sm) + 16 : 0
  const partialAction = ctxText ? t('talk.usage.title') + ' ' + ctxText : ''
  const ctxPartialWidth = partialAction ? measureTextWidth(partialAction, fontSizes.sm) + 16 : 0
  // Fold order: only items that exist take a stage.
  const foldOrder: ('cache' | 'ctx' | 'model')[] = [
    ...(cacheText ? ['cache' as const] : []),
    ...(ctxAction ? ['ctx' as const] : []),
    ...(meta?.model ? ['model' as const] : []),
  ]
  const layoutFor = (k: number) => {
    const foldedKeys = foldOrder.slice(0, k)
    const modelShown = !!meta?.model && !foldedKeys.includes('model')
    const ctxShown = !!ctxAction && !foldedKeys.includes('ctx')
    const cacheShown = !!cacheText && !foldedKeys.includes('cache')
    const ctxLabel = ctxShown ? (cacheShown ? ctxAction : partialAction) : ''
    const pieces: number[] = []
    if (modelShown) pieces.push(modelWidth)
    if (ctxShown && ctxLabel) pieces.push(measureTextWidth(ctxLabel, fontSizes.sm) + 16)
    if (k > 0) pieces.push(dotsWidth)
    const width = pieces.reduce((a, b) => a + b, 0) + Math.max(0, pieces.length - 1) * 8 + 6
    return { foldedKeys, modelShown, ctxShown, cacheShown, ctxLabel, width }
  }
  let foldCount = 0
  if (!compact && availableWidth !== undefined && foldOrder.length > 0) {
    foldCount = foldOrder.length
    for (let k = 0; k <= foldOrder.length; k++) {
      if (availableWidth >= layoutFor(k).width) { foldCount = k; break }
    }
  }
  const layout = layoutFor(foldCount)
  const foldedKeys = layout.foldedKeys
  const foldedAnything = foldCount > 0
  // Hover reveals the menu; a click pins it. A short grace delay lets the
  // pointer travel from the dots into the menu itself.
  const [dotsAt, setDotsAt] = useState<UsageAnchor | null>(null)
  const [dotsHover, setDotsHover] = useState(false)
  const [dotsPinned, setDotsPinned] = useState(false)
  const dotsTimer = useRef(0)
  useEffect(() => () => window.clearTimeout(dotsTimer.current), [])
  const openDots = (el: HTMLElement) => {
    window.clearTimeout(dotsTimer.current)
    const r = el.getBoundingClientRect()
    setDotsAt({ left: r.left, right: r.right, top: r.top, bottom: r.bottom })
    setDotsHover(true)
  }
  const scheduleCloseDots = () => {
    window.clearTimeout(dotsTimer.current)
    dotsTimer.current = window.setTimeout(() => { setDotsHover(false); setDotsPinned(false) }, 260)
  }
  const dotsMenuShown = !!dotsAt && (dotsHover || dotsPinned)
  // Outside click / Escape / page movement dismisses the pinned menu too.
  useEffect(() => {
    if (!dotsMenuShown) return
    const onDown = (e: MouseEvent) => {
      const target = e.target as Element | null
      if (target?.closest?.('[data-usage-label]')) return
      setDotsPinned(false); setDotsHover(false)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') { setDotsPinned(false); setDotsHover(false) } }
    const onMove = () => { setDotsPinned(false); setDotsHover(false) }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    window.addEventListener('wheel', onMove, { passive: true })
    window.addEventListener('scroll', onMove, true)
    window.addEventListener('resize', onMove)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('wheel', onMove)
      window.removeEventListener('scroll', onMove, true)
      window.removeEventListener('resize', onMove)
    }
  }, [dotsMenuShown])

  const moreButton = (
    <span
      ref={moreRef}
      data-usage-label=""
      data-usage-more=""
      onMouseEnter={(e) => openDots(e.currentTarget)}
      onMouseLeave={scheduleCloseDots}
      style={{ display: 'inline-flex', alignItems: 'center', alignSelf: 'center', lineHeight: 1, minWidth: 0, flexShrink: 0 }}
    >
      <TextButton
        band
        title={t('talk.usage.more')}
        onClick={(e) => {
          e.stopPropagation()
          if (dotsPinned) { setDotsPinned(false); setDotsHover(false); return }
          openDots(e.currentTarget)
          setDotsPinned(true)
        }}
      >
        {/* Three drawn dots instead of the "…" glyph: the glyph sits on the
            text baseline and reads low, while these centre optically in the
            24px band. */}
        <span data-dots="" aria-hidden="true" style={{ display: 'inline-flex', alignItems: 'center', gap: 2 }}>
          {[0, 1, 2].map((i) => (
            <span key={i} style={{ width: 2.5, height: 2.5, borderRadius: '50%', background: 'currentColor' }} />
          ))}
        </span>
      </TextButton>
    </span>
  )
  const foldedHasModel = foldedKeys.includes('model') && !!meta?.model
  const foldedHasCtx = foldedKeys.includes('ctx') && !!ctxAction
  const foldedHasCache = foldedKeys.includes('cache') && !!cacheText
  const moreMenu = dotsMenuShown && dotsAt && meta && createPortal(
    <div
      data-usage-more-menu=""
      onMouseEnter={() => window.clearTimeout(dotsTimer.current)}
      onMouseLeave={scheduleCloseDots}
      onClick={(e) => e.stopPropagation()}
      style={{
        position: 'fixed',
        right: Math.max(8, window.innerWidth - dotsAt.right),
        top: dotsAt.bottom + 4,
        zIndex: 500, minWidth: 180, maxWidth: 320,
        background: colors.overlayBg, border: '1px solid ' + colors.border,
        borderRadius: 4, boxShadow: 'var(--niq-popup-shadow)',
        padding: '6px 0', fontSize: fontSizes.sm, color: colors.text,
      }}
    >
      {foldedHasModel && (
        <div style={{ display: 'flex', gap: 10, padding: '5px 12px', alignItems: 'baseline' }}>
          <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{t('wd.model')}</span>
          <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{meta.model}</span>
        </div>
      )}
      {foldedHasCtx && (
        <div
          className={canOpen ? 'btn-hover' : undefined}
          style={{ display: 'flex', gap: 10, padding: '5px 12px', alignItems: 'baseline', cursor: canOpen ? 'pointer' : 'default' }}
          onClick={(e) => {
            if (!canOpen) return
            e.stopPropagation()
            const r = e.currentTarget.getBoundingClientRect()
            setDotsPinned(false); setDotsHover(false)
            setAnchor({ left: r.left, right: r.right, top: r.top, bottom: r.bottom })
          }}
        >
          <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{t('talk.usage.title')}</span>
          <span style={{ fontVariantNumeric: 'tabular-nums' }}>{ctxText || '\u2014'}</span>
        </div>
      )}
      {foldedHasCache && (
        <div style={{ display: 'flex', gap: 10, padding: '5px 12px', alignItems: 'baseline' }}>
          <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{t('talk.usage.cache')}</span>
          <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatPercent(meta.cacheHitPercent)}%</span>
        </div>
      )}
    </div>,
    document.body,
  )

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
            {layout.modelShown && (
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
                  {meta!.model}
                </span>
              </span>
            )}
            {layout.ctxShown && layout.ctxLabel && (
              <TextButton
                band
                disabled={!canOpen}
                onClick={openContext}
                title={canOpen ? t('talk.usage.tooltip') : t('talk.usage.tooltipPlain')}
                style={{ fontVariantNumeric: 'tabular-nums' }}
              >
                {layout.ctxLabel}
              </TextButton>
            )}
            {foldedAnything && moreButton}
          </>
        )}
      </span>
      {moreMenu}
      {/* Portalled and pinned to the viewport: the tip must clear the composer
          and every other surface the card lives under, and a card low in the
          scroller would otherwise clip it. Values it does not have yet are
          reserved rows, never a later growth. */}
      {tipAt && meta && createPortal(
        <div style={{
          position: 'fixed', left: tipAt.left, top: tipAt.top, zIndex: 500,
          // The same surface as the avatar's hover hint: one tip language.
          background: colors.overlayBg, border: '1px solid ' + colors.border,
          borderRadius: 4, boxShadow: 'var(--niq-popup-shadow)',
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
