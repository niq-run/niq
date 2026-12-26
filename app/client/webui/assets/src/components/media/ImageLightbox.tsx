import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'

export interface LightboxImage {
  src: string
  alt?: string
}

export interface LightboxOrigin {
  left: number
  top: number
  width: number
  height: number
}

interface ImageLightboxProps {
  images: LightboxImage[]
  // Index the lightbox opens on.
  index: number
  // The clicked thumbnail's viewport rect; when present the image FLIPs from
  // that frame into place (and back on close).
  origin?: LightboxOrigin
  onClose: () => void
}

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

const OPEN_EASE = 'cubic-bezier(0.2, 0.8, 0.2, 1)'
const CLOSE_EASE = 'cubic-bezier(0.4, 0, 0.8, 0.4)'
const OPEN_MS = 220
const CLOSE_MS = 165

// ImageLightbox is the full-screen viewer for a message's images: one slide per
// image, scrolled horizontally (swipe / trackpad / arrow keys), each sized to
// fit the viewport. It is portalled so no ancestor's overflow or transform can
// clip it, and it closes on the backdrop, the ✕, or Escape.
export default function ImageLightbox({ images, index, origin, onClose }: ImageLightboxProps) {
  const { colors } = useTheme()
  const rootRef = useRef<HTMLDivElement>(null)
  const scrollerRef = useRef<HTMLDivElement>(null)
  const imgRefs = useRef<Array<HTMLImageElement | null>>([])
  const [current, setCurrent] = useState(index)
  const [closing, setClosing] = useState(false)
  const closingRef = useRef(false)
  const closeTimer = useRef<number | undefined>(undefined)

  useEffect(() => () => window.clearTimeout(closeTimer.current), [])

  // Jump to the clicked image before the first paint, then FLIP it open from
  // the thumbnail's viewport rect (or gently scale it in when there is no rect).
  useLayoutEffect(() => {
    const el = scrollerRef.current
    if (!el) return
    el.scrollLeft = index * el.clientWidth
    const img = imgRefs.current[index]
    if (!img || prefersReducedMotion()) return
    let cancelled = false
    const run = () => {
      if (cancelled) return
      if (origin) {
        const target = img.getBoundingClientRect()
        if (target.width <= 0 || target.height <= 0) return
        const dx = origin.left - target.left
        const dy = origin.top - target.top
        const sx = origin.width / target.width
        const sy = origin.height / target.height
        img.animate([
          { transformOrigin: 'top left', transform: `translate(${dx}px, ${dy}px) scale(${sx}, ${sy})`, opacity: 0.88 },
          { transformOrigin: 'top left', transform: 'translate(0px, 0px) scale(1, 1)', opacity: 1 },
        ], { duration: OPEN_MS, easing: OPEN_EASE })
      } else {
        img.animate([
          { transform: 'scale(0.94)', opacity: 0.7 },
          { transform: 'scale(1)', opacity: 1 },
        ], { duration: OPEN_MS, easing: OPEN_EASE })
      }
    }
    if (img.complete || img.naturalWidth > 0) run()
    else img.addEventListener('load', run, { once: true })
    return () => {
      cancelled = true
      img.removeEventListener('load', run)
    }
  }, [index, origin])

  // Keep `current` in step with manual scrolling so the counter and arrows
  // stay honest.
  useEffect(() => {
    const el = scrollerRef.current
    if (!el) return
    const onScroll = () => setCurrent(Math.round(el.scrollLeft / Math.max(1, el.clientWidth)))
    el.addEventListener('scroll', onScroll, { passive: true })
    return () => el.removeEventListener('scroll', onScroll)
  }, [])

  const go = (next: number) => {
    const el = scrollerRef.current
    if (!el || closingRef.current) return
    const i = Math.max(0, Math.min(images.length - 1, next))
    el.scrollTo({ left: i * el.clientWidth, behavior: 'smooth' })
  }

  // Play the reverse FLIP / fade before unmounting; reduced motion closes at once.
  const requestClose = () => {
    if (closingRef.current) return
    closingRef.current = true
    if (prefersReducedMotion()) { onClose(); return }
    setClosing(true)
    const img = imgRefs.current[current]
    if (img) {
      if (origin && current === index) {
        const target = img.getBoundingClientRect()
        if (target.width > 0 && target.height > 0) {
          const dx = origin.left - target.left
          const dy = origin.top - target.top
          const sx = origin.width / target.width
          const sy = origin.height / target.height
          img.animate([
            { transformOrigin: 'top left', transform: 'translate(0px, 0px) scale(1, 1)', opacity: 1 },
            { transformOrigin: 'top left', transform: `translate(${dx}px, ${dy}px) scale(${sx}, ${sy})`, opacity: 0.75 },
          ], { duration: CLOSE_MS, easing: CLOSE_EASE, fill: 'forwards' })
        }
      } else {
        img.animate([
          { transform: 'scale(1)', opacity: 1 },
          { transform: 'scale(0.94)', opacity: 0 },
        ], { duration: CLOSE_MS, easing: 'ease-in', fill: 'forwards' })
      }
    }
    closeTimer.current = window.setTimeout(onClose, CLOSE_MS)
  }

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { e.stopPropagation(); requestClose() }
      else if (e.key === 'ArrowRight') go(current + 1)
      else if (e.key === 'ArrowLeft') go(current - 1)
    }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  })

  const arrow = (dir: -1 | 1) => {
    const target = current + dir
    if (target < 0 || target >= images.length || closingRef.current) return null
    return (
      <span
        onClick={(e) => { e.stopPropagation(); go(target) }}
        role="button"
        aria-label={dir < 0 ? 'previous' : 'next'}
        style={{
          position: 'absolute', top: '50%', [dir < 0 ? 'left' : 'right']: 16, transform: 'translateY(-50%)',
          width: 40, height: 56, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
          cursor: 'pointer', userSelect: 'none', zIndex: 2,
          background: 'rgba(0,0,0,0.45)', color: '#fff', fontSize: 22, borderRadius: 4,
        } as React.CSSProperties}
      >
        {dir < 0 ? '‹' : '›'}
      </span>
    )
  }

  return createPortal(
    <div
      ref={rootRef}
      onClick={requestClose}
      className={closing ? 'niq-lightbox-fade-out' : 'niq-lightbox-fade-in'}
      style={{
        position: 'fixed', inset: 0, zIndex: 400,
        background: 'rgba(0,0,0,0.86)',
        display: 'flex', alignItems: 'center', justifyContent: 'center',
        pointerEvents: closing ? 'none' : undefined,
      }}
    >
      <div
        ref={scrollerRef}
        // The scroller covers the whole viewport, so the backdrop's own click
        // never fires. A click that is not on the picture (letterbox space,
        // slide padding) counts as "click the blank area" and closes.
        onClick={(e) => {
          // A click on the picture itself must not reach the backdrop (which
          // closes); a click on the letterbox / slide padding is the "blank
          // area" and closes.
          if (e.target instanceof HTMLImageElement) e.stopPropagation()
          else requestClose()
        }}
        style={{
          display: 'flex', width: '100%', height: '100%',
          overflowX: 'auto', overflowY: 'hidden',
          scrollSnapType: 'x mandatory',
          scrollbarWidth: 'none',
        }}
      >
        {images.map((img, i) => (
          <div
            key={i}
            style={{
              flex: '0 0 100%', height: '100%', scrollSnapAlign: 'center',
              display: 'flex', alignItems: 'center', justifyContent: 'center',
              padding: 24, boxSizing: 'border-box',
            }}
          >
            <img
              ref={(el) => { imgRefs.current[i] = el }}
              src={img.src}
              alt={img.alt || ''}
              draggable={false}
              style={{ maxWidth: '100%', maxHeight: '100%', objectFit: 'contain', borderRadius: 4, willChange: 'transform' }}
            />
          </div>
        ))}
      </div>
      {/* Counter + close float above the slides. */}
      {images.length > 1 && (
        <span style={{ position: 'absolute', bottom: 18, left: '50%', transform: 'translateX(-50%)', color: 'rgba(255,255,255,0.8)', fontSize: fontSizes.sm, userSelect: 'none' }}>
          {current + 1} / {images.length}
        </span>
      )}
      <span
        onClick={(e) => { e.stopPropagation(); requestClose() }}
        role="button"
        aria-label="close"
        style={{ position: 'absolute', top: 14, right: 16, width: 32, height: 32, display: 'inline-flex', alignItems: 'center', justifyContent: 'center', cursor: 'pointer', color: '#fff', fontSize: 18, background: 'rgba(0,0,0,0.45)', borderRadius: 4, userSelect: 'none', border: '1px solid ' + colors.border }}
      >
        {'✕'}
      </span>
      {arrow(-1)}
      {arrow(1)}
    </div>,
    document.body,
  )
}
