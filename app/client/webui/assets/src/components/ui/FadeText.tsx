// Single-line text that clips with a soft right fade instead of an ellipsis
// when it outgrows its slot. Mirrors the sidebar's clipped-text treatment so
// long model / provider names melt out at the edge instead of ending on a hard
// "…". The fade is applied only while the content actually overflows, and a
// clipped name reveals its full value in a side hover detail card using the
// same immediate show/hide timing and card chrome as the shared mention picker
// hint. In a dropdown row the hover target is the whole row, and the card opens
// outside the row/panel rather than covering the row's actions.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, useTheme } from '../../theme'

const CARD_MAX = 480 // same cap as the sidebar's workspace directory hover tip
const GAP = 8
const MARGIN = 8

export function HoverCard({ children, anchor }: {
  children: ReactNode
  anchor: DOMRect
}) {
  const { colors } = useTheme()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const spaceRight = vw - anchor.right - GAP - MARGIN
  const spaceLeft = anchor.left - GAP - MARGIN
  const sideRight = spaceRight >= 160 || spaceRight >= spaceLeft
  // Size to the content (short labels get a compact card; long ones wrap at
  // the cap or the available side-room, whichever is smaller).
  const maxWidth = Math.max(0, Math.min(CARD_MAX, sideRight ? spaceRight : spaceLeft))
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const r = el.getBoundingClientRect()
    let left = sideRight ? anchor.right + GAP : anchor.left - GAP - r.width
    left = Math.max(MARGIN, Math.min(left, window.innerWidth - r.width - MARGIN))
    const top = Math.max(MARGIN, Math.min(anchor.top, window.innerHeight - r.height - MARGIN))
    setPos({ left, top })
  }, [anchor, children, sideRight, maxWidth])
  return createPortal(
    <div
      ref={ref}
      role="tooltip"
      data-fade-tooltip=""
      data-fade-tooltip-side={sideRight ? 'right' : 'left'}
      style={{
        position: 'fixed',
        left: pos?.left ?? anchor.right + GAP,
        top: pos?.top ?? anchor.top,
        zIndex: 1000,
        width: 'max-content',
        maxWidth,
        // Match the sidebar's workspace-directory hover tip: compact padding,
        // secondary text at xs size and normal weight, content-sized within
        // the shared 480px cap.
        padding: '3px 8px',
        borderRadius: 4,
        pointerEvents: 'none',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        boxShadow: 'var(--niq-popup-shadow)',
        color: colors.textDim,
        fontSize: fontSizes.xs,
        fontWeight: 'normal',
        fontFamily: "system-ui, -apple-system, 'Segoe UI', Roboto, Arial, sans-serif",
        whiteSpace: 'normal',
        overflowWrap: 'anywhere',
      }}
    >
      {children}
    </div>,
    document.body,
  )
}

export default function FadeText({
  children, className, style, title, fade = 18, mode = 'fade', tooltip,
}: {
  children: ReactNode
  className?: string
  style?: CSSProperties
  title?: string
  fade?: number
  // fade trims the tail with a soft gradient; ellipsis keeps the classic "…"
  // (both still reveal the full content in the hover card when clipped).
  mode?: 'fade' | 'ellipsis'
  // Optional explicit hover-card text for rich children (e.g. highlighted
  // search fragments) whose rendered nodes are not a plain string.
  tooltip?: string
}) {
  const ref = useRef<HTMLSpanElement>(null)
  const [clipped, setClipped] = useState(false)
  const [tipAnchor, setTipAnchor] = useState<DOMRect | null>(null)
  const tooltipText = tooltip ?? (typeof children === 'string' || typeof children === 'number' ? String(children) : '')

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

  // The whole dropdown row is the hover target (it already paints a row-wide
  // hover band); standalone triggers/fields fall back to the text itself.
  useEffect(() => {
    if (!clipped || !tooltipText) {
      setTipAnchor(null)
      return
    }
    const el = ref.current
    if (!el) return
    const anchorEl = el.closest<HTMLElement>('[data-dd-row], [data-dd-subrow], [role="option"]') ?? el
    const show = () => setTipAnchor(anchorEl.getBoundingClientRect())
    const hide = () => setTipAnchor(null)
    anchorEl.addEventListener('mouseenter', show)
    anchorEl.addEventListener('mouseleave', hide)
    return () => {
      anchorEl.removeEventListener('mouseenter', show)
      anchorEl.removeEventListener('mouseleave', hide)
    }
  }, [clipped, tooltipText, children])

  // Scrolling/resizing moves the anchor under a stationary pointer; dismiss
  // immediately rather than leaving the card pinned to stale coordinates.
  useEffect(() => {
    if (!tipAnchor) return
    const hide = () => setTipAnchor(null)
    window.addEventListener('scroll', hide, true)
    window.addEventListener('resize', hide)
    return () => {
      window.removeEventListener('scroll', hide, true)
      window.removeEventListener('resize', hide)
    }
  }, [tipAnchor])

  const mask = `linear-gradient(to right, #000 calc(100% - ${fade}px), transparent 100%)`
  return (
    <>
      <span
        ref={ref}
        className={className}
        title={title}
        data-fade-text=""
        data-fade-clipped={clipped ? 'true' : undefined}
        data-clip-mode={mode}
        style={{
          display: 'block', minWidth: 0, overflow: 'hidden', whiteSpace: 'nowrap',
          textOverflow: mode === 'ellipsis' ? 'ellipsis' : 'clip',
          ...(mode === 'fade' && clipped ? { maskImage: mask, WebkitMaskImage: mask } : null),
          ...style,
        }}
      >
        {children}
      </span>
      {clipped && tipAnchor && tooltipText && (
        <HoverCard anchor={tipAnchor}>
          {tooltipText}
        </HoverCard>
      )}
    </>
  )
}
