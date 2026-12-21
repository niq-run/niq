// The receiver name in the message bubble's `sender → receiver` header. It carries the same
// affordances as the sender badge on the left of a row: a click mentions the
// worker into the input, and right-click / long-press opens the worker menu
// (details / show only this worker).
//
// It does not reuse WorkerBadge: a right-aligned bubble's label sits at the
// bubble's right edge, where the badge's floating tip would hang off-screen, and
// the arrow between them is drawn inline here (the header reads "sender → target").
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import WorkerBadgeMenu from '../../components/worker/WorkerBadgeMenu'
import { chipNameStyle } from '../../components/talk/placeholderChipStyle'
import { useContextMenu, contextMenuElementStyle } from '../../hooks/useContextMenu'
import type { RowCtx } from './RowCtx'

// The mention gesture uses cmd on macOS and Ctrl on Windows/Linux; the hint
// says which one this platform actually accepts (same as WorkerBadge).
const IS_MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)

export default function MentionTarget({ id, ctx, arrow = true, bold = false }: { id: string; ctx: RowCtx; arrow?: boolean; bold?: boolean }) {
  const { colors } = useTheme()
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [hover, setHover] = useState(false)
  // ⌘/Ctrl held down: while the pointer rests on the label, reveal the "@"
  // that marks the mention gesture (same affordance as the avatar badge).
  // Tracked globally because the key usually goes down before the pointer
  // arrives, or while it is already hovering.
  const [modDown, setModDown] = useState(false)
  useEffect(() => {
    const set = (down: boolean) => (e: KeyboardEvent) => {
      if (e.key === 'Meta' || e.key === 'Control') setModDown(down)
    }
    const onDown = set(true)
    const onUp = set(false)
    const onBlur = () => setModDown(false)
    window.addEventListener('keydown', onDown)
    window.addEventListener('keyup', onUp)
    window.addEventListener('blur', onBlur)
    return () => {
      window.removeEventListener('keydown', onDown)
      window.removeEventListener('keyup', onUp)
      window.removeEventListener('blur', onBlur)
    }
  }, [])
  const { humanId, isPartner, onMention, onOpenDetail, onAddFilter, onFocusWorker, displayName, t } = ctx
  // Only a mentionable partner answers a click with a mention; the human and
  // non-partner ids (e.g. a workspace target) are labels only.
  const mentionable = id !== humanId && isPartner(id) && !!onMention
  const hasMenu = !!(onOpenDetail || onAddFilter || onFocusWorker || onMention)
  // The Context tab is a reason-family feature; other targets (e.g. a niq link)
  // do not have one, so their menu omits the entry.
  const hasContextTab = ctx.isReason(id)
  const contextMenu = useContextMenu((pos) => { if (hasMenu) setMenu(pos) })
  // Hover hint below the label: details on click, mention with the modifier
  // held. Same wording/visual language as WorkerBadge's small tip.
  const modLabel = IS_MAC ? 'cmd' : 'Ctrl'
  const tip = onOpenDetail && mentionable ? t('talk.badge.tip.detailMention', { mod: modLabel })
    : onOpenDetail ? t('talk.badge.tip.detail')
    : mentionable ? t('talk.badge.tip.mention', { mod: modLabel }) : ''
  const [tipMounted, setTipMounted] = useState(false)
  const [tipVisible, setTipVisible] = useState(false)
  // The tip is portaled to the viewport: inside a split pane its ancestor
  // scroller clips horizontal overflow at the pane edge, so a left-opening
  // hint on the right pane was cut off by the left pane instead of floating
  // above it. Fixed positioning also keeps it clear of stacking contexts.
  const [tipAt, setTipAt] = useState<{ top: number; left?: number; right?: number } | null>(null)
  const labelRef = useRef<HTMLSpanElement>(null)
  useEffect(() => {
    if (hover && tip) {
      const r = labelRef.current?.getBoundingClientRect()
      if (r) {
        setTipAt({
          top: r.bottom + 6,
          ...(r.left + r.width / 2 > window.innerWidth / 2
            ? { right: window.innerWidth - r.right }
            : { left: r.left }),
        })
      }
      setTipMounted(true)
      const raf = requestAnimationFrame(() => setTipVisible(true))
      return () => cancelAnimationFrame(raf)
    }
    setTipVisible(false)
    if (!tip) { setTipMounted(false); return }
    const id = window.setTimeout(() => setTipMounted(false), 160)
    return () => window.clearTimeout(id)
  }, [hover, tip])
  // A fixed tip would otherwise stay pinned while the transcript scrolls
  // under it; close it on the same gestures that move its anchor.
  useEffect(() => {
    if (!(hover && tip)) return
    const close = () => setHover(false)
    window.addEventListener('wheel', close, { passive: true })
    window.addEventListener('scroll', close, true)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('wheel', close)
      window.removeEventListener('scroll', close, true)
      window.removeEventListener('resize', close)
    }
  }, [hover, tip])
  // Same mapping as the sender badge: click opens details, ⌘/Ctrl+click
  // mentions, right-click opens the menu (which also offers mention).
  const onClick = (e: React.MouseEvent) => {
    e.stopPropagation()
    if ((e.metaKey || e.ctrlKey) && mentionable) { onMention?.(id); return }
    if (onOpenDetail) { onOpenDetail(id); return }
    if (mentionable) onMention?.(id)
  }

  return (
    <span
      ref={labelRef}
      onClick={onClick}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      onContextMenu={(e) => { e.stopPropagation(); contextMenu.onContextMenu(e) }}
      onTouchStart={contextMenu.onTouchStart}
      onTouchMove={contextMenu.onTouchMove}
      onTouchEnd={contextMenu.onTouchEnd}
      onTouchCancel={contextMenu.onTouchCancel}
      className={(mentionable ? 'badge-mention ' : '') + 'md-ref-chip mention-chip'}
      data-ref-kind="mention"
      style={{
        // Addressee label, not a mention placeholder: plain inline text with
        // no chip frame/background so "sender @ receiver" stays visually one
        // phrase and never reads like an inline @mention. Keep normal inline
        // baseline flow (no flex baseline override) so it sits on the same
        // horizontal line as the sender name and the mode label.
        position: 'relative',
        fontSize: fontSizes.sm, whiteSpace: 'nowrap',
        color: colors.accent,
        fontWeight: bold ? 'bold' : undefined,
        cursor: mentionable || onOpenDetail ? 'pointer' : (hasMenu ? 'context-menu' : 'default'),
        ...contextMenuElementStyle,
      }}
    >
      {arrow && (
        <svg
          aria-hidden="true"
          width="13"
          height="10"
          viewBox="0 0 13 10"
          fill="none"
          style={{
            display: 'inline-block', verticalAlign: 'middle', position: 'relative', top: '-0.12em',
            marginRight: 4, flexShrink: 0, color: colors.textDimmed,
          }}
        >
          <path d="M1 5h10M7.5 1.5L11 5l-3.5 3.5" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )}
      {mentionable && (
        <span
          aria-hidden="true"
          style={{
            display: 'inline-block', overflow: 'hidden', whiteSpace: 'nowrap', verticalAlign: 'bottom',
            maxWidth: hover && modDown ? '1.1em' : 0, transition: 'max-width 0.18s',
          }}
        >
          @
        </span>
      )}
      <span style={{ ...chipNameStyle, lineHeight: 'inherit' }}>{displayName(id)}</span>
      {tip && tipMounted && tipAt && createPortal(
        <span
          aria-hidden
          style={{
            position: 'fixed', top: tipAt.top,
            ...(tipAt.right != null ? { right: tipAt.right } : { left: tipAt.left }),
            zIndex: 500,
            padding: '3px 8px', borderRadius: 4, whiteSpace: 'nowrap', pointerEvents: 'none',
            background: colors.overlayBg, border: '1px solid ' + colors.border,
            boxShadow: 'var(--niq-popup-shadow)',
            color: colors.textDim, fontSize: fontSizes.xs, fontWeight: 'normal',
            fontFamily: "system-ui, -apple-system, 'Segoe UI', Roboto, Arial, sans-serif",
            opacity: tipVisible ? 1 : 0,
            transition: 'opacity 0.15s ease',
          }}
        >
          {tip}
        </span>,
        document.body,
      )}
      {menu && (
        <WorkerBadgeMenu
          x={menu.x}
          y={menu.y}
          workerId={id}
          onDetail={onOpenDetail ? () => onOpenDetail(id) : () => {}}
          onReadme={onOpenDetail ? () => onOpenDetail(id, 'readme') : undefined}
          onContext={onOpenDetail && hasContextTab ? () => onOpenDetail(id, 'context') : undefined}
          onMention={mentionable ? () => onMention?.(id) : undefined}
          onFocus={onFocusWorker ? () => onFocusWorker(id) : () => {}}
          onAddFilter={onAddFilter ? () => onAddFilter(id) : undefined}
          onClose={() => setMenu(null)}
        />
      )}
    </span>
  )
}
