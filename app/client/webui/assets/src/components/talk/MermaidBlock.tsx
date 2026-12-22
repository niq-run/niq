// MermaidBlock renders a ```mermaid fenced block as an actual diagram.
//
// The mermaid library is loaded on demand (dynamic import), so it stays out of
// the main bundle and only costs anything when a reply actually contains a
// diagram. Rendering is async; invalid source falls back to the raw text.
//
// Zooming / panning live INSIDE the region (inline and full screen alike):
//   - the zoom buttons and Reset change the scale;
//   - Cmd/Ctrl + wheel zooms (Chrome/Blink), and a trackpad pinch zooms on
//     Safari/WKWebView via gesturestart/gesturechange (cumulative `scale`);
//   - a plain wheel scrolls the region once the diagram is bigger than it.
// The zoom is a width multiple of the viewport, so the SVG scales crisply and
// the scrollable area grows with it.
//
// Interaction is bound ONCE at the document (capture) level and resolved to the
// mermaid zone via closest(<zone class>): the older per-element listeners
// stopped working after any re-render/other interaction, because the event
// target could be a child or the element node could have been replaced. A
// document listener survives both. State is committed at most once per frame
// (rAF) so a burst of gesture/wheel events never collapses into "one step".
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import { isMacPlatform } from '../../shortcuts'
import { copySvgAsPng } from './mermaidExport'
import { useMetaKey } from '../../hooks/useMetaKey'
import { getProjectStorage, setProjectStorage, useProjectScope } from '../../services/projectStorage'

interface MermaidBlockProps {
  code: string
  dark: boolean
  colors: any
}

const MAX_ZOOM = 4
const clampMax = (z: number) => Math.min(MAX_ZOOM, z)
const ZONE_CLASS = 'niq-mermaid-zone'
const WHEEL_ZOOM_KEY = 'niq-mermaid-wheel-zoom'
const WHEEL_ZOOM_EVENT = 'niq:mermaid-wheel-zoom'

// Monotonic id so several diagrams on one page never collide in mermaid's own
// element ids.
let mermaidSeq = 0

async function renderMermaid(code: string, dark: boolean, colors: any): Promise<string> {
  const mermaid = (await import('mermaid')).default
  mermaid.initialize({
    startOnLoad: false,
    // Mermaid 12 changed the unconfigured defaults (ELK layout, `neo` look).
    // Pin the pre-12 pair so existing diagrams keep the layout and the clean
    // line look the app was built against; upgrading the library should not
    // silently redraw every flowchart.
    layout: 'dagre',
    look: 'classic',
    // Keep labels as native SVG <text> rather than <foreignObject> HTML: the
    // diagram can then be serialized and rasterized into a PNG on the clipboard
    // reliably in WebKit/Safari/WKWebView as well as Chromium.
    htmlLabels: false,
    // dark → mermaid's dark theme; light → neutral (grayscale), NOT the colourful
    // "default" theme whose purple nodes clash with the app's light palette.
    theme: dark ? 'dark' : 'neutral',
    // The diagram sits on the conversation's surface, so its brightest fill is
    // that surface: the neutral theme's pure-white clusters, edge-label boxes
    // and canvas would otherwise glare out of the page (and the dark theme's
    // own near-black clusters would not match it either).
    themeVariables: {
      darkMode: dark,
      background: colors.bg,
      mainBkg: colors.bgLight,
      primaryColor: colors.bgLight,
      primaryTextColor: colors.text,
      primaryBorderColor: colors.accent,
      secondaryColor: colors.bgLighter,
      tertiaryColor: colors.inputBg,
      lineColor: colors.textDimmed,
      textColor: colors.text,
      nodeBorder: colors.accent,
      nodeTextColor: colors.text,
      clusterBkg: colors.inputBg,
      clusterBorder: colors.border,
      titleColor: colors.text,
      edgeLabelBackground: colors.bg,
      edgeLabelTextColor: colors.textMuted,
      arrowheadColor: colors.textDimmed,
      actorBkg: colors.bgLight,
      actorBorder: colors.accent,
      actorTextColor: colors.text,
      actorLineColor: colors.border,
      signalColor: colors.textMuted,
      signalTextColor: colors.textMuted,
      labelBoxBkgColor: colors.bgLight,
      labelBoxBorderColor: colors.border,
      labelTextColor: colors.text,
      loopTextColor: colors.textMuted,
      noteBkgColor: colors.bgLighter,
      noteBorderColor: colors.border,
      noteTextColor: colors.text,
      activationBkgColor: colors.accentBg,
      activationBorderColor: colors.accent,
      classText: colors.text,
      labelColor: colors.text,
      attributeBackgroundColorOdd: colors.bg,
      attributeBackgroundColorEven: colors.bgLight,
    },
    fontFamily: 'inherit',
  })
  const { svg } = await mermaid.render(`niq-mermaid-${++mermaidSeq}`, code)
  return svg
}

// The zoom (as a width-multiple of the viewport) that makes the whole diagram
// fit inside the region without exceeding it. Measured from the rendered SVG,
// so it holds for the given viewport and its padding. Independent of the current
// zoom (currentZoom cancels out).
function fitZoomFor(vp: HTMLElement, currentZoom: number): number | null {
  const svgEl = vp.querySelector('.niq-mermaid svg') as SVGSVGElement | null
  if (!svgEl) return null
  const r = svgEl.getBoundingClientRect()
  if (!r.width || !r.height) return null
  const cs = getComputedStyle(vp)
  const padX = parseFloat(cs.paddingLeft) + parseFloat(cs.paddingRight)
  const padY = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom)
  // Use the border-box rect (minus padding) rather than clientWidth/Height: the
  // latter exclude the scrollbar, so the available size changes when the
  // scrollbar appears/disappears at the fit boundary and the min oscillates.
  const box = vp.getBoundingClientRect()
  const availW = Math.max(1, box.width - padX)
  const availH = Math.max(1, box.height - padY)
  const factor = Math.min(availW / r.width, availH / r.height)
  return currentZoom * factor
}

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
  const projectScope = useProjectScope()
  const [svg, setSvg] = useState('')
  const [error, setError] = useState('')
  const [zoom, setZoom] = useState(1)
  const [full, setFull] = useState(false)
  const [wheelZoom, setWheelZoom] = useState(() => getProjectStorage(WHEEL_ZOOM_KEY, projectScope) === '1')
  const cmdDown = useMetaKey()
  const [hoverDiagram, setHoverDiagram] = useState(false)
  const [copyState, setCopyState] = useState<'idle' | 'working' | 'copied' | 'error'>('idle')
  const copyTimerRef = useRef(0)

  const vpRef = useRef<HTMLDivElement>(null)
  const fullVpRef = useRef<HTMLDivElement>(null)
  // Drag-to-pan: the region scrolls, so panning is just a scroll offset. Bound
  // while the pointer is down (window-level) so the gesture survives leaving the
  // box, and only for a mouse — touch keeps its native scroll.
  const dragRef = useRef<{ vp: HTMLElement; x: number; y: number; left: number; top: number } | null>(null)
  const [dragging, setDragging] = useState(false)
  const startPan = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 || e.pointerType === 'touch') return
    // Cmd/Ctrl+click is the open-fullscreen gesture, not a pan start.
    if (isMacPlatform() ? e.metaKey : e.ctrlKey) return
    const vp = e.currentTarget
    dragRef.current = { vp, x: e.clientX, y: e.clientY, left: vp.scrollLeft, top: vp.scrollTop }
    setDragging(true)
  }
  useEffect(() => {
    if (!dragging) return
    const move = (e: PointerEvent) => {
      const d = dragRef.current
      if (!d) return
      d.vp.scrollLeft = d.left - (e.clientX - d.x)
      d.vp.scrollTop = d.top - (e.clientY - d.y)
    }
    const stop = () => { dragRef.current = null; setDragging(false) }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', stop)
    window.addEventListener('pointercancel', stop)
    return () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', stop)
      window.removeEventListener('pointercancel', stop)
    }
  }, [dragging])
  // zoomRef is authoritative; `zoom` state only triggers renders. Never re-sync
  // the ref from state during render (a stale render would clobber it).
  const zoomRef = useRef(1)
  const commitZoom = useCallback((z: number) => {
    zoomRef.current = z
    setZoom(z)
  }, [])
  // At most one state commit per frame; interim events only advance zoomRef.
  const rafRef = useRef(0)
  const scheduleZoom = useCallback(() => {
    if (rafRef.current) return
    rafRef.current = requestAnimationFrame(() => {
      rafRef.current = 0
      commitZoom(zoomRef.current)
    })
  }, [commitZoom])
  const pending = useRef<PendingZoom | null>(null)
  // Zoom currently applied to the DOM (lags zoomRef by up to one frame). Scroll
  // anchors must divide by THIS, not the ahead-of-DOM zoomRef, or rapid events
  // within one frame anchor against a scale the layout does not have yet.
  const layoutZoomRef = useRef(1)

  useEffect(() => {
    let alive = true
    setSvg('')
    setError('')
    renderMermaid(code, dark, colors)
      .then(out => { if (alive) setSvg(out) })
      .catch(err => { if (alive) setError(String(err?.message ?? err)) })
    return () => { alive = false }
  }, [code, dark, colors])

  useEffect(() => {
    if (!full) return
    // Escape through the shared stack: this diagram layer is on top, so it eats
    // the first Escape without also closing the full-screen reply beneath it.
    return pushEscape(() => setFull(false))
  }, [full])

  useEffect(() => () => window.clearTimeout(copyTimerRef.current), [])

  // Wheel-zoom mode is a project-scoped preference shared by all diagrams in
  // the current project; a custom event keeps every mounted diagram in sync.
  useEffect(() => {
    const load = () => setWheelZoom(getProjectStorage(WHEEL_ZOOM_KEY, projectScope) === '1')
    load()
    window.addEventListener(WHEEL_ZOOM_EVENT, load)
    return () => window.removeEventListener(WHEEL_ZOOM_EVENT, load)
  }, [projectScope])
  const toggleWheelZoom = () => {
    const next = !wheelZoom
    setWheelZoom(next)
    setProjectStorage(WHEEL_ZOOM_KEY, next ? '1' : '0', projectScope)
    window.dispatchEvent(new Event(WHEEL_ZOOM_EVENT))
  }
  const wheelZoomRef = useRef(wheelZoom)
  wheelZoomRef.current = wheelZoom

  const copyPng = useCallback(async () => {
    if (!svg || copyState === 'working') return
    window.clearTimeout(copyTimerRef.current)
    setCopyState('working')
    try {
      const fontFamily = getComputedStyle(document.body).fontFamily || 'sans-serif'
      await copySvgAsPng(svg, { background: colors.bg, fontFamily })
      setCopyState('copied')
    } catch (err) {
      console.error('copy mermaid png failed', err)
      setCopyState('error')
    }
    copyTimerRef.current = window.setTimeout(() => setCopyState('idle'), 1800)
  }, [svg, colors.bg, copyState])

  const activeVp = () => (full ? fullVpRef.current : vpRef.current)

  const applyZoomTo = useCallback((vp: HTMLElement | null, next: number, clientX?: number, clientY?: number, minZoom?: number | null) => {
    let z = clampMax(next)
    if (vp) {
      // Measure against the zoom actually applied to the DOM (layoutZoomRef),
      // NOT zoomRef which can be a frame ahead — otherwise the computed fit
      // lower bound is slightly too large and fights the zoom near the minimum.
      const min = minZoom !== undefined ? minZoom : fitZoomFor(vp, layoutZoomRef.current)
      if (min != null && z < min) z = clampMax(min)
    }
    if (!vp) { zoomRef.current = z; scheduleZoom(); return }
    const rect = vp.getBoundingClientRect()
    const mx = (clientX ?? rect.left + vp.clientWidth / 2) - rect.left
    const my = (clientY ?? rect.top + vp.clientHeight / 2) - rect.top
    const contentX = (vp.scrollLeft + mx) / layoutZoomRef.current
    const contentY = (vp.scrollTop + my) / layoutZoomRef.current
    zoomRef.current = z
    pending.current = { vp, mx, my, contentX, contentY, zoom: z }
    scheduleZoom()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scheduleZoom])

  // Stable indirection so document listeners (bound once) call the latest logic.
  const applyRef = useRef(applyZoomTo)
  applyRef.current = applyZoomTo

  // Restore the anchor once the new scale has been painted.
  useLayoutEffect(() => {
    layoutZoomRef.current = zoom
    const p = pending.current
    if (!p) return
    pending.current = null
    p.vp.scrollLeft = p.contentX * p.zoom - p.mx
    p.vp.scrollTop = p.contentY * p.zoom - p.my
  }, [zoom])

  // Document-level, capture-phase interaction: survives re-renders and works
  // regardless of which child the event targets. Only acts when the pointer is
  // over a mermaid zone.
  useEffect(() => {
    const zoneOf = (e: any): HTMLElement | null => {
      const t = e.target as Element | null
      const byTarget = t ? (t.closest(`.${ZONE_CLASS}`) as HTMLElement | null) : null
      if (byTarget) return byTarget
      const el = document.elementFromPoint?.(e.clientX, e.clientY) || null
      const byPoint = el ? (el.closest(`.${ZONE_CLASS}`) as HTMLElement | null) : null
      return byPoint || null
    }

    const zoomByWheel = (vp: HTMLElement, e: WheelEvent) => {
      // Smooth, proportional zoom: a small coefficient so a trackpad's many
      // small deltas feel gentle, with a wide clamp that keeps a coarse mouse
      // notch from jumping. Frames are committed once (rAF in scheduleZoom).
      const raw = Math.exp(-e.deltaY * 0.0025)
      const factor = Math.min(1.5, Math.max(0.7, raw))
      applyRef.current(vp, zoomRef.current * factor, e.clientX, e.clientY)
    }
    const onWheel = (e: WheelEvent) => {
      const vp = zoneOf(e)
      if (!vp) return
      // Shift+wheel always scrolls the diagram horizontally (plain Shift, no
      // Cmd/Ctrl needed), in both wheel modes.
      if (e.shiftKey) {
        e.preventDefault()
        const delta = Math.abs(e.deltaY) >= Math.abs(e.deltaX) ? e.deltaY : e.deltaX
        vp.scrollLeft += delta
        return
      }
      const mod = e.metaKey || e.ctrlKey
      if (wheelZoomRef.current) {
        e.preventDefault()
        if (mod) {
          // In wheel-zoom mode, Cmd/Ctrl+wheel pans the diagram instead of
          // zooming it: vertical wheel moves up/down, trackpad deltas move
          // both axes.
          vp.scrollTop += e.deltaY
          vp.scrollLeft += e.deltaX
        } else {
          zoomByWheel(vp, e)
        }
        return
      }
      if (!mod) return
      e.preventDefault()
      zoomByWheel(vp, e)
    }
    document.addEventListener('wheel', onWheel, { passive: false, capture: true })
    return () => {
      document.removeEventListener('wheel', onWheel, true)
      if (rafRef.current) { cancelAnimationFrame(rafRef.current); rafRef.current = 0 }
    }
  }, [commitZoom])

  const resetZoom = useCallback(() => {
    pending.current = null
    commitZoom(1)
    const vp = activeVp()
    if (vp) { vp.scrollLeft = 0; vp.scrollTop = 0 }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [commitZoom, full])

  const fitToScreen = useCallback(() => {
    const vp = activeVp()
    if (!vp) return
    const fit = fitZoomFor(vp, zoomRef.current)
    if (fit == null) return
    pending.current = null
    commitZoom(clampMax(fit))
    vp.scrollLeft = 0
    vp.scrollTop = 0
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [commitZoom, full])

  const fitRef = useRef(fitToScreen)
  fitRef.current = fitToScreen
  const resetRef = useRef(resetZoom)
  resetRef.current = resetZoom
  useLayoutEffect(() => {
    if (svg) fitRef.current()
  }, [svg])
  useLayoutEffect(() => {
    if (full && svg) fitRef.current()
  }, [full, svg])

  // Full-screen diagram shortcuts: F fits the diagram to the viewport, R
  // restores the 100% zoom. Capture phase so keys do not leak to the reader
  // (or composer) underneath the full-screen layer.
  useEffect(() => {
    if (!full) return
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return
      const key = e.key.toLowerCase()
      if (key !== 'f' && key !== 'r') return
      e.preventDefault()
      e.stopImmediatePropagation()
      if (key === 'f') fitRef.current()
      else resetRef.current()
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [full])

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
    background: 'transparent', border: '1px solid ' + colors.border, borderRadius: 4,
    padding: '1px 8px', lineHeight: '18px',
  }
  const pctText: CSSProperties = {
    fontSize: fontSizes.xs, color: colors.textDimmed, minWidth: 40, textAlign: 'center',
    fontVariantNumeric: 'tabular-nums', userSelect: 'none',
  }
  // Zoom symbols are drawn (bars), not font glyphs, so they centre exactly.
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
  // Cmd+click (macOS; Ctrl+click elsewhere) on the diagram opens the same
  // full-screen layer as the toolbar button. Ignore clicks on links inside the
  // SVG so external links keep working.
  const openFullscreenFromClick = (e: React.MouseEvent<HTMLDivElement>) => {
    const mod = isMacPlatform() ? e.metaKey : e.ctrlKey
    if (!mod || (e.target as Element | null)?.closest?.('a')) return
    e.preventDefault()
    e.stopPropagation()
    setFull(true)
  }
  const cmdHover = cmdDown && hoverDiagram
  const hoverTint = dark ? 'rgba(255,255,255,0.05)' : 'rgba(0,0,0,0.04)'
  const diagram = (
    <div
      className="niq-mermaid"
      onClick={openFullscreenFromClick}
      onMouseOver={() => setHoverDiagram(true)}
      onMouseOut={(e) => {
        const related = e.relatedTarget as Node | null
        if (!related || !e.currentTarget.contains(related)) setHoverDiagram(false)
      }}
      style={{ width: `${zoom * 100}%`, margin: zoom <= 1 ? '0 auto' : 0 }}
      dangerouslySetInnerHTML={{ __html: svg }}
    />
  )

  const wheelZoomBtn = (
    <button
      className="btn-hover"
      aria-pressed={wheelZoom}
      data-mermaid-wheel-zoom=""
      onClick={toggleWheelZoom}
      title={t('mermaid.wheelZoomHint')}
      style={{
        ...btn,
        color: wheelZoom ? colors.accent : colors.textDim,
        borderColor: wheelZoom ? colors.accent : colors.border,
        background: wheelZoom ? colors.accentBg : 'transparent',
      }}
    >
      {t('mermaid.wheelZoom')}
    </button>
  )

  const copyLabel =
    copyState === 'working' ? t('mermaid.copying')
      : copyState === 'copied' ? t('mermaid.copied')
        : copyState === 'error' ? t('mermaid.copyFailed')
          : t('mermaid.copyPng')
  const copyBtn = (
    <button
      className="btn-hover"
      data-mermaid-copy-png=""
      onClick={copyPng}
      disabled={copyState === 'working'}
      title={t('mermaid.copyPng')}
      style={{ ...btn, cursor: copyState === 'working' ? 'default' : 'pointer', opacity: copyState === 'working' ? 0.6 : 1 }}
    >
      {copyLabel}
    </button>
  )

  const zoomControls = (
    <>
      <button className="btn-hover" onClick={() => applyRef.current(activeVp(), zoomRef.current / 1.25)} title={t('mermaid.zoomOut')} style={iconBtn}>{glyph(false)}</button>
      <span style={pctText}>{Math.round(zoom * 100)}%</span>
      <button className="btn-hover" onClick={() => applyRef.current(activeVp(), zoomRef.current * 1.25)} title={t('mermaid.zoomIn')} style={iconBtn}>{glyph(true)}</button>
      <button className="btn-hover" onClick={resetZoom} style={btn}>{t('mermaid.reset')}</button>
      <button className="btn-hover" onClick={fitToScreen} style={btn}>{t('mermaid.fit')}</button>
      {wheelZoomBtn}
      {copyBtn}
    </>
  )

  return (
    <>
      <div
        data-block=""
        style={{
          margin: '10px 0', padding: 8,
          border: '1px solid ' + colors.border, borderRadius: 4,
          // The page's own surface, not a darker plate: a darker frame made
          // the diagram's fills (which are the page colour) read as brighter
          // than they are. The border still marks the block. Cmd+hover tints
          // THIS block while the reply card suppresses its own tint, so it is
          // clear that the click opens the diagram rather than the message.
          background: colors.bg,
          backgroundImage: cmdHover ? `linear-gradient(${hoverTint}, ${hoverTint})` : undefined,
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginBottom: 6, flexWrap: 'wrap' }}>
          {zoomControls}
          <button className="btn-hover" onClick={() => setFull(true)} style={{ ...btn, marginLeft: 'auto' }}>{t('mermaid.fullscreen')}</button>
        </div>
        <div
          ref={vpRef}
          className={ZONE_CLASS}
          onPointerDown={startPan}
          style={{
            // As tall as the diagram needs, up to 70vh: a short diagram must
            // not sit in a tall empty frame (past the cap the region scrolls).
            // No border of its own: the block already draws one, and two
            // nested frames read as noise.
            overflow: 'auto', maxHeight: '70vh', borderRadius: 4,
            cursor: cmdDown ? 'pointer' : dragging ? 'grabbing' : 'grab',
            userSelect: dragging ? 'none' : undefined,
          }}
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
              className={ZONE_CLASS}
              onPointerDown={startPan}
              style={{
                position: 'absolute', inset: 0, overflow: 'auto', padding: '56px 24px 40px',
                cursor: dragging ? 'grabbing' : 'grab',
                userSelect: dragging ? 'none' : undefined,
              }}
            >
              {diagram}
            </div>
          </div>
          <div
            style={{
              position: 'fixed', top: 14, right: 18, zIndex: 701,
              display: 'flex', alignItems: 'center', gap: 8,
              background: colors.bg, padding: '4px 6px', borderRadius: 4,
            }}
          >
            {zoomControls}
            <span
              onClick={() => setFull(false)}
              className="btn-hover"
              title={t('mermaid.exitFullscreen')}
              style={{
                cursor: 'pointer', userSelect: 'none',
                border: '1px solid ' + colors.border, borderRadius: 4,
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
