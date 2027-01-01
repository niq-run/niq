import type { CSSProperties, MouseEvent as ReactMouseEvent, ReactNode } from 'react'
import { useContextMenu, contextMenuElementStyle, type ContextMenuPosition } from '../../hooks/useContextMenu'

interface ContextMenuSurfaceProps {
  // Trigger coordinates reported to onOpenMenu.
  onOpenMenu: (pos: ContextMenuPosition) => void
  style?: CSSProperties
  className?: string
  title?: string
  onClick?: () => void
  onMouseEnter?: () => void
  onMouseLeave?: (e: ReactMouseEvent<HTMLDivElement>) => void
  // Optional HTML5 drag-and-drop wiring (used to reorder pinned rows). Passed
  // straight through to the surface element.
  draggable?: boolean
  onDragStart?: (e: React.DragEvent<HTMLDivElement>) => void
  onDragOver?: (e: React.DragEvent<HTMLDivElement>) => void
  onDragEnd?: (e: React.DragEvent<HTMLDivElement>) => void
  onDrop?: (e: React.DragEvent<HTMLDivElement>) => void
  // Marks the row for the live-reorder code (FLIP + drag hit tests).
  rowId?: string
  // Unique key for this rendered row occurrence (the same worker can appear in
  // several workspace groups). Used for hover/focus/menu targeting.
  rowKey?: string
  // Marks a workspace group header for the group reorder code.
  groupId?: string
  // Optional hover-band key for non-worker rows (workspace/fold headers) so
  // SlidingRowHighlight can target them without claiming data-row-key.
  hoverKey?: string
  children: ReactNode
}

// A thin shell that grants its children a right-click (desktop) / long-press
// (mobile) context menu. The row content is passed through as `children`, and
// the gesture wiring (contextmenu + touch hold) plus the anti-text-selection
// styles are owned here so every call site behaves identically on phones.
export default function ContextMenuSurface({
  onOpenMenu, style, className, title, onClick, onMouseEnter, onMouseLeave,
  draggable, onDragStart, onDragOver, onDragEnd, onDrop, rowId, rowKey, groupId, hoverKey, children,
}: ContextMenuSurfaceProps) {
  const handlers = useContextMenu((pos) => onOpenMenu(pos))
  return (
    <div
      {...handlers}
      data-worker-row={rowId}
      data-row-key={rowKey}
      data-group-id={groupId}
      data-hover-key={hoverKey}
      className={className}
      title={title}
      onClick={onClick}
      onMouseEnter={onMouseEnter}
      onMouseLeave={onMouseLeave}
      draggable={draggable}
      onDragStart={onDragStart}
      onDragOver={onDragOver}
      onDragEnd={onDragEnd}
      onDrop={onDrop}
      style={style ? { ...style, ...contextMenuElementStyle } : { ...contextMenuElementStyle }}
    >
      {children}
    </div>
  )
}