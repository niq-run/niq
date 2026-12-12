// The speaker badge shown on rows and as the trailing run marker. Lives apart
// from rows.tsx because both rows and TalkView/StreamingTail use it directly.
import { useEffect, useRef, useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import WorkerBadgeMenu from '../../components/WorkerBadgeMenu'
import { useContextMenu, contextMenuElementStyle } from '../../hooks/useContextMenu'
import type { WorkerDetailTab } from '../../types'

// The mention gesture uses cmd on macOS and Ctrl on Windows/Linux; the hint
// says which one this platform actually accepts.
const IS_MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)

export default function WorkerBadge({ id, show, humanId, isReason, isPartner, onMention, onOpenDetail, onAddFilter, onFocusWorker, displayName, small }: {
  id: string
  show: boolean
  humanId: string
  isReason: (id: string) => boolean
  // isPartner (talk partner: reason / coding / niq) gates single-click
  // mention. Falls back to isReason when absent (older callers).
  isPartner?: (id: string) => boolean
  onMention?: (id: string, opts?: { selectTarget?: boolean }) => void
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void
  onAddFilter?: (id: string) => void
  onFocusWorker?: (id: string) => void
  displayName: (id?: string) => string
  // small renders a compact trailing marker (font ~sm) instead of the big
  // speaker badge — used for the bottom-right run footer.
  small?: boolean
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [hover, setHover] = useState(false)
  // ⌘/Ctrl held down: while the pointer rests on the badge, reveal the "@"
  // that marks the mention gesture. Tracked globally because the key usually
  // goes down before the pointer arrives (or while it already hovers).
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
  // Context menu position (right-click / long-press), or null.
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const hasMenu = !!(onOpenDetail || onAddFilter || onFocusWorker || onMention)
  const contextMenu = useContextMenu((pos) => { if (hasMenu) setMenu(pos) })
  const isHuman = id === humanId
  const partner = isPartner ? isPartner(id) : isReason(id)
  const mentionable = !isHuman && partner && !!onMention
  // Context tab deep link: only reason-family workers have one (their detail
  // panel's context.status view), so other partners keep the original menu.
  const hasContextTab = isReason(id)
  // Hover hint naming the two gestures the badge supports: details on click
  // and mention with the modifier held. The small footer marker drops it below
  // itself; the big speaker badge opens it to its right. The modifier is cmd on
  // macOS and Ctrl elsewhere, matching the click handler (metaKey/ctrlKey).
  const modLabel = IS_MAC ? 'cmd' : 'Ctrl'
  const tip = onOpenDetail && mentionable ? t('talk.badge.tip.detailMention', { mod: modLabel })
    : onOpenDetail ? t('talk.badge.tip.detail')
    : mentionable ? t('talk.badge.tip.mention', { mod: modLabel }) : ''
  // Mounted only while shown, so the badge's text stays just the name; kept
  // through a short fade-out so leaving the pointer does not snap it away.
  const [tipMounted, setTipMounted] = useState(false)
  const [tipVisible, setTipVisible] = useState(false)
  // Which side of a big badge the hint opens on: the right of a left-side
  // speaker, the left of a right-side one, so it never runs off the window.
  const [tipLeft, setTipLeft] = useState(false)
  const badgeRef = useRef<HTMLSpanElement>(null)
  useEffect(() => {
    if (hover && tip) {
      const r = badgeRef.current?.getBoundingClientRect()
      if (r) setTipLeft(r.left + r.width / 2 > window.innerWidth / 2)
      setTipMounted(true)
      const raf = requestAnimationFrame(() => setTipVisible(true))
      return () => cancelAnimationFrame(raf)
    }
    setTipVisible(false)
    if (!tip) { setTipMounted(false); return }
    const id = window.setTimeout(() => setTipMounted(false), 160)
    return () => window.clearTimeout(id)
  }, [hover, tip])
  if (!show) return null
  // One click opens the detail panel; ⌘/Ctrl+click mentions instead. Without a
  // detail handler the plain click falls back to mention, so a caller that only
  // wires mention keeps the old affordance.
  const onClick = (e: React.MouseEvent) => {
    e.stopPropagation()
    if ((e.metaKey || e.ctrlKey) && mentionable) { onMention?.(id, { selectTarget: true }); return }
    if (onOpenDetail) { onOpenDetail(id); return }
    if (mentionable) onMention?.(id)
  }
  return (
    <span
      ref={badgeRef}
      onClick={onClick}
      onContextMenu={(e) => { e.stopPropagation(); contextMenu.onContextMenu(e) }}
      onTouchStart={contextMenu.onTouchStart}
      onTouchMove={contextMenu.onTouchMove}
      onTouchEnd={contextMenu.onTouchEnd}
      onTouchCancel={contextMenu.onTouchCancel}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      className={mentionable ? 'badge-mention' : undefined}
      style={{
        cursor: mentionable || onOpenDetail ? 'pointer' : (hasMenu ? 'context-menu' : 'default'),
        fontSize: small ? fontSizes.sm : fontSizes.xxl,
        color: colors.accent,
        fontWeight: 'bold',
        fontFamily: 'monospace',
        position: 'relative',
        ...contextMenuElementStyle,
      }}
    >
      {mentionable && (
        <span style={{ display: 'inline-block', overflow: 'hidden', whiteSpace: 'nowrap', verticalAlign: 'bottom', maxWidth: hover && modDown ? '1ch' : 0, transition: 'max-width 0.18s' }}>@</span>
      )}
      {displayName(id)}
      {tip && tipMounted && (
        <span
          aria-hidden
          style={{
            position: 'absolute',
            ...(small
              ? { top: '100%', right: 0, marginTop: 6 }
              : tipLeft
                ? { right: '100%', top: '50%', transform: 'translateY(-50%)', marginRight: 8 }
                : { left: '100%', top: '50%', transform: 'translateY(-50%)', marginLeft: 8 }),
            zIndex: 320,
            padding: '3px 8px', borderRadius: 4, whiteSpace: 'nowrap', pointerEvents: 'none',
            background: colors.overlayBg, border: '1px solid ' + colors.border,
            boxShadow: '0 6px 18px rgba(0,0,0,0.3)',
            color: colors.textDim, fontSize: fontSizes.xs, fontWeight: 'normal',
            fontFamily: "system-ui, -apple-system, 'Segoe UI', Roboto, Arial, sans-serif",
            // Faded in on mount and out before unmount: hover reads as a
            // transition, not a pop.
            opacity: tipVisible ? 1 : 0,
            transition: 'opacity 0.15s ease',
          }}
        >
          {tip}
        </span>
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
