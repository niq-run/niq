// Single-line text that clips with a soft right fade instead of an ellipsis
// when it outgrows its slot. Mirrors the sidebar's clipped-text treatment so
// long model / provider names melt out at the edge instead of ending on a hard
// "…". The fade is applied only while the content actually overflows, and a
// clipped name reveals its full value in a side floating layer on hover using
// the same fade/delay feel as the mention chip hover card. In a dropdown row
// the hover target is the whole row, and the layer opens outside the row/panel
// rather than covering the row's actions.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, POPUP_RADIUS, useTheme } from '../../theme'

const HIDE_DELAY_MS = 180
const FADE_MS = 150
const CARD_MIN = 180
const CARD_MAX = 340
const GAP = 8
const MARGIN = 8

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
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const spaceRight = vw - anchor.right - GAP - MARGIN
  const spaceLeft = anchor.left - GAP - MARGIN
  const sideRight = spaceRight >= CARD_MIN || spaceRight >= spaceLeft
  const maxWidth = Math.min(CARD_MAX, Math.max(160, sideRight ? spaceRight : spaceLeft))
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const r = el.getBoundingClientRect()
    let left = sideRight ? anchor.right + GAP : anchor.left - GAP - r.width
    left = Math.max(MARGIN, Math.min(left, window.innerWidth - r.width - MARGIN))
    const top = Math.max(MARGIN, Math.min(anchor.top + anchor.height / 2 - r.height / 2, window.innerHeight - r.height - MARGIN))
    setPos({ left, top })
  }, [anchor, text, sideRight, maxWidth])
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
      data-fade-tooltip-side={sideRight ? 'right' : 'left'}
      style={{
        position: 'fixed',
        left: pos?.left ?? anchor.right + GAP,
        top: pos?.top ?? anchor.top,
        zIndex: 1300,
        minWidth: Math.min(CARD_MIN, maxWidth),
        maxWidth,
        width: 'max-content',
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

  // The whole dropdown row is the hover target (it already paints a row-wide
  // hover band); standalone triggers/fields fall back to the text itself.
  useEffect(() => {
    if (!clipped || !tooltipText) {
      clearTimers()
      setTipOpen(false)
      setTipAnchor(null)
      return
    }
    const el = ref.current
    if (!el) return
    const anchorEl = el.closest<HTMLElement>('[data-dd-row], [data-dd-subrow], [role="option"]') ?? el
    const show = () => {
      clearTimers()
      setTipAnchor(anchorEl.getBoundingClientRect())
      setTipOpen(true)
    }
    const hide = () => {
      clearTimers()
      hideTimer.current = window.setTimeout(() => {
        setTipOpen(false)
        unmountTimer.current = window.setTimeout(() => setTipAnchor(null), FADE_MS + 20)
      }, HIDE_DELAY_MS)
    }
    anchorEl.addEventListener('mouseenter', show)
    anchorEl.addEventListener('mouseleave', hide)
    return () => {
      anchorEl.removeEventListener('mouseenter', show)
      anchorEl.removeEventListener('mouseleave', hide)
      clearTimers()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [clipped, tooltipText, children])

  // Scrolling/resizing moves the anchor under a stationary pointer; dismiss
  // immediately rather than leaving the card pinned to stale coordinates.
  useEffect(() => {
    if (!tipAnchor) return
    const hide = () => {
      clearTimers()
      setTipOpen(false)
      setTipAnchor(null)
    }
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
