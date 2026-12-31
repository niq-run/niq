// Schema-driven controls for the active color scheme's adjustable variables.
// Rendered under Theme options → Custom options. Each scheme declares its own
// schema on ColorScheme.varsSchema; values are persisted per scheme and exposed
// to the scheme's CSS as --niq-var-<key>.
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import ChoicePills from '../ui/ChoicePills'

export default function ThemeVarsControls() {
  const { colors, activeScheme, themeVars, setThemeVar } = useTheme()
  const { t } = useI18n()
  const schema = activeScheme.varsSchema
  const items = schema ?? []

  return (
    <div
      data-theme-vars=""
      style={{
        borderTop: '1px solid ' + colors.border,
        padding: '8px 12px 10px',
        display: 'flex', flexDirection: 'column', gap: 10,
      }}
    >
      <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>
        {t('theme.vars.title' as any)}
      </div>
      {items.length === 0 && (
        <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>
          {t('theme.vars.none' as any)}
        </div>
      )}
      {items.map((def) => {
        const value = themeVars[def.key]
        const label = t(def.labelKey as any)
        const hint = def.hintKey ? t(def.hintKey as any) : undefined
        if (def.type === 'boolean') {
          const on = value === true
          return (
            <div
              key={def.key}
              data-theme-var={def.key}
              title={hint}
              style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}
            >
              <span style={{ flex: 1, minWidth: 0, color: colors.textMuted }}>{label}</span>
              <span
                role="switch"
                aria-checked={on}
                aria-label={label}
                onClick={() => setThemeVar(def.key, !on)}
                style={{
                  position: 'relative', width: 34, height: 20, borderRadius: 10,
                  flexShrink: 0, cursor: 'pointer',
                  background: on ? colors.sidebarAccent : colors.border,
                  transition: 'background 0.15s ease',
                }}
              >
                <span style={{
                  position: 'absolute', top: 3, left: on ? 17 : 3,
                  width: 14, height: 14, borderRadius: '50%',
                  background: on ? colors.onAccent : colors.bg,
                  transition: 'left 0.15s ease',
                }} />
              </span>
            </div>
          )
        }
        if (def.type === 'enum') {
          return (
            <div
              key={def.key}
              data-theme-var={def.key}
              title={hint}
              style={{ display: 'flex', flexDirection: 'column', gap: 5 }}
            >
              <span style={{ fontSize: fontSizes.sm, color: colors.textMuted }}>{label}</span>
              <ChoicePills
                value={String(value ?? def.default)}
                options={def.options.map((o) => ({
                  value: o.value,
                  label: t(o.labelKey as any),
                  title: o.hintKey ? t(o.hintKey as any) : undefined,
                }))}
                onChange={(v) => setThemeVar(def.key, v)}
                stretch
              />
            </div>
          )
        }
        const num = typeof value === 'number' ? value : def.default
        return (
          <div
            key={def.key}
            data-theme-var={def.key}
            style={{ display: 'flex', flexDirection: 'column', gap: 3 }}
          >
            <div
              title={hint}
              style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: fontSizes.sm }}
            >
              <span style={{ flex: 1, minWidth: 0, color: colors.textMuted }}>{label}</span>
              <span style={{ color: colors.text, fontVariantNumeric: 'tabular-nums', fontSize: fontSizes.xs }}>
                {num}{def.unit ?? ''}
              </span>
            </div>
            <input
              type="range"
              min={def.min}
              max={def.max}
              step={def.step ?? 1}
              value={num}
              aria-label={label}
              title={hint}
              onChange={(e) => setThemeVar(def.key, Number(e.target.value))}
              style={{ width: '100%', accentColor: colors.accent, cursor: 'pointer', margin: 0 }}
            />
            {hint && (
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.4 }}>{hint}</div>
            )}
          </div>
        )
      })}
    </div>
  )
}
