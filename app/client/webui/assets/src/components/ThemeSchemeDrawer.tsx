// Right-side drawer for creating a custom color scheme. Starts from the
// default theme palette for the chosen group, previews every edit live across
// the whole app, and saves the palette as a local custom theme scheme.
import { useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  useTheme, BUILTIN_SCHEMES, DEFAULT_DARK_SCHEME_ID, DEFAULT_LIGHT_SCHEME_ID,
  DEFAULT_THEME_BACKGROUND, uploadThemeBackground, fontSizes, colorToHex, withAccentDerived,
  type Palette, type ThemeBackground,
} from '../theme'
import { useI18n } from '../i18n'
import { pushEscape } from './escapeStack'
import ChoicePills from './ChoicePills'

type EditableColorKey =
  | 'accent' | 'bg' | 'bgLight' | 'bgLighter' | 'bgChip' | 'inputBg' | 'panelBg' | 'overlayBg'
  | 'trackBg' | 'selectedBg'
  | 'border' | 'borderLight' | 'text' | 'textMuted' | 'replyText'
  | 'textDim' | 'textDimmed' | 'detailBg' | 'toolRequested' | 'toolCompleted' | 'toolFailed'

const FIELDS: { key: EditableColorKey; labelKey: string }[] = [
  { key: 'accent', labelKey: 'theme.color.accent' },
  { key: 'bg', labelKey: 'theme.color.bg' },
  { key: 'bgLight', labelKey: 'theme.color.bgLight' },
  { key: 'bgLighter', labelKey: 'theme.color.bgLighter' },
  { key: 'bgChip', labelKey: 'theme.color.bgChip' },
  { key: 'inputBg', labelKey: 'theme.color.inputBg' },
  { key: 'panelBg', labelKey: 'theme.color.panelBg' },
  { key: 'overlayBg', labelKey: 'theme.color.overlayBg' },
  { key: 'trackBg', labelKey: 'theme.color.trackBg' },
  { key: 'selectedBg', labelKey: 'theme.color.selectedBg' },
  { key: 'border', labelKey: 'theme.color.border' },
  { key: 'borderLight', labelKey: 'theme.color.borderLight' },
  { key: 'text', labelKey: 'theme.color.text' },
  { key: 'textMuted', labelKey: 'theme.color.textMuted' },
  { key: 'replyText', labelKey: 'theme.color.replyText' },
  { key: 'textDim', labelKey: 'theme.color.textDim' },
  { key: 'textDimmed', labelKey: 'theme.color.textDimmed' },
  { key: 'detailBg', labelKey: 'theme.color.detailBg' },
  { key: 'toolRequested', labelKey: 'theme.color.toolRequested' },
  { key: 'toolCompleted', labelKey: 'theme.color.toolCompleted' },
  { key: 'toolFailed', labelKey: 'theme.color.toolFailed' },
]

function defaultPaletteFor(dark: boolean): Palette {
  const id = dark ? DEFAULT_DARK_SCHEME_ID : DEFAULT_LIGHT_SCHEME_ID
  return BUILTIN_SCHEMES.find((s) => s.id === id)!.colors
}

function hexMap(colors: Palette): Record<EditableColorKey, string> {
  const out = {} as Record<EditableColorKey, string>
  for (const f of FIELDS) out[f.key] = colorToHex((colors as any)[f.key])
  return out
}

export default function ThemeSchemeDrawer({ initialDark, onClose }: {
  initialDark: boolean
  onClose: () => void
}) {
  const { colors, schemes, saveCustomScheme, setPreviewScheme } = useTheme()
  const { t } = useI18n()
  const initial = useMemo(() => defaultPaletteFor(initialDark), [initialDark])
  const [dark, setDark] = useState(initialDark)
  const [draft, setDraft] = useState<Palette>(() => initial)
  const [hexes, setHexes] = useState<Record<EditableColorKey, string>>(() => hexMap(initial))
  const customCount = schemes.filter((s) => s.custom).length
  const [name, setName] = useState(() => t('theme.custom.defaultName') + (customCount ? ` ${customCount + 1}` : ''))
  const [saving, setSaving] = useState(false)
  const [bg, setBg] = useState<ThemeBackground>(() => ({ ...DEFAULT_THEME_BACKGROUND }))
  const [uploadingBg, setUploadingBg] = useState(false)
  const [bgError, setBgError] = useState('')
  const bgFileRef = useRef<HTMLInputElement>(null)

  useEffect(() => pushEscape(onClose), [onClose])

  const chooseBg = async (file: File | undefined) => {
    if (!file || uploadingBg) return
    setUploadingBg(true)
    setBgError('')
    try {
      const url = await uploadThemeBackground(file)
      setBg((prev) => ({ ...prev, image: url }))
    } catch (e) {
      setBgError((e as Error)?.message || t('theme.background.uploadFailed'))
    } finally {
      setUploadingBg(false)
    }
  }
  const imageTransparency = Math.round((1 - bg.imageOpacity) * 100)
  const sidebarTransparency = Math.round((1 - bg.sidebarOpacity) * 100)

  const switchGroup = (nextDark: boolean) => {
    if (nextDark === dark) return
    const base = defaultPaletteFor(nextDark)
    setDark(nextDark)
    setDraft(base)
    setHexes(hexMap(base))
  }

  // Live global preview: every edit updates the preview scheme used by
  // ThemeProvider; leaving/cancelling restores the previously selected scheme.
  useEffect(() => {
    setPreviewScheme({
      id: '__theme-drawer-preview__',
      name,
      dark,
      colors: withAccentDerived(draft, dark),
      custom: true,
      background: bg,
    })
    return () => setPreviewScheme(null)
  }, [dark, draft, name, bg, setPreviewScheme])

  const setColor = (key: EditableColorKey, value: string) => {
    setDraft((prev) => ({ ...prev, [key]: value }))
  }

  const onText = (key: EditableColorKey, raw: string) => {
    setHexes((prev) => ({ ...prev, [key]: raw }))
    if (/^#[0-9a-fA-F]{6}$/.test(raw)) setColor(key, raw)
  }

  const confirm = () => {
    if (saving) return
    setSaving(true)
    saveCustomScheme({ name, dark, colors: withAccentDerived(draft, dark), background: bg })
    onClose()
  }

  return createPortal(
    <div
      className="niq-drawer-backdrop"
      onClick={onClose}
      style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.38)', zIndex: 340 }}
    >
      <div
        className="niq-drawer-panel"
        role="dialog"
        aria-modal="true"
        aria-label={t('theme.custom.title')}
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'fixed', top: 0, right: 0, bottom: 0, width: 'min(400px, 100vw)',
          display: 'flex', flexDirection: 'column',
          background: colors.panelBg, color: colors.text,
          borderLeft: '1px solid ' + colors.border,
          boxShadow: '-8px 0 28px rgba(0,0,0,0.32)',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '14px 16px', borderBottom: '1px solid ' + colors.border, flexShrink: 0 }}>
          <strong style={{ fontSize: fontSizes.md, flex: 1 }}>{t('theme.custom.title')}</strong>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            aria-label={t('theme.custom.cancel')}
            style={{ cursor: 'pointer', padding: '2px 6px', borderRadius: 4, color: colors.textDim }}
          >
            {'\u2715'}
          </span>
        </div>

        <div style={{ flex: 1, overflowY: 'auto', padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 12 }}>
          <label style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
            <span style={{ color: colors.textMuted, width: 72, flexShrink: 0 }}>{t('theme.custom.name')}</span>
            <input
              value={name}
              onChange={(e) => setName(e.target.value)}
              style={{
                flex: 1, minWidth: 0, background: colors.inputBg, color: colors.text,
                border: '1px solid ' + colors.border, padding: '5px 8px', fontSize: fontSizes.sm,
              }}
            />
          </label>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
            <span style={{ color: colors.textMuted, width: 72, flexShrink: 0 }}>{t('theme.custom.group')}</span>
            <ChoicePills
              value={dark ? 'dark' : 'light'}
              options={[
                { value: 'dark', label: t('theme.scheme.darkGroup') },
                { value: 'light', label: t('theme.scheme.lightGroup') },
              ]}
              onChange={(v) => switchGroup(v === 'dark')}
            />
          </div>

          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 10, fontSize: fontSizes.xs, color: colors.textDimmed }}>
            {t('theme.custom.colors')}
          </div>
          {FIELDS.map((f) => (
            <label key={f.key} style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
              <span style={{ color: colors.textMuted, flex: 1, minWidth: 0 }}>
                {t(f.labelKey as any)}
              </span>
              <input
                type="color"
                value={hexes[f.key]}
                onChange={(e) => {
                  const v = e.target.value
                  setHexes((prev) => ({ ...prev, [f.key]: v }))
                  setColor(f.key, v)
                }}
                style={{
                  width: 30, height: 24, padding: 0, border: '1px solid ' + colors.border,
                  background: 'transparent', cursor: 'pointer', borderRadius: 4,
                }}
              />
              <input
                value={hexes[f.key]}
                onChange={(e) => onText(f.key, e.target.value)}
                maxLength={7}
                spellCheck={false}
                style={{
                  width: 82, background: colors.inputBg, color: colors.text,
                  border: '1px solid ' + colors.border, padding: '3px 6px',
                  fontSize: fontSizes.xs, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                }}
              />
            </label>
          ))}

          {/* Per-scheme background image + scope + content transparency: a newly
              created scheme can configure its own background right here. */}
          <div style={{ borderTop: '1px solid ' + colors.border, marginTop: 4, paddingTop: 10, fontSize: fontSizes.xs, color: colors.textDimmed }}>
            {t('theme.background.title')}
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
            <div style={{ flex: 1, minWidth: 0 }}>
              <div style={{ fontSize: fontSizes.sm, color: colors.text }}>{t('theme.background.enabled')}</div>
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 2 }}>{t('theme.background.enabled.hint')}</div>
            </div>
            <span
              role="switch"
              aria-checked={bg.enabled !== false}
              aria-label={t('theme.background.enabled')}
              onClick={() => setBg((prev) => ({ ...prev, enabled: prev.enabled === false }))}
              style={{
                position: 'relative', width: 34, height: 20, borderRadius: 10, flexShrink: 0, cursor: 'pointer',
                background: bg.enabled !== false ? colors.accent : colors.border,
                transition: 'background 0.15s ease',
              }}
            >
              <span style={{
                position: 'absolute', top: 3, left: bg.enabled !== false ? 17 : 3, width: 14, height: 14,
                borderRadius: '50%', background: bg.enabled !== false ? colors.onAccent : colors.bg,
                transition: 'left 0.15s ease',
              }} />
            </span>
          </div>
          {bg.image ? (
            <div style={{ border: '1px solid ' + colors.border, borderRadius: 6, overflow: 'hidden', background: colors.bg }}>
              <img src={bg.image} alt="" style={{ display: 'block', width: '100%', height: 110, objectFit: 'cover', opacity: bg.enabled !== false ? 1 : 0.45 }} />
            </div>
          ) : (
            <div style={{
              height: 72, borderRadius: 6, border: '1px dashed ' + colors.border,
              display: 'flex', alignItems: 'center', justifyContent: 'center',
              color: colors.textDimmed, fontSize: fontSizes.sm,
            }}>
              {t('theme.background.empty')}
            </div>
          )}
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <input
              ref={bgFileRef}
              type="file"
              accept="image/*"
              style={{ display: 'none' }}
              onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; void chooseBg(f) }}
            />
            <span
              onClick={() => { if (!uploadingBg) bgFileRef.current?.click() }}
              className="btn-hover"
              role="button"
              style={{
                cursor: uploadingBg ? 'default' : 'pointer', padding: '5px 10px', borderRadius: 4,
                border: '1px solid ' + colors.border, fontSize: fontSizes.sm, color: colors.text,
                opacity: uploadingBg ? 0.6 : 1,
              }}
            >
              {uploadingBg ? t('theme.background.uploading') : t('theme.background.choose')}
            </span>
            {bg.image && (
              <span
                onClick={() => setBg((prev) => ({ ...prev, image: '' }))}
                className="btn-hover"
                role="button"
                style={{ cursor: 'pointer', padding: '5px 8px', borderRadius: 4, fontSize: fontSizes.sm, color: colors.textDim }}
              >
                {t('theme.background.remove')}
              </span>
            )}
          </div>
          {bgError && <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{bgError}</div>}
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
            <span style={{ color: colors.textMuted, width: 84, flexShrink: 0 }}>{t('theme.background.scope')}</span>
            <ChoicePills
              value={bg.scope}
              options={[
                { value: 'talk', label: t('theme.background.scope.talk') },
                { value: 'app', label: t('theme.background.scope.app') },
              ]}
              onChange={(v) => setBg((prev) => ({ ...prev, scope: v === 'talk' ? 'talk' : 'app' }))}
            />
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
              <span style={{ color: colors.textMuted, flex: 1 }}>{t('theme.background.transparency')}</span>
              <span style={{ color: colors.text, fontVariantNumeric: 'tabular-nums' }}>{imageTransparency}%</span>
            </div>
            <input
              type="range"
              min={0}
              max={90}
              step={1}
              value={imageTransparency}
              onChange={(e) => {
                const opacity = 1 - Number(e.target.value) / 100
                setBg((prev) => ({ ...prev, imageOpacity: opacity }))
              }}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer' }}
            />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.background.transparency.hint')}</div>
          </div>
          {bg.scope === 'app' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
              <span style={{ color: colors.textMuted, flex: 1 }}>{t('theme.background.sidebarTransparency')}</span>
              <span style={{ color: colors.text, fontVariantNumeric: 'tabular-nums' }}>{sidebarTransparency}%</span>
            </div>
            <input
              type="range"
              min={0}
              max={90}
              step={1}
              value={sidebarTransparency}
              onChange={(e) => {
                const opacity = 1 - Number(e.target.value) / 100
                setBg((prev) => ({ ...prev, sidebarOpacity: opacity }))
              }}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer' }}
            />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.background.sidebarTransparency.hint')}</div>
          </div>
          )}
        </div>

        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-end', gap: 8, padding: '10px 16px', borderTop: '1px solid ' + colors.border, flexShrink: 0 }}>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            style={{ cursor: 'pointer', padding: '6px 12px', borderRadius: 4, fontSize: fontSizes.sm, color: colors.textMuted }}
          >
            {t('theme.custom.cancel')}
          </span>
          <span
            onClick={confirm}
            className="btn-hover"
            role="button"
            style={{
              cursor: 'pointer', padding: '6px 14px', borderRadius: 4, fontSize: fontSizes.sm,
              color: colors.onAccent, background: colors.accent,
            }}
          >
            {t('theme.custom.save')}
          </span>
        </div>
      </div>
    </div>,
    document.body,
  )
}
