import { type ReactNode } from 'react'
import { useTheme, fontSizes } from '../theme'

// A segmented switch: two or more mutually exclusive options joined into one
// control, with the current one filled. It exists so a mode switch cannot be
// mistaken for the standalone buttons beside it — separate outlined pills read
// as "actions", one frame with internal dividers reads as "one choice, several
// values". Every such group in the app goes through this component.
export interface SegmentedOption<T extends string> {
  value: T
  label: ReactNode
  title?: string
}

export type SegmentedSize = 'xs' | 'sm' | 'md' | 'lg'

const METRICS: Record<SegmentedSize, { height: number; padding: string; fontSize: number }> = {
  xs: { height: 22, padding: '0 8px', fontSize: fontSizes.xs },
  sm: { height: 26, padding: '0 12px', fontSize: fontSizes.sm },
  md: { height: 30, padding: '0 14px', fontSize: fontSizes.md },
  lg: { height: 34, padding: '0 18px', fontSize: fontSizes.md },
}

export default function SegmentedControl<T extends string>({ value, options, onChange, ariaLabel, size = 'sm', fill = false, tone = 'subtle', style }: {
  value: T
  options: ReadonlyArray<SegmentedOption<T>>
  onChange: (v: T) => void
  ariaLabel?: string
  size?: SegmentedSize
  // Segments share the row's width equally instead of hugging their labels.
  fill?: boolean
  // subtle: the chosen segment takes a chip fill and the accent label.
  // solid: it takes the accent fill (a compact "current step" readout).
  tone?: 'subtle' | 'solid'
  style?: React.CSSProperties
}) {
  const { colors } = useTheme()
  const m = METRICS[size]
  return (
    <div
      role="tablist"
      aria-label={ariaLabel}
      style={{
        display: 'flex',
        alignItems: 'stretch',
        flexShrink: 0,
        width: fill ? '100%' : undefined,
        height: m.height,
        // A track of its own, not a frame on the page: the group reads as one
        // inset control and the chosen segment as the raised part of it.
        background: colors.inputBg,
        border: '1px solid ' + colors.border,
        borderRadius: 4,
        overflow: 'hidden',
        boxSizing: 'border-box',
        ...style,
      }}
    >
      {options.map((o, i) => {
        const on = o.value === value
        return (
          <span
            key={o.value}
            role="tab"
            aria-selected={on}
            title={o.title}
            onClick={() => onChange(o.value)}
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              justifyContent: 'center',
              flex: fill ? '1 1 0' : undefined,
              minWidth: 0,
              padding: m.padding,
              cursor: 'pointer',
              userSelect: 'none',
              whiteSpace: 'nowrap',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              fontSize: m.fontSize,
              color: on ? (tone === 'solid' ? '#fff' : colors.accent) : colors.textDim,
              background: on ? (tone === 'solid' ? colors.accent : colors.accentBg) : 'transparent',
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
