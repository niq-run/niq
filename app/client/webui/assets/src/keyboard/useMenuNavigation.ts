// One keyboard-navigation handler shared by dropdowns, pickers, cascades and
// popup menus: movement (arrows / Ctrl+N/P / optional j/k), page jumps
// (PageUp/PageDown), and line scrolling (Ctrl+E/Y) all go through
// menuListKeyAction so their scrolling/selection contract cannot drift.
import { useCallback, useRef } from 'react'
import { asMenuKeyEvent, menuListKeyAction, type MenuKeyInput } from './menuKeys'

export interface MenuNavigationOptions {
  count: number
  current: number
  onCurrentChange: (index: number) => void
  enabled?: (index: number) => boolean
  letters?: boolean
  onMove?: () => void
  getScroller?: () => HTMLElement | null | undefined
  getRow?: (index: number) => HTMLElement | null | undefined
}

export function useMenuNavigation(options: MenuNavigationOptions): (e: MenuKeyInput) => boolean {
  const ref = useRef(options)
  ref.current = options
  return useCallback((e: MenuKeyInput): boolean => {
    const o = ref.current
    return menuListKeyAction(asMenuKeyEvent(e), {
      count: o.count,
      current: o.current,
      setCurrent: o.onCurrentChange,
      enabled: o.enabled,
      letters: o.letters,
      onMove: o.onMove,
      scroller: o.getScroller?.() ?? null,
      getRow: o.getRow ? (i) => o.getRow!(i) : undefined,
    })
  }, [])
}
