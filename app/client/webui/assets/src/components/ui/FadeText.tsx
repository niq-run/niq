// Single-line text that clips with a soft right fade instead of an ellipsis
// when it outgrows its slot. Mirrors the sidebar's clipped-text treatment so
// long model / provider names melt out at the edge instead of ending on a hard
// "…". The fade is applied only while the content actually overflows.
import { useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'

export default function FadeText({ children, className, style, title, fade = 18 }: {
  children: ReactNode
  className?: string
  style?: CSSProperties
  title?: string
  fade?: number
}) {
  const ref = useRef<HTMLSpanElement>(null)
  const [clipped, setClipped] = useState(false)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const measure = () => {
      const next = el.scrollWidth > el.clientWidth + 0.5
      setClipped((prev) => (prev === next ? prev : next))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [children, fade])
  const mask = `linear-gradient(to right, #000 calc(100% - ${fade}px), transparent 100%)`
  return (
    <span
      ref={ref}
      className={className}
      title={title}
      data-fade-text=""
      data-fade-clipped={clipped ? 'true' : undefined}
      style={{
        display: 'block', minWidth: 0, overflow: 'hidden', whiteSpace: 'nowrap',
        textOverflow: 'clip',
        ...(clipped ? { maskImage: mask, WebkitMaskImage: mask } : null),
        ...style,
      }}
    >
      {children}
    </span>
  )
}
