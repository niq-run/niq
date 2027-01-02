import { type ReactNode } from 'react'
import { useTheme, fontSizes } from '../../theme'

// A segmented switch: two or more mutually exclusive options joined into one
// control, with the current one filled. It exists so a mode switch cannot be
// mistaken for the standalone buttons beside it — separate outlined pills read
// as "actions", one frame with internal dividers reads as "one choice, several
// values". Every such group in the app goes through this component.
export interface SegmentedOption<T extends string> {
  value: T
  label: ReactNode
  title?: string
  // Individual segments may be unavailable (the rest of the control still
  // works), e.g. a texture tab on a scheme without a texture.
  disabled?: boolean
}

export type SegmentedSize = 'xs' | 'sm' | 'md' | 'lg'

const METRICS: Record<SegmentedSize, { height: number; padding: string; fontSize: number }> = {
  xs: { height: 22, padding: '0 8px', fontSize: fontSizes.xs },
  sm: { height: 26, padding: '0 12px', fontSize: fontSizes.sm },
  md: { height: 30, padding: '0 14px', fontSize: fontSizes.md },
  lg: { height: 34, padding: '0 18px', fontSize: fontSizes.md },
}

export default function SegmentedControl<T extends string>({ value, options, onChange, ariaLabel, size = 'sm', fill = false, tone = 'subtle', pad, wrap = false, style, disabled = false }: {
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
  // Let the segments flow onto more than one line (a variable-length list of
  // choices, as the send-event form's event types are). Each segment then keeps
  // its own corner instead of collapsing shared edges, since there is no single
  // left-to-right run any more.
  wrap?: boolean
  style?: React.CSSProperties
  // A read-only readout: the chosen segment keeps the selected styling, clicks
  // do nothing. Used where a value is shown with the same geometry as when it
  // is edited.
  disabled?: boolean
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
        height: wrap ? undefined : m.height,
        flexWrap: wrap ? 'wrap' : undefined,
        gap: wrap ? 4 : undefined,
        // No frame of its own: each segment carries its border, and adjacent
        // borders are collapsed with a -1px margin. That way the shared edge is
        // one line, and the chosen segment's accent border replaces it outright
        // instead of drawing a second line inside the frame.
        ...style,
      }}
    >
      {options.map((o, i) => {
        const on = o.value === value
        const off = disabled || !!o.disabled
        // The end segments follow the frame's corner, so the accent ring on a
        // chosen end piece curves with it instead of squaring off inside it.
        const radius = wrap || options.length === 1
          ? 4
          : i === 0
            ? '4px 0 0 4px'
            : i === options.length - 1
              ? '0 4px 4px 0'
              : 0
        return (
          <span
            key={o.value}
            role="tab"
            className={off ? undefined : 'seg-tint'}
            aria-selected={on}
            aria-disabled={off || undefined}
            title={o.title}
            onClick={off ? undefined : () => onChange(o.value)}
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              justifyContent: 'center',
              flex: fill ? '1 1 0' : undefined,
              minWidth: 0,
              padding: pad ?? m.padding,
              height: wrap ? m.height : undefined,
              position: 'relative',
              // Collapse the shared border with the previous segment.
              marginLeft: wrap || i === 0 ? undefined : -1,
              border: '1px solid ' + (on ? colors.accent : colors.borderLight),
              borderRadius: radius,
              // The chosen one wins the shared edge.
              zIndex: on ? 1 : 0,
              background: on ? (tone === 'solid' ? colors.accent : colors.selectedBg) : colors.trackBg,
              boxSizing: 'border-box',
              cursor: off ? 'default' : 'pointer',
              opacity: o.disabled && !disabled ? 0.45 : 1,
              userSelect: 'none',
              whiteSpace: 'nowrap',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              fontSize: m.fontSize,
              color: on ? (tone === 'solid' ? colors.onAccent : colors.accent) : colors.textDim,
              transition: 'background 0.12s, color 0.12s, border-color 0.12s',
            }}
          >
            {o.label}
          </span>
        )
      })}
    </div>
  )
}
