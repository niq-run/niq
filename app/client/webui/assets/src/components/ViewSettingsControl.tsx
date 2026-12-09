import { useEffect, useRef, useState } from 'react'
import { useTheme, fontSizes, type Palette } from '../theme'
import { useI18n, type StringKey } from '../i18n'
import type { ViewSettings, ViewSettingKey } from '../types'

// A labeled switch row (the pill toggle), shared by the view settings popover.
function ToggleRow({ label, on, onToggle, colors, dark, size = fontSizes.sm }: {
  label: string
  on: boolean
  onToggle: () => void
  colors: Palette
  dark: boolean
  size?: number
}) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 16 }}>
      <span style={{ color: colors.textMuted, fontSize: size }}>{label}</span>
      <div
        onClick={onToggle}
        style={{
          width: 32, height: 18, borderRadius: 9,
          background: on ? colors.accent : colors.textDim,
          cursor: 'pointer', position: 'relative', transition: 'background 0.15s', flexShrink: 0,
        }}
      >
        <div
          style={{
            width: 14, height: 14, borderRadius: 7,
            // Knob: soft off-white in light mode (not harsh pure white) and a
            // dark grey in dark mode so it sits on the track instead of glaring.
            background: dark ? '#3a3a3a' : '#ececec',
            position: 'absolute', top: 2, left: on ? 16 : 2, transition: 'left 0.15s',
          }}
        />
      </div>
    </div>
  )
}

// The conversation text sizes offered by the popover. Multipliers over the
// theme's body size; the labels are localized, the multipliers are not
// (they are what gets persisted).
const FONT_SCALES: { value: number; label: StringKey }[] = [
  { value: 0.9, label: 'view.fontSize.small' },
  { value: 1, label: 'view.fontSize.standard' },
  { value: 1.15, label: 'view.fontSize.large' },
  { value: 1.3, label: 'view.fontSize.xlarge' },
]

// The talk view's settings, moved here from the sidebar: a plain text trigger
// with a small popover. Reused on desktop (the view header) and in the mobile
// top bar, where there is no in-view header.
export default function ViewSettingsControl({ settings, onToggle, onFontScale }: {
  settings: ViewSettings
  onToggle: (k: ViewSettingKey) => void
  onFontScale: (n: number) => void
}) {
  const { dark, colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    // Defer registration one frame so the click that opened the popover does
    // not immediately count as an outside click.
    const id = window.setTimeout(() => {
      document.addEventListener('mousedown', onDown)
      document.addEventListener('keydown', onKey)
    }, 0)
    return () => {
      window.clearTimeout(id)
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const rows: { key: ViewSettingKey; label: string }[] = [
    { key: 'streamingMode', label: t('view.toggle.streamingMode') },
    { key: 'thinkingExpanded', label: t('view.toggle.expandThinking') },
    { key: 'collapseEvents', label: t('view.toggle.collapseEvents') },
    { key: 'responseOnly', label: t('view.toggle.responseOnly') },
    { key: 'centered', label: t('view.toggle.centered') },
  ]

  return (
    // inline-flex, not a block: an inline-flex child in a block would sit on the
    // header's (large) inherited line box and land a couple of pixels low; as a
    // shrink-wrapped flex box it simply centres on the trigger's own line.
    <div ref={ref} style={{ position: 'relative', display: 'inline-flex', alignItems: 'center' }}>
      <span
        onClick={() => setOpen(v => !v)}
        title={t('talk.viewSettings')}
        className="btn-hover"
        style={{ cursor: 'pointer', color: colors.textMuted, fontSize: fontSizes.sm, padding: '0 6px', borderRadius: 4, userSelect: 'none', whiteSpace: 'nowrap', lineHeight: '20px', display: 'inline-flex', alignItems: 'center' }}
      >
        {t('talk.viewSettings')}
      </span>
      {open && (
        <div style={{
          position: 'absolute', top: '100%', right: 0, marginTop: 6, zIndex: 80,
          minWidth: 250, padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 12,
          background: colors.bgLight, border: '1px solid ' + colors.border, borderRadius: 6,
          boxShadow: '0 8px 24px rgba(0,0,0,0.25)',
        }}>
          {rows.map(r => (
            <ToggleRow key={r.key} label={r.label} on={settings[r.key]} onToggle={() => onToggle(r.key)} colors={colors} dark={dark} />
          ))}
          {/* Text size: a choice, not a switch — four steps, the active one
              filled. It scales message bodies only (a reply, and what someone
              sent); tool cards, thinking, code and the rest of the UI keep their
              designed size. */}
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12, flexWrap: 'wrap', borderTop: '1px solid ' + colors.border, paddingTop: 10 }}>
            {/* The percentage is the only readout when the size was set by
                Cmd+wheel rather than by one of the presets, so it never looks
                like nothing took effect. */}
            <span
              title={t('view.fontSize.hint')}
              style={{ color: colors.textMuted, fontSize: fontSizes.sm, whiteSpace: 'nowrap' }}
            >
              {t('view.fontSize')}
              <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 6, fontVariantNumeric: 'tabular-nums' }}>
                {Math.round((settings.fontScale ?? 1) * 100)}%
              </span>
            </span>
            <div style={{ display: 'flex', gap: 2 }}>
              {FONT_SCALES.map(o => {
                const active = Math.abs((settings.fontScale ?? 1) - o.value) < 0.01
                return (
                  <span
                    key={o.value}
                    onClick={() => onFontScale(o.value)}
                    className={active ? undefined : 'btn-hover'}
                    style={{
                      cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
                      padding: '2px 7px', borderRadius: 3, fontSize: fontSizes.xs,
                      background: active ? colors.accent : 'transparent',
                      color: active ? colors.bg : colors.textDim,
                    }}
                  >
                    {t(o.label)}
                  </span>
                )
              })}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
