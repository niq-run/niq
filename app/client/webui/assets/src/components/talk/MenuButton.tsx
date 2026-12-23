// Shared toolbar menu button used by Mermaid blocks and markdown tables.
// Three visual variants share one interaction contract:
//   - split: primary action + hairline + arrow that opens the menu
//   - single: labelled button with a trailing chevron
//   - icon: square icon button
// All menus open on hover (with a short grace period so the pointer can cross
// into the panel), also toggle on click for touch/keyboard users, sit 4px
// cornered and right-aligned to the trigger, and only one menu is open at once.
import { useCallback, useEffect, useRef, useState, type CSSProperties, type MouseEvent, type ReactNode } from 'react'
import { fontSizes, type Palette } from '../../theme'
import PopupMenu, { type PopupMenuItem } from '../ui/PopupMenu'
import { pushEscape } from '../ui/escapeStack'

let activeMenu: { owner: symbol; close: () => void } | null = null

export interface MenuButtonProps {
  colors: Palette
  title: string
  menuTitle?: string
  items: PopupMenuItem[]
  variant?: 'split' | 'single' | 'icon'
  label?: ReactNode
  labelColor?: string
  icon?: ReactNode
  disabled?: boolean
  onPrimary?: (e: MouseEvent<HTMLButtonElement>) => void
  triggerDataAttr?: string
  menuDataAttr?: string
  menuZIndex?: number
  style?: CSSProperties
}

const CHEVRON = (
  <svg width="8" height="8" viewBox="0 0 8 8" fill="none" aria-hidden="true" style={{ display: 'block', flexShrink: 0 }}>
    <path d="M1.5 2.75 4 5.25l2.5-2.5" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
)

export default function MenuButton({
  colors, title, menuTitle, items, variant = 'split', label, labelColor, icon, disabled = false,
  onPrimary, triggerDataAttr, menuDataAttr = 'data-fullscreen-menu', menuZIndex = 300, style,
}: MenuButtonProps) {
  const ownerRef = useRef(Symbol('menu-button'))
  const triggerRef = useRef<HTMLSpanElement>(null)
  const closeTimerRef = useRef<number | undefined>(undefined)
  const [open, setOpen] = useState(false)
  const [anchor, setAnchor] = useState<{ x: number; y: number }>({ x: 0, y: 0 })

  const closeMenu = useCallback(() => {
    window.clearTimeout(closeTimerRef.current)
    setOpen(false)
    if (activeMenu?.owner === ownerRef.current) activeMenu = null
  }, [])
  const closeRef = useRef(closeMenu)
  closeRef.current = closeMenu

  const openMenu = useCallback(() => {
    if (disabled) return
    const el = triggerRef.current
    if (!el) return
    window.clearTimeout(closeTimerRef.current)
    if (activeMenu && activeMenu.owner !== ownerRef.current) activeMenu.close()
    const rect = el.getBoundingClientRect()
    setAnchor({ x: rect.right, y: rect.bottom })
    setOpen(true)
    activeMenu = { owner: ownerRef.current, close: closeRef.current }
  }, [disabled])

  const keepOpen = () => { if (open) window.clearTimeout(closeTimerRef.current) }
  const scheduleClose = () => {
    window.clearTimeout(closeTimerRef.current)
    closeTimerRef.current = window.setTimeout(() => closeRef.current(), 160)
  }

  useEffect(() => {
    if (disabled) closeMenu()
  }, [disabled, closeMenu])

  useEffect(() => {
    if (!open) return
    return pushEscape(closeMenu)
  }, [open, closeMenu])

  useEffect(() => () => {
    window.clearTimeout(closeTimerRef.current)
    if (activeMenu?.owner === ownerRef.current) activeMenu = null
  }, [])

  const segment: CSSProperties = {
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    height: '100%', margin: 0, border: 'none', padding: 0,
    background: 'var(--btn-bg, transparent)', color: colors.textDim,
    fontFamily: 'inherit', fontSize: fontSizes.xs, lineHeight: 1,
    whiteSpace: 'nowrap', cursor: disabled ? 'default' : 'pointer', flexShrink: 0,
  }
  const dataAttr = (name?: string) => (name ? { [name]: '' } : null)

  return (
    <span
      ref={triggerRef}
      onMouseEnter={openMenu}
      onMouseLeave={scheduleClose}
      style={{ display: 'inline-flex', alignItems: 'stretch', flexShrink: 0, ...style }}
    >
      {variant === 'split' ? (
        <span style={{
          display: 'inline-flex', alignItems: 'stretch', flexShrink: 0,
          boxSizing: 'border-box', height: 24,
          border: '1px solid ' + colors.border, borderRadius: 4,
          overflow: 'hidden',
        }}>
          <button
            type="button"
            className="btn-hover"
            onClick={(e) => { closeMenu(); onPrimary?.(e) }}
            title={title}
            disabled={disabled}
            style={{ ...segment, padding: '0 8px', color: labelColor ?? colors.textDim, opacity: disabled ? 0.6 : 1 }}
          >
            {label}
          </button>
          <span aria-hidden="true" style={{ width: 1, flexShrink: 0, alignSelf: 'stretch', background: colors.border }} />
          <button
            type="button"
            className="btn-hover"
            {...dataAttr(menuDataAttr)}
            aria-haspopup="menu"
            aria-expanded={open}
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation()
              if (open) closeMenu()
              else openMenu()
            }}
            title={menuTitle ?? title}
            style={{
              ...segment, width: 22,
              background: open ? colors.bgLight : 'var(--btn-bg, transparent)',
              color: open ? colors.text : colors.textDim,
            }}
          >
            {CHEVRON}
          </button>
        </span>
      ) : (
        <button
          type="button"
          className="btn-hover"
          {...dataAttr(triggerDataAttr)}
          aria-haspopup="menu"
          aria-expanded={open}
          disabled={disabled}
          onMouseDown={(e) => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation()
            if (disabled) return
            if (open) closeMenu()
            else openMenu()
          }}
          title={title}
          style={{
            ...segment,
            height: 24, boxSizing: 'border-box',
            border: '1px solid ' + colors.border, borderRadius: 4,
            padding: variant === 'icon' ? 0 : '0 8px',
            width: variant === 'icon' ? 24 : undefined,
            gap: 4,
            color: open ? colors.text : (labelColor ?? colors.textDim),
            background: open ? colors.bgLight : 'var(--btn-bg, transparent)',
            opacity: disabled ? 0.6 : 1,
          }}
        >
          {variant === 'icon' ? icon : <>{label}{icon ?? CHEVRON}</>}
        </button>
      )}

      {open && (
        <PopupMenu
          x={anchor.x}
          y={anchor.y}
          align="right"
          radius={4}
          items={items}
          onMouseEnter={keepOpen}
          onMouseLeave={scheduleClose}
          onClose={closeMenu}
          zIndex={menuZIndex}
        />
      )}
    </span>
  )
}
