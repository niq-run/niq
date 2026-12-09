import { useTheme, fontSizes } from '../theme'
import { useI18n, type StringKey } from '../i18n'

// The text sizes offered wherever the app lets a reader pick one: multipliers
// over the theme's body size. The labels are localized, the multipliers are not
// (they are what gets persisted).
export const FONT_SCALES: { value: number; label: StringKey }[] = [
  { value: 0.9, label: 'view.fontSize.small' },
  { value: 1, label: 'view.fontSize.standard' },
  { value: 1.15, label: 'view.fontSize.large' },
  { value: 1.3, label: 'view.fontSize.xlarge' },
]

// FontSizeChoices is the four-step size picker shared by the conversation's
// view-settings popover and the full-screen reader's corner control, so the two
// surfaces offer the same sizes in the same order and look like one control.
// The step matching the current multiplier is filled; a size set by Cmd+wheel
// between steps fills none, which is why the callers show the percentage too.
export default function FontSizeChoices({ value, onChange }: {
  value: number
  onChange: (n: number) => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  return (
    <div role="radiogroup" style={{ display: 'flex', gap: 2 }}>
      {FONT_SCALES.map((o) => {
        const active = Math.abs(value - o.value) < 0.01
        return (
          <span
            key={o.value}
            role="radio"
            aria-checked={active}
            onClick={() => onChange(o.value)}
            className={active ? undefined : 'btn-hover'}
            style={{
              cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
              padding: '2px 7px', borderRadius: 4, fontSize: fontSizes.xs,
              background: active ? colors.accent : 'transparent',
              color: active ? colors.bg : colors.textDim,
            }}
          >
            {t(o.label)}
          </span>
        )
      })}
    </div>
  )
}
