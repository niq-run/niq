import SegmentedControl from '../ui/SegmentedControl'
import { type StringKey, useI18n } from '../../i18n'

export interface WidthStep { value: number; label: StringKey }

// The column widths offered to the full-screen reader, as percentages of the
// reading area (the measure cap of its centered column). The last step is the
// full area: the reader's own horizontal padding still keeps the text off the
// window edge. The labels are localized; the numbers are what gets persisted.
export const FULLSCREEN_WIDTHS: WidthStep[] = [
  { value: 50, label: 'view.width.narrow' },
  { value: 65, label: 'view.width.standard' },
  { value: 80, label: 'view.width.wide' },
  { value: 100, label: 'view.width.full' },
]

// WidthChoices is the width picker shared by the full-screen reader's corner
// control and the conversation's view settings (the talk steps live in
// views/talk/column.ts). A stored width that is between steps matches nothing
// and leaves every segment unfilled, exactly like the size control.
export default function WidthChoices({ value, onChange, steps = FULLSCREEN_WIDTHS }: {
  value: number
  onChange: (n: number) => void
  steps?: WidthStep[]
}) {
  const { t } = useI18n()
  const matched = steps.find((o) => Math.abs(value - o.value) < 0.5)
  return (
    <SegmentedControl
      ariaLabel={t('view.width.hint')}
      size="sm"
      value={matched ? String(matched.value) : ''}
      onChange={(v) => onChange(Number(v))}
      options={steps.map((o) => ({ value: String(o.value), label: t(o.label) }))}
    />
  )
}
