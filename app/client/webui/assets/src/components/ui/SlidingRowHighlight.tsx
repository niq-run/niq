// A single background band that slides between rows of a list container.
// Painted once behind the rows instead of per-row backgrounds, so switching the
// target (selection or hover) is just a CSS transition on `transform` and
// `height` — no animation loop or FLIP bookkeeping. Geometry is measured from
// the target row relative to the list's content box, so scrolling the list does
// not move the band (it scrolls with the rows; sticky group headers are tracked
// on scroll because their viewport rect stays pinned).
import { useLayoutEffect, useRef, type RefObject } from 'react'

interface SlidingRowHighlightProps {
  listRef: RefObject<HTMLElement | null>
  // Target by rendered row key (hover) or by worker id (selection).
  rowKey?: string | null
  matchIds?: Set<string> | null
  color: string
  kind: 'selected' | 'hover'
}

interface BandRect {
  top: number
  height: number
}

const EASE = 'transform 180ms cubic-bezier(0.2, 0, 0, 1), height 180ms cubic-bezier(0.2, 0, 0, 1), opacity 120ms ease'

export default function SlidingRowHighlight({ listRef, rowKey, matchIds, color, kind }: SlidingRowHighlightProps) {
  const ref = useRef<HTMLDivElement>(null)
  const lastRect = useRef<BandRect | null>(null)
  const lastVisible = useRef(false)

  useLayoutEffect(() => {
    const list = listRef.current
    const el = ref.current
    if (!list || !el) return

    const findRow = (): HTMLElement | null => {
      if (rowKey) {
        const escaped = CSS.escape(rowKey)
        return list.querySelector<HTMLElement>(`[data-hover-key="${escaped}"], [data-row-key="${escaped}"]`)
      }
      if (matchIds && matchIds.size > 0) {
        for (const row of list.querySelectorAll<HTMLElement>('[data-worker-row]')) {
          const id = row.getAttribute('data-worker-row')
          if (id && matchIds.has(id)) return row
        }
      }
      return null
    }

    // `animate=false` is used while scrolling a sticky group header: its
    // viewport position is pinned while scrollTop advances, so the band must
    // follow in the same frame instead of easing behind the pointer's scroll.
    const update = (animate = true) => {
      const row = findRow()
      if (row) {
        const lr = list.getBoundingClientRect()
        const rr = row.getBoundingClientRect()
        const next: BandRect = { top: rr.top - lr.top + list.scrollTop, height: rr.height }
        const prev = lastRect.current
        const same = !!prev && Math.abs(prev.top - next.top) < 0.5 && Math.abs(prev.height - next.height) < 0.5
        if (!prev) {
          // First appearance: land directly on the row instead of sliding in
          // from the list's top-left origin.
          el.style.transition = 'none'
          el.style.transform = `translateY(${next.top}px)`
          el.style.height = next.height + 'px'
          el.style.opacity = '1'
          void el.offsetWidth
          el.style.transition = EASE
        } else if (!same) {
          if (animate) {
            el.style.transition = EASE
          } else {
            el.style.transition = 'none'
          }
          el.style.transform = `translateY(${next.top}px)`
          el.style.height = next.height + 'px'
          el.style.opacity = '1'
          if (!animate) {
            void el.offsetWidth
            el.style.transition = EASE
          }
        } else if (!lastVisible.current) {
          el.style.transition = EASE
          el.style.opacity = '1'
        }
        lastRect.current = next
        lastVisible.current = true
        return
      }
      if (lastVisible.current) {
        el.style.transition = EASE
        el.style.opacity = '0'
      }
      lastVisible.current = false
    }

    update()

    const onScroll = () => update(false)
    list.addEventListener('scroll', onScroll, { passive: true })

    // Row heights / positions can change without a target change (filtering,
    // folding, a sidebar resize wrapping text, drag reorder). Observe the list
    // and its rows so the band follows the row's new geometry.
    let ro: ResizeObserver | undefined
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(() => update())
      ro.observe(list)
      list.querySelectorAll('[data-row-key], [data-hover-key]').forEach((row) => ro!.observe(row))
    }
    return () => {
      list.removeEventListener('scroll', onScroll)
      ro?.disconnect()
    }
  })

  return (
    <div
      ref={ref}
      aria-hidden="true"
      data-worker-highlight={kind}
      style={{
        position: 'absolute',
        left: 0,
        right: 0,
        top: 0,
        height: 0,
        zIndex: 0,
        pointerEvents: 'none',
        background: color,
        opacity: 0,
        transform: 'translateY(0px)',
        transition: EASE,
      }}
    />
  )
}
