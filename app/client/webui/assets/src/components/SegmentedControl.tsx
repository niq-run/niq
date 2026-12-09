import { type ReactNode } from 'react'
import { useTheme, fontSizes } from '../theme'

// A segmented switch: two or more options joined into one control, with the
// current one filled. It exists so a mode switch cannot be mistaken for the
// standalone buttons beside it — separate outlined pills read as "actions",
// one frame with internal dividers reads as "one choice, several values".
export interface SegmentedOption<T extends string> {
  value: T
  label: ReactNode
}

export default function SegmentedControl<T extends string>({ value, options, onChange, ariaLabel, height = 26 }: {
  value: T
  options: ReadonlyArray<SegmentedOption<T>>
  onChange: (v: T) => void
  ariaLabel?: string
  height?: number
}) {
  const { colors } = useTheme()
  return (
    <div
      role="tablist"
      aria-label={ariaLabel}
      style={{
        display: 'inline-flex',
        alignItems: 'stretch',
        flexShrink: 0,
        height,
        // The frame is drawn once for the whole group; the dividers below are
        // the only internal lines.
        border: '1px solid ' + colors.border,
        borderRadius: 4,
        overflow: 'hidden',
        boxSizing: 'border-box',
      }}
    >
      {options.map((o, i) => {
        const on = o.value === value
        return (
          <span
            key={o.value}
            role="tab"
            aria-selected={on}
            onClick={() => onChange(o.value)}
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              padding: '0 12px',
              cursor: 'pointer',
              userSelect: 'none',
              whiteSpace: 'nowrap',
              fontSize: fontSizes.sm,
              color: on ? colors.accent : colors.textDim,
              background: on ? colors.bgChip : 'transparent',
              // A divider before every segment but the first: the group reads as
              // one bar rather than as neighbouring pills.
              borderLeft: i === 0 ? undefined : '1px solid ' + colors.border,
              transition: 'background 0.12s, color 0.12s',
            }}
          >
            {o.label}
          </span>
        )
      })}
    </div>
  )
}
