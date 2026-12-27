// Right-side drawer for the theme background image: upload an image (stored
// in the local theme directory), choose whether it covers the whole app or
// only the talk area, and adjust the foreground content opacity so the image
// shows through.
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import ChoicePills from '../ui/ChoicePills'

export default function ThemeBackgroundDrawer({ onClose }: { onClose: () => void }) {
  const { colors, background, setBackground, uploadBackground } = useTheme()
  const { t } = useI18n()
  const fileRef = useRef<HTMLInputElement>(null)
  const [uploading, setUploading] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => pushEscape(onClose), [onClose])

  const chooseFile = async (file: File | undefined) => {
    if (!file || uploading) return
    setUploading(true)
    setError('')
    try {
      await uploadBackground(file)
    } catch (e) {
      setError((e as Error)?.message || t('theme.background.uploadFailed'))
    } finally {
      setUploading(false)
    }
  }

  // Sliders work in transparency percent; both opacities are stored 0.05..1.
  const imageTransparency = Math.round((1 - background.imageOpacity) * 100)
  const sidebarTransparency = Math.round((1 - background.sidebarOpacity) * 100)
  const contentTransparency = Math.round((1 - background.contentOpacity) * 100)
  const inputTransparency = Math.round((1 - background.inputOpacity) * 100)
  const fullscreenTransparency = Math.round((1 - background.fullscreenOpacity) * 100)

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
        aria-label={t('theme.background.title')}
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'fixed', top: 0, right: 0, bottom: 0, width: 'min(380px, 100vw)',
          display: 'flex', flexDirection: 'column',
          background: colors.panelBg, color: colors.text,
          borderLeft: '1px solid ' + colors.border,
          boxShadow: 'var(--niq-drawer-shadow)',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '14px 16px', borderBottom: '1px solid ' + colors.border, flexShrink: 0 }}>
          <strong style={{ fontSize: fontSizes.md, flex: 1 }}>{t('theme.background.title')}</strong>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            aria-label={t('theme.background.close')}
            style={{ cursor: 'pointer', padding: '2px 6px', borderRadius: 4, color: colors.textDim }}
          >
            {'\u2715'}
          </span>
        </div>

        <div style={{ flex: 1, overflowY: 'auto', padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 14 }}>
          <div style={{
            fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.5,
            background: colors.bgLight, border: '1px solid ' + colors.border,
            borderRadius: 4, padding: '7px 9px',
          }}>
            {t('theme.background.globalHint')}
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
            <div style={{ flex: 1, minWidth: 0 }}>
              <div style={{ fontSize: fontSizes.sm, color: colors.text }}>{t('theme.background.enabled')}</div>
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 2 }}>{t('theme.background.enabled.hint')}</div>
            </div>
            <span
              role="switch"
              aria-checked={background.enabled !== false}
              aria-label={t('theme.background.enabled')}
              onClick={() => setBackground({ enabled: background.enabled === false })}
              style={{
                position: 'relative', width: 34, height: 20, borderRadius: 10, flexShrink: 0, cursor: 'pointer',
                background: background.enabled !== false ? colors.accent : colors.border,
                transition: 'background 0.15s ease',
              }}
            >
              <span style={{
                position: 'absolute', top: 3, left: background.enabled !== false ? 17 : 3, width: 14, height: 14,
                borderRadius: '50%', background: background.enabled !== false ? colors.onAccent : colors.bg,
                transition: 'left 0.15s ease',
              }} />
            </span>
          </div>
          <div style={{ fontSize: fontSizes.sm, color: colors.textMuted }}>{t('theme.background.image')}</div>
          {background.image ? (
            <div style={{ border: '1px solid ' + colors.border, borderRadius: 6, overflow: 'hidden', background: colors.bg }}>
              <img
                src={background.image}
                alt=""
                style={{ display: 'block', width: '100%', height: 150, objectFit: 'cover', opacity: background.enabled !== false ? 1 : 0.45 }}
              />
            </div>
          ) : (
            <div style={{
              height: 110, borderRadius: 6, border: '1px dashed ' + colors.border,
              display: 'flex', alignItems: 'center', justifyContent: 'center',
              color: colors.textDimmed, fontSize: fontSizes.sm,
            }}>
              {t('theme.background.empty')}
            </div>
          )}
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <input
              ref={fileRef}
              type="file"
              accept="image/*"
              style={{ display: 'none' }}
              onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; void chooseFile(f) }}
            />
            <span
              onClick={() => { if (!uploading) fileRef.current?.click() }}
              className="btn-hover"
              role="button"
              style={{
                cursor: uploading ? 'default' : 'pointer', padding: '6px 12px', borderRadius: 4,
                border: '1px solid ' + colors.border, fontSize: fontSizes.sm, color: colors.text,
                opacity: uploading ? 0.6 : 1,
              }}
            >
              {uploading ? t('theme.background.uploading') : t('theme.background.choose')}
            </span>
            {background.image && (
              <span
                onClick={() => setBackground({ image: '' })}
                className="btn-hover"
                role="button"
                style={{ cursor: 'pointer', padding: '6px 10px', borderRadius: 4, fontSize: fontSizes.sm, color: colors.textDim }}
              >
                {t('theme.background.remove')}
              </span>
            )}
          </div>
          {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{error}</div>}

          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 12, display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
            <span style={{ color: colors.textMuted, width: 84, flexShrink: 0 }}>{t('theme.background.scope')}</span>
            <ChoicePills
              value={background.scope}
              options={[
                { value: 'talk', label: t('theme.background.scope.talk') },
                { value: 'app', label: t('theme.background.scope.app') },
              ]}
              onChange={(v) => setBackground({ scope: v === 'talk' ? 'talk' : 'app' })}
            />
          </div>

          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 12, display: 'flex', flexDirection: 'column', gap: 6 }}>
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
              onChange={(e) => setBackground({ imageOpacity: 1 - Number(e.target.value) / 100 })}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer' }}
            />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.background.transparency.hint')}</div>
          </div>

          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 12, display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
              <span style={{ color: colors.textMuted, flex: 1 }}>{t('theme.background.contentTransparency')}</span>
              <span style={{ color: colors.text, fontVariantNumeric: 'tabular-nums' }}>{contentTransparency}%</span>
            </div>
            <input
              type="range"
              min={0}
              max={90}
              step={1}
              value={contentTransparency}
              onChange={(e) => setBackground({ contentOpacity: 1 - Number(e.target.value) / 100 })}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer' }}
            />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.background.contentTransparency.hint')}</div>
          </div>

          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 12, display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
              <span style={{ color: colors.textMuted, flex: 1 }}>{t('theme.background.fullscreenTransparency')}</span>
              <span style={{ color: colors.text, fontVariantNumeric: 'tabular-nums' }}>{fullscreenTransparency}%</span>
            </div>
            <input
              type="range"
              min={0}
              max={90}
              step={1}
              value={fullscreenTransparency}
              onChange={(e) => setBackground({ fullscreenOpacity: 1 - Number(e.target.value) / 100 })}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer' }}
            />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.background.fullscreenTransparency.hint')}</div>
          </div>

          <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 12, display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}>
              <span style={{ color: colors.textMuted, flex: 1 }}>{t('theme.background.inputTransparency')}</span>
              <span style={{ color: colors.text, fontVariantNumeric: 'tabular-nums' }}>{inputTransparency}%</span>
            </div>
            <input
              type="range"
              min={0}
              max={90}
              step={1}
              value={inputTransparency}
              onChange={(e) => setBackground({ inputOpacity: 1 - Number(e.target.value) / 100 })}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer' }}
            />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.background.inputTransparency.hint')}</div>
          </div>

          {background.scope === 'app' && (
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
              onChange={(e) => setBackground({ sidebarOpacity: 1 - Number(e.target.value) / 100 })}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer' }}
            />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('theme.background.sidebarTransparency.hint')}</div>
          </div>
          )}
        </div>

        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-end', padding: '10px 16px', borderTop: '1px solid ' + colors.border, flexShrink: 0 }}>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            style={{ cursor: 'pointer', padding: '6px 14px', borderRadius: 4, fontSize: fontSizes.sm, color: colors.text, border: '1px solid ' + colors.border }}
          >
            {t('theme.background.done')}
          </span>
        </div>
      </div>
    </div>,
    document.body,
  )
}
