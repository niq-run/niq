// Window-order operations for Ctrl+W commands, matching Vim's window
// movement grammar. Kept as a pure permutation over pane slots so supporting
// more than two panes later only widens the arrays it reorders.

export type WindowMove = 'exchange' | 'leftmost' | 'rightmost'

// Returns dest[from] = to, where `from` is the old slot index and `to` is its
// position after the move. `current` is the slot of the focused pane.
export function windowPermutation(count: number, current: number, move: WindowMove): number[] {
  const identity = Array.from({ length: count }, (_, i) => i)
  if (count < 2 || current < 0 || current >= count) return identity
  if (move === 'exchange') {
    // Vim exchanges with the next window, wrapping to the previous one when
    // the current window is the last.
    const other = current + 1 < count ? current + 1 : current - 1
    const dest = [...identity]
    ;[dest[current], dest[other]] = [dest[other], dest[current]]
    return dest
  }
  const target = move === 'leftmost' ? 0 : count - 1
  if (target === current) return identity
  // Move current to the edge and shift the slots in between one step over.
  const order = [...identity]
  order.splice(current, 1)
  order.splice(target, 0, current)
  const dest = new Array<number>(count)
  order.forEach((from, to) => { dest[from] = to })
  return dest
}
