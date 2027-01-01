import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { ReactNode } from 'react'
import {useTheme, fontSizes, type Palette, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import FontSizeChoices, { formatReadingFontSize } from './FontSizeChoices'
import WidthChoices from './WidthChoices'
import TextButton from '../ui/TextButton'
import StreamSweepDialog from '../talk/StreamSweepDialog'
import { TALK_WIDTHS, TALK_WIDTH_STANDARD, talkWidthLabel } from '../../views/talk/column'
import { useIsMobile } from '../../hooks/useIsMobile'
import Modal from '../ui/Modal'
import type { ViewSettings, ViewSettingKey } from '../../types'

// A labeled switch row (the pill toggle), shared by the view settings popover.
function ToggleRow({ label, on, onToggle, colors, size = fontSizes.sm, action }: {
  label: string
  on: boolean
  onToggle: () => void
  colors: Palette
  size?: number
  action?: ReactNode
}) {
  // On uses the theme accent as a filled track with the on-accent knob; off
  // uses the neutral border as a dark/light track with a text-dim knob. Tying
  // the two states to different palette roles keeps them clearly distinct even
  // in monochrome themes like Classic (white on / grey off in dark mode, black
  // on / grey off in light mode).
  const track = on ? colors.accent : colors.border
  const knob = on ? colors.onAccent : colors.textDim
  return (
    <div
      onClick={onToggle}
      style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 16, cursor: 'pointer', userSelect: 'none', padding: '4px 0' }}
    >
      <span style={{ color: colors.textMuted, fontSize: size }}>{label}</span>
      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, flexShrink: 0 }}>
        {action}
        {/* The switch itself owns the toggle: clicking the track must not rely
            on the click bubbling to the row (a wrapper stopPropagation once made
            the switch ignore clicks again). stopPropagation here keeps the
            row's own onClick from flipping it a second time. */}
        <button
          type="button"
          role="switch"
          aria-checked={on}
          aria-label={label}
          className="niq-switch"
          onClick={(e) => { e.stopPropagation(); onToggle() }}
          style={{
            width: 32, height: 18, borderRadius: 9, display: 'inline-block',
            background: track, border: 'none', padding: 0, margin: 0,
            cursor: 'pointer', position: 'relative', transition: 'background 0.15s', flexShrink: 0,
            appearance: 'none', WebkitAppearance: 'none',
          }}
        >
          <span
            style={{
              width: 14, height: 14, borderRadius: 7, display: 'block',
              background: knob,
              position: 'absolute', top: 2, left: on ? 16 : 2, transition: 'left 0.15s',
            }}
          />
        </button>
      </span>
    </div>
  )
}

// The talk view's settings, moved here from the sidebar: a plain text trigger
// with a small popover. Reused on desktop (the view header) and in the mobile
// top bar, where there is no in-view header.
export default function ViewSettingsControl({
  settings, onToggle, onFontScale, onWidth, flushRight = false,
  // A compact header can fold this trigger into its overflow menu: the caller
  // then hides the inline trigger and owns the popover's open state and anchor.
  hideTrigger = false,
  externalOpen,
  externalAnchor,
  onExternalOpenChange,
}: {
  settings: ViewSettings
  onToggle: (k: ViewSettingKey) => void
  onFontScale: (n: number) => void
  onWidth: (n: number) => void
  // Let the text's right edge sit on the centered column's right edge: the
  // band's 8px right padding is pulled out into the header gutter, like the
  // sidebar's hover bands.
  flushRight?: boolean
  hideTrigger?: boolean
  externalOpen?: boolean
  externalAnchor?: { cx: number; top: number } | null
  onExternalOpenChange?: (open: boolean) => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const [internalOpen, setInternalOpen] = useState(false)
  const open = externalOpen ?? internalOpen
  const setOpen = (next: boolean) => {
    if (externalOpen !== undefined) onExternalOpenChange?.(next)
    else setInternalOpen(next)
  }
  const [streamDialogOpen, setStreamDialogOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  // The panel is portalled to the body and fixed to the trigger's rect: inside
  // a split pane the header sits in a clipping container (the timeline scrolls
  // and the pane hides its overflow), and an absolutely positioned panel would
  // be cut at the pane's edge instead of floating over the whole window.
  const [anchor, setAnchor] = useState<{ cx: number; top: number } | null>(null)
  const panelAnchor = externalAnchor ?? anchor
  // The panel is centred on its trigger; this is the extra shift that keeps it
  // inside the window when centring would push it past an edge.
  const [shift, setShift] = useState(0)
  const toggle = () => {
    if (open) { setOpen(false); return }
    const r = ref.current?.getBoundingClientRect()
    if (!r) return
    setAnchor({ cx: r.left + r.width / 2, top: r.bottom + 6 })
    setShift(0)
    setOpen(true)
  }
  // If the header grows while this was opened from the overflow menu, close
  // the externally-driven popover so a later collapse does not reopen it.
  useEffect(() => {
    if (!hideTrigger && externalOpen) onExternalOpenChange?.(false)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hideTrigger, externalOpen])
  useLayoutEffect(() => {
    if (!open) { setShift(0); return }
    const el = panelRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const margin = 8
    const overRight = r.right - (window.innerWidth - margin)
    const overLeft = margin - r.left
    setShift(overRight > 0 ? -overRight : overLeft > 0 ? overLeft : 0)
  }, [open, panelAnchor?.cx, panelAnchor?.top])

  useEffect(() => {
    if (!open || isMobile) return
    const onDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (ref.current?.contains(target) || panelRef.current?.contains(target)) return
      setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    // The anchor is a snapshot of the trigger's position, so a resize drops
    // the popover rather than leaving it floating away from the header.
    const onResize = () => setOpen(false)
    // Defer registration one frame so the click that opened the popover does
    // not immediately count as an outside click.
    const id = window.setTimeout(() => {
      document.addEventListener('mousedown', onDown)
      document.addEventListener('keydown', onKey)
      window.addEventListener('resize', onResize)
    }, 0)
    return () => {
      window.clearTimeout(id)
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('resize', onResize)
    }
  }, [open, isMobile])

  const rows: { key: ViewSettingKey; label: string }[] = [
    { key: 'streamingMode', label: t('view.toggle.streamingMode') },
    { key: 'thinkingExpanded', label: t('view.toggle.expandThinking') },
    { key: 'collapseEvents', label: t('view.toggle.collapseEvents') },
    { key: 'responseOnly', label: t('view.toggle.responseOnly') },
    { key: 'centered', label: t('view.toggle.centered') },
    { key: 'wheelZoom', label: t('view.toggle.wheelZoom') },
  ]

  const panelContent = (
    <>
          {rows.map(r => (
            <ToggleRow
              key={r.key}
              label={r.label}
              on={settings[r.key]}
              onToggle={() => onToggle(r.key)}
              colors={colors}
              size={isMobile ? fontSizes.md : fontSizes.sm}
              action={r.key === 'streamingMode' ? (
                <span
                  role="button"
                  className="btn-hover"
                  onClick={(e) => { e.stopPropagation(); setOpen(false); setStreamDialogOpen(true) }}
                  title={t('view.streaming.more')}
                  style={{
                    cursor: 'pointer', padding: '1px 7px', borderRadius: 4,
                    border: '1px solid ' + colors.border, color: colors.textDim,
                    fontSize: fontSizes.xs, lineHeight: '18px', userSelect: 'none', whiteSpace: 'nowrap',
                  }}
                >
                  {t('view.streaming.more')}
                </span>
              ) : undefined}
            />
          ))}
          {/* Text size: a choice, not a switch — four steps, the active one
              filled. It scales message bodies only (a reply, and what someone
              sent); tool cards, thinking, code and the rest of the UI keep their
              designed size. */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8, borderTop: '1px solid ' + colors.border, paddingTop: 10 }}>
            {/* The percentage is the only readout when the size was set by
                Cmd+wheel rather than by one of the presets, so it never looks
                like nothing took effect. */}
            <span
              title={t('view.fontSize.hint')}
              style={{ color: colors.textMuted, fontSize: fontSizes.sm, whiteSpace: 'nowrap' }}
            >
              {t('view.fontSize')}
              <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 6, fontVariantNumeric: 'tabular-nums' }}>
                {formatReadingFontSize(settings.fontScale ?? 1)}
              </span>
            </span>
            <FontSizeChoices value={settings.fontScale ?? 1} onChange={onFontScale} />
          </div>
          {/* Column width, the other half of readability. Same picker as the
              full-screen reader, but with the conversation's own steps: fixed
              measures, so folding the sidebar does not re-flow the text. No
              divider: it reads as one block with the text size above it. */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <span
              title={t('view.width.hint.talk')}
              style={{ color: colors.textMuted, fontSize: fontSizes.sm, whiteSpace: 'nowrap' }}
            >
              {t('view.width')}
              <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 6, fontVariantNumeric: 'tabular-nums' }}>
                {talkWidthLabel(settings.talkWidth)}
              </span>
            </span>
            <WidthChoices value={settings.talkWidth ?? TALK_WIDTH_STANDARD} onChange={onWidth} steps={TALK_WIDTHS} />
          </div>
    </>
  )

  return (
    // inline-flex, not a block: an inline-flex child in a block would sit on the
    // header's (large) inherited line box and land a couple of pixels low; as a
    // shrink-wrapped flex box it simply centres on the trigger's own line.
    <div ref={ref} style={{
      position: 'relative',
      display: hideTrigger ? 'none' : 'inline-flex',
      alignItems: 'center',
      marginRight: flushRight && !hideTrigger ? -8 : undefined,
    }}>
      {!hideTrigger && (
        <TextButton band onClick={toggle} title={t('talk.viewSettings')} style={{ color: colors.textMuted }}>
          {t('talk.viewSettings')}
        </TextButton>
      )}
      {open && isMobile && (
        <Modal
          onClose={() => setOpen(false)}
          title={t('talk.viewSettings')}
          headerBorder
          width={500}
          maxHeight="82vh"
          padded={false}
          zIndex={400}
          bodyStyle={{ padding: '12px 16px 18px', display: 'flex', flexDirection: 'column', gap: 14 }}
        >
          {panelContent}
        </Modal>
      )}
      {open && !isMobile && panelAnchor && createPortal(
        <div ref={panelRef} style={{
          // Laid out at the viewport's left edge and moved into place by the
          // transform: anchoring with `left` would make the browser's
          // shrink-to-fit width depend on the trigger's position, squeezing the
          // content near the right edge. This way the width is the content's.
          position: 'fixed', top: panelAnchor.top, left: 0,
          transform: `translateX(calc(${panelAnchor.cx}px - 50% + ${shift}px))`,
          zIndex: 400,
          // Hug the content (the widest row: the four-step size picker in
          // English, a shorter one in Chinese) instead of a fixed width sized
          // for English, which leaves the Chinese panel half empty.
          width: 'max-content', minWidth: 200, maxWidth: 'calc(100vw - 16px)',
          padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 12,
          background: colors.overlayBg, border: '1px solid ' + colors.border, borderRadius: POPUP_RADIUS,
          boxShadow: 'var(--niq-popup-shadow)',
        }}>
          {panelContent}
        </div>,
        document.body,
      )}
      {streamDialogOpen && <StreamSweepDialog onClose={() => setStreamDialogOpen(false)} />}
    </div>
  )
}
