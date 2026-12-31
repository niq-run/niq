// Single-line text that clips with a soft right fade instead of an ellipsis
// when it outgrows its slot. Mirrors the sidebar's clipped-text treatment so
// long model / provider names melt out at the edge instead of ending on a hard
// "…". The fade is applied only while the content actually overflows, and a
// clipped name reveals its full value in a side floating layer on hover using
// the same fade/delay feel as the mention chip hover card.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, POPUP_RADIUS, useTheme } from '../../theme'

const HIDE_DELAY_MS = 180
const FADE_MS = 150

function HoverTooltip({ children, anchor, text, open }: {
  children: ReactNode
  anchor: DOMRect
  text: string
  open: boolean
}) {
  const { colors } = useTheme()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  const [entered, setEntered] = useState(false)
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
  useEffect(() => {
    if (!open) {
      setEntered(false)
      return
    }
    let second = 0
    const first = requestAnimationFrame(() => {
      second = requestAnimationFrame(() => setEntered(true))
    })
    return () => {
      cancelAnimationFrame(first)
      if (second) cancelAnimationFrame(second)
    }
  }, [open])
  const visible = open && entered
  return createPortal(
    <div
      ref={ref}
      role="tooltip"
      data-fade-tooltip=""
      style={{
        position: 'fixed',
        left: pos?.left ?? anchor.right + 8,
        top: pos?.top ?? anchor.top,
        zIndex: 1300,
        minWidth: 180,
        maxWidth: 'min(340px, calc(100vw - 16px))',
        padding: 12,
        borderRadius: POPUP_RADIUS,
        pointerEvents: 'none',
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        boxShadow: 'var(--niq-popup-shadow)',
        color: colors.text,
        fontSize: fontSizes.sm,
        lineHeight: 1.5,
        whiteSpace: 'pre-wrap',
        overflowWrap: 'anywhere',
        opacity: visible ? 1 : 0,
        visibility: 'visible',
        transition: `opacity ${FADE_MS}ms ease`,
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
  const [tipAnchor, setTipAnchor] = useState<DOMRect | null>(null)
  const [tipOpen, setTipOpen] = useState(false)
  const hideTimer = useRef<number | undefined>(undefined)
  const unmountTimer = useRef<number | undefined>(undefined)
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

  const clearTimers = () => {
    window.clearTimeout(hideTimer.current)
    window.clearTimeout(unmountTimer.current)
  }
  useEffect(() => () => clearTimers(), [])

  const showTip = (rect: DOMRect) => {
    clearTimers()
    setTipAnchor(rect)
    setTipOpen(true)
  }
  const hideTip = (immediate = false) => {
    clearTimers()
    if (immediate) {
      setTipOpen(false)
      setTipAnchor(null)
      return
    }
    hideTimer.current = window.setTimeout(() => {
      setTipOpen(false)
      unmountTimer.current = window.setTimeout(() => setTipAnchor(null), FADE_MS + 20)
    }, HIDE_DELAY_MS)
  }

  // Scrolling/resizing moves the anchor under a stationary pointer; dismiss
  // immediately rather than leaving the card pinned to stale coordinates.
  useEffect(() => {
    if (!tipAnchor) return
    const hide = () => hideTip(true)
    window.addEventListener('scroll', hide, true)
    window.addEventListener('resize', hide)
    return () => {
      window.removeEventListener('scroll', hide, true)
      window.removeEventListener('resize', hide)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
        onMouseEnter={(e) => {
          if (clipped && tooltipText) showTip(e.currentTarget.getBoundingClientRect())
        }}
        onMouseLeave={() => {
          if (tipAnchor) hideTip()
        }}
        style={{
          display: 'block', minWidth: 0, overflow: 'hidden', whiteSpace: 'nowrap',
          textOverflow: 'clip',
          ...(clipped ? { maskImage: mask, WebkitMaskImage: mask } : null),
          ...style,
        }}
      >
        {children}
      </span>
      {clipped && tipAnchor && tooltipText && (
        <HoverTooltip anchor={tipAnchor} text={tooltipText} open={tipOpen}>
          {tooltipText}
        </HoverTooltip>
      )}
    </>
  )
}
