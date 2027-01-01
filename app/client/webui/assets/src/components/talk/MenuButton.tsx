// Shared toolbar menu button used by Mermaid blocks and markdown tables.
// Three visual variants share one interaction contract:
//   - split: primary action + hairline + arrow that opens the menu
//   - single: labelled button with a trailing chevron
//   - icon: square icon button
// Single menus open on hover anywhere over the button (the Mermaid export/copy
// control); split menus open on hover only over their dropdown arrow, so
// hovering the primary action does not cover it with a menu. Icon menus open on
// hover over the icon. Only mouse hover opens a menu: touch taps toggle via
// click (touch pointerenter would otherwise open and close in one tap). Menus
// are right-aligned to the trigger, share the control radius, and only one is open.
import { useCallback, useEffect, useRef, useState, type CSSProperties, type MouseEvent, type PointerEvent, type ReactNode } from 'react'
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
  // Default true: single/icon buttons open their menu on mouse hover.
  // Set false for click-only menus (e.g. a position chooser).
  openOnHover?: boolean
  // Solid fill behind the trigger (full-screen toolbars pass the canvas colour
  // so controls stay legible over the diagram); hover tints over it via .seg-tint.
  background?: string
  // Split controls can render as inline text actions with a trailing arrow
  // instead of the bordered pill (the reply header action row).
  textStyle?: boolean
  style?: CSSProperties
}

const CHEVRON = (
  <svg width="8" height="8" viewBox="0 0 8 8" fill="none" aria-hidden="true" style={{ display: 'block', flexShrink: 0 }}>
    <path d="M1.5 2.75 4 5.25l2.5-2.5" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
)

export default function MenuButton({
  colors, title, menuTitle, items, variant = 'split', label, labelColor, icon, disabled = false,
  onPrimary, triggerDataAttr, menuDataAttr = 'data-fullscreen-menu', menuZIndex = 300,
  openOnHover = true, background = 'transparent', textStyle = false, style,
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

  // Pointer events are the primary hover signal; keep a mouseenter fallback
  // for desktop shells where pointerenter is absent or reports no pointer
  // type. The timestamp debounces the same entry delivered by both events,
  // while touch taps (where hover media is false) never open on hover.
  const hoverSeenAtRef = useRef(0)
  const hoverOpen = (e: PointerEvent) => {
    hoverSeenAtRef.current = Date.now()
    if (e.pointerType === 'mouse') openMenu()
  }
  const hoverOpenFallback = () => {
    if (Date.now() - hoverSeenAtRef.current < 500) return
    if (typeof window !== 'undefined' && window.matchMedia && !window.matchMedia('(hover: hover)').matches) return
    openMenu()
  }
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

  // A solid toolbar fill keeps its opaque colour while hovered; the hover tint
  // is painted over it by .seg-tint's inset shadow instead of replacing it.
  const solid = background !== 'transparent'
  const triggerClass = 'btn-hover' + (solid ? ' seg-tint' : '')
  const triggerBg = (open: boolean) => (solid
    ? { backgroundColor: open ? colors.bgLight : background }
    : { background: open ? colors.bgLight : 'var(--btn-bg, transparent)' })
  const segment: CSSProperties = {
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    height: '100%', margin: 0, border: 'none', padding: 0,
    color: colors.textDim,
    fontFamily: 'inherit', fontSize: fontSizes.xs, lineHeight: 1,
    whiteSpace: 'nowrap', cursor: disabled ? 'default' : 'pointer', flexShrink: 0,
  }
  const dataAttr = (name?: string) => (name ? { [name]: '' } : null)
  const textSplit = variant === 'split' && textStyle

  return (
    <span
      ref={triggerRef}
      onMouseLeave={scheduleClose}
      style={{ display: 'inline-flex', alignItems: textSplit ? 'center' : 'stretch', flexShrink: 0, ...style }}
    >
      {variant === 'split' ? (
        <span style={{
          display: 'inline-flex', alignItems: textSplit ? 'center' : 'stretch', flexShrink: 0,
          boxSizing: 'border-box', height: textSplit ? 18 : 24,
          ...(textSplit
            ? { gap: 1 }
            : { border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)', overflow: 'hidden' }),
        }}>
          <button
            type="button"
            className={triggerClass}
            onClick={(e) => { closeMenu(); onPrimary?.(e) }}
            title={title}
            disabled={disabled}
            style={{
              ...segment,
              ...triggerBg(false),
              padding: textSplit ? '0 4px' : '0 8px',
              borderRadius: textSplit ? 'var(--niq-control-radius)' : undefined,
              color: labelColor ?? colors.textDim,
              opacity: disabled ? 0.6 : 1,
            }}
          >
            {label}
          </button>
          {!textSplit && <span aria-hidden="true" style={{ width: 1, flexShrink: 0, alignSelf: 'stretch', background: colors.border }} />}
          <button
            type="button"
            className={triggerClass}
            {...dataAttr(menuDataAttr)}
            aria-haspopup="menu"
            aria-expanded={open}
            onPointerEnter={openOnHover ? hoverOpen : undefined}
            onMouseEnter={openOnHover ? hoverOpenFallback : undefined}
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation()
              if (open) closeMenu()
              else openMenu()
            }}
            title={menuTitle ?? title}
            style={{
              ...segment, ...triggerBg(open),
              width: textSplit ? 16 : 22,
              borderRadius: textSplit ? 'var(--niq-control-radius)' : undefined,
              color: open ? colors.text : colors.textDim,
            }}
          >
            {CHEVRON}
          </button>
        </span>
      ) : (
        <button
          type="button"
          className={triggerClass}
          {...dataAttr(triggerDataAttr)}
          aria-haspopup="menu"
          aria-expanded={open}
          disabled={disabled}
          onPointerEnter={openOnHover && (variant === 'icon' || variant === 'single') ? hoverOpen : undefined}
          onMouseEnter={openOnHover && (variant === 'icon' || variant === 'single') ? hoverOpenFallback : undefined}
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
            ...triggerBg(open),
            height: 24, boxSizing: 'border-box',
            border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)',
            padding: variant === 'icon' ? 0 : '0 8px',
            width: variant === 'icon' ? 24 : undefined,
            gap: 4,
            color: open ? colors.text : (labelColor ?? colors.textDim),
            opacity: disabled ? 0.6 : 1,
          }}
        >
          {variant === 'icon' ? icon : (
            <>
              {label}
              <span
                aria-hidden="true"
                style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0 }}
              >
                {icon ?? CHEVRON}
              </span>
            </>
          )}
        </button>
      )}

      {open && (
        <PopupMenu
          x={anchor.x}
          y={anchor.y}
          align="right"
          radius="var(--niq-control-radius)"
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
