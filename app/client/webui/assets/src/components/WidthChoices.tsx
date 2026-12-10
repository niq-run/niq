import SegmentedControl from './SegmentedControl'
import { type StringKey, useI18n } from '../i18n'

// The column widths offered to the full-screen reader, in pixels (the measure
// cap of its centered column). The labels are localized; the numbers are what
// gets persisted.
export const FULLSCREEN_WIDTHS: { value: number; label: StringKey }[] = [
  { value: 640, label: 'view.width.narrow' },
  { value: 860, label: 'view.width.standard' },
  { value: 1080, label: 'view.width.wide' },
  { value: 1320, label: 'view.width.wider' },
]

// WidthChoices is the reader's width picker, sitting beside FontSizeChoices in
// the same corner popover. A stored width that is between steps (or from an
// older build) matches nothing and leaves every segment unfilled, exactly like
// the size control.
export default function WidthChoices({ value, onChange }: {
  value: number
  onChange: (n: number) => void
}) {
  const { t } = useI18n()
  const matched = FULLSCREEN_WIDTHS.find((o) => Math.abs(value - o.value) < 1)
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
