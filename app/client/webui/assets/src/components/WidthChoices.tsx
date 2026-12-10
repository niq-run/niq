import SegmentedControl from './SegmentedControl'
import { type StringKey, useI18n } from '../i18n'

// The column widths offered to the full-screen reader, as percentages of the
// reading area (the measure cap of its centered column). The last step is the
// full area: the reader's own horizontal padding still keeps the text off the
// window edge. The labels are localized; the numbers are what gets persisted.
export const FULLSCREEN_WIDTHS: { value: number; label: StringKey }[] = [
  { value: 50, label: 'view.width.narrow' },
  { value: 65, label: 'view.width.standard' },
  { value: 80, label: 'view.width.wide' },
  { value: 100, label: 'view.width.full' },
]

// WidthChoices is the reader's width picker, sitting beside FontSizeChoices in
// the same corner popover. A stored width that is between steps (or a pixel
// value from an older build) matches nothing and leaves every segment
// unfilled, exactly like the size control.
export default function WidthChoices({ value, onChange }: {
  value: number
  onChange: (n: number) => void
}) {
  const { t } = useI18n()
  const matched = FULLSCREEN_WIDTHS.find((o) => Math.abs(value - o.value) < 0.5)
  return (
    <SegmentedControl
      ariaLabel={t('view.width.hint')}
      size="sm"
      value={matched ? String(matched.value) : ''}
      onChange={(v) => onChange(Number(v))}
      options={FULLSCREEN_WIDTHS.map((o) => ({ value: String(o.value), label: t(o.label) }))}
    />
  )
}
