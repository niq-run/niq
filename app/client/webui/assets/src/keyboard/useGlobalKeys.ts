// The global keys that sit above the focus owner: quick switcher (⌘/Ctrl+P),
// help (?), and normal-mode ex/insert entry (:, /, i). Mode routing lives here
// so components do not each re-check editable targets and dialogs:
//   dialog open     → the dialog owns the keyboard
//   editable target → insert mode; only global combos above apply
//   focusOwner      → sidebar / pane normal keys (handled by those regions)
import { useEffect, type Dispatch, type SetStateAction } from 'react'
import { isEditableTarget, isMacPlatform } from '../shortcuts'
import type { FocusOwner } from './focus'

interface GlobalKeysOptions {
  focusOwner: FocusOwner
  setPaletteOpen: Dispatch<SetStateAction<boolean>>
  setShortcutsOpen: Dispatch<SetStateAction<boolean>>
  setExMenu: Dispatch<SetStateAction<':' | '/' | null>>
  focusComposer: () => void
}

export function useGlobalKeys({
  focusOwner,
  setPaletteOpen,
  setShortcutsOpen,
  setExMenu,
  focusComposer,
}: GlobalKeysOptions): void {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const mod = isMacPlatform() ? e.metaKey : e.ctrlKey
      if (mod && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'p') {
        // On non-mac Ctrl+P is also the sidebar list's "previous row" key
        // while the sidebar owns focus; let that handler take it.
        if (focusOwner === 'sidebar' && !isMacPlatform()) return
        e.preventDefault()
        setPaletteOpen((v) => !v)
        return
      }
      // "?" is a plain character: never steal it from a field or a dialog.
      if (!mod && !e.altKey && e.key === '?' && !isEditableTarget(e.target) &&
        !document.querySelector('[role="dialog"]')) {
        e.preventDefault()
        setShortcutsOpen(true)
        return
      }
      // Normal mode only: insert mode (editable target) and dialogs never
      // receive : / i from here. The sidebar shares the ex command line (`:`),
      // while `/` and `i` belong to the talk pane because the sidebar binds
      // `/` to its own worker search.
      if (mod || e.altKey || e.ctrlKey || isEditableTarget(e.target) || document.querySelector('[role="dialog"]')) return
      if (e.key === ':') {
        e.preventDefault()
        setExMenu(':')
        return
      }
      if (focusOwner !== 0 && focusOwner !== 1) return
      if (e.key === '/') {
        e.preventDefault()
        setExMenu('/')
      } else if (e.key === 'i') {
        e.preventDefault()
        focusComposer()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [focusOwner, setPaletteOpen, setShortcutsOpen, setExMenu, focusComposer])
}
