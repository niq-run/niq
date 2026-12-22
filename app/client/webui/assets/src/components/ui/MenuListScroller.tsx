// Shared scroll viewport for menu/picker lists. Besides owning the
// overflow-y container, it keeps the viewport to an odd number of visible
// rows whenever the content overflows, so a keyboard-selected row can sit on
// a true middle row while centre-locked scrolling is active.
import { useLayoutEffect, useRef, type HTMLAttributes, type ReactNode } from 'react'

interface MenuListScrollerProps extends HTMLAttributes<HTMLDivElement> {
  // Selector for one row (used for its height). Group headers/captions are
  // intentionally not matched.
  rowSelector: string
  // Re-measure when the list content/query/layout changes.
  refreshKey?: unknown
  children: ReactNode
}

export default function MenuListScroller({ rowSelector, refreshKey, style, children, ...rest }: MenuListScrollerProps) {
  const ref = useRef<HTMLDivElement>(null)
  const rowSelectorRef = useRef(rowSelector)
  rowSelectorRef.current = rowSelector

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const adjust = () => {
      // Reset first so the parent's max-height determines the available
      // viewport; only then decide whether the content overflows it.
      el.style.maxHeight = ''
      if (el.scrollHeight <= el.clientHeight + 1) return
      const row = el.querySelector<HTMLElement>(rowSelectorRef.current)
      const rowH = row?.getBoundingClientRect().height ?? 0
      if (rowH <= 0) return
      const cs = getComputedStyle(el)
      const pt = parseFloat(cs.paddingTop) || 0
      const pb = parseFloat(cs.paddingBottom) || 0
      const contentAvail = el.clientHeight - pt - pb
      if (contentAvail <= 0) return
      const fit = Math.floor((contentAvail + 0.5) / rowH)
      if (fit < 1) return
      // Keep the largest odd number of rows that fits in the current height.
      const odd = fit % 2 === 0 ? Math.max(1, fit - 1) : fit
      const contentH = odd * rowH
      const maxH = cs.boxSizing === 'border-box' ? contentH + pt + pb : contentH
      el.style.maxHeight = Math.ceil(maxH) + 'px'
    }
    adjust()
    window.addEventListener('resize', adjust)
    return () => {
      window.removeEventListener('resize', adjust)
      el.style.maxHeight = ''
    }
  }, [refreshKey])

  return (
    <div ref={ref} style={{ flex: 1, minHeight: 0, overflowY: 'auto', ...style }} {...rest}>
      {children}
    </div>
  )
}
