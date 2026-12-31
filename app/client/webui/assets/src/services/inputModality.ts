// Last user input modality: whether the most recent interaction came from a
// pointer or the keyboard. Menus/pickers use this when they open so a row is
// only auto-highlighted for keyboard-initiated opens; pointer-opened lists
// start with nothing selected until hover or arrow keys choose a row.
//
// Listeners are capture-phase on the window so the modality is updated before
// React's click/keydown handlers open a menu.
export type InputModality = 'pointer' | 'keyboard'

let lastModality: InputModality = 'pointer'

if (typeof window !== 'undefined') {
  const pointer = () => { lastModality = 'pointer' }
  const keyboard = () => { lastModality = 'keyboard' }
  window.addEventListener('pointerdown', pointer, true)
  window.addEventListener('pointermove', pointer, { capture: true, passive: true })
  window.addEventListener('mousedown', pointer, true)
  window.addEventListener('mousemove', pointer, { capture: true, passive: true })
  window.addEventListener('touchstart', pointer, { capture: true, passive: true })
  window.addEventListener('keydown', keyboard, true)
}

export function lastInputModality(): InputModality {
  return lastModality
}
