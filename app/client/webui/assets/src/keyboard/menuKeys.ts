import type React from 'react'

// Shared keyboard contract for dropdowns, menus and list panels.
//
// Selection movement: ↑/↓ and Ctrl+P/N (next/previous). Ctrl+Y/E scroll the
// list viewport up/down WITHOUT moving the selected row (Vim window-scroll
// semantics). Components may opt into Vim's j/k for movement too.

export interface MenuKeyEvent {
  key: string
  ctrlKey?: boolean
  metaKey?: boolean
  altKey?: boolean
  shiftKey?: boolean
  isComposing?: boolean
  keyCode?: number
}

export function isComposingKey(e: MenuKeyEvent): boolean {
  return !!e.isComposing || e.keyCode === 229
}

// menuMoveDelta returns +1 (next row) or -1 (previous row) for the shared
// selection keys, 0 for everything else. `letters` opts into j/k.
export function menuMoveDelta(e: MenuKeyEvent, opts?: { letters?: boolean }): -1 | 0 | 1 {
  if (isComposingKey(e)) return 0
  const key = e.key
  if (key === 'ArrowDown') return 1
  if (key === 'ArrowUp') return -1
  const lower = key.toLowerCase()
  if (e.ctrlKey && !e.metaKey && !e.altKey) {
    if (lower === 'n') return 1
    if (lower === 'p') return -1
    return 0
  }
  if (opts?.letters && !e.ctrlKey && !e.metaKey && !e.altKey) {
    if (lower === 'j') return 1
    if (lower === 'k') return -1
  }
  return 0
}

// menuScrollDelta handles the pure viewport scroll keys: Ctrl+E scrolls down,
// Ctrl+Y scrolls up; the selected row is intentionally untouched.
export function menuScrollDelta(e: MenuKeyEvent): -1 | 0 | 1 {
  if (isComposingKey(e)) return 0
  if (!e.ctrlKey || e.metaKey || e.altKey) return 0
  const lower = e.key.toLowerCase()
  if (lower === 'e') return 1
  if (lower === 'y') return -1
  return 0
}

// menuPageDelta handles the page-jump keys: PageDown/PageUp move the active
// row by one viewport page. (Ctrl+E/Ctrl+Y stay line-scroll only.)
export function menuPageDelta(e: MenuKeyEvent): -1 | 0 | 1 {
  if (isComposingKey(e)) return 0
  if (e.key === 'PageDown') return 1
  if (e.key === 'PageUp') return -1
  return 0
}

// Scroll the list by one row (Vim Ctrl+E/Ctrl+Y line scroll) without changing
// the selection.
export function scrollMenuBy(el: HTMLElement | null | undefined, delta: -1 | 1, rowHeight = 32): void {
  if (!el) return
  el.scrollBy({ top: delta * Math.max(16, Math.min(96, Math.round(rowHeight))) })
}

// stepActive moves a highlighted index with wrapping, optionally skipping
// disabled rows. Returns -1 when there is nothing selectable.
export function stepActive(
  current: number,
  delta: -1 | 1,
  count: number,
  enabled?: (index: number) => boolean,
): number {
  if (count <= 0) return -1
  let i = current < 0 ? (delta > 0 ? -1 : 0) : Math.min(Math.max(current, 0), count - 1)
  for (let step = 0; step < count; step++) {
    i = (i + delta + count) % count
    if (!enabled || enabled(i)) return i
  }
  return current >= 0 && current < count ? current : -1
}

// stepPage moves the active row by one viewport page, clamping at the ends
// (unlike arrow/page wrapping) and skipping disabled rows.
export function stepPage(
  current: number,
  direction: -1 | 1,
  count: number,
  pageSize: number,
  enabled?: (index: number) => boolean,
): number {
  if (count <= 0) return -1
  const step = Math.max(1, pageSize)
  let target: number
  if (current < 0) {
    target = direction > 0 ? Math.min(count - 1, step - 1) : Math.max(0, count - step)
  } else {
    target = Math.min(count - 1, Math.max(0, current + direction * step))
  }
  const valid = (i: number) => !enabled || enabled(i)
  for (let i = target; i >= 0 && i < count; i += direction) {
    if (valid(i)) return i
  }
  for (let i = target; i >= 0 && i < count; i -= direction) {
    if (valid(i)) return i
  }
  return current >= 0 && current < count ? current : -1
}

// scrollMenuRow keeps one row aligned inside a menu's scroll viewport.
//   center  — used for keyboard selection movement once the row reaches the
//             middle: the viewport scrolls until the row sits centred, then
//             clamps at the top/bottom edge (so the first/last rows stay put).
//   nearest — bring an off-screen row just into view (hover/reset/open); a
//             visible row is left untouched.
export function scrollMenuRow(
  scroller: HTMLElement | null | undefined,
  row: HTMLElement | null | undefined,
  mode: 'center' | 'nearest' = 'nearest',
): void {
  if (!scroller || !row) return
  const sr = scroller.getBoundingClientRect()
  const rr = row.getBoundingClientRect()
  if (sr.height <= 0 || rr.height <= 0) return
  const max = Math.max(0, scroller.scrollHeight - scroller.clientHeight)
  let next: number | null = null
  if (mode === 'center') {
    next = scroller.scrollTop + (rr.top + rr.height / 2 - sr.top) - scroller.clientHeight / 2
  } else if (rr.top < sr.top) {
    next = scroller.scrollTop + (rr.top - sr.top)
  } else if (rr.bottom > sr.bottom) {
    next = scroller.scrollTop + (rr.bottom - sr.bottom)
  }
  if (next === null) return
  scroller.scrollTop = Math.max(0, Math.min(max, Math.round(next)))
}

// menuPageSize estimates how many rows fit in a menu viewport, leaving one
// overlap row as context on the next page.
export function menuPageSize(
  scroller: HTMLElement | null | undefined,
  current: number,
  getRow: ((index: number) => HTMLElement | null | undefined) | undefined,
  count: number,
): number {
  const probe = getRow?.(Math.max(0, current)) ?? getRow?.(0)
  const rowH = probe?.getBoundingClientRect().height || 32
  const viewH = scroller?.clientHeight || 0
  if (viewH > rowH * 2) return Math.max(1, Math.floor(viewH / rowH) - 1)
  return Math.max(1, Math.min(Math.max(1, count), 8))
}

// MenuListKeyState is the common navigation state shared by every dropdown,
// picker level and popup menu. Movement/page/scroll keys all go through this
// one contract; callers only supply the row lookup and current-index setter.
export interface MenuListKeyState {
  count: number
  current: number
  setCurrent: (index: number) => void
  enabled?: (index: number) => boolean
  letters?: boolean
  scroller?: HTMLElement | null
  getRow?: (index: number) => HTMLElement | null | undefined
  // Called before onCurrentChange on a keyboard move (e.g. to open the side
  // preview in a cascade picker).
  onMove?: () => void
}

export type MenuKeyInput = MenuKeyEvent | React.KeyboardEvent

export function asMenuKeyEvent(e: MenuKeyInput): MenuKeyEvent {
  if ('nativeEvent' in e) {
    return {
      key: e.key,
      ctrlKey: e.ctrlKey,
      metaKey: e.metaKey,
      altKey: e.altKey,
      shiftKey: e.shiftKey,
      isComposing: e.nativeEvent?.isComposing,
      keyCode: e.keyCode,
    }
  }
  return e
}

// menuListKeyAction handles the shared menu navigation keys in priority order:
// Ctrl+E/Y line scroll, PageUp/PageDown page jumps, then arrow/Ctrl+N/P moves.
// Keyboard moves keep the selected row centred once it reaches the viewport
// middle (until the scroll clamps at an edge). Returns true when handled.
export function menuListKeyAction(e: MenuKeyEvent, state: MenuListKeyState): boolean {
  const scrollDelta = menuScrollDelta(e)
  if (scrollDelta !== 0) {
    if (!state.scroller) return false
    const selection = state.current >= 0 && state.count > 0
      ? {
          current: state.current,
          count: state.count,
          getRow: (i: number) => state.getRow?.(i) ?? null,
          setCurrent: state.setCurrent,
          enabled: state.enabled,
        }
      : undefined
    scrollMenuViewport(state.scroller, scrollDelta, selection)
    return true
  }
  const pageDelta = menuPageDelta(e)
  if (pageDelta !== 0 && state.count > 0) {
    const page = menuPageSize(state.scroller, state.current, state.getRow, state.count)
    const next = stepPage(state.current, pageDelta, state.count, page, state.enabled)
    if (next !== state.current && next >= 0) {
      state.onMove?.()
      state.setCurrent(next)
      const row = state.getRow?.(next)
      if (state.scroller && row) scrollMenuRow(state.scroller, row, 'center')
    }
    return true
  }
  const delta = menuMoveDelta(e, { letters: state.letters })
  if (delta !== 0 && state.count > 0) {
    const next = stepActive(state.current, delta, state.count, state.enabled)
    if (next !== state.current && next >= 0) {
      state.onMove?.()
      state.setCurrent(next)
      const row = state.getRow?.(next)
      if (state.scroller && row) scrollMenuRow(state.scroller, row, 'center')
    }
    return true
  }
  return false
}

// React event convenience wrappers (nativeEvent carries composition state).
export function reactMenuMoveDelta(e: React.KeyboardEvent, opts?: { letters?: boolean }): -1 | 0 | 1 {
  return menuMoveDelta({
    key: e.key,
    ctrlKey: e.ctrlKey,
    metaKey: e.metaKey,
    altKey: e.altKey,
    shiftKey: e.shiftKey,
    isComposing: e.nativeEvent?.isComposing,
    keyCode: e.keyCode,
  }, opts)
}

export function reactMenuScrollDelta(e: React.KeyboardEvent): -1 | 0 | 1 {
  return menuScrollDelta({
    key: e.key,
    ctrlKey: e.ctrlKey,
    metaKey: e.metaKey,
    altKey: e.altKey,
    shiftKey: e.shiftKey,
    isComposing: e.nativeEvent?.isComposing,
    keyCode: e.keyCode,
  })
}

// Scroll the menu one row in the given direction. When selection is supplied
// and the scroll leaves the selected row outside the visible region, the
// selection follows the direction of travel: scrolling down lands on the first
// visible enabled row, scrolling up on the last visible enabled row.
export function scrollMenuViewport(
  scroller: HTMLElement | null | undefined,
  delta: -1 | 1,
  selection?: {
    current: number
    count: number
    getRow: (index: number) => HTMLElement | null | undefined
    setCurrent: (index: number) => void
    enabled?: (index: number) => boolean
  },
): void {
  if (!scroller) return
  let rowH = 32
  if (selection && selection.count > 0) {
    const at = selection.current >= 0 && selection.current < selection.count
      ? selection.current
      : (delta > 0 ? 0 : selection.count - 1)
    const probe = selection.getRow(at) ?? selection.getRow(0)
    const h = probe?.getBoundingClientRect().height
    if (h && h > 0) rowH = Math.round(h)
  }
  scroller.scrollBy({ top: delta * rowH })
  if (!selection || selection.count <= 0) return
  const sr = scroller.getBoundingClientRect()
  const isVisible = (el: HTMLElement | null | undefined) => {
    if (!el) return false
    const r = el.getBoundingClientRect()
    return r.bottom > sr.top + 1 && r.top < sr.bottom - 1
  }
  const cur = selection.current
  if (cur >= 0 && cur < selection.count && isVisible(selection.getRow(cur))) return
  const ok = (i: number) => !selection.enabled || selection.enabled(i)
  if (delta > 0) {
    for (let i = 0; i < selection.count; i++) {
      if (ok(i) && isVisible(selection.getRow(i))) {
        selection.setCurrent(i)
        return
      }
    }
  } else {
    for (let i = selection.count - 1; i >= 0; i--) {
      if (ok(i) && isVisible(selection.getRow(i))) {
        selection.setCurrent(i)
        return
      }
    }
  }
}
