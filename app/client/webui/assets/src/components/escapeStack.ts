// A stack for Escape-driven overlays (full-screen readers, full-screen
// diagrams, ...). Each open layer pushes a handler; a single document listener
// dispatches Escape to the TOPMOST layer only and swallows the event, so a
// diagram opened inside a full-screen reply closes on the first Escape while
// the reply full screen stays up — a second Escape then closes that.
type EscHandler = () => void

const stack: EscHandler[] = []
let installed = false

function onKeyDown(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  const top = stack[stack.length - 1]
  if (!top) return
  e.preventDefault()
  e.stopImmediatePropagation()
  top()
}

export function pushEscape(fn: EscHandler): () => void {
  if (!installed) {
    document.addEventListener('keydown', onKeyDown, true)
    installed = true
  }
  stack.push(fn)
  return () => {
    const i = stack.lastIndexOf(fn)
    if (i >= 0) stack.splice(i, 1)
  }
}
