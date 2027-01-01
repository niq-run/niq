// Single-line sidebar text that keeps its existing ellipsis/fade styling and,
// only while actually clipped, shows the full string in the shared FadeText
// hover card on pointer hover. Sizing is preserved: the span stays the same
// size as the plain text it replaces; callers pass flex/minWidth via style.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { HoverCard } from './FadeText'

export default function ClippedText({ text, className, style, title }: {
  text: string
  className?: string
  style?: CSSProperties
  title?: string
}) {
  const ref = useRef<HTMLSpanElement>(null)
  const [clipped, setClipped] = useState(false)
  const [anchor, setAnchor] = useState<DOMRect | null>(null)

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const measure = () => {
      const next = el.scrollWidth > el.clientWidth + 0.5 || el.scrollHeight > el.clientHeight + 0.5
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
  }, [text])

  useEffect(() => {
    if (!clipped || !text) {
      setAnchor(null)
      return
    }
    const el = ref.current
    if (!el) return
    const show = () => setAnchor(el.getBoundingClientRect())
    const hide = () => setAnchor(null)
    el.addEventListener('mouseenter', show)
    el.addEventListener('mouseleave', hide)
    return () => {
      el.removeEventListener('mouseenter', show)
      el.removeEventListener('mouseleave', hide)
    }
  }, [clipped, text])

  useEffect(() => {
    if (!anchor) return
    const hide = () => setAnchor(null)
    window.addEventListener('scroll', hide, true)
    window.addEventListener('resize', hide)
    return () => {
      window.removeEventListener('scroll', hide, true)
      window.removeEventListener('resize', hide)
    }
  }, [anchor])

  return (
    <>
      <span
        ref={ref}
        className={className}
        title={title}
        style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', ...style }}
      >
        {text}
      </span>
      {clipped && anchor && <HoverCard anchor={anchor}>{text}</HoverCard>}
    </>
  )
}
