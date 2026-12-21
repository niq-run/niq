// Global keyboard focus ownership for the WebUI's normal-mode keys.
//
// Exactly one region owns plain keys at a time: the sidebar selector or one
// talk pane. Ctrl+W window commands move that ownership; pane content, the
// sidebar, and App's global normal-mode shortcuts all consult this one state
// instead of guessing from hover/DOM focus.
import { createContext, useContext, type ReactNode } from 'react'

// A pane index (0 | 1), or the sidebar selector.
export type FocusOwner = 'sidebar' | 0 | 1

export interface FocusContextValue {
  owner: FocusOwner
  // The pane that pane-targeted actions address while the sidebar is focused:
  // the pane the user came from (NERDTree's "previous window" rule for o/Enter).
  targetPane: 0 | 1
  focusPane: (pane: 0 | 1) => void
  focusSidebar: () => void
}

const FocusContext = createContext<FocusContextValue>({
  owner: 0,
  targetPane: 0,
  focusPane: () => {},
  focusSidebar: () => {},
})

export function FocusProvider({ value, children }: { value: FocusContextValue; children: ReactNode }) {
  return <FocusContext.Provider value={value}>{children}</FocusContext.Provider>
}

export function useFocusOwner(): FocusContextValue {
  return useContext(FocusContext)
}
