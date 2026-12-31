// Height reveal for a newly appended process-event row or process group while
// the conversation is pinned to the bottom. The wrapper starts clipped at 0
// and eases to the block's natural height each frame; every height write
// notifies the scroller (STREAM_LAYOUT_EVENT) so the bottom edge stays locked
// and the existing content slides up smoothly instead of jumping.
//
// Inactive wrappers use display: contents (and stay in the tree) so the DOM
// shape is stable across remounts; an active wrapper switches to a clipped
// block during the animation and back to display: contents when it settles.
// Clipping uses overflow: clip instead of hidden: both cut the child at the
// animated height, but hidden turns the wrapper into a scroll container and
// breaks sticky descendants (the thinking header and the process-run chip would
// stick to the wrapper's temporary scrollport instead of the conversation).
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { nextRevealHeight, notifyStreamLayout, streamNow } from '../../services/streamSweep'

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

export default function BlockReveal({ animate = false, speed = 2, durationMs = 600, unwrapWhenSettled = false, children }: {
  animate?: boolean
  speed?: number
  // Hard cap for this reveal: even a tall row finishes within this window.
  durationMs?: number
  // For chrome wrappers whose child must become a direct child of its real
  // container after the reveal (e.g. a sticky chip, whose sticky range is
  // bounded by its parent): render children directly once inactive.
  unwrapWhenSettled?: boolean
  children: ReactNode
}) {
  // The decision is taken at mount only: a row is either newly appended (and
  // gets the reveal once) or an ordinary historical/static row.
  const [revealing, setRevealing] = useState(() => !!animate && !prefersReducedMotion())
  const outerRef = useRef<HTMLDivElement>(null)
  const innerRef = useRef<HTMLDivElement>(null)
  const speedRef = useRef(speed)
  speedRef.current = speed
  const durationRef = useRef(durationMs)
  durationRef.current = durationMs

  // Once the reveal hands off to display: contents, tell the scroller the
  // final layout is in place so it can pin before paint if the hand-off moved
  // the bottom by a fraction of a pixel.
  const settlingRef = useRef(false)
  useLayoutEffect(() => {
    if (revealing) {
      settlingRef.current = true
      return
    }
    if (settlingRef.current) {
      settlingRef.current = false
      const outer = outerRef.current
      // Drop the imperative height while display is already contents, so the
      // settled DOM matches a never-animated wrapper exactly.
      if (outer) {
        outer.style.removeProperty('height')
        notifyStreamLayout(outer)
      }
    }
  }, [revealing])

  useLayoutEffect(() => {
    if (!revealing) return
    const outer = outerRef.current
    const inner = innerRef.current
    if (!outer || !inner) return
    let raf = 0
    let stopped = false
    let lastTs = 0
    let targetHeight = 0
    const deadline = streamNow() + Math.max(0, durationRef.current)
    // Final display is `contents`: collapsing margins and trailing margins do
    // not always contribute exactly the same pixels as a clipped block. Measure
    // the difference once now (full natural block vs contents) and apply it to
    // the animated target so the hand-off back to contents has no final jump.
    let targetAdjust = 0
    const scroller = outer.closest('.talk-scroll') as HTMLElement | null
    if (scroller) {
      const blockSh = scroller.scrollHeight
      outer.style.display = 'contents'
      inner.style.display = 'contents'
      const finalSh = scroller.scrollHeight
      outer.style.display = 'block'
      outer.style.overflow = 'clip'
      inner.style.display = 'flow-root'
      targetAdjust = finalSh - blockSh
    }
    // Clip before the browser paints; the child is fully laid out inside, so
    // its natural height is measured from the inner box every frame.
    outer.style.height = '0px'
    // Measure the natural height once; only changes reported by the observer
    // refresh it, so the per-frame tick never forces a layout read.
    targetHeight = inner.getBoundingClientRect().height
    notifyStreamLayout(outer)
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(() => {
      if (stopped) return
      targetHeight = inner.getBoundingClientRect().height
    })
    ro?.observe(inner)
    const finish = () => {
      if (stopped) return
      stopped = true
      if (raf) cancelAnimationFrame(raf)
      // Hand off straight to display: contents without clearing the height
      // first: height:auto on the clipped block would include the child's
      // trailing margin (targetAdjust is that exact difference), so the page
      // would briefly expand and then drop by a couple of pixels when React
      // commits the contents wrapper. The settle effect below notifies the
      // scroller again after that commit.
      setRevealing(false)
    }
    const tick = () => {
      if (stopped) return
      const target = Math.max(0, targetHeight + targetAdjust)
      const cur = parseFloat(outer.style.height) || 0
      const remaining = target - cur
      if (remaining <= 0.5) {
        finish()
        return
      }
      const now = streamNow()
      const dtMs = lastTs > 0 ? Math.min(100, Math.max(0.5, now - lastTs)) : 16.6667
      lastTs = now
      const next = nextRevealHeight(cur, target, dtMs, speedRef.current, deadline, now)
      outer.style.height = next + 'px'
      notifyStreamLayout(outer, next - cur)
      if (next >= target - 0.5) {
        finish()
        return
      }
      raf = requestAnimationFrame(tick)
    }
    raf = requestAnimationFrame(tick)
    return () => {
      stopped = true
      if (raf) cancelAnimationFrame(raf)
      ro?.disconnect()
    }
  }, [revealing])

  if (!revealing && unwrapWhenSettled) return <>{children}</>

  return (
    <div
      ref={outerRef}
      data-block-reveal={revealing ? 'active' : undefined}
      style={revealing ? { display: 'block', overflow: 'clip' } : { display: 'contents' }}
    >
      <div ref={innerRef} style={revealing ? { display: 'flow-root' } : { display: 'contents' }}>
        {children}
      </div>
    </div>
  )
}
