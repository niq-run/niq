import type { CSSProperties, ReactNode } from 'react'
import SegmentedControl from './SegmentedControl'

export interface ChoicePillOption<T extends string> {
  value: T
  label: ReactNode
  title?: string
  disabled?: boolean
}

export type ChoicePillSize = 'sm' | 'lg'

interface ChoicePillsProps<T extends string> {
  value: T
  options: ChoicePillOption<T>[]
  onChange: (value: T) => void
  // sm is the compact chip used inside form rows; lg is the prominent
  // two-or-three-way choice that heads a dialog.
  size?: ChoicePillSize
  // Each pill grows to an equal share of the row instead of hugging its label.
  stretch?: boolean
  style?: CSSProperties
}

// ChoicePills is the "pick one of these" control: the shared SegmentedControl
// at the two sizes form rows and dialog headings use. It stays a thin spelling
// of that component so the whole app has one switch shape — an outlined frame
// with the chosen value filled, not a row of separate pills.
export default function ChoicePills<T extends string>({
  value,
  options,
  onChange,
  size = 'sm',
  stretch = false,
  style,
}: ChoicePillsProps<T>) {
  return (
    <SegmentedControl
      value={value}
      options={options}
      onChange={onChange}
      size={size}
      fill={stretch}
      style={style}
    />
  )
}
