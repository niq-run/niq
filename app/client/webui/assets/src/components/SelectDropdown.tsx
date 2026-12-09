import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../theme'

interface SelectDropdownProps {
  value: string
  options: string[]
  placeholder: string
  onChange: (v: string) => void
  /** Optional custom rendering of each option (e.g. `#tag`). */
  render?: (o: string) => React.ReactNode
  /** Show a "clear" (placeholder) option at the top of the panel. Default true. */
  allowClear?: boolean
  /** A quiet label inside the trigger, before the value ("模板  default"). Use
   *  it when the chosen value alone does not say what is being chosen. */
  prefix?: string
}

// The panel's preferred height, and the minimum room it needs below the trigger
// before it prefers opening upward instead.
const PANEL_MAX_H = 220
const PANEL_MIN_H = 80
// Gap between the trigger and the panel.
const PANEL_GAP = 4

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

// SelectDropdown is a single-select dropdown styled like the sidebar picker's
// TagFilterDropdown: a trigger showing the current choice opens an option panel;
// closes on outside click. Used for the worker-list filters (type / tag / online
// status) and the detail drawer's provider/model switcher.
//
// The panel renders in a portal with viewport-fixed coordinates rather than as
// an absolute child: the detail drawer is a scrolling column that clips its
// content, so an in-flow panel lost its tail behind the drawer's edge. Position
// is recomputed while open, and the panel flips above the trigger when there is
// more room there — the "上下拉框" behaviour a selector near the bottom of a
// dialog needs.
export default function SelectDropdown({ value, options, placeholder, onChange, render, allowClear = true, prefix }: SelectDropdownProps) {
  const { colors } = useTheme()
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<PanelPos | null>(null)
  const wrapRef = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  // Measure the trigger and pick the side with room. Inside a dialog the dialog
  // is the boundary — a panel that hangs past the card reads as detached, and
  // the card's backdrop would sit on top of it. Elsewhere (the detail drawer,
  // the sidebar) the window is the boundary: it keeps the panel on screen
  // regardless of which ancestor scrollport clips it.
  const place = () => {
    const el = wrapRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const dialog = el.closest('[role="dialog"]') as HTMLElement | null
    const card = dialog?.getBoundingClientRect()
    const limitTop = card ? Math.max(8, card.top) : 8
    const limitBottom = card ? Math.min(window.innerHeight, card.bottom) : window.innerHeight
    const spaceBelow = limitBottom - r.bottom - PANEL_GAP - 8
    const spaceAbove = r.top - PANEL_GAP - limitTop
    const up = spaceBelow < Math.min(PANEL_MAX_H, 120) && spaceAbove > spaceBelow
    const maxHeight = Math.max(PANEL_MIN_H, Math.min(PANEL_MAX_H, up ? spaceAbove : spaceBelow))
    // Above the dialog card it belongs to (Modal renders the card one level
    // over its backdrop); otherwise the old, umbrella-level 200.
    const cardZ = dialog ? parseInt(getComputedStyle(dialog).zIndex, 10) || 0 : 0
    setPos({
      left: Math.max(8, Math.min(r.left, window.innerWidth - r.width - 8)),
      width: r.width,
      up,
      top: up ? undefined : r.bottom + PANEL_GAP,
      bottom: up ? window.innerHeight - r.top + PANEL_GAP : undefined,
      maxHeight,
      z: cardZ ? cardZ + 2 : 200,
    })
  }

  // Place before the first paint so the panel never flashes at the wrong side.
  useLayoutEffect(() => {
    if (open) place()
  }, [open])

  // While open, the trigger can move under a scrolling drawer or a resize; the
  // fixed panel must follow it. Scroll is captured so scrolling an inner
  // container (the drawer body) is seen too.
  useEffect(() => {
    if (!open) return
    const onScroll = () => place()
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', onScroll)
    return () => {
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', onScroll)
    }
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

  const active = value !== ''

  const panel = open && pos && createPortal(
    <div
      ref={panelRef}
      style={{
        position: 'fixed',
        left: pos.left,
        width: pos.width,
        ...(pos.up ? { bottom: pos.bottom } : { top: pos.top }),
        maxHeight: pos.maxHeight,
        overflowY: 'auto',
        background: colors.panelBg,
        border: '1px solid ' + colors.border,
        borderRadius: 4,
        boxShadow: '0 4px 12px rgba(0,0,0,0.15)',
        zIndex: pos.z,
      }}
    >
      {allowClear && (
        <div
          onClick={() => { onChange(''); setOpen(false) }}
          style={{
            cursor: 'pointer', padding: '8px 12px', fontSize: fontSizes.md,
            color: !active ? colors.accent : colors.textDim,
            background: !active ? colors.bg : undefined,
          }}
        >
          {placeholder}
        </div>
      )}
      {options.map((o) => (
        <div
          key={o}
          onClick={() => { onChange(o); setOpen(false) }}
          style={{
            cursor: 'pointer', padding: '8px 12px', fontSize: fontSizes.md,
            color: o === value ? colors.accent : colors.text,
            background: o === value ? colors.bg : undefined,
          }}
        >
          {render ? render(o) : o}
        </div>
      ))}
    </div>,
    document.body,
  )

  return (
    <div ref={wrapRef} style={{ position: 'relative', width: '100%' }}>
      {/* Trigger: shows the current choice; toggles the panel. */}
      <div
        onClick={(e) => { e.stopPropagation(); setPos(null); setOpen((v) => !v) }}
        style={{
          cursor: 'pointer',
          userSelect: 'none',
          display: 'flex',
          alignItems: 'center',
          gap: 6,
          width: '100%',
          boxSizing: 'border-box',
          justifyContent: 'space-between',
          fontSize: fontSizes.md,
          lineHeight: 1.6,
          padding: '8px 12px',
          borderRadius: 4,
          color: active ? colors.accent : colors.textDim,
          border: '1px solid ' + (active ? colors.accent : colors.border),
          background: active ? colors.bg : undefined,
        }}
      >
        {prefix && (
          <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{prefix}</span>
        )}
        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, minWidth: 0 }}>
          {active ? (render ? render(value) : value) : placeholder}
        </span>
        <span style={{ fontSize: fontSizes.base, color: colors.textDimmed, flexShrink: 0 }}>{open ? '▴' : '▾'}</span>
      </div>
      {panel}
    </div>
  )
}
