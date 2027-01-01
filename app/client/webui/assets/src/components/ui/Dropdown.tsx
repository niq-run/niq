import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import { useIsMobile } from '../../hooks/useIsMobile'
import { MODAL_RADIUS } from './Modal'
import { CONTROL_H, COMPACT_CONTROL_H } from './Form'
import CheckBox from '../CheckBox'
import FadeText from './FadeText'
import { reactMenuMoveDelta, menuPageDelta, asMenuKeyEvent, scrollMenuRow } from '../../keyboard/menuKeys'
import { useMenuNavigation } from '../../keyboard/useMenuNavigation'
import MenuSearchInput from './MenuSearchInput'
import MenuListScroller from './MenuListScroller'
import { lastInputModality } from '../../services/inputModality'

// One option. `label` is what the row (and the trigger) shows; a plain string
// option is normalized to { value, label: value }.
export interface DropdownOption<T extends string = string> {
  value: T
  label?: ReactNode
  title?: string
  disabled?: boolean
  // Center the label and omit the trailing check column (action rows such as
  // "load more").
  align?: 'left' | 'center'
  // Keep the panel open after picking this row (opening a nested list/page or
  // toggling a per-row action). The caller typically handles the value itself.
  keepOpen?: boolean
  // Optional trailing control rendered inside the row (before the check mark).
  // Clicks on it are ignored by the row pick handler; give the control its own
  // handler and data-dd-action wrapper so it does not select the option.
  action?: ReactNode
  // Optional side flyout options: hovering/clicking the row opens them in a
  // second panel beside the main dropdown without replacing the main list.
  submenu?: ReadonlyArray<DropdownOptionInput<T>>
}

export type DropdownOptionInput<T extends string = string> = T | DropdownOption<T>

// 'field' is a form control: page background, input padding, text in the normal
// text colour. 'compact' is the smaller filter box, where the chosen value is
// tinted with the accent.
export type DropdownSize = 'field' | 'compact'

interface DropdownProps<T extends string = string> {
  options: ReadonlyArray<DropdownOptionInput<T>>
  // Single selection. An empty string means "nothing chosen" (the placeholder
  // shows).
  value?: T
  onChange?: (v: T) => void
  // Multi selection: pass `values` + `onToggle`. The panel stays open while
  // toggling, and each row carries a checkbox.
  values?: T[]
  onToggle?: (v: T) => void
  multiple?: boolean
  // A clear row at the top of the panel. Single clears to '', multi calls
  // onClear.
  allowClear?: boolean
  clearLabel?: string
  onClear?: () => void
  placeholder?: string
  // Custom rendering of a value, used by the trigger and the rows (e.g. `#tag`).
  render?: (v: T) => ReactNode
  // A quiet label inside the trigger, before the value.
  prefix?: string
  // Replace the whole trigger content (the tag filter's "标签: 2").
  renderTrigger?: () => ReactNode
  size?: DropdownSize
  disabled?: boolean
  title?: string
  // Styling of the trigger box (size, background, border overrides).
  style?: CSSProperties
  // Optional class on the trigger (e.g. btn-hover for a bare text button).
  triggerClassName?: string
  // Hide the trailing chevron when the caller supplies its own affordance.
  hideChevron?: boolean
  // Styling of the wrapper that owns the trigger's footprint in the layout
  // (width, flex). Kept apart from `style` because a trigger with its own width
  // (a 280px field in a card) still needs the wrapper to shrink to it, and the
  // panel measures the trigger, not the wrapper.
  containerStyle?: CSSProperties
  panelWidth?: number
  // Size the panel to the widest option/clear label instead of the trigger,
  // so a short selected value does not truncate the rest of the list.
  panelFitContent?: boolean
  // Preferred panel height. The panel still shrinks to the room on the side it
  // opens toward, so a big cap never pushes it off screen.
  maxHeight?: number
  // A filter box at the top of the panel: type to narrow the options by value
  // or label (case-insensitive). The rows scroll under it.
  searchable?: boolean
  searchPlaceholder?: string
  ariaLabel?: string
  // Custom panel body, replacing the option rows. The trigger, the placement
  // and the outside-click/Escape closing stay Dropdown's, so a richer filter
  // (a mode switch above a list) keeps the standard behaviour. `close` closes
  // the panel after a pick.
  panelContent?: (close: () => void) => ReactNode
  // Reports the panel's open state so callers can reset a nested page/query
  // when the popup closes.
  onOpenChange?: (open: boolean) => void
}

// Drawn check mark matching the star action's 13px SVG box: using the same
// geometric centre for both keeps the check and star on one horizontal line
// instead of relying on a font glyph's baseline.
function CheckIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" aria-hidden="true" style={{ display: 'block', flexShrink: 0 }}>
      <path
        d="M3.1 8.2 6.3 11.4 13 4.6"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  )
}

// The panel's preferred height, and the minimum room it needs below the trigger
// before it prefers opening upward instead.
const PANEL_MAX_H = 220
const PANEL_MIN_H = 80
// A small gap keeps the panel's shadow outside it: a panel flush against its
// trigger has nowhere for the shadow to fall, which reads as an inner shadow.
const PANEL_GAP = 3

interface PanelPos {
  left: number
  width: number
  // Opening upward anchors the panel's bottom edge to the trigger, so a short
  // list still sits flush against it.
  up: boolean
  top?: number
  bottom?: number
  maxHeight: number
  // The panel is portaled to the body, so it needs an explicit stack level: one
  // above the dialog it was opened from, or the dialog's backdrop covers it.
  z: number
}

// Dropdown is the app's one select control: the trigger box, the portaled panel
// and the option rows are declared here so every dropdown in the app — the
// worker filters, the provider/model switches, the tag filter and the plain
// form selects — shares one shape, one hover treatment and one positioning
// rule.
//
// The panel renders in a portal with viewport-fixed coordinates rather than as
// an absolute child: a dialog or drawer clips its content, so an in-flow panel
// lost its tail behind the edge. Inside a dialog the panel is clamped to the
// dialog's own box and stacked two levels above its card; elsewhere the window
// is the boundary.
export default function Dropdown<T extends string = string>({
  options,
  value,
  onChange,
  values,
  onToggle,
  multiple = false,
  allowClear = false,
  clearLabel,
  onClear,
  placeholder = '',
  render,
  prefix,
  renderTrigger,
  size = 'compact',
  disabled = false,
  title,
  style,
  triggerClassName,
  hideChevron = false,
  containerStyle,
  panelWidth,
  panelFitContent = false,
  maxHeight = PANEL_MAX_H,
  searchable = false,
  searchPlaceholder,
  ariaLabel,
  panelContent,
  onOpenChange,
}: DropdownProps<T>) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const opts: DropdownOption<T>[] = options.map((o) =>
    typeof o === 'string' ? { value: o as T, label: o } : o,
  )
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<PanelPos | null>(null)
  const [hover, setHover] = useState(false)
  // The row the keyboard cursor is on while the panel is open. -1 means no
  // row highlighted yet (pointer-opened panels until hover/keyboard move).
  const [activeRow, setActiveRow] = useState(-1)
  // The search box's text. Reset on every open so a closed panel never
  // remembers a filter the user cannot see.
  const [query, setQuery] = useState('')
  const [submenuValue, setSubmenuValue] = useState<string | null>(null)
  const [submenuPos, setSubmenuPos] = useState<{ left: number; top: number; width: number; maxHeight: number; z: number } | null>(null)
  const submenuRef = useRef<HTMLDivElement>(null)
  const submenuCloseTimer = useRef<number | undefined>(undefined)
  const onOpenChangeRef = useRef(onOpenChange)
  onOpenChangeRef.current = onOpenChange
  useEffect(() => { onOpenChangeRef.current?.(open) }, [open])
  useEffect(() => {
    if (open) return
    window.clearTimeout(submenuCloseTimer.current)
    setSubmenuValue(null)
    setSubmenuPos(null)
  }, [open])
  useEffect(() => {
    if (submenuValue === null) return
    if (!opts.some((o) => o.value === submenuValue && o.submenu?.length)) {
      setSubmenuValue(null)
      setSubmenuPos(null)
    }
  }, [opts, submenuValue])
  useEffect(() => () => window.clearTimeout(submenuCloseTimer.current), [])
  useEffect(() => {
    if (!submenuValue) return
    const close = (e: Event) => {
      if (e.type === 'scroll' && submenuRef.current?.contains(e.target as Node)) return
      window.clearTimeout(submenuCloseTimer.current)
      setSubmenuValue(null)
      setSubmenuPos(null)
    }
    window.addEventListener('resize', close)
    window.addEventListener('scroll', close, true)
    return () => {
      window.removeEventListener('resize', close)
      window.removeEventListener('scroll', close, true)
    }
  }, [submenuValue])
  const dropdownId = useId()
  const wrapRef = useRef<HTMLDivElement>(null)
  const trigRef = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)

  const chosen = multiple ? (values ?? []) : (value ? [value] : [])
  const isOn = (v: T) => chosen.includes(v)
  const active = chosen.length > 0

  // Measure the trigger and pick the side with room. Inside a dialog the dialog
  // is the boundary; elsewhere the window is, which keeps the panel on screen
  // regardless of which ancestor scrollport clips it.
  const place = () => {
    // The trigger, not the wrapper: a field may be narrower than the cell it
    // sits in, and the panel follows the box the user clicked.
    const el = trigRef.current ?? wrapRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    // A dialog or another floating panel is the boundary when there is one: a
    // menu opened inside a popover belongs to that popover, not to the window.
    // Another dropdown's portal panel (a ModelPicker popover, a filter panel)
    // is a floating surface, not a clipping dialog: treating it as the boundary
    // made a nested long list tiny. Skip it so placement falls through to the
    // window (portal panels are siblings in body, not descendants of the modal).
    const dialog = el.closest('[role="dialog"]:not([data-dropdown-panel]),[data-popover]:not([data-dropdown-panel])') as HTMLElement | null
    const card = dialog?.getBoundingClientRect()
    const limitTop = card ? Math.max(8, card.top) : 8
    const limitBottom = card ? Math.min(window.innerHeight, card.bottom) : window.innerHeight
    const spaceBelow = limitBottom - r.bottom - PANEL_GAP - 8
    const spaceAbove = r.top - PANEL_GAP - limitTop
    // The caller's cap is the preference, not a second ceiling (a model list
    // asks for more than the small default).
    const cap = Math.max(maxHeight, PANEL_MIN_H)
    // How tall the panel would like to be: its rows, the filter box and the
    // clear row, capped by the preference. Knowing it up front is what lets a
    // long list open toward the roomier side instead of a side that merely has
    // a few rows' worth of space left.
    const rowH = 31
    // A custom panel (ModelPicker, filters, …) has no option rows to estimate
    // from: use its cap so it can open toward the roomier side instead of
    // being treated as a 2px list and squashed against the nearer edge.
    const wanted = panelContent
      ? cap
      : Math.min(cap, opts.length * rowH + (searchable ? 40 : 0) + (allowClear ? rowH : 0) + 2)
    const up = spaceBelow < Math.min(wanted, spaceAbove) && spaceAbove > spaceBelow
    const room = Math.max(0, up ? spaceAbove : spaceBelow)
    // Never claim more than the chosen side has: the old floor of PANEL_MIN_H
    // could push a short panel past the viewport edge.
    const height = Math.max(32, Math.min(cap, room))
    const cardZ = dialog ? parseInt(getComputedStyle(dialog).zIndex, 10) || 0 : 0
    let width = panelWidth ?? r.width
    if (panelWidth === undefined && panelFitContent) {
      const cs = getComputedStyle(el)
      const canvas = document.createElement('canvas')
      const ctx = canvas.getContext('2d')
      if (ctx) {
        ctx.font = `${cs.fontWeight} ${cs.fontSize} ${cs.fontFamily}`
        const labels: string[] = []
        for (const o of opts) {
          if (typeof o.label === 'string') labels.push(o.label)
          else if (typeof o.value === 'string') labels.push(o.value)
        }
        if (allowClear && clearLabel) labels.push(clearLabel)
        let widest = 0
        for (const label of labels) widest = Math.max(widest, ctx.measureText(label).width)
        // Row padding (12px × 2), gap (8px), checkbox/check mark (13–14px)
        // and the panel border: enough room for the longest label.
        width = Math.max(r.width, Math.ceil(widest) + 60)
      }
    }
    width = Math.min(width, Math.max(120, window.innerWidth - 16))
    const next: PanelPos = {
      left: Math.max(8, Math.min(r.left, window.innerWidth - width - 8)),
      width,
      up,
      top: up ? undefined : r.bottom + PANEL_GAP,
      bottom: up ? window.innerHeight - r.top + PANEL_GAP : undefined,
      maxHeight: height,
      z: cardZ ? cardZ + 2 : 200,
    }
    // Keep the previous object when geometry did not change: a scroll/resize
    // listener calls place() often, and a fresh object on every tick re-renders
    // the panel and re-runs its active-row scroll effect for no reason.
    setPos((prev) =>
      prev
      && prev.left === next.left
      && prev.width === next.width
      && prev.up === next.up
      && prev.top === next.top
      && prev.bottom === next.bottom
      && prev.maxHeight === next.maxHeight
      && prev.z === next.z
        ? prev
        : next,
    )
  }

  // Place before the first paint so the panel never flashes at the wrong side.
  useLayoutEffect(() => {
    if (open && !isMobile) place()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, isMobile])

  // A searchable panel also takes keyboard focus on open (the input already
  // carries autoFocus; this re-asserts it after the portal has positioned).
  useEffect(() => {
    if (!open || !searchable) return
    const id = window.setTimeout(() => searchRef.current?.focus({ preventScroll: true }), 0)
    return () => window.clearTimeout(id)
  }, [open, searchable])

  // While open, the trigger can move under a scrolling dialog or a resize; the
  // fixed panel must follow it. Scroll is captured so an inner container is
  // seen too.
  useEffect(() => {
    if (!open) return
    const onScroll = (e: Event) => {
      // The list's own scrolling must not re-place the panel: place() would
      // update pos and the active-row effect would pull the scroll position
      // back toward the hovered row while the wheel is still moving it.
      const target = e.target as Node | null
      if (target && panelRef.current?.contains(target)) return
      place()
    }
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', onScroll)
    return () => {
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', onScroll)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  // Close on a click outside both the trigger and the (ported) panel. Capture
  // phase: dialogs stop their own bubble-phase clicks, which would otherwise
  // hide every outside click from this listener.
  useEffect(() => {
    if (!open) return
    const handler = (e: MouseEvent) => {
      const t = e.target as Node
      if (wrapRef.current?.contains(t)) return
      if (panelRef.current?.contains(t)) return
      // A nested dropdown inside a custom panel portals its option list to the
      // body; selecting one belongs to this panel, not an outside click.
      if ((t as Element | null)?.closest?.('[role="listbox"]')) return
      setOpen(false)
    }
    window.addEventListener('click', handler, true)
    return () => window.removeEventListener('click', handler, true)
  }, [open])

  const pick = (v: T) => {
    if (multiple) {
      onToggle?.(v)
      return
    }
    onChange?.(v)
    if (!opts.find((o) => o.value === v)?.keepOpen) setOpen(false)
  }

  const cancelSubmenuClose = () => window.clearTimeout(submenuCloseTimer.current)
  const scheduleSubmenuClose = () => {
    window.clearTimeout(submenuCloseTimer.current)
    submenuCloseTimer.current = window.setTimeout(() => {
      setSubmenuValue(null)
      setSubmenuPos(null)
    }, 160)
  }
  const openSubmenu = (i: number, o: DropdownOption<T>) => {
    if (!o.submenu?.length) return
    const rowEl = panelRef.current?.querySelector(`[data-dd-row="${i}"]`) as HTMLElement | null
    const panelEl = panelRef.current
    if (!rowEl || !panelEl) return
    window.clearTimeout(submenuCloseTimer.current)
    const rowRect = rowEl.getBoundingClientRect()
    const panelRect = panelEl.getBoundingClientRect()
    const width = Math.min(280, Math.max(180, window.innerWidth - 16))
    const spaceRight = window.innerWidth - panelRect.right - 8
    const left = spaceRight >= width + 6
      ? panelRect.right + 4
      : Math.max(8, Math.min(panelRect.left - width - 4, window.innerWidth - width - 8))
    // Match the shared CascadePicker side panels: anchored just above the row
    // top and capped to the same 320px visible list.
    const top = Math.max(8, Math.min(rowRect.top - 6, window.innerHeight - 160))
    const maxHeight = Math.min(320, Math.max(120, window.innerHeight - top - 8))
    const z = (pos?.z ?? 200) + 1
    setSubmenuValue(o.value)
    setSubmenuPos({ left, top, width, maxHeight, z })
  }

  const labelOf = (v: T): ReactNode => {
    const o = opts.find((x) => x.value === v)
    if (render) return render(v)
    return o?.label ?? v
  }

  const field = size === 'field'
  // The accent marks the control as *active* — open, i.e. in use — not as
  // merely holding a value. A chosen value at rest reads in the normal text
  // tone; a placeholder stays quiet. Painting every populated select blue made
  // a page of forms look like a wall of links.
  const triggerColor = active ? colors.text : colors.textDim
  const triggerBorder = open ? colors.accent : (hover && !disabled ? colors.textDim : colors.border)

  // What the panel lists: everything, or the options matching the query by
  // value or by a string label (a rendered label has no text to match).
  const q = query.trim().toLowerCase()
  const shown = q
    ? opts.filter((o) => {
        const label = typeof o.label === 'string' ? o.label : ''
        return o.value.toLowerCase().includes(q) || label.toLowerCase().includes(q)
      })
    : opts
  const submenuParent = submenuValue !== null ? opts.find((o) => o.value === submenuValue) : undefined
  const submenuOptions: DropdownOption<T>[] = (submenuParent?.submenu ?? []).map((o) =>
    typeof o === 'string' ? { value: o as T, label: o } : o,
  )

  // A keyboard-initiated open (or typing in the search box) starts at the
  // first enabled row; a pointer-opened panel starts with nothing highlighted
  // until the pointer hovers a row or arrow keys move the cursor.
  useEffect(() => {
    if (!open) {
      setActiveRow(-1)
      return
    }
    if (lastInputModality() !== 'keyboard' && !q) {
      setActiveRow(-1)
      return
    }
    const first = shown.findIndex((o) => !o.disabled)
    setActiveRow(first >= 0 ? first : -1)
    // shown is derived from open/query/options; this effect is for the open
    // and query transitions.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, query])
  useEffect(() => {
    if (!open) return
    setActiveRow((i) => (i < 0 || shown.length === 0 ? -1 : Math.min(i, shown.length - 1)))
  }, [open, shown.length])
  // The shared menu navigation contract: arrows/Ctrl+N/P/page keys move and
  // centre the active row; Ctrl+E/Y line-scroll the viewport. The nearest
  // effect below also covers open/query/hover changes without centring them.
  const scrollRows = () =>
    (panelRef.current?.querySelector('[data-dd-scroll]') as HTMLElement | null) ?? panelRef.current
  const handleMenuKey = useMenuNavigation({
    count: shown.length,
    current: activeRow,
    onCurrentChange: (i) => setActiveRow(i),
    enabled: (i) => !shown[i]?.disabled,
    getScroller: scrollRows,
    getRow: (i) => panelRef.current?.querySelector<HTMLElement>(`[data-dd-row="${i}"]`),
  })
  // Hovering a row only moves the highlight; it must not scroll the list.
  // Wheel scrolling changes the row under a stationary pointer (and fires
  // mouseenter), and pulling that partially visible row into view on every
  // tick fought the wheel and made long lists jitter/oscillate. Keyboard
  // navigation scrolls explicitly (centred); open/query transitions still use
  // the nearest-row effect below.
  const activeRowRef = useRef(activeRow)
  activeRowRef.current = activeRow
  const hoverHighlightRef = useRef(false)
  useLayoutEffect(() => {
    if (!open) return
    if (hoverHighlightRef.current) {
      hoverHighlightRef.current = false
      return
    }
    scrollMenuRow(scrollRows(), panelRef.current?.querySelector<HTMLElement>(`[data-dd-row="${activeRow}"]`), 'nearest')
  }, [open, activeRow, shown.length, pos])
  const pickActive = () => {
    if (activeRow < 0) return
    const o = shown[Math.min(activeRow, shown.length - 1)]
    if (o && !o.disabled) pick(o.value)
  }

  const panel = open && (isMobile || pos) && createPortal(
    <>
    {isMobile && (
      <div
        onClick={() => setOpen(false)}
        style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.45)', zIndex: 900 }}
      />
    )}
    <div
      ref={panelRef}
      data-dropdown-panel={dropdownId}
      role={panelContent ? 'dialog' : 'listbox'}
      aria-multiselectable={panelContent ? undefined : multiple || undefined}
      style={isMobile ? {
        position: 'fixed', top: '50%', left: '50%', transform: 'translate(-50%, -50%)',
        width: 'min(440px, calc(100vw - 24px))', maxHeight: '78vh',
        // Option lists keep their filter pinned and scroll only the rows; a
        // custom panel body still owns its own scrolling.
        ...(panelContent
          ? { overflowY: 'auto' }
          : { overflow: 'hidden', display: 'flex', flexDirection: 'column' }),
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: MODAL_RADIUS,
        boxShadow: 'var(--niq-popup-shadow)',
        zIndex: 901,
      } : {
        position: 'fixed',
        left: pos!.left,
        width: pos!.width,
        ...(pos!.up ? { bottom: pos!.bottom } : { top: pos!.top }),
        maxHeight: pos!.maxHeight,
        // Option lists keep their filter pinned and scroll only the rows; a
        // custom panel body still owns its own scrolling.
        ...(panelContent
          ? { overflowY: 'auto' }
          : { overflow: 'hidden', display: 'flex', flexDirection: 'column' }),
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS,
        boxShadow: 'var(--niq-popup-shadow)',
        zIndex: pos!.z,
      }}
    >
      {panelContent ? panelContent(() => setOpen(false)) : (
        <>
      {searchable && (
        <div style={{ flexShrink: 0 }}>
          <MenuSearchInput
            inputRef={searchRef}
            autoFocus
            value={query}
            onChange={setQuery}
            onMouseDown={(e) => e.stopPropagation()}
            onKeyDown={(e) => {
              if (e.nativeEvent.isComposing) return
              if (e.key === 'Escape') {
                e.stopPropagation()
                setOpen(false)
                trigRef.current?.focus()
                return
              }
              if (handleMenuKey(e)) {
                e.preventDefault()
                return
              }
              if (e.key === 'Enter' && !multiple) {
                // Enter takes the highlighted match (typing a query resets the
                // cursor to the first one): shortest path from typing a model
                // name to switching to it.
                e.preventDefault()
                pickActive()
              }
            }}
            placeholder={searchPlaceholder ?? t('dropdown.search')}
            aria-label={searchPlaceholder ?? t('dropdown.search')}
            style={{ padding: isMobile ? '12px 16px' : '8px 12px' }}
          />
        </div>
      )}
      {allowClear && !q && (
        <div
          className="dd-row"
          // Pressing a row must not begin a text selection: the panel can
          // close before the release, and the drag would then select the page
          // text under the pointer.
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => {
            if (multiple) onClear?.()
            else onChange?.('' as T)
            if (!multiple) setOpen(false)
          }}
          style={{
            display: 'flex', alignItems: 'center', gap: 8,
            cursor: 'pointer', userSelect: 'none',
            padding: isMobile ? '13px 16px' : '7px 12px', fontSize: fontSizes.md,
            color: active ? colors.accent : colors.textDimmed,
            borderBottom: '1px solid ' + colors.border,
            marginBottom: 2,
          }}
        >
          {clearLabel ?? placeholder}
        </div>
      )}
      <MenuListScroller
        data-dd-scroll
        rowSelector='[data-dd-row="0"]'
        refreshKey={`${shown.length}|${q}|${pos?.maxHeight ?? 0}|${searchable ? 1 : 0}|${allowClear && !q ? 1 : 0}`}
      >
      {shown.map((o, i) => {
        const on = isOn(o.value)
        const activeRowNow = i === activeRow && !o.disabled
        return (
          <div
            key={o.value}
            data-dd-row={i}
            role="option"
            aria-selected={on}
            aria-disabled={o.disabled || undefined}
            title={o.title}
            className="dd-row"
            onMouseDown={(e) => {
              if ((e.target as Element | null)?.closest?.('[data-dd-action]')) return
              e.preventDefault()
            }}
            onMouseEnter={() => {
              if (o.disabled) return
              if (i === activeRowRef.current) return
              hoverHighlightRef.current = true
              setActiveRow(i)
              if (o.submenu?.length) openSubmenu(i, o)
              else if (submenuValue !== null) scheduleSubmenuClose()
            }}
            onMouseLeave={() => {
              if (o.submenu?.length && submenuValue === o.value) scheduleSubmenuClose()
            }}
            onClick={(e) => {
              if ((e.target as Element | null)?.closest?.('[data-dd-action]')) return
              if (o.disabled) return
              if (o.submenu?.length) { openSubmenu(i, o); return }
              pick(o.value)
            }}
            style={{
              display: 'flex', alignItems: 'center', gap: 8,
              cursor: o.disabled ? 'default' : 'pointer',
              userSelect: 'none',
              padding: isMobile ? '13px 16px' : '7px 12px', fontSize: fontSizes.md,
              color: on ? colors.accent : colors.text,
              opacity: o.disabled ? 0.45 : 1,
              background: activeRowNow ? 'rgba(128,128,128,0.15)' : undefined,
            }}
          >
            {multiple && (
              <CheckBox active={on} size={13} />
            )}
            <FadeText style={{
              flex: 1, minWidth: 0,
              textAlign: o.align === 'center' ? 'center' : undefined,
            }}>
              {o.label ?? o.value}
            </FadeText>
            {o.action && (
              <span data-dd-action style={{ display: 'inline-flex', flexShrink: 0, alignItems: 'center' }}>
                {o.action}
              </span>
            )}
            {!multiple && o.align !== 'center' && (
              <span style={{
                width: 14, flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'flex-end',
                lineHeight: 1, color: o.submenu?.length && !on ? colors.textDim : colors.accent,
              }}>
                {o.submenu?.length && !on ? '\u203a' : on ? <CheckIcon /> : null}
              </span>
            )}
          </div>
        )
      })}
      {q && shown.length === 0 && (
        <div style={{ padding: isMobile ? '13px 16px' : '7px 12px', fontSize: fontSizes.md, color: colors.textDimmed }}>
          {t('dropdown.noMatch')}
        </div>
      )}
      </MenuListScroller>
        </>
      )}
    </div>
    {submenuPos && submenuOptions.length > 0 && (
      <div
        ref={submenuRef}
        data-dropdown-submenu=""
        role="listbox"
        onMouseEnter={cancelSubmenuClose}
        onMouseLeave={scheduleSubmenuClose}
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'fixed',
          left: submenuPos.left,
          top: submenuPos.top,
          width: submenuPos.width,
          maxHeight: submenuPos.maxHeight,
          overflowY: 'auto',
          zIndex: submenuPos.z,
          padding: '4px 0',
          background: colors.overlayBg,
          border: '1px solid ' + colors.border,
          borderRadius: POPUP_RADIUS,
          boxShadow: 'var(--niq-popup-shadow)',
        }}
      >
        {submenuOptions.map((o, i) => {
          const on = isOn(o.value)
          return (
            <div
              key={o.value}
              data-dd-subrow={i}
              role="option"
              aria-selected={on}
              aria-disabled={o.disabled || undefined}
              title={o.title}
              className="dd-row"
              onMouseDown={(e) => {
                if ((e.target as Element | null)?.closest?.('[data-dd-action]')) return
                e.preventDefault()
              }}
              onClick={(e) => {
                if ((e.target as Element | null)?.closest?.('[data-dd-action]')) return
                if (!o.disabled) pick(o.value)
              }}
              style={{
                display: 'flex', alignItems: 'center', gap: 8,
                cursor: o.disabled ? 'default' : 'pointer',
                userSelect: 'none',
                padding: isMobile ? '13px 16px' : '7px 12px', fontSize: fontSizes.base,
                color: on ? colors.accent : colors.text,
                opacity: o.disabled ? 0.45 : 1,
              }}
            >
              <FadeText style={{ flex: 1, minWidth: 0 }}>
                {o.label ?? o.value}
              </FadeText>
              {o.action && (
                <span data-dd-action style={{ display: 'inline-flex', flexShrink: 0, alignItems: 'center' }}>
                  {o.action}
                </span>
              )}
              {!multiple && (
                <span style={{
                  width: 16, flexShrink: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'flex-end',
                  color: on ? colors.accent : colors.textDim, lineHeight: 1,
                }}>
                  {on ? <CheckIcon /> : null}
                </span>
              )}
            </div>
          )
        })}
      </div>
    )}
    </>,
    document.body,
  )

  return (
    <div ref={wrapRef} data-dropdown-id={dropdownId} style={{ position: 'relative', width: '100%', ...containerStyle }}>
      <div
        ref={trigRef}
        className={triggerClassName}
        role="button"
        tabIndex={disabled ? -1 : 0}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-label={ariaLabel}
        title={title}
        onClick={(e) => {
          e.stopPropagation()
          if (disabled) return
          setPos(null)
          setQuery('')
          setOpen((v) => !v)
        }}
        onKeyDown={(e) => {
          if (disabled || panelContent) return
          if (e.key === 'Escape' && open) {
            e.preventDefault()
            setOpen(false)
            return
          }
          if (open && handleMenuKey(e)) {
            e.preventDefault()
            return
          }
          if (!open) {
            const move = reactMenuMoveDelta(e) !== 0 || menuPageDelta(asMenuKeyEvent(e)) !== 0
            if (move || e.key === 'Enter') {
              e.preventDefault()
              setPos(null); setQuery(''); setOpen(true)
            }
            return
          }
          if (e.key === 'Enter') {
            e.preventDefault()
            pickActive()
          }
        }}
        onMouseEnter={() => setHover(true)}
        onMouseLeave={() => setHover(false)}
        style={{
          cursor: disabled ? 'default' : 'pointer',
          userSelect: 'none',
          display: 'flex',
          alignItems: 'center',
          gap: 6,
          width: '100%',
          boxSizing: 'border-box',
          justifyContent: 'space-between',
          fontSize: field ? fontSizes.md : fontSizes.base,
          lineHeight: 1.4,
          // The same two heights as the fields and buttons it shares a row with
          // (see Form.tsx's CONTROL_H / COMPACT_CONTROL_H).
          height: field ? CONTROL_H : COMPACT_CONTROL_H,
          padding: field ? '0 12px' : '0 9px',
          borderRadius: 4,
          color: triggerColor,
          border: '1px solid ' + triggerBorder,
          // Open, the trigger joins the panel's raised surface, so field and
          // list read as one control rather than a field with a hole over it.
          background: open ? colors.overlayBg : (field ? colors.bg : (active ? colors.bg : undefined)),
          opacity: disabled ? 0.55 : 1,
          transition: 'border-color 0.12s',
          ...style,
        }}
      >
        {renderTrigger ? renderTrigger() : (
          <>
            {prefix && <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{prefix}</span>}
            <FadeText style={{
              flex: 1, minWidth: 0, textAlign: 'left',
              // The form field style passed by SelectInput carries the normal
              // text colour; the placeholder must keep its own quiet tone.
              ...(active ? null : { color: 'var(--niq-placeholder-color)' }),
            }}>
              {active ? labelOf(chosen[0]) : placeholder}
            </FadeText>
          </>
        )}
        {/* A drawn chevron, not a text triangle: the glyph's shape and baseline
            never match the line box. The SVG is symmetric about its own centre,
            so rotating it for the open state keeps it horizontally centred. */}
        {!hideChevron && (
          <svg
            aria-hidden
            width={8} height={8} viewBox="0 0 8 8"
            style={{
              flexShrink: 0,
              display: 'block',
              transform: open ? 'rotate(180deg)' : 'none',
              transformOrigin: 'center',
              transition: 'transform 0.12s',
            }}
          >
            <path
              d="M1.75 3 L4 5.25 L6.25 3"
              fill="none"
              stroke={colors.textDimmed}
              strokeWidth="1.5"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        )}
      </div>
      {panel}
    </div>
  )
}
