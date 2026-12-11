// The speaker badge shown on rows and as the trailing run marker. Lives apart
// from rows.tsx because both rows and TalkView/StreamingTail use it directly.
import { useEffect, useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import WorkerBadgeMenu from '../../components/WorkerBadgeMenu'
import { useContextMenu, contextMenuElementStyle } from '../../hooks/useContextMenu'
import type { WorkerDetailTab } from '../../types'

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
  if (!show) return null
  const isHuman = id === humanId
  const partner = isPartner ? isPartner(id) : isReason(id)
  const mentionable = !isHuman && partner && !!onMention
  // Context tab deep link: only reason-family workers have one (their detail
  // panel's context.status view), so other partners keep the original menu.
  const hasContextTab = isReason(id)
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
        ...contextMenuElementStyle,
      }}
    >
      {mentionable && (
        <span style={{ display: 'inline-block', overflow: 'hidden', whiteSpace: 'nowrap', verticalAlign: 'bottom', maxWidth: hover && modDown ? '1ch' : 0, transition: 'max-width 0.18s' }}>@</span>
      )}
      {displayName(id)}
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
