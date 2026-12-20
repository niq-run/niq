import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS } from '../../theme'

export interface PopupMenuItem {
  label: string
  onSelect?: () => void
  // Painted in accent: the menu's forward action, as opposed to a view jump.
  accent?: boolean
  // Optional right-aligned secondary value (a model name, a percentage): the
  // row reads "label   value" with the value dimmed.
  value?: string
  // Tooltip for the row.
  title?: string
  // An inert read-out row: no hover band, no click.
  disabled?: boolean
}

interface PopupMenuProps {
  // Trigger's horizontal centre and bottom edge (viewport coordinates): the
  // panel hangs centred under the control that opened it.
  x: number
  y: number
  items: PopupMenuItem[]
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
}

// A short one-shot menu hanging under the control that opened it — the
// sidebar's "+" and a workspace group's dots both open one. It renders through
// a portal with fixed coordinates because the sidebar's frame clips its own
// overflow, sizes itself to its widest label (never a fixed width with dead
// space), and clamps into the viewport, flipping above the trigger when there is
// no room below. Closes on outside click and Escape.
export default function PopupMenu({ x, y, items, onClose, onMouseEnter, onMouseLeave, direction = 'down' }: PopupMenuProps) {
  const { colors } = useTheme()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)

  // Measure after mount: the panel sizes to its content, so its box is only
  // known once it is in the document.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const margin = 8
    const { width, height } = el.getBoundingClientRect()
    let left = Math.max(margin, Math.min(x - width / 2, window.innerWidth - width - margin))
    // Centre on the trigger, but never let the panel's edge land ON the
    // sidebar's divider: a border coinciding with the divider reads as the panel
    // being clipped by it. Only a near-miss is nudged — a panel that clearly
    // spans the divider (opened from the list's right edge) stays centred.
    const host = document.querySelector('[data-sidebar-root]')
    if (host) {
      const divider = host.getBoundingClientRect().right
      if (Math.abs(left + width - divider) < 6) left = divider - width - margin
    }
    const below = y + 4
    const top = direction === 'up'
      ? Math.max(margin, y - height - 4)
      : below + height + margin > window.innerHeight
        ? Math.max(margin, y - height - 4)
        : below
    setPos({ left, top })
  }, [x, y, items.length, direction])

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [onClose])

  return createPortal(
    <div
      ref={ref}
      onClick={(e) => e.stopPropagation()}
      onMouseEnter={onMouseEnter}
      onMouseLeave={onMouseLeave}
      style={{
        position: 'fixed',
        left: pos?.left ?? 0,
        top: pos?.top ?? 0,
        zIndex: 300,
        // Sized by the labels themselves; the cap only keeps a long single
        // label from pushing the panel off screen.
        width: 'max-content',
        maxWidth: 'calc(100vw - 16px)',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS,
        // No vertical padding: the first and last rows' hover bands reach the
        // panel's own edges (the rounding clips them, so no square corner).
        padding: 0,
        overflow: 'hidden',
        boxShadow: 'var(--niq-popup-shadow)',
        // Not painted until measured, so it never flashes at the origin.
        visibility: pos ? 'visible' : 'hidden',
      }}
    >
      {items.map((item) => (
        <div
          key={item.label}
          className={item.disabled ? undefined : 'btn-hover'}
          title={item.title}
          onClick={item.disabled ? undefined : () => { item.onSelect?.(); onClose() }}
          style={{
            display: 'flex', alignItems: 'baseline', gap: 14,
            padding: '6px 14px', cursor: item.disabled ? 'default' : 'pointer', fontSize: fontSizes.sm,
            color: item.accent ? colors.accent : colors.text,
            whiteSpace: 'nowrap', userSelect: 'none',
          }}
        >
          <span>{item.label}</span>
          {item.value && (
            <span style={{ marginLeft: 'auto', color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>
              {item.value}
            </span>
          )}
        </div>
      ))}
    </div>,
    document.body,
  )
}
