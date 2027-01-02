// MermaidBlock renders a ```mermaid fenced block as an SVG diagram using Pele
// (Obsidian's lightweight Mermaid renderer).
//
// Pele and its diagram types are loaded on demand through `pele/lazy`, so the
// main WebUI bundle carries none of the renderer and a reply only downloads the
// one diagram type it needs. Pele's output is plain SVG styled with CSS
// variables, so the diagram follows the active WebUI theme live (no re-render
// when the theme changes) and serializes cleanly for PNG copy.
//
// Zooming / panning use Pele's built-in `Zoom` controller attached by mount():
// pinch / Cmd(Ctrl)+wheel zoom, drag pans a zoomed diagram, double-click zooms
// or resets, and +/-/0/arrow keys work when it has focus. The toolbar keeps the
// existing WebUI controls (percent, 复位, wheel-zoom preference, export/copy,
// full screen) and drives that Zoom instance instead of maintaining a second
// zoom implementation. Every diagram starts contain-fitted to its canvas — as
// wide or as tall as the viewport allows, whichever fills first, with no
// scrollbars — and 复位 returns to that default fit after manual adjustments.
// Full screen has app-level, split-pane and other-pane modes, selectable from
// the dropdown beside the toolbar button or via Cmd/Ctrl(+Shift)+click.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import type { MathResolver, Mounted, Zoom } from 'pele'
import { fontSizes, useTheme, type Palette } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import { copyText } from '../../services/clipboard'
import { copySvgAsPng, downloadDiagramHtml, downloadDiagramPng, downloadDiagramSvg } from './diagramExport'
import { useMetaKey } from '../../hooks/useMetaKey'
import { getProjectStorage, setProjectStorage, useProjectScope } from '../../services/projectStorage'
import { FullscreenMode, fullscreenClickMode, fullscreenKey, fullscreenShortcutMode, hasTextSelectionIn, useFullscreenPlacement, useOtherPaneFullscreenControl } from './fullscreen'
import { isMacDesktopApp } from '../../services/desktop'
import MenuButton from './MenuButton'
import FullscreenCorner from './FullscreenCorner'

interface MermaidBlockProps {
  code: string
  dark: boolean
  colors: Palette
}

// Pele measures maxScale against the natural SVG scale, while a contained fit
// can already be several times natural size for a small diagram on a wide or
// full-screen canvas. Keep enough headroom above that fit for zooming in.
const MAX_ZOOM = 16
const ZONE_CLASS = 'niq-mermaid-zone'
const WHEEL_ZOOM_KEY = 'niq-mermaid-wheel-zoom'
const WHEEL_ZOOM_EVENT = 'niq:mermaid-wheel-zoom'
const CONTROLS_CORNER_KEY = 'niq-mermaid-controls-corner'
const CONTROLS_CORNER_EVENT = 'niq:mermaid-controls-corner'
type ControlsCorner = 'top-left' | 'top-right' | 'bottom-left' | 'bottom-right'
const CONTROLS_CORNERS: ReadonlyArray<ControlsCorner> = ['top-left', 'top-right', 'bottom-left', 'bottom-right']
function readControlsCorner(scope: string): ControlsCorner {
  const value = getProjectStorage(CONTROLS_CORNER_KEY, scope)
  return CONTROLS_CORNERS.includes(value as ControlsCorner) ? value as ControlsCorner : 'top-right'
}
// Horizontal/vertical insets match the old padded control group's visible
// button edges (18px from the top/bottom, 24px from the left/right). The close
// button stays fixed in the top-right corner, so the top-right group sits just
// left of it. The bottom-right corner also carries the fullscreen live status
// / quick-send control (32px tall, 18px from the bottom), so the diagram group
// sits above it instead of covering it.
const CORNER_POSITIONS: Record<ControlsCorner, CSSProperties> = {
  'top-left': { top: 18, left: 24 },
  'top-right': { top: 18, right: 60 },
  'bottom-left': { bottom: 18, left: 24 },
  'bottom-right': { bottom: 62, right: 24 },
}
// The macOS desktop shell overlays the native traffic lights on the window's
// top-left; a window-level top-left toolbar starts after them, matching the
// main header's inset instead of sitting under the red/yellow/green buttons.
const MAC_TRAFFIC_LIGHT_INSET = 90
const MONO_FONT = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

type DiagramAction = 'copy-source' | 'copy-png' | 'export-png' | 'export-svg' | 'export-html'

type PeleLazy = typeof import('pele/lazy')
let pelePromise: Promise<PeleLazy> | null = null
function loadPele(): Promise<PeleLazy> {
  return (pelePromise ??= import('pele/lazy'))
}

let katexPromise: Promise<typeof import('katex')> | null = null
function loadKatex(): Promise<typeof import('katex')> {
  return (katexPromise ??= import('katex'))
}

// Pele leaves `$$...$$` to the host app (as Mermaid 12 does via KaTeX). Only
// pay for KaTeX when a diagram actually contains math; MathML output renders
// inside Pele's foreignObject without layout differences across engines.
async function mathResolverFor(code: string): Promise<MathResolver | undefined> {
  if (!code.includes('$$')) return undefined
  const katex = (await loadKatex()).default
  return (tex, size) => {
    const probe = document.createElement('div')
    probe.style.cssText = 'position:absolute;left:-9999px;visibility:hidden;display:inline-block;white-space:nowrap;font-size:' + size + 'px'
    document.body.append(probe)
    try {
      probe.innerHTML = katex.renderToString(tex, { displayMode: true, output: 'mathml' })
      const expression = probe.querySelector('math')
      if (!expression) return null
      const { width, height } = expression.getBoundingClientRect()
      return { html: expression.outerHTML, width, height }
    } catch {
      return null
    } finally {
      probe.remove()
    }
  }
}

/** Theme values passed to Pele as CSS variables (and embedded when exporting
 *  PNG). Pele's own defaults are light; every colour the diagrams use comes
 *  from these variables, so switching theme repaints the SVG in place. */
export function peleThemeVars(colors: Palette): Record<string, string> {
  return {
    '--pele-bg': colors.bg,
    '--pele-fg': colors.text,
    '--pele-fg-on-light': '#1a1a1a',
    '--pele-fg-on-dark': '#ffffff',
    '--pele-muted': colors.textDimmed,
    '--pele-line': colors.textDimmed,
    '--pele-surface': colors.bgLight,
    '--pele-surface-alt': colors.inputBg,
    // Old Mermaid themed node borders in the accent and subgraph borders in
    // the neutral divider; Pele has one border variable, so nodes use accent
    // and the cluster override reads this custom property.
    '--pele-border': colors.accent,
    '--pele-accent': colors.accent,
    '--pele-critical': colors.toolFailed,
    '--pele-error': colors.toolFailed,
    '--pele-radius': '4px',
    '--pele-title-weight': '600',
    '--pele-heading-weight': '600',
    '--pele-bold-weight': '600',
    '--pele-font-mono': MONO_FONT,
    '--niq-pele-cluster-border': colors.border,
    // Pele's series palette covers pie/git/timeline/radar/xy charts. Use the
    // app's muted usage hues so charts follow both light and dark themes.
    '--pele-series-1': colors.accent,
    '--pele-series-2': colors.usage.program,
    '--pele-series-3': colors.usage.tools,
    '--pele-series-4': colors.usage.messages,
    '--pele-series-5': colors.usage.toolCalls,
    '--pele-series-6': colors.usage.thinking,
    '--pele-series-7': colors.usage.system,
    '--pele-series-8': colors.usage.output,
  }
}

interface PeleDiagramProps {
  code: string
  labels: { zoomIn: string; zoomOut: string; reset: string }
  wheelZoom: boolean
  fullHeight?: boolean
  onZoom?: (zoom: Zoom | null) => void
  onSvg?: (svg: string) => void
  onScale?: (ratio: number) => void
  onReady?: () => void
  onError?: (error: unknown) => void
}

// One mounted Pele diagram (inline or full screen). Pele inserts the SVG and
// its own responsive layout into `host`; React never owns that subtree, so
// theme changes repaint via the CSS variables on the ancestor without touching
// the rendered SVG.
//
// A diagram starts contain-fitted inside its canvas: whichever of the canvas
// width or height fills first decides the scale, the other dimension follows
// the diagram's aspect ratio, and nothing overflows (no scrollbars). The
// fitted style is captured as Pele's reset base, so Pele's own reset paths and
// our fit calculation agree.
function PeleDiagram({ code, labels, wheelZoom, fullHeight, onZoom, onSvg, onScale, onReady, onError }: PeleDiagramProps) {
  const hostRef = useRef<HTMLDivElement>(null)
  const wheelZoomRef = useRef(wheelZoom)
  wheelZoomRef.current = wheelZoom
  const callbacksRef = useRef({ onZoom, onSvg, onScale, onReady, onError })
  callbacksRef.current = { onZoom, onSvg, onScale, onReady, onError }

  useEffect(() => {
    const host = hostRef.current
    if (!host) return
    let disposed = false
    let mounted: Mounted | null = null
    let zoom: Zoom | null = null
    let raf = 0
    let fitRaf = 0
    let pendingForceFit = false
    let observer: ResizeObserver | null = null
    let fitBase: { width: number; height: number } | null = null
    const reportScale = () => {
      if (!zoom) return
      const fit = zoom.fit || 1
      callbacksRef.current.onScale?.(zoom.scale / fit)
    }
    const scheduleScale = () => {
      if (raf) return
      raf = requestAnimationFrame(() => {
        raf = 0
        reportScale()
      })
    }
    const onZoomEvent = () => scheduleScale()
    // How large the diagram should render to fill the canvas without ever
    // overflowing it: width fills for landscape diagrams, height fills (at the
    // 70vh inline cap or the full-screen viewport) for portrait/tall ones.
    const fitTarget = () => {
      const svg = host.firstElementChild
      if (!svg || svg.localName !== 'svg') return null
      const naturalWidth = Number(svg.getAttribute('width')) || 0
      const naturalHeight = Number(svg.getAttribute('height')) || 0
      if (!(naturalWidth > 0 && naturalHeight > 0)) return null
      const availWidth = host.clientWidth
      const availHeight = fullHeight ? host.clientHeight : window.innerHeight * 0.7
      if (!(availWidth > 0 && availHeight > 0)) return null
      const scale = Math.min(availWidth / naturalWidth, availHeight / naturalHeight)
      if (!(scale > 0) || !Number.isFinite(scale)) return null
      return {
        width: Math.max(1, naturalWidth * scale),
        height: Math.max(1, naturalHeight * scale),
      }
    }
    const applyFit = (force: boolean) => {
      if (!zoom) return
      const svg = host.firstElementChild
      if (!svg || svg.localName !== 'svg') return
      const target = fitTarget()
      if (!target) return
      if (!force && fitBase && Math.abs(fitBase.width - target.width) < 0.5 && Math.abs(fitBase.height - target.height) < 0.5) return
      // Leave any active zoom first so Pele restores its stored base style
      // before we replace it with our fitted width/height.
      zoom.reset()
      const el = svg as SVGElement
      el.style.width = `${target.width}px`
      el.style.height = `${target.height}px`
      el.style.maxWidth = 'none'
      el.style.margin = '0 auto'
      // refresh() captures the fitted style as the reset base and recalculates
      // fit from it, so reset / 100% means this contain-fit state.
      zoom.refresh()
      fitBase = target
      scheduleScale()
    }
    const scheduleFit = (force: boolean) => {
      pendingForceFit ||= force
      if (fitRaf) return
      fitRaf = requestAnimationFrame(() => {
        fitRaf = 0
        const forced = pendingForceFit
        pendingForceFit = false
        applyFit(forced)
      })
    }
    const onWindowResize = () => {
      scheduleScale()
      scheduleFit(false)
    }
    let panPointerId = 0
    // Pele exposes no wheel-pan API, but its drag-pan handler is the same
    // pointer stream it listens to on the host. Feed it a short synthetic
    // drag for a wheel/trackpad scroll while zoomed so two-finger trackpad
    // movement pans the canvas without fighting Pele's internal viewBox state.
    const panZoomedBy = (deltaX: number, deltaY: number) => {
      if (!zoom || zoom.scale <= zoom.fit * 1.001) return
      const rect = host.getBoundingClientRect()
      const cx = rect.left + rect.width / 2
      const cy = rect.top + rect.height / 2
      const id = --panPointerId
      const hadOwnCapture = Object.prototype.hasOwnProperty.call(host, 'setPointerCapture')
      const previousCapture = host.setPointerCapture
      // Synthetic pointer ids are not active browser pointers; skip capture for
      // this drag pass and restore the native method afterwards.
      host.setPointerCapture = () => {}
      try {
        const base = {
          bubbles: true, cancelable: true, composed: true,
          pointerId: id, pointerType: 'mouse', button: 0, buttons: 1,
          clientX: cx, clientY: cy,
        }
        host.dispatchEvent(new PointerEvent('pointerdown', base))
        host.dispatchEvent(new PointerEvent('pointermove', { ...base, clientX: cx - deltaX, clientY: cy - deltaY }))
        host.dispatchEvent(new PointerEvent('pointerup', { ...base, buttons: 0, clientX: cx - deltaX, clientY: cy - deltaY }))
      } finally {
        if (hadOwnCapture) host.setPointerCapture = previousCapture
        else delete (host as Partial<HTMLElement>).setPointerCapture
      }
    }
    // Plain-wheel zoom (the per-project "滚轮缩放" preference) sits in the
    // capture phase so it runs before Pele's modifier-wheel handler and can
    // stop that handler for the unmodified wheel. Cmd/Ctrl+wheel stays Pele's
    // own zoom-at-pointer. Without the zoom preference, a two-finger wheel over
    // a zoomed diagram pans it; at fit size it scrolls the conversation.
    const onWheelCapture = (e: WheelEvent) => {
      if (!zoom) return
      if (e.metaKey || e.ctrlKey) return
      if (!wheelZoomRef.current) {
        if (zoom.scale > zoom.fit * 1.001 && (e.deltaX !== 0 || e.deltaY !== 0)) {
          e.preventDefault()
          e.stopPropagation()
          panZoomedBy(e.deltaX, e.deltaY)
        }
        return
      }
      e.preventDefault()
      e.stopPropagation()
      const raw = Math.exp(-e.deltaY * 0.0025)
      const factor = Math.min(1.5, Math.max(0.7, raw))
      zoom.zoomBy(factor)
      scheduleScale()
    }

    const ZOOM_EVENTS = ['pointerup', 'pointercancel', 'dblclick', 'keydown', 'keyup', 'click', 'touchend', 'gestureend'] as const
    host.innerHTML = ''
    ;(async () => {
      try {
        const pele = await loadPele()
        if (disposed) return
        const math = await mathResolverFor(code)
        if (disposed) return
        const instance = await pele.mountAsync(host, code, {
          math,
          zoom: { always: true, maxScale: MAX_ZOOM, controls: false, labels },
          onRender: (result) => {
            if (disposed) return
            callbacksRef.current.onSvg?.(result.svg)
            // A re-render (font load / adaptive width) gives Pele a fresh SVG
            // with its default style; refit on the next frame, after Pele's own
            // resize handling has finished.
            if (zoom) scheduleFit(true)
          },
          onError: (error) => { if (!disposed) callbacksRef.current.onError?.(error) },
        })
        if (disposed) {
          instance.destroy()
          host.innerHTML = ''
          return
        }
        mounted = instance
        if (instance.error) {
          callbacksRef.current.onError?.(instance.error)
          return
        }
        zoom = instance.zoom ?? null
        callbacksRef.current.onZoom?.(zoom)
        if (zoom) {
          applyFit(false)
          if (typeof ResizeObserver !== 'undefined') {
            observer = new ResizeObserver(onWindowResize)
            observer.observe(host)
          }
          window.addEventListener('resize', onWindowResize)
        }
        for (const name of ZOOM_EVENTS) host.addEventListener(name, onZoomEvent)
        host.addEventListener('wheel', onZoomEvent)
        host.addEventListener('wheel', onWheelCapture, { capture: true, passive: false })
        callbacksRef.current.onReady?.()
        scheduleScale()
      } catch (error) {
        if (!disposed) callbacksRef.current.onError?.(error)
      }
    })()

    return () => {
      disposed = true
      if (raf) cancelAnimationFrame(raf)
      if (fitRaf) cancelAnimationFrame(fitRaf)
      observer?.disconnect()
      window.removeEventListener('resize', onWindowResize)
      for (const name of ZOOM_EVENTS) host.removeEventListener(name, onZoomEvent)
      host.removeEventListener('wheel', onZoomEvent)
      host.removeEventListener('wheel', onWheelCapture, true)
      callbacksRef.current.onZoom?.(null)
      mounted?.destroy()
      host.innerHTML = ''
    }
    // The label strings are part of the dependency list so switching language
    // remounts with translated Pele reset labels; colours are intentionally not
    // dependencies (Pele themes through inherited CSS variables).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [code, labels.zoomIn, labels.zoomOut, labels.reset, fullHeight])

  return (
    <div
      ref={hostRef}
      className="niq-mermaid niq-pele"
      style={{
        width: '100%',
        ...(fullHeight ? { height: '100%', display: 'flex', alignItems: 'center', justifyContent: 'center' } : null),
        overflow: 'hidden',
      }}
    />
  )
}

export default function MermaidBlock({ code, dark, colors }: MermaidBlockProps) {
  const { contentBg } = useTheme()
  const { t } = useI18n()
  const projectScope = useProjectScope()
  const [ready, setReady] = useState(false)
  const [error, setError] = useState('')
  const [fullMode, setFullMode] = useState<FullscreenMode | null>(null)
  const full = fullMode !== null
  const fsPlacement = useFullscreenPlacement(fullMode ?? 'app')
  // Diagrams have no event id of their own; their source is a stable content
  // key across the single -> split remount that claims an other-pane request.
  const fullKey = useMemo(() => fullscreenKey('mermaid', code), [code])
  const { canOtherPane, openOtherPaneFullscreen } = useOtherPaneFullscreenControl({
    key: fullKey,
    full: fullMode,
    setFull: setFullMode,
  })
  const fullscreenItems = [
    { label: t('fullscreen.pane'), onSelect: () => setFullMode('pane') },
    ...(canOtherPane ? [{ label: t('fullscreen.otherPane'), onSelect: openOtherPaneFullscreen }] : []),
  ]
  const [zoomRatio, setZoomRatio] = useState(1)
  const [wheelZoom, setWheelZoom] = useState(() => getProjectStorage(WHEEL_ZOOM_KEY, projectScope) === '1')
  const [controlsCorner, setControlsCorner] = useState<ControlsCorner>(() => readControlsCorner(projectScope))
  const cmdDown = useMetaKey()
  const [hoverDiagram, setHoverDiagram] = useState(false)
  const [actionState, setActionState] = useState<{ action: DiagramAction; state: 'working' | 'done' | 'error' } | null>(null)
  const [errorCopyState, setErrorCopyState] = useState<'idle' | 'done' | 'error'>('idle')
  const errorCopyTimerRef = useRef(0)
  const [compactToolbar, setCompactToolbar] = useState(false)
  const toolbarRef = useRef<HTMLDivElement>(null)
  const actionTimerRef = useRef(0)

  const inlineZoomRef = useRef<Zoom | null>(null)
  const fullZoomRef = useRef<Zoom | null>(null)
  const inlineSvgRef = useRef('')
  const fullSvgRef = useRef('')
  const fullRef = useRef(full)
  fullRef.current = full

  // A new source starts from the loading state and drops any previous error.
  useEffect(() => {
    setError('')
    setReady(false)
    setZoomRatio(1)
    inlineSvgRef.current = ''
    fullSvgRef.current = ''
  }, [code])

  const handleError = useCallback((err: unknown) => {
    const message = String((err as { message?: unknown } | null)?.message ?? err ?? '')
    setError(message || 'diagram error')
    setFullMode(null)
  }, [])
  const onInlineZoom = useCallback((zoom: Zoom | null) => { inlineZoomRef.current = zoom }, [])
  const onFullZoom = useCallback((zoom: Zoom | null) => { fullZoomRef.current = zoom }, [])
  const onInlineSvg = useCallback((svg: string) => { inlineSvgRef.current = svg }, [])
  const onFullSvg = useCallback((svg: string) => { fullSvgRef.current = svg }, [])
  const onInlineReady = useCallback(() => setReady(true), [])
  const onScale = useCallback((ratio: number) => {
    setZoomRatio(prev => (Math.abs(prev - ratio) < 0.004 ? prev : ratio))
  }, [])

  useEffect(() => {
    if (!full) {
      const zoom = inlineZoomRef.current
      if (zoom) {
        const fit = zoom.fit || 1
        setZoomRatio(zoom.scale / fit)
      }
    }
  }, [full])

  useEffect(() => {
    if (!full) return
    // Escape through the shared stack: this diagram layer is on top, so it eats
    // the first Escape without also closing the full-screen reply beneath it.
    return pushEscape(() => setFullMode(null))
  }, [full])

  useEffect(() => () => {
    window.clearTimeout(actionTimerRef.current)
    window.clearTimeout(errorCopyTimerRef.current)
  }, [])
  // Narrow diagram cards move Reset/Wheel zoom into one overflow menu so the
  // primary zoom + export + full-screen controls stay on a single row.
  useLayoutEffect(() => {
    const el = toolbarRef.current
    if (!el) return
    const measure = () => setCompactToolbar(el.clientWidth < 560)
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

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

  // Full-screen controls corner, also shared by every diagram in the project.
  useEffect(() => {
    const load = () => setControlsCorner(readControlsCorner(projectScope))
    load()
    window.addEventListener(CONTROLS_CORNER_EVENT, load)
    return () => window.removeEventListener(CONTROLS_CORNER_EVENT, load)
  }, [projectScope])
  const chooseControlsCorner = (corner: ControlsCorner) => {
    setControlsCorner(corner)
    setProjectStorage(CONTROLS_CORNER_KEY, corner, projectScope)
    window.dispatchEvent(new Event(CONTROLS_CORNER_EVENT))
  }

  const applyZoomAction = useCallback((action: (zoom: Zoom) => void) => {
    const zoom = fullRef.current ? fullZoomRef.current : inlineZoomRef.current
    if (!zoom) return
    action(zoom)
    const fit = zoom.fit || 1
    setZoomRatio(zoom.scale / fit)
  }, [])
  const zoomOut = () => applyZoomAction(zoom => zoom.zoomBy(1 / 1.25))
  const zoomIn = () => applyZoomAction(zoom => zoom.zoomBy(1.25))
  // Pele's built-in reset restores the contain-fit base captured when the
  // diagram mounted (or last resized), so 复位 returns to the default state.
  const resetZoom = () => applyZoomAction(zoom => zoom.reset())
  const resetRef = useRef(resetZoom)
  resetRef.current = resetZoom

  // Full-screen diagram shortcut: R restores the fit-to-canvas default.
  // Capture phase so the key does not leak to the reader (or composer)
  // underneath the full-screen layer.
  useEffect(() => {
    if (!full) return
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return
      const target = e.target as HTMLElement | null
      if (target && (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName))) return
      if (e.key.toLowerCase() !== 'r') return
      e.preventDefault()
      e.stopImmediatePropagation()
      resetRef.current()
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [full])

  const runDiagramAction = useCallback(async (action: DiagramAction) => {
    const svgMarkup = fullRef.current ? fullSvgRef.current : inlineSvgRef.current
    if (actionState?.state === 'working') return
    if (action !== 'copy-source' && !svgMarkup) return
    window.clearTimeout(actionTimerRef.current)
    setActionState({ action, state: 'working' })
    try {
      if (action === 'copy-source') {
        await copyText(code)
      } else {
        const fontFamily = getComputedStyle(document.body).fontFamily || 'sans-serif'
        const options = {
          background: colors.bg,
          fontFamily,
          variables: { ...peleThemeVars(colors), '--pele-font': fontFamily },
        }
        if (action === 'copy-png') await copySvgAsPng(svgMarkup, options)
        else if (action === 'export-png') await downloadDiagramPng(svgMarkup, options)
        else if (action === 'export-svg') downloadDiagramSvg(svgMarkup, options)
        else downloadDiagramHtml(svgMarkup, options)
      }
      setActionState({ action, state: 'done' })
    } catch (err) {
      console.error(`diagram action ${action} failed`, err)
      setActionState({ action, state: 'error' })
    }
    actionTimerRef.current = window.setTimeout(() => setActionState(null), 1800)
  }, [code, colors, actionState?.state])

  const labels = {
    zoomIn: t('mermaid.zoomIn'),
    zoomOut: t('mermaid.zoomOut'),
    reset: t('mermaid.reset'),
  }

  const copyErrorReport = async () => {
    window.clearTimeout(errorCopyTimerRef.current)
    const report = [
      'Mermaid render error:',
      error || '(no error message)',
      '',
      'Mermaid source:',
      '```mermaid',
      code,
      '```',
    ].join('\n')
    try {
      await copyText(report)
      setErrorCopyState('done')
    } catch {
      setErrorCopyState('error')
    }
    errorCopyTimerRef.current = window.setTimeout(() => setErrorCopyState('idle'), 1800)
  }

  if (error) {
    const errorBtn: CSSProperties = {
      cursor: 'pointer', userSelect: 'none', fontSize: fontSizes.xs,
      color: colors.textDim, background: 'transparent',
      border: '1px solid ' + colors.border, borderRadius: 0,
      height: 24, padding: '0 8px', lineHeight: 1,
      display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
      whiteSpace: 'nowrap', flexShrink: 0,
    }
    return (
      <div style={{ margin: '10px 0', border: '1px solid ' + colors.border, borderRadius: 0, padding: '8px 10px', background: colors.bgLight }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 6 }}>
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, flex: 1, minWidth: 0 }}>{t('mermaid.error')}</span>
          <button
            type="button"
            className="btn-hover"
            onClick={() => { void copyErrorReport() }}
            title={t('mermaid.copyErrorReport')}
            style={errorBtn}
          >
            {errorCopyState === 'done' ? t('mermaid.copied')
              : errorCopyState === 'error' ? t('mermaid.copyFailed')
                : t('mermaid.copyErrorReport')}
          </button>
        </div>
        <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 3 }}>{t('mermaid.errorDetail')}</div>
        <pre style={{ margin: '0 0 8px', whiteSpace: 'pre-wrap', wordBreak: 'break-word', fontFamily: 'monospace', fontSize: fontSizes.sm, color: colors.toolFailed, background: colors.bg, border: '1px solid ' + colors.borderLight, borderRadius: 0, padding: '6px 8px' }}>{error || t('mermaid.error')}</pre>
        <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 3 }}>{t('mermaid.source')}</div>
        <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-word', fontFamily: 'monospace', fontSize: fontSizes.sm, color: colors.textMuted, background: colors.bg, border: '1px solid ' + colors.borderLight, borderRadius: 0, padding: '6px 8px' }}>{code}</pre>
      </div>
    )
  }

  // One fixed height for every toolbar control (zoom icons, text buttons,
  // export dropdown and the full-screen close button) so they line up as a
  // single row of matching pills.
  const btn: CSSProperties = {
    cursor: 'pointer', userSelect: 'none', fontSize: fontSizes.xs, color: colors.textDim,
    background: 'var(--btn-bg, transparent)', border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)',
    boxSizing: 'border-box', height: 24, padding: '0 8px', lineHeight: 1,
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    whiteSpace: 'nowrap', flexShrink: 0,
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
    ...btn, width: 24, padding: 0,
  }
  // Cmd/Ctrl+click (macOS/elsewhere) on the diagram opens app-level full
  // screen; adding Shift opens it in the split pane. Ignore clicks on links
  // inside the SVG so external links keep working.
  const openFullscreenFromClick = (e: React.MouseEvent<HTMLDivElement>) => {
    const mode = hasTextSelectionIn(e.currentTarget) ? null : fullscreenShortcutMode(e)
    if (!mode || (e.target as Element | null)?.closest?.('a')) return
    e.preventDefault()
    e.stopPropagation()
    setFullMode(mode)
  }
  const cmdHover = cmdDown && hoverDiagram
  const hoverTint = dark ? 'rgba(255,255,255,0.05)' : 'rgba(0,0,0,0.04)'
  // Theme variables live on the wrapper so both the inline SVG and the
  // full-screen portal inherit them; changing theme repaints without a remount.
  const themeVars = peleThemeVars(colors) as unknown as CSSProperties
  const fullControlsStyle: CSSProperties = (
    controlsCorner === 'top-left' && isMacDesktopApp() && fsPlacement?.windowLevel
      ? { ...CORNER_POSITIONS[controlsCorner], left: MAC_TRAFFIC_LIGHT_INSET }
      : CORNER_POSITIONS[controlsCorner]
  )
  // Full-screen controls carry a solid canvas fill; .seg-tint paints the hover
  // tint over it, so the diagram behind never shows through a button.
  const fullButtonBg = colors.bg
  const wheelZoomBtn = (
    <button
      className={'btn-hover' + (full ? ' seg-tint' : '')}
      aria-pressed={wheelZoom}
      data-mermaid-wheel-zoom=""
      onClick={toggleWheelZoom}
      title={t('mermaid.wheelZoomHint')}
      style={{
        ...btn,
        color: wheelZoom ? colors.accent : colors.textDim,
        borderColor: wheelZoom ? colors.accent : colors.border,
        background: wheelZoom
          ? (full ? colors.bg : colors.accentBg)
          : (full ? fullButtonBg : 'var(--btn-bg, transparent)'),
        backgroundImage: full && wheelZoom
          ? `linear-gradient(${colors.accentBg}, ${colors.accentBg})`
          : undefined,
      }}
    >
      {t('mermaid.wheelZoom')}
    </button>
  )
  const actionBusy = actionState?.state === 'working'
  const actionIsExport = actionState
    ? actionState.action === 'export-png' || actionState.action === 'export-svg' || actionState.action === 'export-html'
    : false
  const actionLabel = !actionState ? t('mermaid.exportCopy')
    : actionState.state === 'working' ? (actionIsExport ? t('mermaid.exporting') : t('mermaid.copying'))
      : actionState.state === 'done' ? (actionIsExport ? t('mermaid.exported') : t('mermaid.copied'))
        : (actionIsExport ? t('mermaid.exportFailed') : t('mermaid.copyFailed'))
  const actionItems = [
    { label: t('mermaid.copySource'), onSelect: () => runDiagramAction('copy-source') },
    { label: t('mermaid.copyToClipboard'), onSelect: () => runDiagramAction('copy-png') },
    { label: t('mermaid.exportPng'), onSelect: () => runDiagramAction('export-png') },
    { label: t('mermaid.exportSvg'), onSelect: () => runDiagramAction('export-svg') },
    { label: t('mermaid.exportHtml'), onSelect: () => runDiagramAction('export-html') },
  ]
  const overflowItems = [
    { label: t('mermaid.reset'), onSelect: resetZoom },
    {
      label: t('mermaid.wheelZoom'),
      title: t('mermaid.wheelZoomHint'),
      value: wheelZoom ? '✓' : undefined,
      accent: wheelZoom,
      onSelect: toggleWheelZoom,
    },
  ]
  const actionTrigger = (
    <MenuButton
      colors={colors}
      variant="single"
      label={actionLabel}
      title={t('mermaid.exportCopy')}
      items={actionItems}
      disabled={actionBusy}
      triggerDataAttr="data-mermaid-export"
      menuZIndex={full ? 800 : 300}
      background={full ? colors.bg : undefined}
    />
  )
  const overflowTrigger = (
    <MenuButton
      colors={colors}
      variant="icon"
      title={t('mermaid.more')}
      items={overflowItems}
      triggerDataAttr="data-mermaid-overflow"
      menuZIndex={full ? 800 : 300}
      background={full ? colors.bg : undefined}
      icon={(
        <span aria-hidden="true" style={{ display: 'inline-flex', alignItems: 'center', gap: 2 }}>
          {[0, 1, 2].map(i => (
            <span key={i} style={{ width: 2.5, height: 2.5, borderRadius: '50%', background: 'currentColor' }} />
          ))}
        </span>
      )}
    />
  )
  // In full screen every control gets its own opaque canvas-coloured fill so
  // the diagram passing behind never makes it unreadable. Only the percentage
  // readout carries its fill on the text itself; the buttons use their own
  // border boxes and the +/- are not joined into one band.
  const zoomControls = (fullscreen = false) => {
    const buttonBg = fullscreen ? fullButtonBg : 'var(--btn-bg, transparent)'
    const buttonClass = 'btn-hover' + (fullscreen ? ' seg-tint' : '')
    return (
      <>
        <button className={buttonClass} onClick={zoomOut} title={t('mermaid.zoomOut')} style={{ ...iconBtn, background: buttonBg }}>{glyph(false)}</button>
        <span
          data-mermaid-zoom-percent=""
          style={fullscreen ? { ...pctText, background: colors.bg } : pctText}
        >
          {Math.round(zoomRatio * 100)}%
        </span>
        <button className={buttonClass} onClick={zoomIn} title={t('mermaid.zoomIn')} style={{ ...iconBtn, background: buttonBg }}>{glyph(true)}</button>
        {compactToolbar ? (
          overflowTrigger
        ) : (
          <>
            <button className={buttonClass} onClick={resetZoom} style={{ ...btn, background: buttonBg }}>{t('mermaid.reset')}</button>
            {wheelZoomBtn}
          </>
        )}
        {actionTrigger}
      </>
    )
  }
  // The button's own border is the frame; the icon is only a solid block in
  // the chosen corner, so there is no second outline inside the button.
  const cornerIcon = (
    <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true" style={{ display: 'block' }}>
      <rect
        x={controlsCorner.includes('left') ? 1.5 : 7.5}
        y={controlsCorner.includes('top') ? 1.5 : 7.5}
        width="5" height="5" fill="currentColor"
      />
    </svg>
  )
  const cornerLabel = (corner: ControlsCorner) => {
    switch (corner) {
      case 'top-left': return t('mermaid.corner.topLeft')
      case 'top-right': return t('mermaid.corner.topRight')
      case 'bottom-left': return t('mermaid.corner.bottomLeft')
      case 'bottom-right': return t('mermaid.corner.bottomRight')
    }
  }
  const positionTrigger = (
    <MenuButton
      colors={colors}
      variant="icon"
      title={t('mermaid.position')}
      items={CONTROLS_CORNERS.map((corner) => ({
        label: cornerLabel(corner),
        value: controlsCorner === corner ? '✓' : undefined,
        accent: controlsCorner === corner,
        onSelect: () => chooseControlsCorner(corner),
      }))}
      triggerDataAttr="data-mermaid-position"
      menuZIndex={800}
      openOnHover={false}
      background={colors.bg}
      icon={cornerIcon}
    />
  )

  return (
    <>
      <div
        data-block=""
        data-niq-sharp=""
        style={{
          margin: '10px 0', padding: 8,
          border: '1px solid ' + colors.border, borderRadius: 0,
          // The page's own surface, not a darker plate: a darker frame made
          // the diagram's fills (which are the page colour) read as brighter
          // than they are. The border still marks the block. Cmd+hover tints
          // THIS block while the reply card suppresses its own tint, so it is
          // clear that the click opens the diagram rather than the message.
          background: contentBg,
          backgroundImage: cmdHover ? `linear-gradient(${hoverTint}, ${hoverTint})` : undefined,
          ...themeVars,
        }}
      >
        <div ref={toolbarRef} style={{ display: 'flex', alignItems: 'center', gap: 6, marginBottom: 6, flexWrap: 'wrap' }}>
          {zoomControls()}
          <MenuButton
            colors={colors}
            variant="split"
            label={t('mermaid.fullscreen')}
            title={t('mermaid.fullscreen')}
            menuTitle={t('fullscreen.menu')}
            items={fullscreenItems}
            style={{ marginLeft: 'auto' }}
            menuDataAttr="data-fullscreen-menu"
            menuZIndex={full ? 800 : 300}
            onPrimary={(e) => setFullMode(fullscreenClickMode(e))}
          />
        </div>
        <div
          className={ZONE_CLASS}
          onClick={openFullscreenFromClick}
          onDragStart={(e) => e.preventDefault()}
          onMouseOver={() => setHoverDiagram(true)}
          onMouseOut={(e) => {
            const related = e.relatedTarget as Node | null
            if (!related || !e.currentTarget.contains(related)) setHoverDiagram(false)
          }}
          style={{
            // The fitted diagram never exceeds the region (70vh cap), so there
            // are no scrollbars to manage; zoom/pan stay inside Pele.
            position: 'relative',
            overflow: 'hidden', borderRadius: 'var(--niq-control-radius)',
            cursor: cmdDown ? 'pointer' : 'grab',
          }}
        >
          <PeleDiagram
            code={code}
            labels={labels}
            wheelZoom={wheelZoom}
            onZoom={onInlineZoom}
            onSvg={onInlineSvg}
            onScale={onScale}
            onReady={onInlineReady}
            onError={handleError}
          />
          {!ready && (
            <div style={{ padding: '2px', fontSize: fontSizes.xs, color: colors.textDimmed }}>{'\u2026'}</div>
          )}
        </div>
      </div>

      {full && fsPlacement && createPortal(
        <div
          role="dialog"
          aria-modal="true"
          className="fade-in"
          data-fullscreen-mode={fullMode}
          data-pane={fsPlacement.pane}
          data-niq-sharp=""
          style={{
            position: fsPlacement.contained ? 'absolute' : 'fixed',
            inset: 0, zIndex: 700, background: colors.bg, overflow: 'hidden',
            ...themeVars,
          }}
        >
          {isMacDesktopApp() && (
            <div
              data-tauri-drag-region="deep"
              style={{ position: 'absolute', top: 0, left: 0, right: 0, height: 48, zIndex: 700 }}
            />
          )}
          <div
            className={ZONE_CLASS}
            onDragStart={(e) => e.preventDefault()}
            style={{
              position: 'absolute', inset: 0, overflow: 'hidden', boxSizing: 'border-box',
              // Fill the whole full-screen layer edge to edge. The fitted
              // diagram uses the full viewport height, and the opaque
              // toolbar at top-right still covers only its own controls.
              padding: 0,
              cursor: 'grab',
            }}
          >
            <PeleDiagram
              key="full"
              code={code}
              labels={labels}
              wheelZoom={wheelZoom}
              fullHeight
              onZoom={onFullZoom}
              onSvg={onFullSvg}
              onScale={onScale}
              onError={handleError}
            />
          </div>
          <div
            data-tauri-drag-region="false"
            data-mermaid-fullscreen-controls={controlsCorner}
            style={{
              position: 'absolute', ...fullControlsStyle, zIndex: 701,
              display: 'flex', alignItems: 'center', gap: 8,
              ...themeVars,
            }}
          >
            {zoomControls(true)}
            {positionTrigger}
          </div>
          <span
            data-tauri-drag-region="false"
            onClick={() => setFullMode(null)}
            className="btn-hover seg-tint"
            title={t('mermaid.exitFullscreen')}
            style={{
              ...btn, position: 'absolute', top: 18, right: 24, zIndex: 702,
              cursor: 'pointer', userSelect: 'none',
              fontSize: fontSizes.sm, color: colors.textDim,
              background: fullButtonBg,
            }}
          >
            {'\u2715'}
          </span>
          <FullscreenCorner onClose={() => setFullMode(null)} position={fsPlacement.contained ? 'absolute' : 'fixed'} />
        </div>,
        fsPlacement.target,
      )}
    </>
  )
}
