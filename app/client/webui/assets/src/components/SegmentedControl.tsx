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

export default function SegmentedControl<T extends string>({ value, options, onChange, ariaLabel, size = 'sm', fill = false, tone = 'subtle', pad, style }: {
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
  // Horizontal padding of each segment; the per-size default is roomy, a
  // full-width row of four labels needs it tighter.
  pad?: string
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
        // inset control. The frame is an inset ring rather than a border, so the
        // chosen segment's accent ring lands on the same 1px line instead of
        // stacking into a double edge.
        background: colors.trackBg,
        boxShadow: 'inset 0 0 0 1px ' + colors.borderLight,
        borderRadius: 4,
        overflow: 'hidden',
        boxSizing: 'border-box',
        ...style,
      }}
    >
      {options.map((o, i) => {
        const on = o.value === value
        // The end segments follow the frame's corner, so the accent ring on a
        // chosen end piece curves with it instead of squaring off inside it.
        const radius = options.length === 1
          ? 3
          : i === 0
            ? '3px 0 0 3px'
            : i === options.length - 1
              ? '0 3px 3px 0'
              : 0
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
              padding: pad ?? m.padding,
              borderRadius: radius,
              cursor: 'pointer',
              userSelect: 'none',
              whiteSpace: 'nowrap',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              fontSize: m.fontSize,
              color: on ? (tone === 'solid' ? '#fff' : colors.accent) : colors.textDim,
              background: on ? (tone === 'solid' ? colors.accent : colors.selectedBg) : 'transparent',
              // The chosen segment is outlined in the accent, like the mode
              // cards beside it. Inset, so it cannot move its neighbours.
              boxShadow: on && tone !== 'solid' ? 'inset 0 0 0 1px ' + colors.accent : undefined,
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
