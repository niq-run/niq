import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'

export interface AnchoredPanelPos {
  left: number
  width: number
  top?: number
  bottom?: number
  maxHeight: number
}

interface UseAnchoredPanelOptions {
  open: boolean
  // Element the panel is anchored under (the input wrapper).
  anchorRef: RefObject<HTMLElement | null>
  // Called on a pointer press outside both the anchor and the panel.
  onOutsidePress: () => void
  // Called when Escape is pressed while the panel is open. Callers that already
  // handle Escape on the input itself can omit it.
  onEscape?: () => void
}

// useAnchoredPanel positions a portaled list panel under (or above, when there
// is more room) an anchor element and closes it on outside press / Escape. The
// caller renders the panel while it has items to show; this hook only owns the
// geometry and dismissal.
export function useAnchoredPanel({
  open,
  anchorRef,
  onOutsidePress,
  onEscape,
}: UseAnchoredPanelOptions): { panelRef: RefObject<HTMLDivElement | null>; pos: AnchoredPanelPos | null } {
  const [pos, setPos] = useState<AnchoredPanelPos | null>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  // Listeners register only while open; keep the latest callbacks in refs so
  // they never need to re-subscribe on every keystroke.
  const outsideRef = useRef(onOutsidePress)
  const escapeRef = useRef(onEscape)
  outsideRef.current = onOutsidePress
  escapeRef.current = onEscape

  useLayoutEffect(() => {
    if (!open) return
    const updatePos = () => {
      const r = anchorRef.current?.getBoundingClientRect()
      if (!r) return
      const gap = 4
      const spaceBelow = window.innerHeight - r.bottom - 8
      const spaceAbove = r.top - 8
      const up = spaceBelow < 120 && spaceAbove > spaceBelow
      setPos({
        left: r.left,
        width: r.width,
        maxHeight: Math.min(220, Math.max(80, up ? spaceAbove : spaceBelow)),
        ...(up ? { bottom: window.innerHeight - r.top + gap } : { top: r.bottom + gap }),
      })
    }
    updatePos()
    const onScroll = () => updatePos()
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', onScroll)
    return () => {
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', onScroll)
    }
  }, [open, anchorRef])

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (anchorRef.current?.contains(target) || panelRef.current?.contains(target)) return
      outsideRef.current()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') escapeRef.current?.()
    }
    document.addEventListener('mousedown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open, anchorRef])

  return { panelRef, pos }
}
