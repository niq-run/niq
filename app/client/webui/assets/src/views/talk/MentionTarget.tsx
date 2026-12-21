// The `@worker` addressee label inside a message bubble. It carries the same
// affordances as the sender badge on the left of a row: a click mentions the
// worker into the input, and right-click / long-press opens the worker menu
// (details / show only this worker).
//
// It does not reuse WorkerBadge: a right-aligned bubble's label sits at the
// bubble's right edge, where the badge's floating tip would hang off-screen, and
// the `@` glyph itself is rendered by the row (the header reads "sender @ target").
import { useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import WorkerBadgeMenu from '../../components/worker/WorkerBadgeMenu'
import { chipKindStyle, chipNameStyle } from '../../components/talk/placeholderChipStyle'
import { useContextMenu, contextMenuElementStyle } from '../../hooks/useContextMenu'
import type { RowCtx } from './RowCtx'

export default function MentionTarget({ id, ctx }: { id: string; ctx: RowCtx }) {
  const { colors } = useTheme()
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const { humanId, isPartner, onMention, onOpenDetail, onAddFilter, onFocusWorker, displayName } = ctx
  // Only a mentionable partner answers a click with a mention; the human and
  // non-partner ids (e.g. a workspace target) are labels only.
  const mentionable = id !== humanId && isPartner(id) && !!onMention
  const hasMenu = !!(onOpenDetail || onAddFilter || onFocusWorker || onMention)
  // The Context tab is a reason-family feature; other targets (e.g. a niq link)
  // do not have one, so their menu omits the entry.
  const hasContextTab = ctx.isReason(id)
  const contextMenu = useContextMenu((pos) => { if (hasMenu) setMenu(pos) })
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
      onClick={onClick}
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
        // phrase and never reads like an inline @mention.
        display: 'inline-flex', alignItems: 'center', gap: 4,
        fontSize: fontSizes.sm, lineHeight: 1.35, whiteSpace: 'nowrap',
        color: colors.accent,
        cursor: mentionable || onOpenDetail ? 'pointer' : (hasMenu ? 'context-menu' : 'default'),
        ...contextMenuElementStyle,
      }}
    >
      <span style={chipKindStyle}>@</span>
      <span style={chipNameStyle}>{displayName(id)}</span>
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
