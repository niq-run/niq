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
