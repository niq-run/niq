// Fullscreen placement shared by full-screen replies and diagrams. There are
// two levels: app-level covers the whole app window, while pane-level covers
// only the split/conversation pane that owns the control (the other pane and
// the sidebar stay usable). Cmd/Ctrl+click opens app-level; adding Shift opens
// pane-level. A diagram opened while a reply is already full screen mounts
// inside that reply's layer so it never gets hidden behind it.
import { createContext, useContext } from 'react'
import { isMacPlatform } from '../../shortcuts'

export type FullscreenMode = 'app' | 'pane'

// Which conversation pane the component tree belongs to (0/1). Absent outside
// the talk panes, where pane-level falls back to app-level.
export const PaneIndexContext = createContext<number | null>(null)

// The root element of the fullscreen reply currently on top of this subtree.
export const FullscreenLayerContext = createContext<HTMLElement | null>(null)

export function usePaneIndex(): number | null {
  return useContext(PaneIndexContext)
}

export interface FullscreenPlacement {
  target: HTMLElement
  // True when the layer must position itself absolutely inside target (a pane
  // shell or a full-screen reply layer) instead of fixed over the viewport.
  contained: boolean
  pane: number
}

export function useFullscreenPlacement(mode: FullscreenMode): FullscreenPlacement | null {
  const pane = useContext(PaneIndexContext)
  const layer = useContext(FullscreenLayerContext)
  if (typeof document === 'undefined') return null
  const paneIndex = pane ?? 0
  if (mode === 'pane' && pane !== null) {
    if (layer) return { target: layer, contained: true, pane: paneIndex }
    const shell = document.querySelector<HTMLElement>(`[data-pane-shell="${pane}"]`)
    if (shell) return { target: shell, contained: true, pane: paneIndex }
  }
  return { target: document.body, contained: false, pane: paneIndex }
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
