import { Fragment, useRef, useEffect, useLayoutEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useIsMobile } from '../../hooks/useIsMobile'
import { scrollMenuRow } from '../../keyboard/menuKeys'
import { useMenuNavigation } from '../../keyboard/useMenuNavigation'
import MenuSearchInput from './MenuSearchInput'
import MenuListScroller from './MenuListScroller'
import { useDismissOnOutside } from '../../hooks/useDismissOnOutside'

export interface PickerOption {
  id: string
  label: string
  sublabel?: string
  hint?: string
  // Optional short description rendered as a dimmed second line.
  description?: string
  // Optional section title: rows sharing it are listed under one small
  // caption (the @ picker groups reason workers, workspaces, …). Consecutive
  // options with the same group share the header; it is not a selectable row
  // and takes no keyboard slot.
  group?: string
  // Marks a row that opens a deeper level (shown as a chevron in the check
  // column); the caller handles what opening it means.
  hasChildren?: boolean
}

interface PickerDropdownProps {
  // The cap line above the rows. Empty string omits it entirely (the target
  // picker has no title — the search box alone says what the list is). A node
  // is allowed so a caller can render a clickable breadcrumb.
  header: React.ReactNode
  options: PickerOption[]
  selectedId?: string
  // selectedIds checks off several rows at once (the multi-worker mention
  // picker); selectedId stays the single-selection spelling.
  selectedIds?: string[]
  activeIndex?: number
  onSelect: (id: string) => void
  onActivate?: (index: number, e?: React.MouseEvent) => void
  // Keyboard-only active-row changes (Ctrl+E/Y scrolling can pull the active
  // row into view); distinct from mouse hover's onActivate intent handling.
  onActiveIndexChange?: (index: number) => void
  width?: number
  // Optional live search: when both are provided the dropdown renders a search
  // box under the header. The caller owns the query state and passes the already
  // filtered options (see TalkInput); the dropdown only shows the box and
  // highlights the matching slice of each label. Omitted entirely for pickers
  // that don't need it (e.g. the input-mode selector).
  searchValue?: string
  onSearchValueChange?: (v: string) => void
  // Whether the search box is rendered for those query props. Defaults to
  // true. Setting false keeps the keyboard contract on the panel itself (no
  // field), so a cascade level can turn search off without losing arrows /
  // Enter / Escape / Backspace handling.
  searchable?: boolean
  searchPlaceholder?: string
  // Optional key handling for the search box or the panel when searchable is
  // false (arrow/Enter/Escape), so a caller whose search box replaces draft
  // typing can still commit picks without moving focus back to the editor.
  onSearchKeyDown?: (e: React.KeyboardEvent<HTMLElement>) => void
  onSearchFocus?: () => void
  // Optional "open the full dialog" affordance: the dropdown is a compact
  // list, and a worker set that has outgrown it needs the room of a centered
  // dialog (WorkerPickerModal). It sits beside the search box when there is
  // one, so the pinned row reads like the sidebar's worker selector.
  onExpand?: () => void
  expandLabel?: string
  // Size the desktop panel to its content instead of a fixed width: short
  // option sets (the input-mode selector) read better in a panel that hugs
  // their longest row. `width` then acts as the cap. Mobile ignores this: it
  // always becomes a centered dialog.
  fitContent?: boolean
  // Dimmed line shown in the row area when options is empty (loading, no
  // matches, error), so the panel never looks broken.
  emptyMessage?: string
  // The caller draws its own side panel (next-level preview / details) next
  // to the list, so the built-in pointer-inert hint card stays out of the way.
  hideHint?: boolean
  // Keep the popup dismissible from outside: a click on the mobile backdrop or
  // on blank space anywhere dismisses through this callback (capture phase, so
  // a page-level stopPropagation cannot swallow it). Callers pass a plain close
  // rather than a close-and-focus so an outside tap doesn't steal focus.
  onDismiss?: () => void
  // Extra DOM treated as inside the picker for outside-click dismissal, e.g. a
  // cascade picker's side panels and the control that opened the picker.
  outsideIgnore?: (target: Element) => boolean
}

// Reusable option dropdown (used for the talk target picker, the @mention
// picker, and the input-mode selector). Rows never wrap; the active row is
// highlighted and the selected row carries a check at the far right (in its own
// reserved column, so it never squeezes the text). Header sits with a little
// breathing room under the top border, and each row has a hover style.
export default function PickerDropdown({
  header,
  options,
  selectedId,
  selectedIds,
  activeIndex,
  onSelect,
  onActivate,
  onActiveIndexChange,
  width = 240,
  searchValue,
  onSearchValueChange,
  searchable = true,
  searchPlaceholder,
  onSearchKeyDown,
  onSearchFocus,
  onExpand,
  expandLabel,
  fitContent,
  emptyMessage,
  hideHint,
  onDismiss,
  outsideIgnore,
}: PickerDropdownProps) {
  const { colors } = useTheme()
  const isMobile = useIsMobile()
  // Query props mean the picker owns keyboard input. `searchable` only says
  // whether it does so through a visible search field or through the panel.
  const keyboardDriven = searchValue !== undefined && !!onSearchValueChange
  const hasSearch = searchable && keyboardDriven
  const searchRef = useRef<HTMLInputElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  useDismissOnOutside(
    !!onDismiss,
    () => onDismiss?.(),
    (target) => !!panelRef.current?.contains(target) || !!outsideIgnore?.(target),
  )
  // Where the floating hint goes: beside the ACTIVE row. Hover moves the
  // active row too, so one position serves both the mouse and Ctrl+N/P -- the
  // keyboard needs the details just as much as the pointer does. The row's
  // full horizontal span is kept so the card can flip to the left when there
  // is not enough room on the right.
  const [hintPos, setHintPos] = useState<{ idx: number; left: number; right: number; top: number } | null>(null)
  useLayoutEffect(() => {
    if (activeIndex == null || activeIndex < 0) {
      setHintPos(null)
      return
    }
    const el = panelRef.current?.querySelector<HTMLElement>(`[data-picker-idx="${activeIndex}"]`)
    if (!el) {
      setHintPos(null)
      return
    }
    const r = el.getBoundingClientRect()
    setHintPos({ idx: activeIndex, left: r.left, right: r.right, top: r.top })
  }, [activeIndex, options])

  // A keyboard-driven picker owns the keyboard as soon as it becomes active:
  // focus its search box automatically (including on mobile and when the
  // picker was opened from typing in the composer), so the user can keep
  // typing immediately without clicking the field first. Without a search
  // field the panel itself takes focus so navigation keys still reach it.
  useEffect(() => {
    if (!keyboardDriven) return
    const focus = () => {
      if (hasSearch) {
        if (searchRef.current && document.activeElement !== searchRef.current) {
          searchRef.current.focus({ preventScroll: true })
        }
      } else if (panelRef.current && document.activeElement !== panelRef.current) {
        panelRef.current.focus({ preventScroll: true })
      }
    }
    focus()
    const raf = requestAnimationFrame(focus)
    return () => cancelAnimationFrame(raf)
  }, [hasSearch, keyboardDriven])

  // One shared keyboard contract for the picker list. Navigation keys are
  // consumed here (the caller's onSearchKeyDown only sees Enter/Escape/Tab/
  // Backspace and other custom keys); keyboard moves centre the active row.
  const handleMenuKey = useMenuNavigation({
    count: options.length,
    current: activeIndex ?? -1,
    onCurrentChange: (i) => onActiveIndexChange?.(i),
    getScroller: () => panelRef.current?.querySelector('[data-picker-scroll]') as HTMLElement | null,
    getRow: (i) => panelRef.current?.querySelector<HTMLElement>(`[data-picker-idx="${i}"]`),
  })
  // Non-keyboard changes (open/reset/hover or external activeIndex updates)
  // keep the row merely visible; keyboard moves already centred it above.
  useLayoutEffect(() => {
    if (activeIndex == null || activeIndex < 0) return
    const scroller = panelRef.current?.querySelector('[data-picker-scroll]') as HTMLElement | null
    const el = panelRef.current?.querySelector<HTMLElement>(`[data-picker-idx="${activeIndex}"]`)
    scrollMenuRow(scroller, el, 'nearest')
  }, [activeIndex, options.length])

  // Split a label into [pre, match, post] around the first case-insensitive
  // occurrence of the query (if any), so the matching slice can be highlighted.
  const highlight = (text: string): React.ReactNode => {
    if (!hasSearch || !searchValue) return text
    const idx = text.toLowerCase().indexOf(searchValue.trim().toLowerCase())
    if (idx < 0) return text
    const end = idx + searchValue.trim().length
    return (
      <>
        {text.slice(0, idx)}
        <span style={{ background: colors.accentDim, color: colors.accent, borderRadius: 4, padding: '0 1px' }}>{text.slice(idx, end)}</span>
        {text.slice(end)}
      </>
    )
  }

  // Rows rely on the CSS :hover for their hover background. We must NOT paint
  // an inline `background` (not even `transparent`) on unhighlighted rows, or it
  // would override the class :hover rule.
  //
  // The keyboard-active row (ctrl+n/p / arrow keys) uses the SAME subtle
  // overlay as the CSS :hover rule (.dd-row:hover) so that navigating looks
  // exactly like hovering — the two states are visually identical. Using an
  // opaque chip color here would render the active row differently from hover
  // (darker than the panel in dark mode, ~invisible in light mode), which is
  // what made it look wrong until the row was hovered.
  const highlightBg = 'rgba(128,128,128,0.15)'

  // Mobile: the picker becomes a centered dialog (it cannot fit an anchored
  // dropdown beside the trigger on a phone). Desktop keeps the anchored panel
  // that the caller positions.
  const panelWidth = isMobile
    ? Math.min(width, (typeof window !== 'undefined' ? window.innerWidth : width) - 32)
    : width
  // The expand button: a labelled button rather than an icon (a glyph there
  // went unnoticed), sized to fill the search row's height.
  const expandStyle: React.CSSProperties = {
    cursor: 'pointer', userSelect: 'none', flexShrink: 0,
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    color: colors.textDim, border: '1px solid ' + colors.border,
    borderRadius: 4, padding: '0 10px', whiteSpace: 'nowrap',
    fontSize: isMobile ? fontSizes.base : fontSizes.sm,
  }

  const panelStyle: React.CSSProperties = isMobile ? {
    position: 'fixed',
    top: '50%',
    left: '50%',
    transform: 'translate(-50%, -50%)',
    width: panelWidth,
    maxWidth: panelWidth + 20,
    background: colors.overlayBg,
    border: '1px solid ' + colors.border,
    borderRadius: POPUP_RADIUS,
    maxHeight: '70vh',
    minHeight: 60,
    // The header/search stay put and only the rows scroll (see the inner
    // scroller below), so the panel itself never scrolls.
    display: 'flex',
    flexDirection: 'column',
    overflow: 'hidden',
    boxShadow: 'var(--niq-popup-shadow)',
    zIndex: 91,
  } : {
    // Hug the rows when asked (a short option set), capped by the caller's
    // width; otherwise the fixed width keeps long lists from jittering.
    ...(fitContent
      ? { width: 'max-content', minWidth: 180, maxWidth: width }
      : { width, maxWidth: width + 20 }),
    background: colors.overlayBg,
    border: '1px solid ' + colors.border,
    borderRadius: POPUP_RADIUS,
    // A taller visible window than before so a long option list shows more at
    // once; a floor on the empty/very-short state keeps it from looking cramped.
    maxHeight: 320,
    minHeight: 108,
    display: 'flex',
    flexDirection: 'column',
    overflow: 'hidden',
    boxShadow: 'var(--niq-popup-shadow)',
  }

  const handlePanelKeyDown = (e: React.KeyboardEvent<HTMLElement>) => {
    if (e.nativeEvent.isComposing) {
      onSearchKeyDown?.(e)
      return
    }
    if (handleMenuKey(e)) {
      e.preventDefault()
      return
    }
    onSearchKeyDown?.(e)
  }

  return (
    <>
      {/* Backdrop: blank space that dismisses the picker. The outside-click
          hook marks it for dismissal in the capture phase, so a wrapper that
          stops click propagation cannot keep the dialog stuck open. */}
      {isMobile && (
        <div
          data-popup-backdrop=""
          onClick={() => onDismiss?.()}
          style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.4)', zIndex: 90 }}
        />
      )}
      <div
        className="picker-dropdown"
        ref={panelRef}
        tabIndex={keyboardDriven && !hasSearch ? -1 : undefined}
        onKeyDown={keyboardDriven && !hasSearch ? handlePanelKeyDown : undefined}
        style={keyboardDriven && !hasSearch ? { ...panelStyle, outline: 'none' } : panelStyle}
        // A callers' global window-click handler closes the picker; stop the
        // click from escaping the panel so interacting with the search box or
        // rows (which don't close it) doesn't dismiss the whole dropdown. The
        // mobile backdrop is a separate sibling, so tapping it still closes.
        onClick={(e) => e.stopPropagation()}
      >
      {header !== '' && header != null && (
      <div
        className="picker-header"
        style={{
          // Symmetric vertical padding keeps the header text exactly centred
          // in the header band (including the clickable breadcrumb variant).
          padding: isMobile ? '10px 12px' : '8px 10px',
          fontSize: isMobile ? fontSizes.base : fontSizes.sm,
          color: colors.textDimmed,
          display: 'flex', alignItems: 'center', gap: 8,
          flexShrink: 0,
        }}
      >
        <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{header}</span>
        {/* Without a search row to share, the expand affordance stays up here. */}
        {!hasSearch && onExpand && (
          <span
            role="button"
            className="btn-hover"
            onMouseDown={(e) => e.preventDefault()}
            onClick={onExpand}
            style={expandStyle}
          >
            {expandLabel}
          </span>
        )}
      </div>
      )}
      {hasSearch && (
        /* The search is a full-bleed band at the top of the panel: its padding
           lines the typed text up with the option rows below. An optional
           expand/back action sits at the right end of the same band. */
        <div style={{ display: 'flex', alignItems: 'stretch', flexShrink: 0, background: colors.inputBg }}>
          <div style={{ flex: '1 1 0', minWidth: 0 }}>
            <MenuSearchInput
              inputRef={searchRef}
              value={searchValue}
              onChange={onSearchValueChange!}
              onFocus={onSearchFocus}
              onKeyDown={handlePanelKeyDown}
              placeholder={searchPlaceholder ?? ''}
              style={{ padding: isMobile ? '10px 12px' : '8px 12px' }}
            />
          </div>
          {onExpand && (
            <span
              role="button"
              className="btn-hover"
              onMouseDown={(e) => e.preventDefault()}
              onClick={onExpand}
              style={{
                ...expandStyle,
                border: 'none', borderRadius: 0, background: 'transparent',
                padding: '0 12px', color: colors.textDim,
              }}
            >
              {expandLabel}
            </span>
          )}
        </div>
      )}
      <MenuListScroller
        data-picker-scroll
        rowSelector='[data-picker-idx]'
        refreshKey={`${options.length}|${searchValue?.length ?? 0}|${options[0]?.id ?? ''}`}
      >
      {options.length === 0 && emptyMessage && (
        <div
          style={{
            padding: isMobile ? '12px' : '10px 12px',
            color: colors.textDimmed,
            fontSize: isMobile ? fontSizes.base : fontSizes.sm,
            lineHeight: 1.5,
          }}
        >
          {emptyMessage}
        </div>
      )}
      {options.map((opt, i) => {
        const selected = selectedIds ? selectedIds.includes(opt.id) : (selectedId !== undefined && selectedId === opt.id)
        const active = activeIndex === i
        const showGroup = !!opt.group && (i === 0 || options[i - 1].group !== opt.group)
        return (
          <Fragment key={opt.id}>
          {showGroup && (
            <div
              aria-hidden
              style={{
                padding: isMobile ? '12px 12px 2px' : '9px 12px 2px',
                fontSize: fontSizes.xs,
                color: colors.textDimmed,
                letterSpacing: '0.4px',
                userSelect: 'none',
              }}
            >
              {opt.group}
            </div>
          )}
          <div
            className="dd-row"
            data-picker-idx={i}
            title={opt.hint}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => onSelect(opt.id)}
            onMouseEnter={(e) => (onActivate ?? onActiveIndexChange)?.(i, e)}
            style={{
              padding: isMobile ? '12px' : '7px 12px',
              cursor: 'pointer',
              userSelect: 'none',
              display: 'flex',
              alignItems: 'center',
              gap: isMobile ? 10 : 8,
              fontSize: fontSizes.base,
              // The main line reads at the sidebar item's brightness; the
              // description below stays a step dimmer so it supports rather
              // than competes.
              color: selected ? colors.accent : colors.text,
              background: active ? highlightBg : undefined,
            }}
          >
            {/* Text block: left-aligned, flexes to fill. */}
            <span
              style={{
                flex: '1 1 auto',
                minWidth: 0,
                display: 'flex',
                flexDirection: 'column',
                gap: 2,
                textAlign: 'left',
              }}
            >
              <span style={{ display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0, textAlign: 'left' }}>
                {/* The label hugs its sublabel instead of growing: an id should
                    sit right after the name it belongs to, not be flung to the
                    far edge of the row. */}
                <span style={{ flex: '0 1 auto', minWidth: 0, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                  {highlight(opt.label)}
                </span>
                {opt.sublabel && (
                  // Reads as a second identity, not as prose: dim, small, and
                  // tight against the label it qualifies.
                  <span style={{ flexShrink: 0, color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>
                    {opt.sublabel}
                  </span>
                )}
              </span>
              {opt.description && (
                <span
                  style={{
                    fontSize: fontSizes.sm,
                    color: colors.textDimmed,
                    lineHeight: 1.4,
                    whiteSpace: 'nowrap',
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                  }}
                >
                  {opt.description}
                </span>
              )}
            </span>
            {/* Reserved right column for the selection check — the check never
                squeezes the text, and the text always starts flush left. */}
            <span
              style={{
                flexShrink: 0,
                width: 16,
                textAlign: 'right',
                color: selected ? colors.accent : colors.textDim,
                lineHeight: 1,
              }}
            >
              {selected ? '✓' : opt.hasChildren ? '›' : ''}
            </span>
          </div>
          </Fragment>
        )
      })}
      </MenuListScroller>
      {!hideHint && hintPos && (() => {
        const opt = options[hintPos.idx]
        if (!opt || (!opt.description && !opt.hint && !opt.group)) return null
        const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
        const vh = typeof window !== 'undefined' ? window.innerHeight : 800
        const margin = 8
        const gap = 8
        const width = Math.min(280, Math.max(120, vw - margin * 2))
        // Default to the right of the active row; when the card would cross
        // the viewport edge, flip to the row's left side. If neither side has
        // the full width, pick the roomier side and clamp inside the viewport.
        const rightStart = hintPos.right + gap
        const leftStart = hintPos.left - gap - width
        const fitsRight = rightStart + width <= vw - margin
        const fitsLeft = leftStart >= margin
        let left: number
        if (fitsRight) left = rightStart
        else if (fitsLeft) left = leftStart
        else left = (vw - margin - rightStart) >= (leftStart - margin) ? rightStart : leftStart
        left = Math.max(margin, Math.min(left, vw - margin - width))
        const top = Math.max(margin, Math.min(hintPos.top, vh - 140))
        return createPortal(
          <div
            aria-hidden
            data-picker-hint=""
            style={{
              position: 'fixed', left, top, width,
              zIndex: 1000, pointerEvents: 'none',
              background: colors.overlayBg, border: '1px solid ' + colors.border,
              borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
              padding: '9px 11px', display: 'flex', flexDirection: 'column', gap: 4,
              fontSize: fontSizes.sm, lineHeight: 1.5,
            }}
          >
            <div style={{ display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0 }}>
              <span style={{ color: colors.text, fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{opt.label}</span>
              {opt.sublabel && (
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', flexShrink: 0 }}>{opt.sublabel}</span>
              )}
            </div>
            {opt.group && <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{opt.group}</div>}
            {opt.description && <div style={{ color: colors.textMuted }}>{opt.description}</div>}
            {opt.hint && opt.hint !== opt.description && (
              <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{opt.hint}</div>
            )}
          </div>,
          document.body,
        )
      })()}
    </div>
    </>
  )
}