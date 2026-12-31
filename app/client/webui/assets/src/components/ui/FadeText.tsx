// Single-line text that clips with a soft right fade instead of an ellipsis
// when it outgrows its slot. Mirrors the sidebar's clipped-text treatment so
// long model / provider names melt out at the edge instead of ending on a hard
// "…". The fade is applied only while the content actually overflows, and a
// clipped name reveals its full value in a small side floating layer on hover.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, useTheme } from '../../theme'

function HoverTooltip({ children, anchor, text }: {
  children: ReactNode
  anchor: DOMRect
  text: string
}) {
  const { colors } = useTheme()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const gap = 8
    const margin = 8
    let left = anchor.right + gap
    const spaceRight = window.innerWidth - anchor.right - gap - margin
    if (spaceRight < Math.min(r.width, 240)) left = anchor.left - gap - r.width
    left = Math.max(margin, Math.min(left, window.innerWidth - r.width - margin))
    const top = Math.max(margin, Math.min(anchor.top + anchor.height / 2 - r.height / 2, window.innerHeight - r.height - margin))
    setPos({ left, top })
  }, [anchor, text])
  return createPortal(
    <div
      ref={ref}
      role="tooltip"
      data-fade-tooltip=""
      style={{
        position: 'fixed',
        left: pos?.left ?? anchor.right + 8,
        top: pos?.top ?? anchor.top,
        visibility: pos ? 'visible' : 'hidden',
        zIndex: 1300,
        maxWidth: 'min(480px, calc(100vw - 16px))',
        padding: '5px 8px',
        borderRadius: 4,
        pointerEvents: 'none',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        boxShadow: 'var(--niq-popup-shadow)',
        color: colors.text,
        fontSize: fontSizes.xs,
        lineHeight: 1.5,
        whiteSpace: 'pre-wrap',
        overflowWrap: 'anywhere',
      }}
    >
      {children}
    </div>,
    document.body,
  )
}

export default function FadeText({ children, className, style, title, fade = 18 }: {
  children: ReactNode
  className?: string
  style?: CSSProperties
  title?: string
  fade?: number
}) {
  const ref = useRef<HTMLSpanElement>(null)
  const [clipped, setClipped] = useState(false)
  const [hoverAnchor, setHoverAnchor] = useState<DOMRect | null>(null)
  const tooltipText = typeof children === 'string' || typeof children === 'number' ? String(children) : ''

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

  // Scrolling/resizing moves the anchor under a stationary pointer; close the
  // floating layer rather than leaving it detached from its row.
  useEffect(() => {
    if (!hoverAnchor) return
    const hide = () => setHoverAnchor(null)
    window.addEventListener('scroll', hide, true)
    window.addEventListener('resize', hide)
    return () => {
      window.removeEventListener('scroll', hide, true)
      window.removeEventListener('resize', hide)
    }
  }, [hoverAnchor])

  const mask = `linear-gradient(to right, #000 calc(100% - ${fade}px), transparent 100%)`
  return (
    <>
      <span
        ref={ref}
        className={className}
        title={title}
        data-fade-text=""
        data-fade-clipped={clipped ? 'true' : undefined}
        onMouseEnter={(e) => {
          if (clipped && tooltipText) setHoverAnchor(e.currentTarget.getBoundingClientRect())
        }}
        onMouseLeave={() => setHoverAnchor(null)}
        style={{
          display: 'block', minWidth: 0, overflow: 'hidden', whiteSpace: 'nowrap',
          textOverflow: 'clip',
          ...(clipped ? { maskImage: mask, WebkitMaskImage: mask } : null),
          ...style,
        }}
      >
        {children}
      </span>
      {clipped && hoverAnchor && tooltipText && (
        <HoverTooltip anchor={hoverAnchor} text={tooltipText}>
          {tooltipText}
        </HoverTooltip>
      )}
    </>
  )
}
