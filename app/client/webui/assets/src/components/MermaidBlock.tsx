// MermaidBlock renders a ```mermaid fenced block as an actual diagram.
//
// The mermaid library is loaded on demand (dynamic import), so it stays out of
// the main bundle and only costs anything when a reply actually contains a
// diagram. Rendering is async; invalid source falls back to the raw text.
//
// Zooming / panning live INSIDE the region (inline and full screen alike):
//   - the zoom buttons and Reset change the scale;
//   - Cmd/Ctrl + wheel zooms around the pointer;
//   - a plain wheel (or trackpad) scrolls the region once the diagram is bigger
//     than it, so panning is just native scrolling of an overflow container.
// The zoom is a width multiple of the viewport, so the SVG scales crisply and
// the scrollable area grows with it.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { pushEscape } from './escapeStack'

interface MermaidBlockProps {
  code: string
  dark: boolean
  colors: any
}

const MAX_ZOOM = 4
// The lower bound is dynamic: it is the "fit" scale for the current viewport,
// measured at zoom time, so the diagram can never shrink smaller than fitting
// the region. Only an upper bound is fixed here.
const clampMax = (z: number) => Math.min(MAX_ZOOM, z)

// Monotonic id so several diagrams on one page never collide in mermaid's own
// element ids.
let mermaidSeq = 0

async function renderMermaid(code: string, dark: boolean): Promise<string> {
  const mermaid = (await import('mermaid')).default
  mermaid.initialize({
    startOnLoad: false,
    // dark → mermaid's dark theme; light → neutral (grayscale), NOT the colourful
    // "default" theme whose purple nodes clash with the app's light palette.
    theme: dark ? 'dark' : 'neutral',
    fontFamily: 'inherit',
  })
  const { svg } = await mermaid.render(`niq-mermaid-${++mermaidSeq}`, code)
  return svg
}

// pendingZoom is the scroll point to restore after a zoom change: the content
// coordinate under the pointer (at the old scale) is put back under the same
// screen point (at the new scale), so Cmd+wheel zooms toward the cursor.
interface PendingZoom {
  vp: HTMLElement
  mx: number
  my: number
  contentX: number
  contentY: number
  zoom: number
}

export default function MermaidBlock({ code, dark, colors }: MermaidBlockProps) {
  const { t } = useI18n()
  const [svg, setSvg] = useState('')
  const [error, setError] = useState('')
  const [zoom, setZoom] = useState(1)
  const [full, setFull] = useState(false)

  const vpRef = useRef<HTMLDivElement>(null)
  const fullVpRef = useRef<HTMLDivElement>(null)
  const zoomRef = useRef(1)
  zoomRef.current = zoom
  const pending = useRef<PendingZoom | null>(null)

  useEffect(() => {
    let alive = true
    setSvg('')
    setError('')
    renderMermaid(code, dark)
      .then(out => { if (alive) setSvg(out) })
      .catch(err => { if (alive) setError(String(err?.message ?? err)) })
    return () => { alive = false }
  }, [code, dark])

  useEffect(() => {
    if (!full) return
    // Escape through the shared stack: this diagram layer is on top, so it eats
    // the first Escape without also closing the full-screen reply beneath it.
    return pushEscape(() => setFull(false))
  }, [full])

  // The zoom (as a width-multiple of the viewport) that makes the whole diagram
  // fit inside the region without exceeding it. Measured from the rendered SVG,
  // so it holds for the current viewport (inline box or full screen) and its
  // padding. Independent of the current zoom.
  const measureFitZoom = (vp: HTMLElement): number | null => {
    const svgEl = vp.querySelector('.niq-mermaid svg') as SVGSVGElement | null
    if (!svgEl) return null
    const r = svgEl.getBoundingClientRect()
    if (!r.width || !r.height) return null
    const cs = getComputedStyle(vp)
    const padX = parseFloat(cs.paddingLeft) + parseFloat(cs.paddingRight)
    const padY = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom)
    const availW = Math.max(1, vp.clientWidth - padX)
    const availH = Math.max(1, vp.clientHeight - padY)
    const factor = Math.min(availW / r.width, availH / r.height)
    return zoomRef.current * factor
  }

  const applyZoomAt = useCallback((next: number, clientX?: number, clientY?: number) => {
    const vp = (full ? fullVpRef : vpRef).current
    // Never zoom out below the fit scale: a whole-diagram fit is the smallest
    // useful size.
    let z = clampMax(next)
    if (vp) {
      const fit = measureFitZoom(vp)
      if (fit != null && z < fit) z = clampMax(fit)
    }
    if (!vp) { setZoom(z); return }
    const rect = vp.getBoundingClientRect()
    const mx = (clientX ?? rect.left + vp.clientWidth / 2) - rect.left
    const my = (clientY ?? rect.top + vp.clientHeight / 2) - rect.top
    const contentX = (vp.scrollLeft + mx) / zoomRef.current
    const contentY = (vp.scrollTop + my) / zoomRef.current
    pending.current = { vp, mx, my, contentX, contentY, zoom: z }
    setZoom(z)
  }, [full])

  // Restore the anchor once the new scale has been painted.
  useLayoutEffect(() => {
    const p = pending.current
    if (!p) return
    pending.current = null
    p.vp.scrollLeft = p.contentX * p.zoom - p.mx
    p.vp.scrollTop = p.contentY * p.zoom - p.my
  }, [zoom])

  // Cmd/Ctrl + wheel zooms; a plain wheel is left to native scrolling (pan).
  // A native listener (not React's onWheel) is needed so preventDefault works.
  useEffect(() => {
    const vp = (full ? fullVpRef : vpRef).current
    if (!vp) return
    const onWheel = (e: WheelEvent) => {
      if (!(e.metaKey || e.ctrlKey)) return
      e.preventDefault()
      const factor = e.deltaY < 0 ? 1.15 : 1 / 1.15
      applyZoomAt(zoomRef.current * factor, e.clientX, e.clientY)
    }
    vp.addEventListener('wheel', onWheel, { passive: false })
    return () => vp.removeEventListener('wheel', onWheel)
  }, [full, svg, applyZoomAt])

  const resetZoom = useCallback(() => {
    pending.current = null
    setZoom(1)
    const vp = (full ? fullVpRef : vpRef).current
    if (vp) { vp.scrollLeft = 0; vp.scrollTop = 0 }
  }, [full])

  // Fit the whole diagram inside the viewport (both width and height), never
  // exceeding either. Measured from the rendered SVG, so it accounts for the
  // diagram's own aspect ratio and the viewport's padding.
  const fitToScreen = useCallback(() => {
    const vp = (full ? fullVpRef : vpRef).current
    if (!vp) return
    const fit = measureFitZoom(vp)
    if (fit == null) return
    pending.current = null
    setZoom(clampMax(fit))
    vp.scrollLeft = 0
    vp.scrollTop = 0
  }, [full])

  // Default to "fit": run once when the diagram first renders, and again when
  // entering full screen (the viewport got much bigger). go through a ref so the
  // effect does not re-run on every zoom change.
  const fitRef = useRef(fitToScreen)
  fitRef.current = fitToScreen
  useLayoutEffect(() => {
    if (svg) fitRef.current()
  }, [svg])
  useLayoutEffect(() => {
    if (full && svg) fitRef.current()
  }, [full, svg])

  if (error) {
    return (
      <div style={{ margin: '10px 0', border: '1px solid ' + colors.border, borderRadius: 4, padding: '8px 10px', background: colors.bgLight }}>
        <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 4 }}>{t('mermaid.error')}</div>
        <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-word', fontSize: fontSizes.sm, color: colors.textMuted }}>{code}</pre>
      </div>
    )
  }

  if (!svg) {
    return (
      <div style={{ margin: '10px 0', border: '1px solid ' + colors.border, borderRadius: 4, padding: '10px', background: colors.bgLight, fontSize: fontSizes.xs, color: colors.textDimmed }}>
        {'\u2026'}
      </div>
    )
  }

  const btn: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', fontSize: fontSizes.xs, color: colors.textDim,
    background: 'transparent', border: '1px solid ' + colors.border, borderRadius: 3,
    padding: '1px 8px', lineHeight: '18px',
  }
  const pctText: CSSProperties = {
    fontSize: fontSizes.xs, color: colors.textDimmed, minWidth: 40, textAlign: 'center',
    fontVariantNumeric: 'tabular-nums', userSelect: 'none',
  }
  // Zoom symbols are drawn (bars), not font glyphs, so they centre exactly: one
  // horizontal bar for minus, plus a vertical bar for plus.
  const glyph = (plus: boolean) => (
    <span style={{ position: 'relative', display: 'inline-block', width: 10, height: 10 }}>
      <span style={{ position: 'absolute', left: 0, top: '50%', width: '100%', height: 1.5, background: colors.textDim, transform: 'translateY(-50%)' }} />
      {plus && (
        <span style={{ position: 'absolute', top: 0, left: '50%', width: 1.5, height: '100%', background: colors.textDim, transform: 'translateX(-50%)' }} />
      )}
    </span>
  )
  const iconBtn: CSSProperties = {
    ...btn, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    width: 24, height: 20, padding: 0,
  }
  const diagram = (
    <div
      className="niq-mermaid"
      style={{ width: `${zoom * 100}%`, margin: zoom <= 1 ? '0 auto' : 0 }}
      dangerouslySetInnerHTML={{ __html: svg }}
    />
  )

  // The zoom cluster is shared by the inline toolbar and the full-screen top bar;
  // in full screen it sits in the same fixed top-right row as the ✕ so the two
  // line up.
  const zoomControls = (
    <>
      <button className="btn-hover" onClick={() => applyZoomAt(zoomRef.current / 1.25)} title={t('mermaid.zoomOut')} style={iconBtn}>{glyph(false)}</button>
      <span style={pctText}>{Math.round(zoom * 100)}%</span>
      <button className="btn-hover" onClick={() => applyZoomAt(zoomRef.current * 1.25)} title={t('mermaid.zoomIn')} style={iconBtn}>{glyph(true)}</button>
      <button className="btn-hover" onClick={resetZoom} style={btn}>{t('mermaid.reset')}</button>
      <button className="btn-hover" onClick={fitToScreen} style={btn}>{t('mermaid.fit')}</button>
    </>
  )

  return (
    <>
      <div
        data-block=""
        style={{
          margin: '10px 0', padding: 8,
          border: '1px solid ' + colors.border, borderRadius: 4,
          background: colors.bgLight,
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginBottom: 6, flexWrap: 'wrap' }}>
          {zoomControls}
          <button className="btn-hover" onClick={() => setFull(true)} style={{ ...btn, marginLeft: 'auto' }}>{t('mermaid.fullscreen')}</button>
        </div>
        <div
          ref={vpRef}
          style={{ overflow: 'auto', height: '70vh', border: '1px solid ' + colors.borderLight, borderRadius: 4 }}
        >
          {full ? null : diagram}
        </div>
      </div>

      {full && createPortal(
        <>
          <div
            role="dialog"
            aria-modal="true"
            className="fade-in"
            style={{ position: 'fixed', inset: 0, zIndex: 700, background: colors.bg }}
          >
            <div
              ref={fullVpRef}
              style={{ position: 'absolute', inset: 0, overflow: 'auto', padding: '56px 24px 40px' }}
            >
              {diagram}
            </div>
          </div>
          <div
            style={{
              position: 'fixed', top: 14, right: 18, zIndex: 701,
              display: 'flex', alignItems: 'center', gap: 8,
              // Opaque, app-background bar: the diagram scrolls underneath the
              // controls, so without this the diagram shows through them.
              background: colors.bg, padding: '4px 6px', borderRadius: 6,
            }}
          >
            {zoomControls}
            <span
              onClick={() => setFull(false)}
              className="btn-hover"
              title={t('mermaid.exitFullscreen')}
              style={{
                cursor: 'pointer', userSelect: 'none',
                border: '1px solid ' + colors.border, borderRadius: 3,
                padding: '1px 8px', lineHeight: '20px',
                fontSize: fontSizes.sm, color: colors.textDim, background: colors.bg,
              }}
            >
              {'\u2715'}
            </span>
          </div>
        </>,
        document.body,
      )}
    </>
  )
}
