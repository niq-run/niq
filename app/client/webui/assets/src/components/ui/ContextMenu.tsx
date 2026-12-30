// Shared floating action/context menu.
//
// Every right-click menu and compact dropdown (the header view switcher, the
// split button's new-split menu, the sidebar worker row menu, the talk badge
// menu and the existing PopupMenu callers) renders through this panel so hover,
// keyboard navigation, positioning and outside-click dismissal stay identical.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useIsMobile } from '../../hooks/useIsMobile'
import Modal from './Modal'
import { scrollMenuRow } from '../../keyboard/menuKeys'
import { useMenuNavigation } from '../../keyboard/useMenuNavigation'
import { lastInputModality } from '../../services/inputModality'

export interface ContextMenuItem {
  // Optional stable key; defaults to the label + index.
  key?: string
  label: string
  onSelect?: () => void
  accent?: boolean
  value?: string
  title?: string
  disabled?: boolean
  // Keep the menu open after selecting this row (used by nested choosers such
  // as the view switcher's workspace list).
  keepOpen?: boolean
  // Muted secondary action (e.g. sleep/wake in the worker menu).
  dim?: boolean
}

export interface ContextMenuProps {
  x: number
  y: number
  items: ContextMenuItem[]
  onClose: () => void
  // Optional non-interactive heading above the rows.
  heading?: string
  // Mobile modal title. When omitted the heading (if any) is shown in the body.
  mobileTitle?: string
  onMouseEnter?: () => void
  onMouseLeave?: () => void
  // 'down' hangs the menu under y; 'up' treats y as the trigger's top edge.
  direction?: 'down' | 'up'
  zIndex?: number
  // Horizontal anchor for trigger menus: center (default), right or left edge.
  align?: 'center' | 'right' | 'left'
  // 'trigger' anchors to a control; 'point' puts the top-left at the cursor
  // (right-click position), flipping above when there is no room below.
  anchor?: 'trigger' | 'point'
  radius?: number | string
  itemPadding?: string
  // Optional marker attribute written on every row (kept for e2e selectors).
  itemDataAttr?: string
  // Optional marker attribute written on the desktop panel.
  menuDataAttr?: string
  mobileWidth?: number
  mobileMaxHeight?: string
  mobileBodyStyle?: CSSProperties
  mobileHeaderBorder?: boolean
}

// Only one shared floating menu is open at a time. Opening a second one closes
// the first, even when its trigger intentionally ignores the outside-click
// listener so its own click can toggle it closed.
let activeMenuClose: (() => void) | null = null

// Controls that open/close a menu with their own click carry this marker
// (`data-context-menu-trigger`) or aria-haspopup="menu"; the capture listener
// skips them so the trigger's toggle handler stays authoritative.
const TRIGGER_SELECTOR = '[data-context-menu-trigger], [aria-haspopup="menu"]'

export default function ContextMenu({
  x, y, items, onClose, heading, mobileTitle, onMouseEnter, onMouseLeave,
  direction = 'down', zIndex = 300, align = 'center', anchor = 'trigger', radius = POPUP_RADIUS,
  itemPadding = '6px 14px', itemDataAttr, menuDataAttr,
  mobileWidth = 420, mobileMaxHeight = '78vh', mobileBodyStyle, mobileHeaderBorder,
}: ContextMenuProps) {
  const { colors } = useTheme()
  const isMobile = useIsMobile()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  // -1 = no row highlighted yet (pointer-opened menus until hover/arrow keys).
  const [activeRow, setActiveRow] = useState(-1)
  const keyboardOpened = useRef(lastInputModality() === 'keyboard').current
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const itemAttr = itemDataAttr ?? 'data-context-menu-idx'

  const handleMenuKey = useMenuNavigation({
    count: items.length,
    current: activeRow,
    onCurrentChange: (i) => setActiveRow(i),
    enabled: (i) => !items[i]?.disabled,
    letters: true,
    getScroller: () => ref.current,
    getRow: (i) => ref.current?.querySelector<HTMLElement>(`[${itemAttr}="${i}"]`),
  })

  // Register as the one open menu; opening another one dismisses this one.
  useEffect(() => {
    const close = () => closeRef.current()
    const previous = activeMenuClose
    activeMenuClose = close
    if (previous && previous !== close) previous()
    return () => {
      if (activeMenuClose === close) activeMenuClose = null
    }
  }, [])

  // Measure after mount: the panel sizes to its content, so its box is only
  // known once it is in the document.
  useLayoutEffect(() => {
    if (isMobile) return
    const el = ref.current
    if (!el) return
    const margin = 8
    const { width, height } = el.getBoundingClientRect()
    let left: number
    let top: number
    if (anchor === 'point') {
      left = Math.max(margin, Math.min(x, window.innerWidth - width - margin))
      top = y + height + margin > window.innerHeight
        ? Math.max(margin, y - height - 4)
        : y + 4
    } else {
      const anchorLeft = align === 'right' ? x - width : align === 'left' ? x : x - width / 2
      left = Math.max(margin, Math.min(anchorLeft, window.innerWidth - width - margin))
      // Centre on the trigger, but never let the panel's edge land ON the
      // sidebar's divider: a border coinciding with the divider reads as the
      // panel being clipped by it. Only a near-miss is nudged.
      const host = document.querySelector('[data-sidebar-root]')
      if (host) {
        const divider = host.getBoundingClientRect().right
        if (Math.abs(left + width - divider) < 6) left = divider - width - margin
      }
      top = direction === 'up'
        ? Math.max(margin, y - height - 4)
        : y + 4 + height + margin > window.innerHeight
          ? Math.max(margin, y - height - 4)
          : y + 4
    }
    setPos({ left, top })
  }, [x, y, items.length, heading, direction, align, anchor, isMobile])

  // Keep the keyboard cursor on a real, enabled row as the list changes.
  // Pointer-opened menus start unselected and stay that way until the pointer
  // hovers a row or the keyboard moves the cursor.
  useEffect(() => {
    setActiveRow((i) => {
      if (i >= 0 && i < items.length && !items[i].disabled) return i
      if (!keyboardOpened) return -1
      return items.findIndex((it) => !it.disabled)
    })
  }, [items, keyboardOpened])

  // Keep the highlighted row inside the panel's scrolled viewport.
  useLayoutEffect(() => {
    if (!pos || activeRow < 0) return
    scrollMenuRow(ref.current, ref.current?.querySelector<HTMLElement>(`[${itemAttr}="${activeRow}"]`), 'nearest')
  }, [activeRow, pos, itemAttr])

  useEffect(() => {
    if (isMobile) return
    const close = () => closeRef.current()
    const onDown = (e: MouseEvent) => {
      const target = e.target as Element | null
      if (ref.current?.contains(target as Node)) return
      // A menu trigger owns its own toggle click; otherwise a click on a
      // sibling trigger would close and immediately reopen in the same click.
      if (target?.closest?.(TRIGGER_SELECTOR)) return
      close()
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
        close()
        return
      }
      if (e.key === 'Enter' && activeRow >= 0) {
        const it = items[Math.min(activeRow, items.length - 1)]
        if (it && !it.disabled) {
          e.preventDefault()
          e.stopPropagation()
          it.onSelect?.()
          if (!it.keepOpen) close()
        }
      }
    }
    // Capture phase so controls that stop mousedown propagation (sidebar dots,
    // row action buttons, ...) still dismiss the menu when clicked outside it.
    document.addEventListener('mousedown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [activeRow, items, handleMenuKey, isMobile, itemAttr])

  if (isMobile) {
    const body = (
      <div style={{ display: 'flex', flexDirection: 'column', paddingTop: mobileTitle ? 0 : 4 }}>
        {heading && !mobileTitle && (
          <div style={{
            padding: '8px 16px 4px', fontSize: fontSizes.xs, color: colors.textDimmed,
            whiteSpace: 'nowrap', userSelect: 'none',
          }}>
            {heading}
          </div>
        )}
        {items.map((item, i) => (
          <div
            key={item.key ?? `${item.label}:${i}`}
            {...{ [itemAttr]: i }}
            className={item.disabled ? undefined : 'btn-hover'}
            title={item.title}
            onClick={item.disabled ? undefined : () => { item.onSelect?.(); if (!item.keepOpen) onClose() }}
            style={{
              display: 'flex', alignItems: 'baseline', gap: 14,
              padding: '14px 16px', cursor: item.disabled ? 'default' : 'pointer',
              fontSize: fontSizes.base,
              color: item.accent ? colors.accent : item.dim ? colors.textDim : colors.text,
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
    )
    return (
      <Modal
        onClose={onClose}
        title={mobileTitle}
        headerBorder={mobileHeaderBorder ?? !!mobileTitle}
        width={mobileWidth}
        maxHeight={mobileMaxHeight}
        padded={false}
        zIndex={zIndex + 100}
        bodyStyle={mobileBodyStyle}
      >
        {body}
      </Modal>
    )
  }

  return createPortal(
    <div
      ref={ref}
      {...(menuDataAttr ? { [menuDataAttr]: '' } : { 'data-context-menu': '' })}
      onClick={(e) => e.stopPropagation()}
      onMouseEnter={onMouseEnter}
      onMouseLeave={onMouseLeave}
      style={{
        position: 'fixed',
        left: pos?.left ?? 0,
        top: pos?.top ?? 0,
        zIndex,
        // Sized by labels, capped so a long entry cannot push past the viewport.
        width: 'max-content',
        maxWidth: 'calc(100vw - 16px)',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: radius,
        // No vertical padding so the first/last row hover bands reach the
        // panel edges (rounding clips them).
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
          key={item.key ?? `${item.label}:${i}`}
          {...{ [itemAttr]: i }}
          title={item.title}
          className={item.disabled ? undefined : (i === activeRow ? 'btn-hover is-active' : 'btn-hover')}
          onMouseEnter={() => { if (!item.disabled) setActiveRow(i) }}
          onClick={item.disabled ? undefined : () => { item.onSelect?.(); if (!item.keepOpen) onClose() }}
          style={{
            display: 'flex', alignItems: 'baseline', gap: 14,
            padding: itemPadding, cursor: item.disabled ? 'default' : 'pointer', fontSize: fontSizes.sm,
            color: item.accent ? colors.accent : item.dim ? colors.textDim : colors.text,
            opacity: item.disabled ? 0.55 : 1,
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
