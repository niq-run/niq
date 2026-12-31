// Generic two-pane horizontal split layout.
//
// The layout owns only geometry and viewport interactions: pane sizing, the
// draggable divider, the divider's ratio/swap menu, pane activation and the
// gesture that resets to an even split. What each pane shows (a talk view, a
// worker detail, anything else) is supplied by the caller as React content
// plus an optional footer (e.g. a composer); the layout never reaches into
// pane state.
import { useEffect, useRef, useState, type CSSProperties, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react'
import { useTheme } from '../../theme'
import ChevronButton, { GRIP_LENGTH, GRIP_THICKNESS } from '../ui/ChevronButton'

export interface SplitPaneContent {
  /** Stable key so a pane can be swapped/replaced without mixing children. */
  key: string
  content: ReactNode
  /** Optional bottom slot inside the pane, such as a composer. */
  footer?: ReactNode
}

export interface SplitLayoutLabels {
  resize: string
  menuOpen: string
  /** Labels for the left-1/3, even and right-1/3 presets. */
  presets: [string, string, string]
  swap: string
}

export interface SplitLayoutProps {
  panes: [SplitPaneContent, SplitPaneContent]
  activeIndex: 0 | 1
  ratio: number
  onRatioChange: (ratio: number) => void
  onActivate: (index: 0 | 1) => void
  onSwap?: () => void
  minRatio?: number
  maxRatio?: number
  labels: SplitLayoutLabels
}

export default function SplitLayout({
  panes, activeIndex, ratio, onRatioChange, onActivate, onSwap,
  minRatio = 0.2, maxRatio = 0.8, labels,
}: SplitLayoutProps) {
  const { colors } = useTheme()
  const rowRef = useRef<HTMLDivElement>(null)
  const [menu, setMenu] = useState<{ x: number; y: number; above?: boolean } | null>(null)
  const menuRef = useRef<HTMLDivElement>(null)

  // Drag the divider: it sets the share of the row the left pane takes,
  // clamped so neither side can be dragged away.
  const startDrag = (e: ReactMouseEvent<HTMLDivElement>) => {
    e.preventDefault()
    // Double-click (the second mousedown carries detail === 2): reset to an
    // even 50/50 split instead of starting another drag. Also handled in
    // onDoubleClick for browsers that dispatch the event separately.
    if (e.detail >= 2) {
      setMenu(null)
      onRatioChange(0.5)
      return
    }
    const row = rowRef.current
    if (!row) return
    const rect = row.getBoundingClientRect()
    const move = (ev: MouseEvent) => {
      // Share of the space the panes actually divide (the row minus the 1px
      // divider), snapped to a whole pixel: a fractional pane width leaves a
      // hairline at the edge of its bands.
      const avail = rect.width - 1
      if (avail <= 0) return
      const left = Math.min(avail * maxRatio, Math.max(avail * minRatio, ev.clientX - rect.left))
      onRatioChange(Math.round(left) / avail)
    }
    const up = () => {
      window.removeEventListener('mousemove', move)
      window.removeEventListener('mouseup', up)
    }
    window.addEventListener('mousemove', move)
    window.addEventListener('mouseup', up)
  }

  // The divider's context menu closes on a click elsewhere, Escape, or a
  // scroll/resize that would leave it floating away from the divider. Presses
  // inside the menu are its own (closing on them would drop the click before
  // the item could run).
  useEffect(() => {
    if (!menu) return
    const close = () => setMenu(null)
    const onDown = (e: MouseEvent) => {
      const target = e.target as Element | null
      // The pill toggles the menu itself, so an outside press that lands on it
      // must not close the menu first (the click would reopen it).
      if (target?.closest?.('[data-split-handle]')) return
      if (menuRef.current?.contains(target as Node)) return
      close()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') close() }
    window.addEventListener('mousedown', onDown)
    window.addEventListener('wheel', close, { passive: true })
    window.addEventListener('resize', close)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('mousedown', onDown)
      window.removeEventListener('wheel', close)
      window.removeEventListener('resize', close)
      window.removeEventListener('keydown', onKey)
    }
  }, [menu])

  const renderMenu = () => {
    if (!menu) return null
    const MENU_W = 148
    const presets = [
      { ratio: 1 / 3, label: labels.presets[0] },
      { ratio: 1 / 2, label: labels.presets[1] },
      { ratio: 2 / 3, label: labels.presets[2] },
    ]
    // Centred on the divider, then kept on screen when the line is near an
    // edge. Opened from the pill, the menu hangs ABOVE it (its bottom edge at
    // the anchor), so it never covers the button or the panes below it.
    const MENU_H = 36
    const x = Math.max(8, Math.min(menu.x - MENU_W / 2, (window.innerWidth || MENU_W) - MENU_W - 8))
    const y = menu.above
      ? Math.max(MENU_H + 8, Math.min(menu.y, (window.innerHeight || 60) - 8))
      : Math.max(8, Math.min(menu.y, (window.innerHeight || 60) - 48))
    // The choices are shortcuts, not state buttons: the divider line itself
    // shows where the split is. No per-button frame and no selected tint — a
    // hover background marks the button under the pointer, inside the menu's
    // own frame.
    const itemStyle: CSSProperties = {
      flex: 1, height: 26, display: 'flex', alignItems: 'center', justifyContent: 'center',
      borderRadius: 5, cursor: 'pointer',
    }
    return (
      <div
        ref={menuRef}
        onContextMenu={(e) => e.preventDefault()}
        style={{
          // Above the split divider (800) and pane-level full screen layers.
          position: 'fixed', left: x, top: y, width: MENU_W, zIndex: 810,
          transform: menu.above ? 'translateY(-100%)' : undefined,
          background: colors.overlayBg, border: '1px solid ' + colors.border,
          borderRadius: 6, boxShadow: 'var(--niq-popup-shadow)', padding: 4,
          display: 'flex', gap: 6,
        }}
      >
        {presets.map((p) => (
          <span
            key={p.label}
            role="button"
            aria-label={p.label}
            title={p.label}
            onClick={() => { onRatioChange(p.ratio); setMenu(null) }}
            className="btn-hover"
            style={{ ...itemStyle, color: colors.textDimmed }}
          >
            {/* Two separate solid panes split by a see-through gap: the
                divider cuts through top and bottom, with no frame closing it
                off above or below. */}
            <span style={{ display: 'flex', width: 22, height: 15, alignItems: 'stretch' }} aria-hidden="true">
              <span style={{
                width: `calc(${Math.round(p.ratio * 100)}% - 1px)`, background: 'currentColor',
                borderRadius: '2px 0 0 2px',
              }} />
              <span style={{ width: 2, flexShrink: 0 }} />
              <span style={{ flex: 1, background: 'currentColor', borderRadius: '0 2px 2px 0' }} />
            </span>
          </span>
        ))}
        {onSwap && (
          // Swap is the fourth choice in the same row: an icon like the three
          // shares beside it, with its name in the tooltip.
          <span
            role="button"
            aria-label={labels.swap}
            title={labels.swap}
            onClick={() => { onSwap(); setMenu(null) }}
            className="btn-hover"
            style={{ ...itemStyle, color: colors.textDim }}
          >
            {/* Half arrows: one shaft plus a single barb, as the pair read
                before -- the two arrows are then each other's mirror, with
                both shafts on the same span so neither leans sideways. */}
            <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
              <path d="M2 4.5h10M9.5 2l2.5 2.5M12 9.5H2M4.5 12L2 9.5" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          </span>
        )}
      </div>
    )
  }

  // One pane slot. The key lives on the wrapper so callers can reuse the same
  // content component across slots; activation is captured before the pane's
  // own handlers (a link, a selection, a menu).
  const paneSlot = (pi: 0 | 1) => {
    const pane = panes[pi]
    return (
      <div
        key={pane.key}
        onMouseDownCapture={() => onActivate(pi)}
        data-pane-shell={pi}
        style={{
          position: 'relative',
          flexGrow: pi === 0 ? ratio : 1 - ratio, flexShrink: 1, flexBasis: 0,
          minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden',
        }}
      >
        <div style={{ flex: 1, minWidth: 0, minHeight: 0, position: 'relative' }}>
          {pane.content}
        </div>
        {pane.footer}
      </div>
    )
  }

  return (
    <>
      <div
        ref={rowRef}
        data-split-layout=""
        data-active-pane={activeIndex}
        style={{ flex: 1, minWidth: 0, minHeight: 0, display: 'flex', flexDirection: 'row' }}
      >
        {paneSlot(0)}
        {/* One hairline between the panes: the panes themselves meet it edge to
            edge, so no band is cut short by a gap. The hit area is a wider,
            layout-free overlay (a 1px line is nearly impossible to grab). */}
        <div
          onMouseDown={startDrag}
          onDoubleClick={(e) => {
            // Double-click the divider to reset to an even 50/50 split.
            e.preventDefault()
            e.stopPropagation()
            setMenu(null)
            onRatioChange(0.5)
          }}
          // Right-click picks the share instead of dragging it.
          onContextMenu={(e) => {
            e.preventDefault()
            // Remember the divider's centre (not the pointer): the menu opens
            // centred on the line.
            const r = e.currentTarget.getBoundingClientRect()
            setMenu({ x: r.left + r.width / 2, y: e.clientY })
          }}
          title={labels.resize}
          // Keep the divider and its handle above pane-level full screen
          // layers (response 600, diagram 700), which live inside the
          // neighbouring pane shells. App-level layers portal to <body>, so
          // they still cover the divider.
          style={{ position: 'relative', width: 1, flexShrink: 0, background: colors.border, cursor: 'col-resize', zIndex: 800 }}
        >
          <div style={{ position: 'absolute', left: -4, right: -4, top: 0, bottom: 0, cursor: 'col-resize' }} />
          {/* The divider's handle: the same pill as the sidebar's edge
              control, with three dots instead of a chevron. It opens the share
              menu (the right click's one); mousedown is stopped so it never
              starts a drag. */}
          <span
            data-split-handle=""
            // Right-click on the handle does what a left click does: the share
            // menu, hanging above the pill. It is handled here (and kept from
            // the divider) so the button works the same whatever a browser
            // bubbles out of a <button>.
            onContextMenu={(e) => {
              e.preventDefault()
              e.stopPropagation()
              const r = e.currentTarget.getBoundingClientRect()
              setMenu(prev => prev ? null : { x: r.left + r.width / 2, y: r.top - 8, above: true })
            }}
            style={{ position: 'absolute', top: '50%', left: '50%', transform: 'translate(-50%, -50%)', zIndex: 1, display: 'flex' }}
          >
            <ChevronButton
              width={GRIP_THICKNESS}
              height={GRIP_LENGTH}
              title={labels.menuOpen}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                const r = e.currentTarget.getBoundingClientRect()
                // Second click on the pill closes what the first one opened.
                setMenu(prev => prev ? null : { x: r.left + r.width / 2, y: r.top - 8, above: true })
              }}
              // A fresh pill per menu state: closing the menu remounts it,
              // dropping any hover the pointer left behind, so it cannot stay
              // lit once the menu is gone. Its colours ease like the sidebar
              // grips' (ChevronButton's own transition).
              key={menu ? 'split-handle-open' : 'split-handle-closed'}
              glyph={(
                <span style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                  {[0, 1].map((i) => (
                    <span key={i} style={{ width: 2.5, height: 2.5, borderRadius: '50%', background: 'currentColor' }} />
                  ))}
                </span>
              )}
            />
          </span>
        </div>
        {paneSlot(1)}
      </div>
      {renderMenu()}
    </>
  )
}
