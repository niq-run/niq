// Right-side drawer for creating a custom color scheme or editing an existing
// built-in/custom scheme. It previews every edit live across the whole app and
// saves either as a new custom scheme or as a palette override that can later
// be restored from the theme manager. The most visible colors (accent + main
// backgrounds) stay up front; the rest fold under "more colors".
import { useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  useTheme, BUILTIN_SCHEMES, DEFAULT_DARK_SCHEME_ID, DEFAULT_LIGHT_SCHEME_ID,
  fontSizes, colorToHex, withAccentDerived,
  type ColorScheme, type Palette, type SchemeEditKey,
} from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import ChoicePills from '../ui/ChoicePills'

const FIELDS: { key: SchemeEditKey; labelKey: string }[] = [
  { key: 'accent', labelKey: 'theme.color.accent' },
  { key: 'sidebarAccent', labelKey: 'theme.color.sidebarAccent' },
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
  { key: 'onAccent', labelKey: 'theme.color.onAccent' },
  { key: 'detailBg', labelKey: 'theme.color.detailBg' },
  { key: 'toolRequested', labelKey: 'theme.color.toolRequested' },
  { key: 'toolCompleted', labelKey: 'theme.color.toolCompleted' },
  { key: 'toolFailed', labelKey: 'theme.color.toolFailed' },
]

// The accent pair and the three main backgrounds sit up front; the content
// accent and the sidebar highlight can be set independently.
const KEY_FIELDS: SchemeEditKey[] = ['accent', 'sidebarAccent', 'bg', 'inputBg', 'panelBg']

const MORE_GROUPS: { labelKey: string; keys: SchemeEditKey[] }[] = [
  {
    labelKey: 'theme.edit.group.surface',
    keys: ['bgLight', 'bgLighter', 'bgChip', 'overlayBg', 'trackBg', 'selectedBg', 'detailBg', 'border', 'borderLight'],
  },
  {
    labelKey: 'theme.edit.group.text',
    keys: ['text', 'textMuted', 'replyText', 'textDim', 'textDimmed', 'onAccent'],
  },
  {
    labelKey: 'theme.edit.group.status',
    keys: ['toolRequested', 'toolCompleted', 'toolFailed'],
  },
]

function defaultPaletteFor(dark: boolean): Palette {
  const id = dark ? DEFAULT_DARK_SCHEME_ID : DEFAULT_LIGHT_SCHEME_ID
  return BUILTIN_SCHEMES.find((s) => s.id === id)!.colors
}

function hexMap(colors: Palette): Record<SchemeEditKey, string> {
  const out = {} as Record<SchemeEditKey, string>
  for (const f of FIELDS) out[f.key] = colorToHex((colors as any)[f.key])
  return out
}

export default function ThemeSchemeDrawer({ initialDark: initialDarkProp, scheme: editScheme, onClose }: {
  initialDark?: boolean
  // When present, the drawer edits this existing scheme's palette; otherwise it
  // creates a new custom scheme.
  scheme?: ColorScheme
  onClose: () => void
}) {
  const isEdit = !!editScheme
  const initialDark = editScheme ? editScheme.dark : (initialDarkProp ?? true)
  const { colors, schemes, saveCustomScheme, saveSchemeEdit, saveSchemeCss, setPreviewScheme } = useTheme()
  const { t } = useI18n()
  const initial = useMemo(
    () => (editScheme ? editScheme.colors : defaultPaletteFor(initialDark)),
    [editScheme, initialDark],
  )
  const [dark, setDark] = useState(initialDark)
  const [draft, setDraft] = useState<Palette>(() => initial)
  const [hexes, setHexes] = useState<Record<SchemeEditKey, string>>(() => hexMap(initial))
  const customCount = schemes.filter((s) => s.custom).length
  const [name, setName] = useState(() => t('theme.custom.defaultName') + (customCount ? ` ${customCount + 1}` : ''))
  const [moreOpen, setMoreOpen] = useState(false)
  // The scheme's extra CSS (see ColorScheme.css): shown as a plain textarea,
  // injected live through the preview so its effect is visible while editing.
  const [css, setCss] = useState(() => (editScheme ? (editScheme.css ?? '') : ''))
  const [saving, setSaving] = useState(false)
  const editName = editScheme ? (editScheme.labelKey ? t(editScheme.labelKey as any) : editScheme.name) : ''
  const title = isEdit ? `${t('theme.edit.title')} · ${editName}` : t('theme.custom.title')

  useEffect(() => pushEscape(onClose), [onClose])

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
      name: isEdit ? editName : name,
      dark,
      colors: withAccentDerived(draft, dark),
      custom: true,
      ...(css.trim() ? { css } : null),
      ...(editScheme?.textureCss ? { textureCss: editScheme.textureCss } : null),
    })
    return () => setPreviewScheme(null)
  }, [dark, draft, name, editName, isEdit, css, setPreviewScheme])

  const setColor = (key: SchemeEditKey, value: string) => {
    // While the content and sidebar accents match (all shipped themes except
    // Monokai), editing either keeps the pair together so other themes stay
    // single-accent. A split pair like Monokai's is edited independently.
    if ((key === 'accent' || key === 'sidebarAccent') && draft.accent === draft.sidebarAccent) {
      setDraft((prev) => ({ ...prev, accent: value, sidebarAccent: value }))
      setHexes((prev) => ({ ...prev, accent: colorToHex(value), sidebarAccent: colorToHex(value) }))
      return
    }
    setDraft((prev) => ({ ...prev, [key]: value }))
  }

  const onText = (key: SchemeEditKey, raw: string) => {
    setHexes((prev) => ({ ...prev, [key]: raw }))
    if (/^#[0-9a-fA-F]{6}$/.test(raw)) setColor(key, raw)
  }

  const confirm = () => {
    if (saving) return
    setSaving(true)
    const applied = withAccentDerived(draft, dark)
    if (editScheme) {
      saveSchemeEdit(editScheme.id, applied)
      saveSchemeCss(editScheme.id, css)
    } else {
      saveCustomScheme({ name, dark, colors: applied, css })
    }
    onClose()
  }

  const renderField = (key: SchemeEditKey) => {
    const f = FIELDS.find((x) => x.key === key)!
    return (
      <label key={f.key} data-color-key={f.key} style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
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
    )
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
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'fixed', top: 0, right: 0, bottom: 0, width: 'min(400px, 100vw)',
          display: 'flex', flexDirection: 'column',
          background: colors.panelBg, color: colors.text,
          borderLeft: '1px solid ' + colors.border,
          boxShadow: 'var(--niq-drawer-shadow)',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '14px 16px', borderBottom: '1px solid ' + colors.border, flexShrink: 0 }}>
          <strong style={{ fontSize: fontSizes.md, flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{title}</strong>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            aria-label={t('theme.custom.cancel')}
            style={{ cursor: 'pointer', padding: '2px 6px', borderRadius: 4, color: colors.textDim, flexShrink: 0 }}
          >
            {'\u2715'}
          </span>
        </div>

        <div style={{ flex: 1, overflowY: 'auto', padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 12 }}>
          {isEdit ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: fontSizes.sm, color: colors.textMuted }}>
              <span style={{ color: colors.text }}>{editName}</span>
              <span>·</span>
              <span>{t(dark ? 'theme.scheme.darkGroup' : 'theme.scheme.lightGroup')}</span>
            </div>
          ) : (
            <>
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
            </>
          )}

          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 10, fontSize: fontSizes.xs, color: colors.textDimmed }}>
            {t('theme.edit.keyColors')}
          </div>
          <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.45, marginTop: -4 }}>
            {t('theme.edit.keyHint')}
          </div>
          {KEY_FIELDS.map(renderField)}

          <span
            className="btn-hover"
            role="button"
            aria-expanded={moreOpen}
            data-action="toggle-more"
            onClick={() => setMoreOpen((v) => !v)}
            style={{
              display: 'flex', alignItems: 'center', gap: 8, padding: '7px 9px', marginTop: 2,
              border: '1px solid ' + colors.border, borderRadius: 4, cursor: 'pointer',
              fontSize: fontSizes.sm, color: colors.text, userSelect: 'none',
            }}
          >
            <span style={{ flex: 1 }}>{t('theme.edit.more')}</span>
            <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.edit.moreHint')}</span>
            <span style={{ color: colors.textDimmed, width: 10, flexShrink: 0, textAlign: 'center' }}>{moreOpen ? '▾' : '▸'}</span>
          </span>

          {moreOpen && MORE_GROUPS.map((group, gi) => (
            <div
              key={group.labelKey}
              style={{
                display: 'flex', flexDirection: 'column', gap: 9,
                borderTop: gi === 0 ? '1px solid ' + colors.border : undefined,
                paddingTop: gi === 0 ? 10 : 0,
              }}
            >
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t(group.labelKey as any)}</div>
              {group.keys.map(renderField)}
            </div>
          ))}

          {/* Extra CSS: the scheme's presentation layer beyond colours. Only
              this scheme's is injected, while it is active. */}
          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 10, display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.custom.css')}</div>
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.45 }}>
              {t('theme.custom.cssHint')}
            </div>
            <textarea
              value={css}
              onChange={(e) => setCss(e.target.value)}
              rows={5}
              spellCheck={false}
              placeholder={t('theme.custom.cssPlaceholder')}
              style={{
                width: '100%', boxSizing: 'border-box', resize: 'vertical',
                background: colors.inputBg, color: colors.text,
                border: '1px solid ' + colors.border, borderRadius: 4,
                padding: '6px 8px', fontSize: fontSizes.xs, lineHeight: 1.5,
                fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
              }}
            />
          </div>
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
            data-action="save-scheme"
            style={{
              cursor: 'pointer', padding: '6px 14px', borderRadius: 4, fontSize: fontSizes.sm,
              color: colors.onAccent, background: colors.accent,
            }}
          >
            {isEdit ? t('theme.edit.save') : t('theme.custom.save')}
          </span>
        </div>
      </div>
    </div>,
    document.body,
  )
}
