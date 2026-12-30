// Compact dropdown/popup menu anchored under a trigger. Thin adapter over the
// shared ContextMenu so hover, keyboard navigation, outside-click dismissal and
// mobile layout match the right-click menus.
import ContextMenu, { type ContextMenuItem } from './ContextMenu'

export interface PopupMenuItem extends ContextMenuItem {}

interface PopupMenuProps {
  // Trigger's horizontal centre and bottom edge (viewport coordinates): the
  // panel hangs centred under the control that opened it.
  x: number
  y: number
  items: PopupMenuItem[]
  // Optional non-interactive heading above the rows (for example "Switch
  // view"), keeping the rows themselves full-bleed at the panel edges.
  heading?: string
  onClose: () => void
  // Optional pointer hooks on the panel itself: a menu opened by hovering its
  // trigger stays open while the pointer is inside it.
  onMouseEnter?: () => void
  onMouseLeave?: () => void
  // Which way the panel grows from the trigger. 'down' (the default) hangs it
  // under the control and flips above only when there is no room; 'up' is for
  // triggers that sit on the window's bottom edge (the composer's action
  // row), where y is the trigger's TOP edge and the panel always grows up.
  direction?: 'down' | 'up'
  // Optional stacking level override (a menu opened over a popover must sit above it).
  zIndex?: number
  // Horizontal anchor: center (default) treats x as the trigger's centre,
  // 'right' aligns the panel's right edge to x (the trigger's right edge), and
  // 'left' aligns its left edge to x.
  align?: 'center' | 'right' | 'left'
  // Panel corner radius; defaults to the shared POPUP_RADIUS. Menus opened by
  // a compact split button pass the control radius so their corners match it.
  radius?: number | string
}

export default function PopupMenu(props: PopupMenuProps) {
  return <ContextMenu {...props} menuDataAttr="data-popup-menu" itemDataAttr="data-popup-idx" />
}
