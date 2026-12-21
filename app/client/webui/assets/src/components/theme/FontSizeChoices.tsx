import SegmentedControl from '../ui/SegmentedControl'
import { type StringKey, useI18n } from '../../i18n'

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
  const { t } = useI18n()
  // A between-steps scale matches no option, so nothing is filled: pass the
  // scaled value itself and let it match nothing.
  const matched = FONT_SCALES.find((o) => Math.abs(value - o.value) < 0.01)
  return (
    <SegmentedControl
      ariaLabel={t('view.fontSize.hint')}
      size="sm"
      // Content-sized, not filled: four English labels (Small / Standard /
      // Large / Larger) cannot share a narrow popover's width without clipping.
      value={matched ? String(matched.value) : ''}
      onChange={(v) => onChange(Number(v))}
      options={FONT_SCALES.map((o) => ({ value: String(o.value), label: t(o.label) }))}
    />
  )
}
