import type { CSSProperties, ReactNode } from 'react'
import { useTheme, fontSizes } from '../theme'

export interface ChoicePillOption<T extends string> {
  value: T
  label: ReactNode
  title?: string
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

const METRICS: Record<ChoicePillSize, {
  padding: string
  fontSize: number
  lineHeight: string
  radius: number
  gap: number
  weight: number
}> = {
  sm: { padding: '3px 12px', fontSize: fontSizes.sm, lineHeight: '18px', radius: 4, gap: 8, weight: 500 },
  lg: { padding: '8px 22px', fontSize: fontSizes.lg, lineHeight: '22px', radius: 4, gap: 10, weight: 600 },
}

// ChoicePills is the shared "pick one of these" control: a row of mutually
// exclusive chips. Selected chips carry the accent border, a chip fill and a
// heavier label; the same component serves the compact form rows (sm) and the
// dialog-heading choice (lg) so both look like the same control at two sizes.
export default function ChoicePills<T extends string>({
  value,
  options,
  onChange,
  size = 'sm',
  stretch = false,
  style,
}: ChoicePillsProps<T>) {
  const { colors } = useTheme()
  const m = METRICS[size]

  return (
    <div
      role="radiogroup"
      style={{ display: 'flex', alignItems: 'stretch', gap: m.gap, ...style }}
    >
      {options.map((opt) => {
        const active = opt.value === value
        return (
          <span
            key={opt.value}
            role="radio"
            aria-checked={active}
            title={opt.title}
            onClick={() => onChange(opt.value)}
            className="btn-hover"
            style={{
              flex: stretch ? '1 1 0' : '0 0 auto',
              cursor: 'pointer',
              userSelect: 'none',
              textAlign: 'center',
              whiteSpace: 'nowrap',
              border: '1px solid ' + (active ? colors.accent : colors.border),
              borderRadius: m.radius,
              padding: m.padding,
              fontSize: m.fontSize,
              lineHeight: m.lineHeight,
              fontWeight: active ? m.weight : 400,
              color: active ? colors.accent : colors.textDim,
              background: active ? colors.selectedBg : undefined,
              transition: 'border-color 0.12s, color 0.12s, background 0.12s',
            }}
          >
            {opt.label}
          </span>
        )
      })}
    </div>
  )
}
