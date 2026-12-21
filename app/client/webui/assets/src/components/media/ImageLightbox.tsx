import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'

export interface LightboxImage {
  src: string
  alt?: string
}

interface ImageLightboxProps {
  images: LightboxImage[]
  // Index the lightbox opens on.
  index: number
  onClose: () => void
}

// ImageLightbox is the full-screen viewer for a message's images: one slide per
// image, scrolled horizontally (swipe / trackpad / arrow keys), each sized to
// fit the viewport. It is portalled so no ancestor's overflow or transform can
// clip it, and it closes on the backdrop, the ✕, or Escape.
export default function ImageLightbox({ images, index, onClose }: ImageLightboxProps) {
  const { colors } = useTheme()
  const scrollerRef = useRef<HTMLDivElement>(null)
  const [current, setCurrent] = useState(index)

  // Jump to the clicked image before the first paint, then keep `current` in
  // step with manual scrolling so the counter and arrows stay honest.
  useEffect(() => {
    const el = scrollerRef.current
    if (!el) return
    el.scrollLeft = index * el.clientWidth
    const onScroll = () => setCurrent(Math.round(el.scrollLeft / Math.max(1, el.clientWidth)))
    el.addEventListener('scroll', onScroll, { passive: true })
    return () => el.removeEventListener('scroll', onScroll)
  }, [index])

  const go = (next: number) => {
    const el = scrollerRef.current
    if (!el) return
    const i = Math.max(0, Math.min(images.length - 1, next))
    el.scrollTo({ left: i * el.clientWidth, behavior: 'smooth' })
  }

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { e.stopPropagation(); onClose() }
      else if (e.key === 'ArrowRight') go(current + 1)
      else if (e.key === 'ArrowLeft') go(current - 1)
    }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  })

  const arrow = (dir: -1 | 1) => {
    const target = current + dir
    if (target < 0 || target >= images.length) return null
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
      onClick={onClose}
      style={{
        position: 'fixed', inset: 0, zIndex: 400,
        background: 'rgba(0,0,0,0.86)',
        display: 'flex', alignItems: 'center', justifyContent: 'center',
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
          else onClose()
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
              src={img.src}
              alt={img.alt || ''}
              draggable={false}
              style={{ maxWidth: '100%', maxHeight: '100%', objectFit: 'contain', borderRadius: 4 }}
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
        onClick={(e) => { e.stopPropagation(); onClose() }}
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
