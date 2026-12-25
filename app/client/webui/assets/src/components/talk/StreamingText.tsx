// Streaming text renderer shared by live thinking and live reply blocks.
//
// Two coordinated effects on newly appended text:
//  1. Height growth: the wrapper around the text clips to a displayed height
//     that eases toward the content's natural height each frame. The scroller
//     stays strictly pinned to the bottom, so existing content slides up
//     smoothly while the new text emerges from below at the fixed bottom edge.
//     Speed level 1/2/3 (settings dialog) changes the easing factor and cap.
//  2. Mask sweep: the freshly added slice gets a soft, wide CSS mask sweep
//     (duration and angle from the same settings).
//
// Old chunks merge into a static span so long streams keep a small DOM.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { growthEaseFor, notifyStreamLayout, useStreamSweep } from '../../services/streamSweep'

interface StreamChunk { id: number; text: string; animate: boolean; block: boolean }

export default function StreamingText({ text, className, style }: {
  text: string
  className?: string
  style?: CSSProperties
}) {
  const [sweep] = useStreamSweep()
  const sweepRef = useRef(sweep)
  sweepRef.current = sweep
  const sweepVars = {
    '--stream-sweep-ms': sweep.durationMs + 'ms',
    '--stream-sweep-angle': sweep.angleDeg + 'deg',
  } as CSSProperties
  const nextIdRef = useRef(0)
  const [chunks, setChunks] = useState<StreamChunk[]>(() => [{
    id: nextIdRef.current++,
    text,
    animate: text.length > 0,
    block: true,
  }])
  const prevRef = useRef(text)
  const wrapRef = useRef<HTMLDivElement>(null)
  const contentRef = useRef<HTMLDivElement>(null)
  // Currently displayed clipped height (px). Kept as a ref so the per-frame
  // height updates never re-render React.
  const displayHeightRef = useRef(0)
  const heightRafRef = useRef<number | null>(null)
  // A replacement (the prop no longer starts with the previous text) snaps to
  // natural height instead of easing; only appended growth animates.
  const heightModeRef = useRef<'append' | 'replace'>('append')

  // Update the chunk list before paint so the DOM and height measurements are
  // in sync within the same commit as the text prop.
  useLayoutEffect(() => {
    const prev = prevRef.current
    prevRef.current = text
    if (text === prev) return
    if (text.startsWith(prev)) {
      const added = text.slice(prev.length)
      if (!added) return
      const fresh: StreamChunk[] = []
      const push = (part: string, block: boolean) => {
        if (!part) return
        fresh.push({ id: nextIdRef.current++, text: part, animate: true, block })
      }
      if (prev.length === 0 || prev.endsWith('\n')) {
        // Starting at a line boundary: one block so a multi-line chunk gets a
        // single continuous mask sweep across its lines.
        push(added, true)
      } else {
        const nl = added.indexOf('\n')
        if (nl < 0) {
          push(added, false)
        } else {
          // First fragment continues the current line; the rest starts on a
          // new line and can sweep as one block.
          push(added.slice(0, nl + 1), false)
          push(added.slice(nl + 1), true)
        }
      }
      setChunks(prevChunks => {
        const next = [...prevChunks, ...fresh]
        if (next.length > 80) {
          const cut = next.length - 50
          const merged: StreamChunk = {
            id: nextIdRef.current++,
            text: next.slice(0, cut).map(c => c.text).join(''),
            animate: false,
            block: false,
          }
          return [merged, ...next.slice(cut)]
        }
        return next
      })
    } else {
      heightModeRef.current = 'replace'
      setChunks([{ id: nextIdRef.current++, text, animate: text.length > 0, block: true }])
    }
  }, [text])

  // Animate the clipped height after each chunk-list commit. The inner content
  // keeps its natural layout height; only the wrapper's height grows, which is
  // what clips unfurled text at the bottom and makes it emerge from below.
  useLayoutEffect(() => {
    const wrap = wrapRef.current
    const content = contentRef.current
    if (!wrap || !content) return
    const natural = content.getBoundingClientRect().height
    const reduce = typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    const replace = heightModeRef.current === 'replace'
    heightModeRef.current = 'append'
    const stop = () => {
      if (heightRafRef.current !== null) {
        cancelAnimationFrame(heightRafRef.current)
        heightRafRef.current = null
      }
    }
    const finishNow = () => {
      stop()
      wrap.style.height = ''
      displayHeightRef.current = content.getBoundingClientRect().height
      notifyStreamLayout(wrap)
    }
    // Replacement, reduced motion, no growth (same height or shrink): snap.
    if (replace || reduce || natural <= displayHeightRef.current + 0.5) {
      finishNow()
      return
    }
    // Growth: show the previous displayed height immediately (before paint),
    // then let the rAF loop ease it up to the live natural height.
    wrap.style.height = displayHeightRef.current + 'px'
    notifyStreamLayout(wrap)
    if (heightRafRef.current !== null) return
    // Normalize the per-frame step to 60fps-equivalent units so 120Hz screens
    // don't grow twice as fast; dt is clamped so a background tab returning
    // does not leap.
    let lastTs = 0
    const tick = (ts: number) => {
      const w = wrapRef.current
      const c = contentRef.current
      if (!w || !c) { heightRafRef.current = null; return }
      const dt = lastTs > 0 ? Math.min(4, Math.max(0.25, (ts - lastTs) / 16.6667)) : 1
      lastTs = ts
      // Re-measure every frame: a mid-animation resize/font swap or another
      // appended batch simply moves the target; the loop keeps easing to it.
      const target = c.getBoundingClientRect().height
      const cur = displayHeightRef.current
      const diff = target - cur
      if (diff <= 0.5) {
        w.style.height = ''
        displayHeightRef.current = target
        heightRafRef.current = null
        notifyStreamLayout(w)
        return
      }
      const { factor, maxPx } = growthEaseFor(sweepRef.current.followSpeed)
      const eased = 1 - Math.pow(1 - factor, dt)
      const step = Math.min(maxPx * dt, Math.max(0.5 * dt, diff * eased))
      const next = Math.min(target, cur + step)
      displayHeightRef.current = next
      w.style.height = next + 'px'
      // Pin the scroller in the same task as this height write, before paint.
      notifyStreamLayout(w)
      heightRafRef.current = requestAnimationFrame(tick)
    }
    heightRafRef.current = requestAnimationFrame(tick)
  }, [chunks])

  useEffect(() => () => {
    if (heightRafRef.current !== null) cancelAnimationFrame(heightRafRef.current)
  }, [])

  return (
    <div className={className} aria-live="polite" style={{ ...sweepVars, ...style }}>
      <div ref={wrapRef} className="stream-text-height">
        <div ref={contentRef} className="stream-text-content">
          {chunks.map(chunk => (
            <span
              key={chunk.id}
              className={(chunk.animate ? 'stream-text-chunk' : '') + (chunk.block ? ' stream-text-sweep' : '')}
            >{chunk.text}</span>
          ))}
        </div>
      </div>
    </div>
  )
}
