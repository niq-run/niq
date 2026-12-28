import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, useFontScale, useFullscreenFontScale, useSetFullscreenFontScale, useFullscreenWidth, useSetFullscreenWidth, withAlphaColor, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import { formatCompact, formatDateTime, formatDuration, formatElapsed, formatPercent, formatTime, getContentText, getRoundMeta, oneLine, splitSystemReminder, type TurnUsage, type TurnInput } from './talk-utils'
import TurnUsagePopover, { TurnStartPicker } from './TurnUsagePopover'
import FontSizeChoices from '../theme/FontSizeChoices'
import WidthChoices from '../theme/WidthChoices'
import TextButton from '../ui/TextButton'
import FullscreenCorner, { QuickSendContext } from './FullscreenCorner'
import RetryButton from './RetryButton'
import { useMetaKey } from '../../hooks/useMetaKey'
import { useIsMobile } from '../../hooks/useIsMobile'
import Modal from '../ui/Modal'
import type { UsageAnchor } from './ContextUsagePanel'
import StreamingText from './StreamingText'
import { FullscreenLayerContext, fullscreenClickMode, fullscreenShortcutMode, useFullscreenPlacement, usePaneIndex, type FullscreenMode } from './fullscreen'
import { copyText } from '../../services/clipboard'
import { isMacDesktopApp } from '../../services/desktop'
import type { EventPayload } from '../../types'


interface ResponseBlockProps {
  evt: EventPayload
  quotedText?: string | null
  quotedWorker?: string | null
  // When set, the quoted box is clickable and jumps to the original event.
  quotedEvtId?: string
  // The trigger has not loaded yet but older history may still bring it in:
  // reserve the quote box (same height) with a loading line instead of leaving
  // it out and shifting every row below when it finally arrives.
  quotePending?: boolean
  onQuoteClick?: (evtId: string) => void
  // The trigger's accumulated cost, shown on the round that closed the turn
  // (tool_calls == 0). See computeTurnUsage.
  turnUsage?: TurnUsage
  // Earlier input messages and the current/default timing start for this
  // response; passed to the chip's popover so the reader can move the start.
  turnInputs?: TurnInput[]
  turnInputCount?: number
  turnStartId?: string
  turnDefaultStartAt?: number
  turnDefaultStartId?: string
  turnDefaultStartType?: string
  onPickTurnStart?: (startId: string) => void
  // Loads the next older batch (10) of input messages directly from history
  // for the timing-start picker, independent of the rendered timeline.
  fetchOlderInputs?: (beforeId: string) => Promise<TurnInput[]>
  // The streaming tail is not a real event yet (its synthetic timestamp moves
  // with every delta), so it hides the clock until the response commits.
  showTimestamp?: boolean
  // False while the owning conversation view is cached but hidden: the
  // full-screen reader keeps its state but must not cover the visible view.
  viewShown?: boolean
  // Scrolls the conversation back to the top of this reply (its quoted trigger
  // included). Wired by the talk rows to the scroller's event jump.
  onScrollToTop?: () => void
  // Sends a message from the full-screen reader's quick input (the corner
  // button). Absent outside the talk view, where there is nowhere to send.
  onQuickSend?: (text: string) => Promise<boolean>
  // Shows the retry action on a terminal failed round (meta.retryable): it
  // asks the worker to re-run the same transcript without sending a message.
  // The talk rows only set it for a worker's latest failed response.
  retryable?: boolean
  // Live streaming reply text: fade in each newly arrived chunk instead of
  // re-rendering the whole markdown block abruptly.
  streaming?: boolean
  // Offset of the sticky reply header in px: 0 as a standalone row, or below
  // the process-run chip (27) when this reply sits inside an expanded run.
  stickyTop?: number
}

// TurnChip is the turn's total, drawn on the quoted input (the message that set
// it off) or just above the card when there is no quote. It opens the per-round
// list; the totals alone are what stays visible.
function TurnChip({ turnUsage, colors, t }: {
  turnUsage: TurnUsage
  colors: any
  t: (k: any, vars?: Record<string, string | number>) => string
}) {
  const [anchor, setAnchor] = useState<UsageAnchor | null>(null)
  const ref = useRef<HTMLSpanElement>(null)
  const canOpen = turnUsage.items.length > 0
  const open = () => {
    const r = ref.current?.getBoundingClientRect()
    if (!r || !canOpen) return
    setAnchor({ left: r.left, right: r.right, top: r.top, bottom: r.bottom })
  }
  const pct = turnUsage.input > 0 ? (turnUsage.cached / turnUsage.input) * 100 : 0
  return (
    <>
      <span
        ref={ref}
        // Marks the opener so the popover's outside-click handler does not treat
        // a tap on it as "dismiss".
        data-turn-usage=""
        role={canOpen ? 'button' : undefined}
        className={canOpen ? 'btn-hover' : undefined}
        onClick={canOpen ? (e) => {
          // The quote box navigates on click (jump to the source message); the
          // chip is a control of its own.
          e.stopPropagation()
          if (anchor) setAnchor(null)
          else open()
        } : undefined}
        title={t('turn.tooltip', {
          input: formatCompact(turnUsage.input),
          cached: formatCompact(turnUsage.cached),
          output: formatCompact(turnUsage.output),
          elapsed: formatElapsed(turnUsage.elapsed),
        })}
        style={{
          flexShrink: 0, marginLeft: 'auto', padding: '1px 4px',
          fontSize: fontSizes.xs, color: colors.textDimmed,
          whiteSpace: 'nowrap', fontStyle: 'normal', userSelect: 'none',
          fontVariantNumeric: 'tabular-nums',
          cursor: canOpen ? 'pointer' : undefined, borderRadius: 4,
        }}
      >
        {t('turn.summary', {
          spent: formatCompact(turnUsage.spent),
          pct: formatPercent(pct),
          elapsed: formatElapsed(turnUsage.elapsed),
        })}
      </span>
      {anchor && (
        <TurnUsagePopover turnUsage={turnUsage} anchor={anchor} onClose={() => setAnchor(null)} />
      )}
    </>
  )
}

// FullscreenSizeControl is the reader's text-size control, tucked into the
// bottom-right corner. It mirrors the conversation's view-settings popover —
// the same four steps, the same live percentage — because the reader has its
// own multiplier (the reading surface can be resized without touching the
// conversation behind it). A preset click and Cmd+wheel write the same value,
// so the percentage is the honest readout in both cases.
function FullscreenSizeControl({ colors, t }: { colors: any; t: (k: any) => string }) {
  const scale = useFullscreenFontScale()
  const setScale = useSetFullscreenFontScale()
  const width = useFullscreenWidth()
  const setWidth = useSetFullscreenWidth()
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
  if (!setScale) return null

  return (
    <div ref={ref} style={{ position: 'relative', display: 'inline-flex' }}>
      <span
        onClick={() => setOpen(v => !v)}
        title={t('view.fontSize.hint')}
        className="btn-hover"
        style={{
          cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm,
          // Same opaque chrome as the close button beside it: the controls sit
          // over the scrolling reply, so plain text would vanish wherever a
          // line of content passes underneath.
          padding: '1px 8px', borderRadius: 0, userSelect: 'none', whiteSpace: 'nowrap',
          lineHeight: '20px', display: 'inline-flex', alignItems: 'center',
          background: colors.bg, border: '1px solid ' + colors.border,
        }}
      >
        {t('view.fontSize')}
        <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 6, fontVariantNumeric: 'tabular-nums' }}>{Math.round(scale * 100)}%</span>
      </span>
      {open && (
        <div style={{
          position: 'absolute', top: '100%', right: 0, marginTop: 6, zIndex: 601,
          background: colors.overlayBg, border: '1px solid ' + colors.border, borderRadius: POPUP_RADIUS,
          boxShadow: 'var(--niq-popup-shadow)', padding: '10px 12px',
          display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 8,
        }}>
          <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 6 }}>
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{t('view.fontSize.hint')}</span>
            <FontSizeChoices value={scale} onChange={setScale} />
          </div>
          {setWidth && (
            <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 6 }}>
              <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{t('view.width.hint')}</span>
              <WidthChoices value={width} onChange={setWidth} />
            </div>
          )}
        </div>
      )}
    </div>
  )
}

// FullscreenResponse is the reading view: the response alone, on an opaque
// canvas, in one centered column. App-level covers the viewport; pane-level
// covers just the split/conversation pane that owns the reply. In both, the
// sidebar, conversation, and card chrome are gone, so a long answer is read
// without the reply bubble squeezing its line length.
//
// Dismissal is Escape or the corner button; the backdrop deliberately does not
// close it, because a click that ends a text selection would otherwise throw
// the reader out mid-sentence.
function FullscreenResponse({ text, dark, colors, t, mode, onClose, onQuickSend, streaming = false, streamKey }: {
  text: string
  dark: boolean
  colors: any
  t: (k: any) => string
  mode: FullscreenMode
  onClose: () => void
  // The quick message box in the corner; omitted when the reader has no way
  // to send (it is opened outside a conversation).
  onQuickSend?: (text: string) => Promise<boolean>
  streaming?: boolean
  streamKey?: string
}) {
  // The reader's own size and measure, not the conversation's: the two are
  // independent, so Cmd+wheel or the corner control in one leaves the other
  // where it was.
  const { background } = useTheme()
  const fontScale = useFullscreenFontScale()
  const width = useFullscreenWidth()
  const placement = useFullscreenPlacement(mode)
  const pane = usePaneIndex()
  // The layer host is published to descendants (a diagram opened inside the
  // reader) so its own full screen mounts on top of this layer instead of
  // disappearing behind it.
  const layerRef = useRef<HTMLDivElement>(null)
  const [layerEl, setLayerEl] = useState<HTMLDivElement | null>(null)
  useLayoutEffect(() => { setLayerEl(layerRef.current) }, [])

  // Push the Escape handler ONCE on mount (through a ref), so a later re-render
  // (onClose is an inline arrow) cannot re-order it above a diagram's own full
  // screen opened on top of this one.
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  useEffect(() => pushEscape(() => closeRef.current()), [])
  // Paint the reader shell (opaque canvas + controls + fade-in) first, then
  // mount the duplicated markdown on the next frame. For a long reply parsing
  // and laying out a second markdown tree in the opening commit blocked the
  // first paint, which made the fade start only after a visible pause.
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

  if (!placement) return null
  return createPortal(
    <FullscreenLayerContext.Provider value={layerEl}>
      <div
        ref={layerRef}
        role="dialog"
        aria-modal="true"
        className="fade-in"
        data-font-zoom="fullscreen"
        data-fullscreen-mode={mode}
        data-pane={placement.pane}
        data-niq-sharp=""
        style={{
          position: placement.contained ? 'absolute' : 'fixed', inset: 0, zIndex: 600,
          // The page canvas, not a dim scrim: this is a place to read, so the
          // surface matches the app's own background in both themes.
          background: colors.bg,
          overflow: 'hidden',
        }}
      >
        {background.enabled !== false && background.image && (
          // The reader covers the whole app, so the conversation behind it is
          // not visible through a translucent canvas. Re-paint the scheme's
          // background image inside the reader and apply the fullscreen-
          // message transparency as a bg-coloured scrim over it; at the default
          // 100% opacity the scrim is opaque and the reader looks unchanged.
          <div aria-hidden="true" style={{ position: 'absolute', inset: 0, zIndex: 0, pointerEvents: 'none' }}>
            <div style={{
              position: 'absolute', inset: 0,
              backgroundImage: `url("${background.image.replace(/"/g, '\\"')}")`,
              backgroundSize: 'cover', backgroundPosition: 'center center', backgroundRepeat: 'no-repeat',
              opacity: Math.min(1, Math.max(0.05, background.imageOpacity)),
            }} />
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
            {/* Line length is what the bubble never gets right in fullscreen:
                cap the measure and let the text breathe at reading size. */}
            {bodyReady && (
            <QuickSendContext.Provider value={onQuickSend}>
              <StreamingText
                text={text}
                streaming={streaming}
                staticInitial
                dark={dark}
                colors={colors}
                className="md-content md-fullscreen"
                style={{
                  width: '100%', maxWidth: width + '%',
                  fontSize: Math.round(fontSizes.md * fontScale),
                  lineHeight: 1.75,
                  // The same body tone as the card: entering full screen must not
                  // change how the text reads, only how much room it has.
                  color: colors.replyText,
                }}
                streamKey={streamKey}
              />
            </QuickSendContext.Provider>
            )}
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
          <FullscreenSizeControl colors={colors} t={t} />
          <span
            onClick={onClose}
            className="btn-hover"
            title={t('response.fullscreen.exit')}
            style={{
              cursor: 'pointer', userSelect: 'none',
              border: '1px solid ' + colors.border, borderRadius: 0,
              padding: '1px 8px', lineHeight: '20px',
              fontSize: fontSizes.sm, color: colors.textDim,
              background: colors.bg,
            }}
          >
            {'\u2715'}
          </span>
        </div>
        <FullscreenCorner onSend={onQuickSend} onClose={onClose} position={placement.contained ? 'absolute' : 'fixed'} />
      </div>
    </FullscreenLayerContext.Provider>,
    placement.target,
  )
}

// ResponseCard is the response body: the rendered markdown plus a small copy
// affordance at its bottom-left. Right-clicking (or long-pressing) the card
// opens a menu with the same copy action, so the whole response can be taken
// without hand-selecting the rendered text.
function ResponseCard({ text, timestamp, dark, colors, t, durationMs, ttftMs, viewShown = true, onScrollToTop, onQuickSend, retryWorkerId, failure = false, streaming = false, streamKey, stickyTop = 0 }: {
  text: string
  // A terminal failure block (stop_reason=error) omits the reading actions
  // (copy / back to top / full screen): it is an error notice, not a reply.
  failure?: boolean
  // When the response landed; shown in the footer, at the end of the copy row.
  // Undefined while streaming, when there is no final time yet.
  timestamp?: number
  // Set on a retryable failed round: the retry action sits INSIDE this block,
  // below the error text, like the approval block's inline actions.
  retryWorkerId?: string
  // This round's wall clock / time-to-first-token, from reason.response meta.
  // Zero/undefined while streaming or on older events (no meta).
  durationMs?: number
  ttftMs?: number
  dark: boolean
  colors: any
  t: (k: any, vars?: Record<string, string | number>) => string
  // See ResponseBlockProps.viewShown.
  viewShown?: boolean
  // See ResponseBlockProps.onScrollToTop.
  onScrollToTop?: () => void
  // See ResponseBlockProps.onQuickSend.
  onQuickSend?: (text: string) => Promise<boolean>
  // Live streaming reply text.
  streaming?: boolean
  // Shared handoff key between the live tail and committed response body.
  streamKey?: string
  // Offset of the sticky reply header (see ResponseBlockProps.stickyTop).
  stickyTop?: number
}) {
  const { contentInputBg } = useTheme()
  const isMobile = useIsMobile()
  const [copied, setCopied] = useState(false)
  // What the right-click menu will copy: the link under the pointer, the
  // current selection, or (neither) the whole reply. Captured when the menu
  // opens -- a click inside the menu can clear the selection. The anchor is
  // kept so the menu can mark it as hit (see below).
  const [menu, setMenu] = useState<{ x: number; y: number; link?: string; selection?: string; anchor?: HTMLElement } | null>(null)
  // While the menu is open on a link, that link is tinted: the pointer sits
  // over the menu, so without a mark there is nothing on the page saying which
  // link the "copy link" row belongs to. The style is restored when the menu
  // closes (or the card unmounts).
  useLayoutEffect(() => {
    const el = menu?.anchor
    if (!el) return
    const prev = { background: el.style.background, borderRadius: el.style.borderRadius, boxShadow: el.style.boxShadow }
    el.style.background = colors.accentBg
    el.style.borderRadius = '3px'
    el.style.boxShadow = '0 0 0 2px ' + colors.accentBg
    return () => {
      el.style.background = prev.background
      el.style.borderRadius = prev.borderRadius
      el.style.boxShadow = prev.boxShadow
    }
  }, [menu?.anchor, colors.accentBg])
  // Fullscreen is card state, not view state: the reader belongs to this one
  // reply, and closing it returns to the same scroll position behind it. The
  // mode is chosen when opening: app-level by default, pane-level from the
  // explicit header option or Cmd/Ctrl+Shift+click.
  const [full, setFull] = useState<FullscreenMode | null>(null)
  const timer = useRef<number | undefined>(undefined)
  const fontScale = useFontScale()
  // Cmd+hover paints the answer card as a click target and Cmd+click opens it in
  // the reading view (the same fullscreen the footer link opens).
  const cmdDown = useMetaKey()
  const [hovering, setHovering] = useState(false)
  // A mermaid diagram owns the Cmd+hover affordance while the pointer is over
  // it (its block tints itself); the surrounding reply card must not also tint.
  const [hoverMermaid, setHoverMermaid] = useState(false)

  useEffect(() => () => window.clearTimeout(timer.current), [])

  const copy = async (what: string) => {
    try { await copyText(what) } catch { /* clipboard unavailable; still show feedback */ }
    setCopied(true)
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => setCopied(false), 1500)
  }

  // While Cmd is held the card is a click target: a translucent tint over the
  // surface is the hover affordance. The tint is a background-image gradient, so
  // the text layered above it is untouched.
  const tint = cmdDown && hovering && !hoverMermaid
    ? (dark ? 'rgba(255,255,255,0.05)' : 'rgba(0,0,0,0.04)')
    : undefined

  return (
    <div
      data-response-card=""
      onContextMenu={(e) => {
        e.preventDefault()
        // What was actually pointed at wins over the whole reply: the link
        // under the cursor, else the text the reader selected.
        const anchor = (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null
        const selection = window.getSelection()?.toString().trim() || undefined
        setMenu({ x: e.clientX, y: e.clientY, link: anchor?.href || undefined, selection, anchor: anchor ?? undefined })
      }}
      onMouseEnter={() => setHovering(true)}
      onMouseLeave={() => { setHovering(false); setHoverMermaid(false) }}
      onMouseOver={(e) => {
        const over = !!(e.target as Element | null)?.closest?.('.niq-mermaid')
        setHoverMermaid((prev) => (prev === over ? prev : over))
      }}
      onClick={(e) => {
        // Cmd/Ctrl+click opens the reading view; adding Shift scopes it to
        // this split pane. The back-to-top gesture lives on the whole row, not
        // here: it also covers the quoted trigger and the badge (see rows).
        const mode = e.button === 0 ? fullscreenShortcutMode(e) : null
        if (mode) { e.preventDefault(); setFull(mode) }
      }}
      style={{
        // Same message surface as the input bubbles and the composer,
        // following the active scheme's content transparency.
        background: contentInputBg,
        backgroundImage: tint ? `linear-gradient(${tint}, ${tint})` : undefined,
        cursor: cmdDown ? 'pointer' : 'auto',
        border: '1px solid ' + colors.border,
        padding: '12px 16px',
        fontSize: Math.round(fontSizes.md * fontScale),
        lineHeight: 1.6,
        // Body text one step below full brightness (see InputRow): the reply is
        // the largest block of text, and full contrast glared on the bubble tone.
        color: colors.replyText,
      }}
    >
      {!failure && onScrollToTop && (
        <div
          data-response-sticky=""
          style={{
            position: 'sticky', top: stickyTop, zIndex: 2,
            display: 'flex', alignItems: 'center', gap: 4,
            margin: '-12px -16px 10px', padding: '4px 10px 4px 16px',
            background: contentInputBg,
            borderBottom: '1px solid ' + colors.borderLight,
          }}
        >
          {/* The title area is the click target: while any of the reply is in
              view this sticky strip stays at the top and clicking it jumps back
              to the reply's start. The action buttons sit beside it so their
              clicks never also trigger the jump. */}
          <div
            role="button"
            tabIndex={0}
            title={t('response.top.tooltip')}
            onClick={onScrollToTop}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                e.stopPropagation()
                onScrollToTop()
              }
            }}
            className="btn-hover"
            style={{
              flex: 1, minWidth: 0,
              display: 'flex', alignItems: 'center', gap: 8,
              marginLeft: -6, padding: '2px 6px', borderRadius: 4,
              cursor: 'pointer', userSelect: 'none', overflow: 'hidden', whiteSpace: 'nowrap',
              fontSize: fontSizes.base, lineHeight: 1.5, color: colors.textDim,
            }}
          >
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, flexShrink: 0 }}>
              <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.accent, flexShrink: 0, opacity: 0.55 }} />
              <span style={{ color: colors.textDim, fontSize: fontSizes.base }}>{t('response.label')}</span>
            </span>
            <span style={{ color: colors.textDimmed, opacity: 0.6, flexShrink: 0 }}>|</span>
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, flexShrink: 0 }}>{t('thinking.chars', { n: text.length })}</span>
            {durationMs ? (
              <>
                <span style={{ color: colors.textDimmed, opacity: 0.6, flexShrink: 0 }}>|</span>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, whiteSpace: 'nowrap', flexShrink: 0 }}>
                  {t('response.duration', { duration: formatDuration(durationMs) })}
                </span>
              </>
            ) : null}
            <span style={{ marginLeft: 'auto', display: 'inline-flex', alignItems: 'center', gap: 4, paddingLeft: 8, fontSize: fontSizes.xs, color: colors.textDimmed, whiteSpace: 'nowrap', flexShrink: 0 }}>
              <span>{t('response.top')}</span>
              <span aria-hidden="true">{'\u2191'}</span>
            </span>
          </div>
          <span data-response-actions="" style={{ display: 'inline-flex', alignItems: 'center', gap: 2, flexShrink: 0 }}>
            <TextButton
              size="xs"
              tone="dim"
              onClick={(e) => { e.stopPropagation(); void copy(text) }}
              title={t('response.copy.tooltip')}
            >
              {copied ? t('response.copied') : t('response.copy')}
            </TextButton>
            {/* Both reading modes are always laid out: revealing the pane
                option only on hover shifted the full-screen button out from
                under the pointer right as the user was about to click it. */}
            <span data-response-fullscreen-trigger="" style={{ display: 'inline-flex', alignItems: 'center', gap: 2 }}>
              <span
                aria-hidden="true"
                style={{ width: 1, height: 12, flexShrink: 0, margin: '0 2px', background: colors.border }}
              />
              <TextButton
                size="xs"
                tone="dim"
                onClick={(e) => {
                  e.stopPropagation()
                  setFull(fullscreenClickMode(e))
                }}
                title={t('response.fullscreen.tooltip')}
              >
                {t('response.fullscreen')}
              </TextButton>
              {!isMobile && (
                <TextButton
                  size="xs"
                  tone="dim"
                  onClick={(e) => {
                    e.stopPropagation()
                    setFull('pane')
                  }}
                  title={t('fullscreen.pane')}
                >
                  {t('fullscreen.pane')}
                </TextButton>
              )}
            </span>
          </span>
        </div>
      )}
      <QuickSendContext.Provider value={onQuickSend}>
        <StreamingText
          text={text}
          streaming={streaming}
          dark={dark}
          colors={colors}
          className="md-content"
          streamKey={streamKey ? streamKey + ':card' : undefined}
        />
      </QuickSendContext.Provider>
      {retryWorkerId && (
        <div style={{ display: 'flex', gap: 8, marginTop: 10 }}>
          <RetryButton workerId={retryWorkerId} />
        </div>
      )}
      {/* Footer: only the streaming / completion metadata remains; the reply's
          reading actions live in the sticky header above. Marked so the card's
          shift-click gesture leaves these controls alone. */}
      <div data-response-footer="" style={{ display: 'flex', alignItems: 'baseline', justifyContent: 'flex-end', gap: 8, marginTop: 8 }}>
        {streaming ? (
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, whiteSpace: 'nowrap', fontStyle: 'italic' }}>
            {'\u25cf streaming'}
          </span>
        ) : timestamp !== undefined || durationMs ? (
          <span style={{ display: 'inline-flex', alignItems: 'baseline', gap: 8 }}>
            {durationMs ? (
              <span
                title={t('response.duration.tooltip', {
                  duration: formatDuration(durationMs),
                  ttft: ttftMs && ttftMs > 0 ? formatDuration(ttftMs) : '—',
                })}
                style={{ fontSize: fontSizes.xs, color: colors.textDimmed, whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums' }}
              >
                {t('response.duration', { duration: formatDuration(durationMs) })}
              </span>
            ) : null}
            {timestamp !== undefined && (
              <span
                title={formatDateTime(timestamp)}
                style={{ fontSize: fontSizes.xs, color: colors.textDimmed, whiteSpace: 'nowrap' }}
              >
                {formatTime(timestamp)}
              </span>
            )}
          </span>
        ) : null}
      </div>
      {menu && (
        <CopyMenu
          x={menu.x} y={menu.y} copied={copied}
          copyLabel={menu.link
            ? t('response.copyLink')
            : menu.selection
              ? t('response.copySelection')
              : t('response.copy')}
          onCopy={() => copy(menu.link ?? menu.selection ?? text)}
          onFullscreen={(mode) => setFull(mode)}
          onScrollToTop={onScrollToTop}
          onClose={() => setMenu(null)} t={t} colors={colors}
        />
      )}
      {full && viewShown && (
        <FullscreenResponse
          text={text} dark={dark} colors={colors} t={t} mode={full}
          onClose={() => setFull(null)}
          onQuickSend={onQuickSend}
          streaming={streaming}
          streamKey={streamKey ? streamKey + ':full' : undefined}
        />
      )}
    </div>
  )
}

// CopyMenu is the right-click menu on a response card: read full screen (app
// or split-pane), or copy. Rendered through a portal so it escapes the message's
// stacking context; closes on outside click / Escape, mirroring WorkerBadgeMenu.
function CopyMenu({ x, y, copied, copyLabel, onCopy, onFullscreen, onScrollToTop, onClose, t, colors }: {
  x: number
  y: number
  copied: boolean
  // What the copy row says: the whole reply, the selection, or the link.
  copyLabel: string
  onCopy: () => void
  onFullscreen: (mode: FullscreenMode) => void
  onScrollToTop?: () => void
  onClose: () => void
  t: (k: any) => string
  colors: any
}) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [onClose])

  const isMobile = useIsMobile()
  const w = typeof window !== 'undefined' ? window.innerWidth : x
  const h = typeof window !== 'undefined' ? window.innerHeight : y
  const rowStyle: CSSProperties = {
    padding: isMobile ? '14px 16px' : '5px 12px', cursor: 'pointer',
    fontSize: isMobile ? fontSizes.base : fontSizes.sm,
    color: colors.text, whiteSpace: 'nowrap', userSelect: 'none',
    display: 'flex', alignItems: 'center', gap: 8,
    ...(isMobile ? { borderTop: '1px solid ' + colors.border } : {}),
  }
  if (isMobile) {
    const items: Array<{ key: string; label: string; run: () => void }> = []
    if (onScrollToTop) items.push({ key: 'top', label: t('response.top'), run: onScrollToTop })
    items.push({ key: 'full', label: t('fullscreen.app'), run: () => onFullscreen('app') })
    items.push({ key: 'copy', label: copied ? t('response.copied') : copyLabel, run: onCopy })
    return (
      <Modal onClose={onClose} padded={false} width={420} zIndex={300}>
        <div style={{ display: 'flex', flexDirection: 'column', paddingTop: 4, paddingBottom: 4 }}>
          {items.map((it, i) => (
            <div
              key={it.key}
              className="btn-hover"
              onClick={() => { it.run(); onClose() }}
              style={i === 0 ? { ...rowStyle, borderTop: 'none' } : rowStyle}
            >
              {it.label}
            </div>
          ))}
        </div>
      </Modal>
    )
  }
  return createPortal(
    <div
      ref={ref}
      style={{
        position: 'fixed', left: Math.min(x, w - 160), top: Math.min(y, h - 130),
        zIndex: 300, background: colors.overlayBg, border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
        padding: 0, overflow: 'hidden',
      }}
    >
      {onScrollToTop && (
        <div
          className="btn-hover"
          onClick={() => { onScrollToTop(); onClose() }}
          style={rowStyle}
        >
          {t('response.top')}
        </div>
      )}
      <div
        className="btn-hover"
        onClick={() => { onFullscreen('app'); onClose() }}
        style={rowStyle}
      >
        {t('fullscreen.app')}
      </div>
      <div
        className="btn-hover"
        onClick={() => { onFullscreen('pane'); onClose() }}
        style={rowStyle}
      >
        {t('fullscreen.pane')}
      </div>
      <div
        className="btn-hover"
        onClick={() => { onCopy(); onClose() }}
        style={rowStyle}
      >
        {copied ? t('response.copied') : copyLabel}
      </div>
    </div>,
    document.body,
  )
}

export default function ResponseBlock({ evt, quotedText, quotedWorker, quotedEvtId, quotePending = false, onQuoteClick, turnUsage, turnInputs, turnInputCount, turnStartId, turnDefaultStartAt, turnDefaultStartId, turnDefaultStartType, onPickTurnStart, fetchOlderInputs, showTimestamp = true, viewShown = true, onScrollToTop, onQuickSend, retryable = false, streaming = false, stickyTop = 0 }: ResponseBlockProps) {
  const { dark, colors, contentInputBg } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const text = getContentText(evt)
  const failed = evt.payload?.stop_reason === 'error'
  const streamKey = evt.trace_id ? `${evt.trace_id}:${evt.type}` : undefined
  const round = getRoundMeta(evt)
  const lineColor = dark ? 'rgba(128,128,128,0.3)' : 'rgba(128,128,128,0.25)'

  // Older inputs are paged directly from history ten at a time by the picker;
  // they never enter the rendered timeline or its pagination state.
  const [olderInputs, setOlderInputs] = useState<TurnInput[]>([])
  const [olderLoading, setOlderLoading] = useState(false)
  const olderLoadingRef = useRef(false)
  const [olderDone, setOlderDone] = useState(false)
  const [olderError, setOlderError] = useState(false)
  const canPickStart = !!turnUsage && !!onPickTurnStart && ((turnInputCount ?? 0) > 0 || !!fetchOlderInputs)
  const initialEarlier = turnInputs && (turnInputCount ?? 0) > 0 ? turnInputs.slice(0, turnInputCount).reverse() : []

  // A picked timing start replaces the quoted message: when the reader picks
  // another message via 切换消息, the quote box above shows that message (its
  // sender and body) instead of the trace's default trigger. Choosing 自动
  // clears turnStartId and falls back to the default trigger resolved above.
  const pickedStart = turnStartId
    ? (olderInputs.find(inp => inp.id === turnStartId) ?? turnInputs?.find(inp => inp.id === turnStartId))
    : undefined
  const pickedText = pickedStart
    ? (pickedStart.fullText || (pickedStart.hasAttachments ? t('turn.start.attachmentOnly') : pickedStart.text))
    : ''
  const shownQuotedText = pickedStart && pickedText ? pickedText : quotedText
  const shownQuotedWorker = pickedStart && pickedText ? (pickedStart.workerId || '') : quotedWorker
  const shownQuotedEvtId = pickedStart && pickedText ? pickedStart.id : quotedEvtId

  const quoted = shownQuotedText ? splitSystemReminder(shownQuotedText) : null
  const quoteLine = shownQuotedText
    ? (quoted && quoted.content ? oneLine(quoted.content, 200) : oneLine(shownQuotedText, 200))
    : t('response.quote.loading')
  const quoteFull = shownQuotedText ? (quoted && quoted.content ? quoted.content : shownQuotedText) : ''
  const loadOlder = () => {
    if (!fetchOlderInputs || olderLoadingRef.current || olderDone) return
    const anchor = olderInputs.length > 0
      ? olderInputs[olderInputs.length - 1].id
      : (turnInputs && turnInputCount && turnInputCount > 0 ? turnInputs[0].id : (turnDefaultStartId || evt.id))
    olderLoadingRef.current = true
    setOlderLoading(true)
    setOlderError(false)
    void (async () => {
      try {
        const batch = await fetchOlderInputs(anchor)
        const seen = new Set<string>()
        for (const inp of initialEarlier) seen.add(inp.id)
        for (const inp of olderInputs) seen.add(inp.id)
        const add = batch.filter(inp => !seen.has(inp.id))
        if (add.length > 0) setOlderInputs((prev) => [...prev, ...add])
        if (batch.length < 10 || add.length === 0) setOlderDone(true)
      } catch {
        setOlderError(true)
      } finally {
        olderLoadingRef.current = false
        setOlderLoading(false)
      }
    })()
  }

  // Hover tip for the quoted message: show the full text (the row itself is a
  // single truncated line). Same surface language as the model/provider tip
  // under a response.
  const [tipAt, setTipAt] = useState<{ left: number; top: number; width: number } | null>(null)
  const [tipVisible, setTipVisible] = useState(false)
  const tipTimer = useRef(0)
  useEffect(() => () => window.clearTimeout(tipTimer.current), [])
  useEffect(() => {
    if (!tipAt) return
    const close = () => { setTipVisible(false); setTipAt(null) }
    window.addEventListener('wheel', close, { passive: true })
    window.addEventListener('scroll', close, true)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('wheel', close)
      window.removeEventListener('scroll', close, true)
      window.removeEventListener('resize', close)
    }
  }, [tipAt])
  const showQuoteTip = (e: React.MouseEvent<HTMLElement>) => {
    if (!shownQuotedText) return
    window.clearTimeout(tipTimer.current)
    const r = e.currentTarget.getBoundingClientRect()
    const vw = window.innerWidth || 520
    const width = Math.min(520, Math.max(220, vw - 16))
    const left = Math.max(8, Math.min(r.left, vw - width - 8))
    setTipAt({ left, top: r.bottom + 4, width })
    requestAnimationFrame(() => setTipVisible(true))
  }
  const hideQuoteTip = () => {
    setTipVisible(false)
    tipTimer.current = window.setTimeout(() => setTipAt(null), 160)
  }

  if (!shownQuotedText && !quotePending) {
    return (
      <div style={{ marginBottom: 6 }}>
        {/* No quote (a timer- or peer-triggered turn): the totals still belong
            to this reply, so they ride just above the card instead. */}
        {turnUsage && (
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 4 }}>
            <TurnChip turnUsage={turnUsage} colors={colors} t={t} />
          </div>
        )}
        <ResponseCard text={text} timestamp={showTimestamp ? evt.timestamp : undefined} durationMs={showTimestamp ? round?.durationMs : undefined} ttftMs={round?.ttftMs} dark={dark} colors={colors} t={t} viewShown={viewShown} onScrollToTop={onScrollToTop} onQuickSend={onQuickSend} retryWorkerId={retryable ? evt.worker_id : undefined} failure={failed} streaming={streaming} streamKey={streamKey} stickyTop={stickyTop} />
      </div>
    )
  }

  return (
    <div style={{ marginBottom: 6 }}>
      {/* Quote box — shows only the user content (strips the system-reminder).
          Clicking the quote or "回到消息" jumps to the source message; the
          "切换消息" text button opens the native timing-start dropdown. */}
      <div
        data-response-quote=""
        data-quote-evt-id={shownQuotedEvtId || undefined}
        onClick={shownQuotedEvtId && onQuoteClick ? () => onQuoteClick(shownQuotedEvtId!) : undefined}
        title={shownQuotedEvtId && onQuoteClick ? t('response.jump.tooltip') : undefined}
        style={{
          // The quoted input is a message too: one surface throughout, and
          // read as normal text (upright, not an italic quotation).
          background: contentInputBg,
          border: '1px solid ' + colors.border,
          padding: isMobile ? '8px 10px' : '8px 14px',
          fontSize: fontSizes.sm,
          lineHeight: 1.5,
          color: colors.textDim,
          cursor: shownQuotedEvtId && onQuoteClick ? 'pointer' : undefined,
          whiteSpace: isMobile ? 'normal' : 'nowrap',
          overflow: 'hidden',
        }}
      >
        <div style={{ display: 'flex', flexWrap: isMobile ? 'wrap' : 'nowrap', columnGap: 6, rowGap: 4, alignItems: 'center', minWidth: 0 }}>
          <span style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0, flex: isMobile ? '1 1 100%' : '1 1 auto' }}>
            <span
              onMouseEnter={showQuoteTip}
              onMouseLeave={hideQuoteTip}
              style={{ display: 'inline-flex', alignItems: 'baseline', gap: 6, minWidth: 0, flex: '0 1 auto' }}
            >
              {shownQuotedWorker && (
                <span style={{ color: colors.accent, fontWeight: 'bold', flexShrink: 0 }}>
                  @{shownQuotedWorker}
                </span>
              )}
              {/* The ellipsis must live on the text span itself: text-overflow does
                  not reach into a flex child, so putting it on the box
                  only clipped the quote mid-glyph with no "…". */}
              <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flexShrink: 1 }}>
                {quoteLine}
              </span>
            </span>
            {canPickStart && onPickTurnStart && (
              <span
                onClick={(e) => e.stopPropagation()}
                style={{ display: 'inline-flex', alignItems: 'center', gap: 2, flexShrink: 0, fontStyle: 'normal' }}
              >
                <TurnStartPicker
                  turnInputs={turnInputs}
                  turnInputCount={turnInputCount}
                  olderInputs={olderInputs}
                  loadingOlder={olderLoading}
                  olderDone={olderDone}
                  olderError={olderError}
                  onLoadOlder={fetchOlderInputs ? loadOlder : undefined}
                  turnStartId={turnStartId}
                  defaultStartAt={turnDefaultStartAt}
                  defaultStartId={turnDefaultStartId}
                  defaultStartType={turnDefaultStartType}
                  onPickStart={onPickTurnStart}
                />
                {shownQuotedEvtId && onQuoteClick && (
                  <TextButton
                    size="xs"
                    tone="dim"
                    title={t('response.jump.tooltip')}
                    style={{ padding: '1px 6px' }}
                    onClick={(e) => { e.stopPropagation(); onQuoteClick(shownQuotedEvtId) }}
                  >
                    {t('turn.start.menuJump')}
                  </TextButton>
                )}
              </span>
            )}
          </span>
          {/* What this message ended up costing, per round accounting. */}
          {turnUsage && <TurnChip turnUsage={turnUsage} colors={colors} t={t} />}
        </div>
      </div>

      {/* Vertical connector line */}
      <div
        style={{
          marginLeft: 12,
          width: 2,
          height: 14,
          background: lineColor,
          borderRadius: 4,
        }}
      />

      {/* Response card */}
      <ResponseCard text={text} timestamp={showTimestamp ? evt.timestamp : undefined} durationMs={showTimestamp ? round?.durationMs : undefined} ttftMs={round?.ttftMs} dark={dark} colors={colors} t={t} viewShown={viewShown} onScrollToTop={onScrollToTop} onQuickSend={onQuickSend} retryWorkerId={retryable ? evt.worker_id : undefined} failure={failed} streaming={streaming} streamKey={streamKey} stickyTop={stickyTop} />

      {tipAt && shownQuotedText && createPortal(
        <div
          onMouseEnter={() => window.clearTimeout(tipTimer.current)}
          onMouseLeave={hideQuoteTip}
          style={{
            position: 'fixed', left: tipAt.left, top: tipAt.top, zIndex: 500,
            width: tipAt.width, maxHeight: '60vh', overflowY: 'auto', boxSizing: 'border-box',
            background: colors.overlayBg, border: '1px solid ' + colors.border,
            borderRadius: 4, boxShadow: 'var(--niq-popup-shadow)',
            padding: '10px 12px', pointerEvents: tipVisible ? 'auto' : 'none',
            opacity: tipVisible ? 1 : 0, transition: 'opacity 0.15s ease',
            fontSize: fontSizes.sm, lineHeight: 1.55, color: colors.text,
            whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', wordBreak: 'break-word',
            fontStyle: 'normal', textAlign: 'left',
          }}
        >
          {shownQuotedWorker && (
            <div style={{ color: colors.accent, fontWeight: 'bold', marginBottom: 4 }}>@{shownQuotedWorker}</div>
          )}
          {quoteFull}
        </div>,
        document.body,
      )}
    </div>
  )
}
