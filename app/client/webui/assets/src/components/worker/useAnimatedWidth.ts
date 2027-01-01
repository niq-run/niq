import { useLayoutEffect, useRef, useState } from 'react'

// useAnimatedWidth measures an unconstrained inner content element and returns
// its natural pixel width. The owning element sets that width explicitly (with
// a CSS transition), letting inline tags animate between different label
// lengths instead of snapping when their text changes. ResizeObserver keeps the
// target current across font loads, language switches and status updates.
export function useAnimatedWidth<T extends HTMLElement>() {
  const ref = useRef<T>(null)
  const [width, setWidth] = useState<number | undefined>(undefined)

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const measure = () => {
      const next = el.offsetWidth
      setWidth(prev => (prev !== undefined && Math.abs(prev - next) < 0.5 ? prev : next))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  return { ref, width }
}
