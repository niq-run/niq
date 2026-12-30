// Fullscreen placement shared by full-screen replies and diagrams. There are
// two levels: app-level covers the whole app window, while pane-level covers
// only the split/conversation pane that owns the control (the other pane and
// the sidebar stay usable). Cmd/Ctrl+click opens app-level; adding Shift opens
// pane-level. A diagram opened while a reply is already full screen mounts
// inside that reply's layer so it never gets hidden behind it.
import { createContext, useContext } from 'react'
import { isMacPlatform } from '../../shortcuts'

export type FullscreenMode = 'app' | 'pane' | 'other'

// Which conversation pane the component tree belongs to (0/1). Absent outside
// the talk panes, where pane-level falls back to app-level.
export const PaneIndexContext = createContext<number | null>(null)

// True while the two-pane split is on screen.
export const SplitShownContext = createContext(false)

export function useSplitShown(): boolean {
  return useContext(SplitShownContext)
}

// Opening a reply in the other pane from a single-pane view first has to open
// the split. The single view unmounts when that happens, so the request is
// carried here by event id until the remounted pane hosts the reader.
export interface OtherPaneFullscreenBridge {
  pendingEvtId: string | null
  open: (evtId: string) => void
  consume: (evtId: string) => void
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

// The fullscreen reply currently on top of this subtree, if any.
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
    // Read a reply full screen across the split without replacing what the
    // other pane is showing: the layer is a temporary overlay inside that
    // pane's shell, and removing it reveals the pane's unchanged content. The
    // pane index stays the reply's owning pane so reader sizes and Cmd+wheel
    // continue to target the settings that own this reply.
    if (pane === null || !splitShown) return null
    const other = document.querySelector<HTMLElement>(`[data-pane-shell="${1 - pane}"]`)
    if (!other) return null
    return { target: other, contained: true, pane: paneIndex, windowLevel: false }
  }
  return { target: document.body, contained: false, pane: paneIndex, windowLevel: true }
}

// The modifier+Shift/click mode for a click event. Plain clicks and the bare
// platform modifier are app-level; adding Shift asks for pane-level.
export function fullscreenShortcutMode(e: { metaKey: boolean; ctrlKey: boolean; shiftKey: boolean; altKey?: boolean }): FullscreenMode | null {
  const mod = isMacPlatform() ? e.metaKey : e.ctrlKey
  if (!mod || e.altKey) return null
  return e.shiftKey ? 'pane' : 'app'
}

export function fullscreenClickMode(e: { metaKey: boolean; ctrlKey: boolean; shiftKey: boolean; altKey?: boolean }): FullscreenMode {
  return fullscreenShortcutMode(e) ?? 'app'
}
