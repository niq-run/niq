// MarkdownTable wraps GFM tables with a small toolbar (copy to clipboard,
// app-level, split-pane or other-pane full screen), a horizontal scroll surface, and
// column-width handles on each header cell's right edge. Widths stay auto
// (the table's natural layout) until the first drag, then all columns are
// snapshotted to pixels and the table switches to fixed layout so dragging one
// column changes only that column while the total width follows it.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type MouseEvent as ReactMouseEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, useTheme, type Palette } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import MenuButton from './MenuButton'
import FullscreenCorner from './FullscreenCorner'
import { fullscreenClickMode, fullscreenKey, fullscreenShortcutMode, hasTextSelectionIn, useFullscreenPlacement, useOtherPaneFullscreenControl, type FullscreenMode } from './fullscreen'
import { copyText } from '../../services/clipboard'
import { copyTableAsPng } from './tableExport'
import { isMacDesktopApp } from '../../services/desktop'

const MIN_COLUMN_WIDTH = 48
const EDGE_HIT_WIDTH = 8

interface TableSurfaceProps {
  children?: ReactNode
  widths: number[] | null
  onWidthsChange: (widths: number[] | null) => void
}

function TableSurface({ children, widths, onWidthsChange }: TableSurfaceProps) {
  const wrapRef = useRef<HTMLDivElement>(null)
  const tableRef = useRef<HTMLTableElement>(null)
  const dragCleanupRef = useRef<(() => void) | null>(null)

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
    onWidthsChange(startWidths)

    const move = (ev: PointerEvent) => {
      const next = [...startWidths]
      next[index] = Math.max(MIN_COLUMN_WIDTH, Math.round(startWidth + ev.clientX - startX))
      onWidthsChange(next)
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

function escapeHtml(value: string): string {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
}

// Build both clipboard flavors from the rendered table: HTML keeps it a table
// when pasted into rich editors, plain TSV drops cleanly into spreadsheets and
// plain-text fields.
function tableClipboardPayload(table: HTMLTableElement, colors: Palette): { html: string; text: string } {
  const rows = Array.from(table.rows)
  const text = rows.map(row => Array.from(row.cells).map(cell =>
    (cell.innerText || cell.textContent || '').replace(/\r?\n/g, ' ').replace(/\t/g, ' ').trim(),
  ).join('\t')).join('\n')

  const clone = table.cloneNode(true) as HTMLTableElement
  clone.removeAttribute('style')
  clone.querySelectorAll('colgroup').forEach(el => el.remove())
  clone.style.borderCollapse = 'collapse'
  clone.style.fontFamily = getComputedStyle(table).fontFamily
  const origCells = table.querySelectorAll<HTMLElement>('th, td')
  const cloneCells = clone.querySelectorAll<HTMLElement>('th, td')
  origCells.forEach((orig, i) => {
    const cell = cloneCells[i]
    if (!cell) return
    const cs = getComputedStyle(orig)
    const styles = [
      'border:1px solid ' + colors.border,
      'padding:6px 10px',
      'text-align:' + cs.textAlign,
      'color:' + cs.color,
      orig.tagName === 'TH' ? 'background-color:' + colors.bgLight : '',
      orig.tagName === 'TH' ? 'font-weight:600' : '',
    ].filter(Boolean)
    cell.setAttribute('style', styles.join(';'))
  })
  return {
    html: `<table style="border-collapse:collapse;font-family:${escapeHtml(clone.style.fontFamily)};color:${colors.text}">${clone.innerHTML}</table>`,
    text,
  }
}

async function writeTableClipboard(html: string, text: string): Promise<void> {
  const clipboard = globalThis.navigator?.clipboard as Clipboard | undefined
  if (clipboard?.write && typeof ClipboardItem !== 'undefined') {
    try {
      await clipboard.write([new ClipboardItem({
        'text/html': new Blob([html], { type: 'text/html' }),
        'text/plain': new Blob([text], { type: 'text/plain' }),
      })])
      return
    } catch { /* fall back to plain text below */ }
  }
  await copyText(text)
}

export default function MarkdownTable({ children }: { children?: ReactNode }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const blockRef = useRef<HTMLDivElement>(null)
  const fullRootRef = useRef<HTMLDivElement>(null)
  const copyTimerRef = useRef<number | undefined>(undefined)
  const pngTimerRef = useRef<number | undefined>(undefined)
  const [widths, setWidths] = useState<number[] | null>(null)
  const [fullMode, setFullMode] = useState<FullscreenMode | null>(null)
  const full = fullMode !== null
  const placement = useFullscreenPlacement(fullMode ?? 'app')
  // A table has no event id of its own; identify it by its rendered content so
  // a single-view "other pane" request can be claimed after the split remounts
  // the conversation. The signature is read from the mounted table because the
  // children are React elements rather than a stable string.
  const [fullKey, setFullKey] = useState<string | null>(null)
  useLayoutEffect(() => {
    const table = blockRef.current?.querySelector('table') as HTMLTableElement | null
    if (!table) { setFullKey(null); return }
    const signature = Array.from(table.rows).map(row =>
      Array.from(row.cells).map(cell => (cell.textContent || '').replace(/\s+/g, ' ').trim()).join('\t'),
    ).join('\n')
    const next = fullscreenKey('table', `${table.rows[0]?.cells.length ?? 0}:${signature}`)
    setFullKey(prev => (prev === next ? prev : next))
  }, [children])
  const { canOtherPane, openOtherPaneFullscreen } = useOtherPaneFullscreenControl({
    key: fullKey,
    full: fullMode,
    setFull: setFullMode,
  })
  const fullscreenItems = [
    { label: t('fullscreen.pane'), onSelect: () => setFullMode('pane') },
    ...(canOtherPane ? [{ label: t('fullscreen.otherPane'), onSelect: openOtherPaneFullscreen }] : []),
  ]
  const [copyState, setCopyState] = useState<'idle' | 'working' | 'done' | 'error'>('idle')
  const [pngState, setPngState] = useState<'idle' | 'working' | 'done' | 'error'>('idle')

  // A streaming edit can change the table's column count; drop the old pixel
  // widths in that case so the natural table layout resumes.
  useEffect(() => {
    const table = blockRef.current?.querySelector('table')
    if (!table) return
    const header = (table as HTMLTableElement).tHead?.rows[0] ?? (table as HTMLTableElement).rows[0]
    const count = header?.cells.length ?? 0
    setWidths(prev => (prev && prev.length !== count ? null : prev))
  }, [children])

  useEffect(() => () => { window.clearTimeout(copyTimerRef.current); window.clearTimeout(pngTimerRef.current) }, [])

  useEffect(() => {
    if (!full) return
    return pushEscape(() => setFullMode(null))
  }, [full])

  const activeTable = (): HTMLTableElement | null => {
    const root = full ? fullRootRef.current : blockRef.current
    return (root?.querySelector('table') as HTMLTableElement | null) ?? null
  }

  const copyTable = useCallback(async () => {
    if (copyState === 'working') return
    const table = activeTable()
    if (!table) return
    window.clearTimeout(copyTimerRef.current)
    setCopyState('working')
    try {
      const { html, text } = tableClipboardPayload(table, colors)
      await writeTableClipboard(html, text)
      setCopyState('done')
    } catch (err) {
      console.error('table copy failed', err)
      setCopyState('error')
    }
    copyTimerRef.current = window.setTimeout(() => setCopyState('idle'), 1800)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [colors, copyState, full])

  const copyPng = useCallback(async () => {
    if (pngState === 'working') return
    const table = activeTable()
    if (!table) return
    window.clearTimeout(pngTimerRef.current)
    setPngState('working')
    try {
      await copyTableAsPng(table, colors)
      setPngState('done')
    } catch (err) {
      console.error('table PNG copy failed', err)
      setPngState('error')
    }
    pngTimerRef.current = window.setTimeout(() => setPngState('idle'), 1800)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [colors, pngState, full])

  const btn: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', fontSize: fontSizes.xs, color: colors.textDim,
    background: 'var(--btn-bg, transparent)', border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)',
    boxSizing: 'border-box', height: 24, padding: '0 8px', lineHeight: 1,
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    whiteSpace: 'nowrap', flexShrink: 0,
  }
  const copyFeedback = copyState !== 'idle' ? copyState : pngState
  const copyLabel = copyFeedback === 'working' ? t('table.copying')
    : copyFeedback === 'done' ? t('table.copied')
      : copyFeedback === 'error' ? t('table.copyFailed')
        : t('table.copy')

  const openFromBlockClick = (e: ReactMouseEvent<HTMLDivElement>) => {
    const mode = hasTextSelectionIn(e.currentTarget) ? null : fullscreenShortcutMode(e)
    if (!mode || (e.target as Element | null)?.closest?.('a, button, [role="button"]')) return
    e.preventDefault()
    e.stopPropagation()
    setFullMode(mode)
  }

  return (
    <>
      <div ref={blockRef} className="md-table-block" onClick={openFromBlockClick}>
        <div
          className="md-table-toolbar"
          style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start', gap: 6, marginBottom: 4, flexWrap: 'wrap' }}
        >
          <MenuButton
            colors={colors}
            variant="split"
            label={copyLabel}
            title={t('table.copy.tooltip')}
            menuTitle={t('table.copyMenu')}
            items={[{ label: t('table.copyPng'), title: t('table.copyPng.tooltip'), onSelect: () => { void copyPng() } }]}
            menuDataAttr="data-table-copy-menu"
            menuZIndex={full ? 800 : 300}
            onPrimary={() => { void copyTable() }}
          />
          <MenuButton
            colors={colors}
            variant="split"
            label={t('table.fullscreen')}
            title={t('table.fullscreen')}
            menuTitle={t('fullscreen.menu')}
            items={fullscreenItems}
            menuDataAttr="data-fullscreen-menu"
            menuZIndex={full ? 800 : 300}
            onPrimary={(e) => setFullMode(fullscreenClickMode(e))}
          />
        </div>
        <TableSurface widths={widths} onWidthsChange={setWidths}>{children}</TableSurface>
      </div>

      {full && placement && createPortal(
        <div
          ref={fullRootRef}
          role="dialog"
          aria-modal="true"
          className="md-content md-fullscreen md-table-fullscreen fade-in"
          data-fullscreen-mode={fullMode}
          data-pane={placement.pane}
          data-niq-sharp=""
          style={{
            position: placement.contained ? 'absolute' : 'fixed', inset: 0, zIndex: 700,
            display: 'flex', flexDirection: 'column', overflow: 'hidden',
            background: colors.bg, fontSize: fontSizes.md,
          }}
        >
          <div
            {...(isMacDesktopApp() ? { 'data-tauri-drag-region': 'deep' } : {})}
            style={{
              display: 'flex', justifyContent: 'flex-end', alignItems: 'center', flexShrink: 0,
              padding: '14px 18px 0', zIndex: 701,
            }}
          >
            <div style={{
              display: 'flex', alignItems: 'center', gap: 8,
              background: colors.bg, padding: '4px 6px', borderRadius: 'var(--niq-control-radius)',
            }}>
              <MenuButton
                colors={colors}
                variant="split"
                label={copyLabel}
                title={t('table.copy.tooltip')}
                menuTitle={t('table.copyMenu')}
                items={[{ label: t('table.copyPng'), title: t('table.copyPng.tooltip'), onSelect: () => { void copyPng() } }]}
                    menuDataAttr="data-table-copy-menu"
                menuZIndex={800}
                onPrimary={() => { void copyTable() }}
              />
              <span
                onClick={() => setFullMode(null)}
                className="btn-hover"
                title={t('table.exitFullscreen')}
                style={{ ...btn, cursor: 'pointer', fontSize: fontSizes.sm, color: colors.textDim, background: colors.bg }}
              >
                {'\u2715'}
              </span>
            </div>
          </div>
          <div style={{ flex: 1, minHeight: 0, overflow: 'auto', padding: '12px 24px 40px' }}>
            <TableSurface widths={widths} onWidthsChange={setWidths}>{children}</TableSurface>
          </div>
          <FullscreenCorner onClose={() => setFullMode(null)} position={placement.contained ? 'absolute' : 'fixed'} />
        </div>,
        placement.target,
      )}

    </>
  )
}
