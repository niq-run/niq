// Fullscreen placement shared by full-screen replies, tables, diagrams and the
// file preview's Markdown reader. There are three levels: app-level covers the
// whole app window, pane-level covers only the split/conversation pane that
// owns the control, and other-pane shows the surface temporarily inside the
// neighbouring split pane without replacing what that pane is showing. Cmd/Ctrl
// +click opens app-level; adding Shift opens pane-level. A nested fullscreen
// opened inside a pane-level layer stays with that layer, and one opened while
// a reply/markdown reader is already full screen mounts inside that layer so it
// never gets hidden behind it.
import { createContext, useCallback, useContext, useEffect, useMemo } from 'react'
import { isModifierKeyDown } from '../../shortcuts'
import { useIsMobile } from '../../hooks/useIsMobile'

export type FullscreenMode = 'app' | 'pane' | 'other'

// Which conversation pane the component tree belongs to (0/1). Absent outside
// the talk panes, where pane-level falls back to app-level.
export const PaneIndexContext = createContext<number | null>(null)

// True while the two-pane split is on screen.
export const SplitShownContext = createContext(false)

// Whether the enclosing talk view is actually on screen. Split view keeps both
// panes visible; a single-mode conversation cache keeps inactive views mounted
// but hidden, and those must not claim a pending other-pane fullscreen.
export const ViewShownContext = createContext(true)

export function useSplitShown(): boolean {
  return useContext(SplitShownContext)
}

export function useViewShown(): boolean {
  return useContext(ViewShownContext)
}

// Opening any fullscreen surface in the other pane from a single-pane view
// first has to open the split. The single view unmounts when that happens, so
// the request is carried here by a stable key until the remounted surface
// claims it. Keys are namespaced by content (response id, diagram/table
// fingerprint, file tab) so the same component on both sides of the remount
// finds its request again.
export interface OtherPaneFullscreenBridge {
  pendingKey: string | null
  open: (key: string) => void
  // Claims the pending request; false when another surface already claimed it.
  consume: (key: string) => boolean
}

export const OtherPaneFullscreenContext = createContext<OtherPaneFullscreenBridge | null>(null)

export function useOtherPaneFullscreen(): OtherPaneFullscreenBridge | null {
  return useContext(OtherPaneFullscreenContext)
}

export interface FullscreenLayer {
  el: HTMLElement
  // True when the layer itself spans the whole app window (app-level), so a
  // nested full screen mounts inside it still has the window's top-left corner.
  windowLevel: boolean
}

// The fullscreen reply/reader currently on top of this subtree, if any.
export const FullscreenLayerContext = createContext<FullscreenLayer | null>(null)

export function usePaneIndex(): number | null {
  return useContext(PaneIndexContext)
}

export interface FullscreenPlacement {
  target: HTMLElement
  // True when the layer must position itself absolutely inside target (a pane
  // shell or a full-screen reply layer) instead of fixed over the viewport.
  contained: boolean
  pane: number
  // True when the layer's own top-left corner is the window's top-left corner.
  // App-level is always window-level; a pane-level layer nested in an
  // app-level full-screen reply keeps covering the whole window.
  windowLevel: boolean
}

export function useFullscreenPlacement(mode: FullscreenMode): FullscreenPlacement | null {
  const pane = useContext(PaneIndexContext)
  const layer = useContext(FullscreenLayerContext)
  const splitShown = useContext(SplitShownContext)
  if (typeof document === 'undefined') return null
  const paneIndex = pane ?? 0
  if (mode === 'pane' && pane !== null) {
    if (layer) return { target: layer.el, contained: true, pane: paneIndex, windowLevel: layer.windowLevel }
    const shell = document.querySelector<HTMLElement>(`[data-pane-shell="${pane}"]`)
    if (shell) return { target: shell, contained: true, pane: paneIndex, windowLevel: false }
  }
  if (mode === 'other') {
    // Read a surface full screen across the split without replacing what the
    // other pane is showing: the layer is a temporary overlay inside that
    // pane's shell, and removing it reveals the pane's unchanged content. The
    // pane index stays the surface's owning pane so reader sizes and Cmd+wheel
    // continue to target the settings that own it.
    if (pane === null || !splitShown) return null
    const other = document.querySelector<HTMLElement>(`[data-pane-shell="${1 - pane}"]`)
    if (!other) return null
    return { target: other, contained: true, pane: paneIndex, windowLevel: false }
  }
  return { target: document.body, contained: false, pane: paneIndex, windowLevel: true }
}

// The modifier+Shift/click mode for a click event. Plain clicks and the bare
// platform modifier are app-level; adding Shift asks for pane-level. The
// modifier comes from the event's authoritative modifier state (WebViews can
// leave a stale metaKey/ctrlKey on mouse events after the key is released).
export function fullscreenShortcutMode(e: {
  metaKey?: boolean
  ctrlKey?: boolean
  shiftKey: boolean
  altKey?: boolean
  getModifierState?: (key: 'Meta' | 'Control') => boolean
}): FullscreenMode | null {
  if (!isModifierKeyDown(e) || e.altKey) return null
  return e.shiftKey ? 'pane' : 'app'
}

export function fullscreenClickMode(e: {
  metaKey?: boolean
  ctrlKey?: boolean
  shiftKey: boolean
  altKey?: boolean
  getModifierState?: (key: 'Meta' | 'Control') => boolean
}): FullscreenMode {
  return fullscreenShortcutMode(e) ?? 'app'
}

// True when the click lands on an active text selection belonging to this
// element (for example the mouseup that ends a drag-select, or a click after
// double-click selection). Such a click must not also trigger the card-wide
// fullscreen shortcut.
export function hasTextSelectionIn(el: EventTarget | null): boolean {
  if (!(el instanceof Element)) return false
  const sel = typeof window !== 'undefined' ? window.getSelection() : null
  if (!sel || sel.isCollapsed || !sel.toString().trim()) return false
  const nodeEl = (node: Node | null): Element | null => {
    if (!node) return null
    return node.nodeType === 1 ? node as Element : node.parentElement
  }
  const anchor = nodeEl(sel.anchorNode)
  const focus = nodeEl(sel.focusNode)
  return (!!anchor && el.contains(anchor)) || (!!focus && el.contains(focus))
}

// Stable content-addressed key for surfaces identified by their rendered
// content (Markdown tables and Mermaid diagrams) rather than an event id.
export function fullscreenKey(kind: string, value: string): string {
  let hash = 0x811c9dc5
  for (let i = 0; i < value.length; i++) {
    hash ^= value.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193)
  }
  return `${kind}:${(hash >>> 0).toString(36)}:${value.length.toString(36)}`
}

// Shared behaviour for every fullscreen-capable surface: computes whether the
// other-pane mode can be offered, claims a pending single-view request after
// the split remounts, closes an other-pane overlay if the split goes away, and
// exposes the action that opens in the other pane (entering the split first
// when needed).
export function useOtherPaneFullscreenControl({
  key, full, setFull, viewShown,
}: {
  key: string | null
  full: FullscreenMode | null
  setFull: (mode: FullscreenMode | null) => void
  viewShown?: boolean
}) {
  const isMobile = useIsMobile()
  const pane = usePaneIndex()
  const splitShown = useSplitShown()
  const otherPane = useOtherPaneFullscreen()
  const layer = useContext(FullscreenLayerContext)
  const contextViewShown = useViewShown()
  const shown = viewShown ?? contextViewShown
  // Inside an app-level fullscreen reader the other pane is covered by the
  // reader itself, so offering "other pane" there would open behind it. A
  // pane-level layer leaves the other pane visible and keeps the option.
  const canOtherPane = !isMobile && pane !== null && otherPane !== null && key !== null && !(layer && layer.windowLevel)
  useEffect(() => {
    if (!splitShown && full === 'other') setFull(null)
  }, [splitShown, full, setFull])
  useEffect(() => {
    if (!otherPane || !splitShown || !shown || full !== null || pane !== 0 || key === null) return
    if (otherPane.pendingKey !== key) return
    if (!otherPane.consume(key)) return
    setFull('other')
  }, [otherPane, splitShown, shown, full, pane, key, setFull])
  const openOtherPaneFullscreen = useCallback(() => {
    if (!key) return
    if (splitShown) setFull('other')
    else otherPane?.open(key)
  }, [key, splitShown, setFull, otherPane])
  return useMemo(() => ({ canOtherPane, openOtherPaneFullscreen }), [canOtherPane, openOtherPaneFullscreen])
}
