// Right-side drawer for managing themes. Every built-in and custom scheme
// stays listed here with a checkbox; checked schemes appear in the footer's
// first-level 配色 picker, unchecked ones are hidden from it without being
// removed. Each existing scheme can also be edited or restored to its original
// palette from this list.
import { useEffect, useMemo } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, type ColorScheme } from '../theme'
import { useI18n } from '../i18n'
import { pushEscape } from './escapeStack'

export default function ThemeManagerDrawer({ onClose, onEdit }: {
  onClose: () => void
  onEdit: (id: string) => void
}) {
  const {
    colors, schemes, activeScheme, hiddenSchemes, setSchemeHidden,
    editedSchemes, resetSchemeEdit,
  } = useTheme()
  const { t } = useI18n()
  useEffect(() => pushEscape(onClose), [onClose])

  const hiddenSet = useMemo(() => new Set(hiddenSchemes), [hiddenSchemes])
  const editedSet = useMemo(() => new Set(editedSchemes), [editedSchemes])
  const schemeLabel = (sc: ColorScheme) => (sc.labelKey ? t(sc.labelKey as any) : sc.name)
  const groups = ([true, false] as const).map((groupDark) => ({
    groupDark,
    groupLabel: t(groupDark ? 'theme.scheme.darkGroup' : 'theme.scheme.lightGroup'),
    items: schemes.filter((sc) => sc.dark === groupDark),
  }))
  const shownCount = schemes.filter((sc) => !hiddenSet.has(sc.id)).length
  const allShown = shownCount === schemes.length
  const noneShown = shownCount === 0

  const setAll = (visible: boolean) => {
    for (const sc of schemes) setSchemeHidden(sc.id, !visible)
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
        aria-label={t('theme.manager.title')}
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
          <strong style={{ fontSize: fontSizes.md, flex: 1 }}>{t('theme.manager.title')}</strong>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            aria-label={t('theme.manager.close')}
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
            {t('theme.manager.hint')}
          </div>

          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: fontSizes.xs, color: colors.textMuted }}>
            <span style={{ flex: 1 }}>{t('theme.manager.checked', { count: shownCount, total: schemes.length })}</span>
            <span
              className={allShown ? undefined : 'btn-hover'}
              onClick={() => { if (!allShown) setAll(true) }}
              role="button"
              style={{
                padding: '3px 8px', borderRadius: 4, color: colors.textMuted,
                cursor: allShown ? 'default' : 'pointer', opacity: allShown ? 0.4 : 1,
              }}
            >
              {t('theme.manager.selectAll')}
            </span>
            <span
              className={noneShown ? undefined : 'btn-hover'}
              onClick={() => { if (!noneShown) setAll(false) }}
              role="button"
              style={{
                padding: '3px 8px', borderRadius: 4, color: colors.textMuted,
                cursor: noneShown ? 'default' : 'pointer', opacity: noneShown ? 0.4 : 1,
              }}
            >
              {t('theme.manager.clearAll')}
            </span>
          </div>

          {groups.map(({ groupDark, groupLabel, items }, gi) => (
            <div key={groupDark ? 'dark' : 'light'} style={gi ? { borderTop: '1px solid ' + colors.border, paddingTop: 12 } : undefined}>
              <div style={{ padding: '0 2px 5px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
                {groupLabel}
              </div>
              <div>
                {items.map((sc) => {
                  const visible = !hiddenSet.has(sc.id)
                  const edited = editedSet.has(sc.id)
                  return (
                    <div
                      key={sc.id}
                      data-scheme-id={sc.id}
                      className="theme-manager-row btn-hover"
                      style={{
                        display: 'flex', alignItems: 'center', gap: 6,
                        padding: '5px 6px 5px 8px', fontSize: fontSizes.sm, color: colors.text,
                        lineHeight: 1.4,
                      }}
                    >
                      <label style={{
                        display: 'flex', alignItems: 'center', gap: 8, flex: 1, minWidth: 0,
                        cursor: 'pointer', userSelect: 'none', padding: '2px 0',
                      }}>
                        <input
                          type="checkbox"
                          checked={visible}
                          onChange={(e) => setSchemeHidden(sc.id, !e.target.checked)}
                          aria-label={schemeLabel(sc)}
                          style={{ width: 15, height: 15, margin: 0, flexShrink: 0, accentColor: colors.accent, cursor: 'pointer' }}
                        />
                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 2, flexShrink: 0 }}>
                          <span style={{ width: 10, height: 10, borderRadius: 3, background: sc.colors.accent, border: '1px solid ' + colors.border }} />
                          <span style={{ width: 10, height: 10, borderRadius: 3, background: sc.colors.bg, border: '1px solid ' + colors.border }} />
                          <span style={{ width: 10, height: 10, borderRadius: 3, background: sc.colors.inputBg, border: '1px solid ' + colors.border }} />
                        </span>
                        <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                          {schemeLabel(sc)}
                        </span>
                        {activeScheme.id === sc.id && (
                          <span style={{ fontSize: fontSizes.xs, color: colors.accent, flexShrink: 0 }}>
                            {t('theme.manager.current')}
                          </span>
                        )}
                      </label>
                      {edited && (
                        <span
                          role="button"
                          data-action="reset"
                          className="btn-hover"
                          title={t('theme.manager.resetTitle')}
                          onClick={() => resetSchemeEdit(sc.id)}
                          style={{
                            flexShrink: 0, padding: '2px 5px', borderRadius: 4,
                            fontSize: fontSizes.xs, color: colors.accent, cursor: 'pointer', userSelect: 'none',
                          }}
                        >
                          {t('theme.manager.reset')}
                        </span>
                      )}
                      <span
                        role="button"
                        data-action="edit"
                        className="btn-hover"
                        title={t('theme.manager.editTitle')}
                        onClick={() => onEdit(sc.id)}
                        style={{
                          flexShrink: 0, padding: '2px 5px', borderRadius: 4,
                          fontSize: fontSizes.xs, color: colors.textMuted, cursor: 'pointer', userSelect: 'none',
                        }}
                      >
                        {t('theme.manager.edit')}
                      </span>
                    </div>
                  )
                })}
              </div>
            </div>
          ))}
        </div>

        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-end', padding: '10px 16px', borderTop: '1px solid ' + colors.border, flexShrink: 0 }}>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            style={{ cursor: 'pointer', padding: '6px 14px', borderRadius: 4, fontSize: fontSizes.sm, color: colors.text, border: '1px solid ' + colors.border }}
          >
            {t('theme.manager.done')}
          </span>
        </div>
      </div>
    </div>,
    document.body,
  )
}
