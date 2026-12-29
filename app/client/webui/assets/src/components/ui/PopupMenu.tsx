import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS} from '../../theme'
import { useIsMobile } from '../../hooks/useIsMobile'
import Modal from './Modal'
import { scrollMenuRow } from '../../keyboard/menuKeys'
import { useMenuNavigation } from '../../keyboard/useMenuNavigation'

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
  // Keep the menu open after selecting this row (used for a nested chooser
  // such as the view switcher's workspace list).
  keepOpen?: boolean
}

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
  // a compact 4px split button can pass 4 so their corners match the trigger.
  radius?: number
}

// A short one-shot menu hanging under the control that opened it — the
// sidebar's "+" and a workspace group's dots both open one. It renders through
// a portal with fixed coordinates because the sidebar's frame clips its own
// overflow, sizes itself to its widest label (never a fixed width with dead
// space), and clamps into the viewport, flipping above the trigger when there is
// no room below. Closes on outside click and Escape.
export default function PopupMenu({ x, y, items, heading, onClose, onMouseEnter, onMouseLeave, direction = 'down', zIndex = 300, align = 'center', radius = POPUP_RADIUS }: PopupMenuProps) {
  const { colors } = useTheme()
  const isMobile = useIsMobile()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  const [activeRow, setActiveRow] = useState(0)
  const handleMenuKey = useMenuNavigation({
    count: items.length,
    current: activeRow,
    onCurrentChange: (i) => setActiveRow(i),
    enabled: (i) => !items[i]?.disabled,
    letters: true,
    getScroller: () => ref.current,
    getRow: (i) => ref.current?.querySelector<HTMLElement>(`[data-popup-idx="${i}"]`),
  })

  // Measure after mount: the panel sizes to its content, so its box is only
  // known once it is in the document.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const margin = 8
    const { width, height } = el.getBoundingClientRect()
    const anchorLeft = align === 'right' ? x - width : align === 'left' ? x : x - width / 2
    let left = Math.max(margin, Math.min(anchorLeft, window.innerWidth - width - margin))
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
  }, [x, y, items.length, heading, direction, align])

  // Keep the keyboard cursor on a real, enabled row as the list changes.
  useEffect(() => {
    setActiveRow((i) => {
      if (i >= 0 && i < items.length && !items[i].disabled) return i
      const first = items.findIndex((it) => !it.disabled)
      return first >= 0 ? first : 0
    })
  }, [items])

  // Keep the highlighted row inside the panel's scrolled viewport (layout
  // phase: scroll and highlight land in the same frame).
  useLayoutEffect(() => {
    if (!pos) return
    scrollMenuRow(ref.current, ref.current?.querySelector<HTMLElement>(`[data-popup-idx="${activeRow}"]`), 'nearest')
  }, [activeRow, pos])

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.altKey) return
      if (handleMenuKey(e)) {
        e.preventDefault()
        e.stopPropagation()
        return
      }
      if (e.ctrlKey) return
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        onClose()
        return
      }
      if (e.key === 'Enter') {
        const it = items[Math.min(Math.max(activeRow, 0), items.length - 1)]
        if (it && !it.disabled) {
          e.preventDefault()
          e.stopPropagation()
          it.onSelect?.()
          if (!it.keepOpen) onClose()
        }
      }
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [onClose, items, activeRow, handleMenuKey])

  if (isMobile) {
    return (
      <Modal onClose={onClose} padded={false} width={420} maxHeight="78vh" zIndex={zIndex} bodyStyle={{ paddingBottom: 'env(safe-area-inset-bottom)' }}>
        <div style={{ display: 'flex', flexDirection: 'column', paddingTop: 4 }}>
          {heading && (
            <div style={{
              padding: '8px 16px 4px', fontSize: fontSizes.xs, color: colors.textDimmed,
              whiteSpace: 'nowrap', userSelect: 'none',
            }}>
              {heading}
            </div>
          )}
          {items.map((item, i) => (
            <div
              key={item.label}
              className={item.disabled ? undefined : 'btn-hover'}
              title={item.title}
              onClick={item.disabled ? undefined : () => { item.onSelect?.(); if (!item.keepOpen) onClose() }}
              style={{
                display: 'flex', alignItems: 'baseline', gap: 14,
                padding: '14px 16px', cursor: item.disabled ? 'default' : 'pointer',
                fontSize: fontSizes.base,
                color: item.accent ? colors.accent : colors.text,
                opacity: item.disabled ? 0.55 : 1,
                whiteSpace: 'nowrap', userSelect: 'none',
                borderTop: i > 0 ? '1px solid ' + colors.border : undefined,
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
        </div>
      </Modal>
    )
  }

  return createPortal(
    <div
      ref={ref}
      data-popup-menu=""
      onClick={(e) => e.stopPropagation()}
      onMouseEnter={onMouseEnter}
      onMouseLeave={onMouseLeave}
      style={{
        position: 'fixed',
        left: pos?.left ?? 0,
        top: pos?.top ?? 0,
        zIndex,
        // Sized by the labels themselves; the cap only keeps a long single
        // label from pushing the panel off screen.
        width: 'max-content',
        maxWidth: 'calc(100vw - 16px)',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: radius,
        // No vertical padding: the first and last rows' hover bands reach the
        // panel's own edges (the rounding clips them, so no square corner).
        padding: 0,
        maxHeight: 'min(70vh, 360px)',
        overflowY: 'auto',
        overflowX: 'hidden',
        boxShadow: 'var(--niq-popup-shadow)',
        // Not painted until measured, so it never flashes at the origin.
        visibility: pos ? 'visible' : 'hidden',
      }}
    >
      {heading && (
        <div style={{
          padding: '7px 14px 4px', fontSize: fontSizes.xs, color: colors.textDimmed,
          whiteSpace: 'nowrap', userSelect: 'none', fontWeight: 500, letterSpacing: '0.2px',
        }}>
          {heading}
        </div>
      )}
      {items.map((item, i) => (
        <div
          key={item.label}
          data-popup-idx={i}
          className={item.disabled ? undefined : (i === activeRow ? undefined : 'btn-hover')}
          title={item.title}
          onMouseEnter={() => { if (!item.disabled) setActiveRow(i) }}
          onClick={item.disabled ? undefined : () => { item.onSelect?.(); if (!item.keepOpen) onClose() }}
          style={{
            display: 'flex', alignItems: 'baseline', gap: 14,
            padding: '6px 14px', cursor: item.disabled ? 'default' : 'pointer', fontSize: fontSizes.sm,
            color: item.accent ? colors.accent : colors.text,
            whiteSpace: 'nowrap', userSelect: 'none',
            background: i === activeRow && !item.disabled ? colors.bgLight : undefined,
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
