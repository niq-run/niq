// MarkdownTable wraps GFM tables with a horizontal scroll surface and
// column-width handles on each header cell's right edge. Widths stay auto
// (the table's natural layout) until the first drag, then all columns are
// snapshotted to pixels and the table switches to fixed layout so dragging one
// column changes only that column while the total width follows it.
import { useEffect, useRef, useState, type CSSProperties, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'

const MIN_COLUMN_WIDTH = 48
const EDGE_HIT_WIDTH = 8

export default function MarkdownTable({ children }: { children?: ReactNode }) {
  const wrapRef = useRef<HTMLDivElement>(null)
  const tableRef = useRef<HTMLTableElement>(null)
  const dragCleanupRef = useRef<(() => void) | null>(null)
  const [widths, setWidths] = useState<number[] | null>(null)

  // A streaming edit can change the table's column count; drop the old pixel
  // widths in that case so the natural table layout resumes.
  useEffect(() => {
    const table = tableRef.current
    if (!table) return
    const header = table.tHead?.rows[0] ?? table.rows[0]
    const count = header?.cells.length ?? 0
    setWidths(prev => (prev && prev.length !== count ? null : prev))
  }, [children])

  useEffect(() => () => dragCleanupRef.current?.(), [])

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (dragCleanupRef.current) return
    const wrap = wrapRef.current
    const table = tableRef.current
    const target = e.target as Element | null
    const th = target?.closest?.('th') as HTMLTableCellElement | null
    if (!wrap) return
    if (!table || !th || !table.contains(th)) {
      wrap.style.cursor = ''
      return
    }
    const rect = th.getBoundingClientRect()
    wrap.style.cursor = e.clientX >= rect.right - EDGE_HIT_WIDTH ? 'col-resize' : ''
  }

  const onPointerLeave = () => {
    if (!dragCleanupRef.current && wrapRef.current) wrapRef.current.style.cursor = ''
  }

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.pointerType === 'touch' || e.button !== 0) return
    const wrap = wrapRef.current
    const table = tableRef.current
    const target = e.target as Element | null
    const th = target?.closest?.('th') as HTMLTableCellElement | null
    if (!wrap || !table || !th || !table.contains(th)) return
    const rect = th.getBoundingClientRect()
    if (e.clientX < rect.right - EDGE_HIT_WIDTH) return
    const row = th.parentElement as HTMLTableRowElement | null
    const index = th.cellIndex
    if (!row || index < 0) return
    const cols = row.cells.length
    if (cols === 0) return

    const startWidths = widths && widths.length === cols
      ? [...widths]
      : Array.from(row.cells).map(cell => cell.getBoundingClientRect().width)
    const startX = e.clientX
    const startWidth = startWidths[index]
    e.preventDefault()
    e.stopPropagation()
    dragCleanupRef.current?.()

    const previousCursor = document.body.style.cursor
    const previousUserSelect = document.body.style.userSelect
    document.body.style.cursor = 'col-resize'
    document.body.style.userSelect = 'none'
    wrap.style.cursor = 'col-resize'
    // Lock every column to its current rendered width before the drag moves,
    // so only the grabbed column changes and the rest stay put.
    setWidths(startWidths)

    const move = (ev: PointerEvent) => {
      const next = [...startWidths]
      next[index] = Math.max(MIN_COLUMN_WIDTH, Math.round(startWidth + ev.clientX - startX))
      setWidths(next)
    }
    const cleanup = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', cleanup)
      window.removeEventListener('pointercancel', cleanup)
      document.body.style.cursor = previousCursor
      document.body.style.userSelect = previousUserSelect
      if (wrap) wrap.style.cursor = ''
      if (dragCleanupRef.current === cleanup) dragCleanupRef.current = null
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', cleanup)
    window.addEventListener('pointercancel', cleanup)
    dragCleanupRef.current = cleanup
  }

  const totalWidth = widths ? Math.round(widths.reduce((sum, width) => sum + width, 0)) : null
  const tableStyle: CSSProperties | undefined = widths && totalWidth
    ? { tableLayout: 'fixed', width: totalWidth }
    : undefined

  return (
    <div
      ref={wrapRef}
      className="md-table-wrap"
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerLeave={onPointerLeave}
    >
      <table ref={tableRef} style={tableStyle}>
        {widths && (
          <colgroup>
            {widths.map((width, i) => <col key={i} style={{ width }} />)}
          </colgroup>
        )}
        {children}
      </table>
    </div>
  )
}
