// Ctrl+W window commands, kept outside the App shell so the window/focus
// grammar has one home and stays testable as more focusable regions appear.
//
// Regions live in one visually ordered list; adding a panel means adding it to
// focusWindows. H/L move spatially, W cycles, P returns to the previous owner,
// V/S split (or open the focused sidebar worker in the split).
import { useEffect, useMemo, useRef } from 'react'
import { isEditableTarget } from '../shortcuts'
import type { FocusOwner } from './focus'
import type { WindowMove } from './windowLayout'

interface WindowCommandsOptions {
  focusOwner: FocusOwner
  prevFocusOwnerRef: { current: FocusOwner | null }
  split: boolean
  sidebarFocusable: boolean
  sidebarFocusWorkerRef: { current: string | null }
  focusPane: (pane: 0 | 1) => void
  focusSidebar: () => void
  enterSplit: () => void
  openWorkerInSplit: (id: string) => void
  movePane: (move: WindowMove) => void
  closeCurrentWindow: () => void
  onlyCurrentWindow: () => void
}

export function useWindowCommands({
  focusOwner,
  prevFocusOwnerRef,
  split,
  sidebarFocusable,
  sidebarFocusWorkerRef,
  focusPane,
  focusSidebar,
  enterSplit,
  openWorkerInSplit,
  movePane,
  closeCurrentWindow,
  onlyCurrentWindow,
}: WindowCommandsOptions): void {
  const pendingRef = useRef(false)
  const timerRef = useRef(0)
  const focusWindows = useMemo<FocusOwner[]>(() => {
    const out: FocusOwner[] = []
    if (sidebarFocusable) out.push('sidebar')
    out.push(0)
    if (split) out.push(1)
    return out
  }, [sidebarFocusable, split])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // Shift is allowed once Ctrl+W is pending: Vim spells the edge moves
      // <C-w>H / <C-w>L with capital letters, while <C-w>h / <C-w>l shift focus.
      if (e.metaKey || isEditableTarget(e.target) || document.querySelector('[role="dialog"]')) return
      // Ctrl+W is the Vim spelling, but on Windows/Linux the browser (and some
      // webviews) close the tab on it. Alt+W is accepted there as the prefix.
      const isPrefix = !e.shiftKey && (
        (e.ctrlKey && !e.altKey && e.key.toLowerCase() === 'w') ||
        (e.altKey && !e.ctrlKey && e.key.toLowerCase() === 'w'))
      if (isPrefix && !pendingRef.current) {
        // Capture phase and stop propagation: the chord's second key must not
        // also reach the focused region (e.g. sidebar h/l) or a pane shortcut.
        e.preventDefault()
        e.stopImmediatePropagation()
        pendingRef.current = true
        window.clearTimeout(timerRef.current)
        timerRef.current = window.setTimeout(() => { pendingRef.current = false }, 1500)
        return
      }
      if (!pendingRef.current) return
      pendingRef.current = false
      window.clearTimeout(timerRef.current)
      e.preventDefault()
      e.stopImmediatePropagation()
      const k = e.key.toLowerCase()
      const shifted = e.shiftKey
      const focusTarget = (owner: FocusOwner) => {
        if (owner === 'sidebar') focusSidebar()
        else focusPane(owner)
      }
      if ((k === 'h' || k === 'l') && shifted) {
        // Vim <C-w>H / <C-w>L: move the current pane to the far left / right.
        movePane(k === 'h' ? 'leftmost' : 'rightmost')
      } else if (k === 'h' || k === 'arrowleft' || k === 'l' || k === 'arrowright' || k === 'w') {
        e.preventDefault()
        const step = (k === 'h' || k === 'arrowleft') ? -1 : 1
        const cur = focusWindows.indexOf(focusOwner)
        if (cur < 0) {
          focusTarget(focusWindows[0])
          return
        }
        const at = k === 'w' ? (cur + 1) % focusWindows.length : cur + step
        if (at >= 0 && at < focusWindows.length) focusTarget(focusWindows[at])
      } else if (k === 'x') {
        // Vim <C-w>x: exchange the current pane with the next one.
        movePane('exchange')
      } else if (k === 'p') {
        e.preventDefault()
        const prev = prevFocusOwnerRef.current
        if (prev === 'sidebar' && sidebarFocusable) focusSidebar()
        else if (prev === 0 || prev === 1) focusPane(prev)
      } else if (k === 'c' || k === 'q') {
        // Vim's <C-w>c / :close (and <C-w>q / :q for a non-last window).
        e.preventDefault()
        closeCurrentWindow()
      } else if (k === 'o') {
        // Vim's <C-w>o / :only: keep only the current window.
        e.preventDefault()
        onlyCurrentWindow()
      } else if (k === 'v' || k === 's') {
        e.preventDefault()
        if (focusOwner === 'sidebar' && sidebarFocusWorkerRef.current) {
          openWorkerInSplit(sidebarFocusWorkerRef.current)
        } else if (!split) {
          enterSplit()
        }
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => {
      window.removeEventListener('keydown', onKey, true)
      window.clearTimeout(timerRef.current)
    }
  }, [focusOwner, prevFocusOwnerRef, sidebarFocusWorkerRef, focusWindows, sidebarFocusable, focusPane, focusSidebar, split, enterSplit, openWorkerInSplit, movePane, closeCurrentWindow, onlyCurrentWindow])
}
