import { useEffect, useRef } from 'react'

// Dismiss a floating surface when a click lands outside its own DOM. The
// listener runs in the capture phase so page controls that stop click
// propagation (composer buttons, the editor, nested popups) cannot trap the
// surface open — the usual touch-screen failure where tapping the blank
// backdrop of an anchored picker does nothing.
//
// `isInside` should return true for the surface's own DOM (including portalled
// panels) and for the control that opened it, so tapping the trigger keeps its
// normal toggle/close behavior instead of closing and immediately reopening.
export function useDismissOnOutside(
  active: boolean,
  onDismiss: () => void,
  isInside: (target: Element) => boolean,
) {
  const onDismissRef = useRef(onDismiss)
  const isInsideRef = useRef(isInside)
  onDismissRef.current = onDismiss
  isInsideRef.current = isInside

  useEffect(() => {
    if (!active) return
    const onClick = (e: MouseEvent) => {
      const target = e.target
      if (!(target instanceof Element)) return
      // A backdrop is part of the popup's own DOM, but it is still "blank
      // space" to the user: always treat it as outside.
      if (target.closest('[data-popup-backdrop]')) {
        onDismissRef.current()
        return
      }
      if (isInsideRef.current(target)) return
      onDismissRef.current()
    }
    document.addEventListener('click', onClick, true)
    return () => document.removeEventListener('click', onClick, true)
  }, [active])
}
