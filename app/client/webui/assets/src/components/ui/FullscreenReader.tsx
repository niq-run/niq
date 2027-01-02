// Shared full-screen reading shell for replies and file-preview Markdown.
//
// Owns the opaque reading canvas, optional theme background image, centered
// measure column, top-right text-size/width control and close mark, Escape
// dismissal, and (for replies) the bottom corner slot. Callers supply only the
// reading body via the render-prop, so every full-screen surface stays visually
// and behaviorally in sync.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode, type Ref, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, READING_FONT_SIZE, POPUP_RADIUS, useTheme, withAlphaColor } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from './escapeStack'
import FontSizeChoices, { formatReadingFontSize } from '../theme/FontSizeChoices'
import WidthChoices from '../theme/WidthChoices'
import { isMacDesktopApp } from '../../services/desktop'
import { FullscreenLayerContext } from '../talk/fullscreen'

export interface FullscreenReaderPlacement {
  target: Element
  contained: boolean
  pane?: number
}

export function FullscreenSizeControl({
  scale, onScaleChange, width, onWidthChange, fontSizeHint,
}: {
  scale: number
  onScaleChange?: (n: number) => void
  width?: number
  onWidthChange?: (n: number) => void
  fontSizeHint?: string
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)

  // Outside click closes the choices. Registered a frame late so the click
  // that opens them does not immediately count as one.
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    const id = window.setTimeout(() => document.addEventListener('mousedown', onDown), 0)
    return () => {
      window.clearTimeout(id)
      document.removeEventListener('mousedown', onDown)
    }
  }, [open])

  // Escape closes the choices first: the reader pushed its own handler on
  // mount and this one sits above it while the popover is open, so a second
  // Escape still leaves full screen.
  useEffect(() => {
    if (!open) return
    return pushEscape(() => setOpen(false))
  }, [open])

  // No setter means the host has no reading size to change (a reader opened
  // outside the talk view); the corner stays clean instead of offering a
  // control that cannot do anything.
  if (!onScaleChange) return null
  const hint = fontSizeHint ?? t('view.fontSize.hint')
  const showWidth = width !== undefined && !!onWidthChange

  return (
    <div ref={ref} style={{ position: 'relative', display: 'inline-flex' }}>
      <span
        onClick={() => setOpen(v => !v)}
        title={hint}
        className="btn-hover"
        style={{
          cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm,
          // Same opaque chrome as the close button beside it: the controls sit
          // over the scrolling reply, so plain text would vanish wherever a
          // line of content passes underneath.
          padding: '1px 8px', borderRadius: 'var(--niq-control-radius)', userSelect: 'none', whiteSpace: 'nowrap',
          lineHeight: '20px', display: 'inline-flex', alignItems: 'center',
          background: colors.bg, border: '1px solid ' + colors.border,
        }}
      >
        {t('view.fontSize')}
        <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 6, fontVariantNumeric: 'tabular-nums' }}>{formatReadingFontSize(scale)}</span>
      </span>
      {open && (
        <div
          data-fullscreen-size-popover=""
          style={{
            position: 'absolute', top: '100%', right: 0, marginTop: 6, zIndex: 601,
            background: colors.overlayBg, border: '1px solid ' + colors.border, borderRadius: POPUP_RADIUS,
            boxShadow: 'var(--niq-popup-shadow)', padding: '10px 12px',
            display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 8,
          }}
        >
          <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 6 }}>
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{hint}</span>
            <FontSizeChoices value={scale} onChange={onScaleChange} hint={fontSizeHint} />
          </div>
          {showWidth && (
            <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 6 }}>
              <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{t('view.width.hint')}</span>
              <WidthChoices value={width!} onChange={onWidthChange!} />
            </div>
          )}
        </div>
      )}
    </div>
  )
}

export default function FullscreenReader({
  placement, width, scale, onScaleChange, onWidthChange, fontSizeHint,
  exitTitle, onClose, corner, rootRef, dataFontZoom = false, fullscreenMode, pane, profileKind, children,
}: {
  placement: FullscreenReaderPlacement | null
  width: number
  scale: number
  onScaleChange?: (n: number) => void
  onWidthChange?: (n: number) => void
  fontSizeHint?: string
  exitTitle: string
  onClose: () => void
  // Optional bottom-right slot (replies put the live/quick-send corner here).
  corner?: ReactNode
  rootRef?: RefObject<HTMLDivElement | null>
  dataFontZoom?: boolean
  fullscreenMode?: string
  pane?: number
  profileKind?: 'narrow' | 'wide'
  children: (content: { className: string; style: CSSProperties }) => ReactNode
}) {
  const { colors, background, backgroundKind } = useTheme()
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  useEffect(() => pushEscape(() => closeRef.current()), [])

  // Paint the reader shell (opaque canvas + controls + fade-in) first, then
  // mount the duplicated markdown on the next frame. Parsing/laying out a
  // second markdown tree in the opening commit blocked the first paint.
  const [bodyReady, setBodyReady] = useState(false)
  useEffect(() => {
    let second = 0
    const first = requestAnimationFrame(() => {
      second = requestAnimationFrame(() => setBodyReady(true))
    })
    return () => {
      cancelAnimationFrame(first)
      if (second) cancelAnimationFrame(second)
    }
  }, [])

  const root = useRef<HTMLDivElement>(null)
  const resolvedRef: Ref<HTMLDivElement> = rootRef ?? root
  // Publish the layer host to descendants: a table or diagram opened inside
  // this reader mounts inside the layer (above its content), and knows whether
  // the layer is app-level (window-wide) or contained in a pane.
  const [layerEl, setLayerEl] = useState<HTMLDivElement | null>(null)
  useLayoutEffect(() => { setLayerEl(resolvedRef.current) }, [resolvedRef.current, placement?.target])
  const layerContext = useMemo(
    () => layerEl ? { el: layerEl, windowLevel: !placement?.contained } : null,
    [layerEl, placement?.contained],
  )

  if (!placement) return null
  const contentStyle: CSSProperties = {
    width: '100%', maxWidth: width + '%',
    fontSize: Math.round(READING_FONT_SIZE * scale),
    lineHeight: 1.75,
    // The same body tone as the card: entering full screen must not change how
    // the text reads, only how much room it has.
    color: colors.replyText,
  }

  return createPortal(
    <FullscreenLayerContext.Provider value={layerContext}>
    <div
      ref={resolvedRef}
      role="dialog"
      aria-modal="true"
      className="fade-in"
      data-fullscreen-reader=""
      {...(dataFontZoom ? { 'data-font-zoom': 'fullscreen' } : {})}
      {...(fullscreenMode !== undefined ? { 'data-fullscreen-mode': fullscreenMode } : {})}
      {...(profileKind !== undefined ? { 'data-fullscreen-profile': profileKind } : {})}
      {...(pane !== undefined ? { 'data-pane': pane } : {})}
      data-niq-sharp=""
      style={{
        position: placement.contained ? 'absolute' : 'fixed', inset: 0, zIndex: 600,
        // The page canvas, not a dim scrim: this is a place to read, so the
        // surface matches the app's own background in both themes.
        background: colors.bg,
        overflow: 'hidden',
      }}
    >
      {background.enabled !== false && (
        // The reader covers the whole app, so the conversation behind it is
        // not visible through a translucent canvas. Re-paint the scheme's
        // background image inside the reader and apply the fullscreen-message
        // transparency as a bg-coloured scrim over it; at the default 100%
        // opacity the scrim is opaque and the reader looks unchanged. With no
        // image, the same scrim dims the scheme's texture layer (painted by
        // the active scheme CSS on this reader's ::before), so the
        // fullscreen transparency slider still reveals texture + base colour.
        <div aria-hidden="true" style={{ position: 'absolute', inset: 0, zIndex: 0, pointerEvents: 'none' }}>
          {backgroundKind === 'image' && background.image && (
            <div style={{
              position: 'absolute', inset: 0,
              backgroundImage: `url("${background.image.replace(/"/g, '\\"')}")`,
              backgroundSize: 'cover', backgroundPosition: 'center center', backgroundRepeat: 'no-repeat',
              opacity: Math.min(1, Math.max(0.05, background.imageOpacity)),
            }} />
          )}
          <div style={{ position: 'absolute', inset: 0, background: withAlphaColor(colors.bg, background.fullscreenOpacity) }} />
        </div>
      )}
      {isMacDesktopApp() && (
        <div
          data-tauri-drag-region="deep"
          style={{ position: 'absolute', top: 0, left: 0, right: 0, height: 48, zIndex: 600 }}
        />
      )}
      <div style={{
        position: 'absolute', inset: 0, zIndex: 1, overflowY: 'auto',
        WebkitOverflowScrolling: 'touch', overscrollBehavior: 'contain',
      }}>
        <div style={{ display: 'flex', justifyContent: 'center', padding: '56px 32px 96px' }}>
          {bodyReady && children({ className: 'md-content md-fullscreen', style: contentStyle })}
        </div>
      </div>
      {/* The reader's controls, top right: text size beside the close mark
          (the reading surface owns its own size, so the control belongs to
          the page chrome, not the corner). */}
      <div
        data-tauri-drag-region="false"
        style={{
          position: 'absolute', top: 14, right: 18, zIndex: 601,
          display: 'flex', alignItems: 'center', gap: 10,
        }}
      >
        <FullscreenSizeControl
          scale={scale}
          onScaleChange={onScaleChange}
          width={onWidthChange ? width : undefined}
          onWidthChange={onWidthChange}
          fontSizeHint={fontSizeHint}
        />
        <span
          role="button"
          aria-label={exitTitle}
          title={exitTitle}
          onClick={onClose}
          className="btn-hover"
          style={{
            cursor: 'pointer', userSelect: 'none',
            border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)',
            padding: '1px 8px', lineHeight: '20px',
            fontSize: fontSizes.sm, color: colors.textDim,
            background: colors.bg,
          }}
        >
          {'\u2715'}
        </span>
      </div>
      {corner}
    </div>
    </FullscreenLayerContext.Provider>,
    placement.target,
  )
}
