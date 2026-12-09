import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../theme'
import { CONTROL_H, COMPACT_CONTROL_H } from './Form'

// One option. `label` is what the row (and the trigger) shows; a plain string
// option is normalized to { value, label: value }.
export interface DropdownOption<T extends string = string> {
  value: T
  label?: ReactNode
  title?: string
  disabled?: boolean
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
  // Styling of the wrapper that owns the trigger's footprint in the layout
  // (width, flex). Kept apart from `style` because a trigger with its own width
  // (a 280px field in a card) still needs the wrapper to shrink to it, and the
  // panel measures the trigger, not the wrapper.
  containerStyle?: CSSProperties
  panelWidth?: number
  maxHeight?: number
  ariaLabel?: string
}

// The panel's preferred height, and the minimum room it needs below the trigger
// before it prefers opening upward instead.
const PANEL_MAX_H = 220
const PANEL_MIN_H = 80
// The panel sits flush against its trigger: a gap reads as two separate boxes,
// and the two together are one control once it is open.
const PANEL_GAP = 0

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
  containerStyle,
  panelWidth,
  maxHeight = PANEL_MAX_H,
  ariaLabel,
}: DropdownProps<T>) {
  const { colors } = useTheme()
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<PanelPos | null>(null)
  const [hover, setHover] = useState(false)
  const wrapRef = useRef<HTMLDivElement>(null)
  const trigRef = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const opts: DropdownOption<T>[] = options.map((o) =>
    typeof o === 'string' ? { value: o as T, label: o } : o,
  )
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
    const dialog = el.closest('[role="dialog"],[data-popover]') as HTMLElement | null
    const card = dialog?.getBoundingClientRect()
    const limitTop = card ? Math.max(8, card.top) : 8
    const limitBottom = card ? Math.min(window.innerHeight, card.bottom) : window.innerHeight
    const spaceBelow = limitBottom - r.bottom - PANEL_GAP - 8
    const spaceAbove = r.top - PANEL_GAP - limitTop
    const cap = Math.min(PANEL_MAX_H, maxHeight)
    const up = spaceBelow < Math.min(cap, 120) && spaceAbove > spaceBelow
    const height = Math.max(PANEL_MIN_H, Math.min(cap, up ? spaceAbove : spaceBelow))
    const cardZ = dialog ? parseInt(getComputedStyle(dialog).zIndex, 10) || 0 : 0
    setPos({
      left: Math.max(8, Math.min(r.left, window.innerWidth - (panelWidth ?? r.width) - 8)),
      width: panelWidth ?? r.width,
      up,
      top: up ? undefined : r.bottom + PANEL_GAP,
      bottom: up ? window.innerHeight - r.top + PANEL_GAP : undefined,
      maxHeight: height,
      z: cardZ ? cardZ + 2 : 200,
    })
  }

  // Place before the first paint so the panel never flashes at the wrong side.
  useLayoutEffect(() => {
    if (open) place()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  // While open, the trigger can move under a scrolling dialog or a resize; the
  // fixed panel must follow it. Scroll is captured so an inner container is
  // seen too.
  useEffect(() => {
    if (!open) return
    const onScroll = () => place()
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
    setOpen(false)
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

  const panel = open && pos && createPortal(
    <div
      ref={panelRef}
      role="listbox"
      aria-multiselectable={multiple || undefined}
      style={{
        position: 'fixed',
        left: pos.left,
        width: pos.width,
        ...(pos.up ? { bottom: pos.bottom } : { top: pos.top }),
        maxHeight: pos.maxHeight,
        overflowY: 'auto',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        // Open, the trigger and the panel are one box: the shared edge is
        // square and its border is dropped, so no line splits them.
        borderRadius: pos.up ? '4px 4px 0 0' : '0 0 4px 4px',
        // The panel sits above the trigger when `up`: its bottom edge is the
        // shared one, so that is the border that goes away.
        borderBottomColor: pos.up ? 'transparent' : undefined,
        borderTopColor: pos.up ? undefined : 'transparent',
        boxShadow: '0 8px 24px rgba(0,0,0,0.38)',
        zIndex: pos.z,
      }}
    >
      {allowClear && (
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
            padding: '7px 12px', fontSize: fontSizes.md,
            color: active ? colors.accent : colors.textDimmed,
            borderBottom: '1px solid ' + colors.border,
            marginBottom: 2,
          }}
        >
          {clearLabel ?? placeholder}
        </div>
      )}
      {opts.map((o) => {
        const on = isOn(o.value)
        return (
          <div
            key={o.value}
            role="option"
            aria-selected={on}
            aria-disabled={o.disabled || undefined}
            title={o.title}
            className="dd-row"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => { if (!o.disabled) pick(o.value) }}
            style={{
              display: 'flex', alignItems: 'center', gap: 8,
              cursor: o.disabled ? 'default' : 'pointer',
              userSelect: 'none',
              padding: '7px 12px', fontSize: fontSizes.md,
              color: on ? colors.accent : colors.text,
              opacity: o.disabled ? 0.45 : 1,
            }}
          >
            {multiple && (
              <span
                style={{
                  width: 13, height: 13, flexShrink: 0, display: 'inline-flex',
                  alignItems: 'center', justifyContent: 'center', borderRadius: 4,
                  border: '1px solid ' + (on ? colors.accent : colors.border),
                  background: on ? colors.accent : 'transparent',
                  color: '#fff', fontSize: 10, lineHeight: 1,
                }}
              >
                {on ? '\u2713' : ''}
              </span>
            )}
            <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {o.label ?? o.value}
            </span>
            {!multiple && (
              <span style={{ width: 14, flexShrink: 0, textAlign: 'right', color: colors.accent, lineHeight: 1 }}>
                {on ? '\u2713' : ''}
              </span>
            )}
          </div>
        )
      })}
    </div>,
    document.body,
  )

  return (
    <div ref={wrapRef} style={{ position: 'relative', width: '100%', ...containerStyle }}>
      <div
        ref={trigRef}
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
          setOpen((v) => !v)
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
          // The edge that meets the panel goes square, so the two halves join.
          borderRadius: open && pos ? (pos.up ? '0 0 4px 4px' : '4px 4px 0 0') : 4,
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
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, minWidth: 0, textAlign: 'left' }}>
              {active ? labelOf(chosen[0]) : placeholder}
            </span>
          </>
        )}
        {/* A drawn chevron, not a text triangle: the glyph's shape and baseline
            never match the line box. Two borders on a rotated square, the same
            mark the sidebar's group headers use. */}
        <span
          aria-hidden
          style={{
            width: 6, height: 6, flexShrink: 0, marginRight: 2,
            borderRight: '1.5px solid ' + colors.textDimmed,
            borderBottom: '1.5px solid ' + colors.textDimmed,
            transform: open ? 'rotate(-135deg)' : 'rotate(45deg)',
            transition: 'transform 0.12s',
          }}
        />
      </div>
      {panel}
    </div>
  )
}
