// CheckBox: the one tick box used across the WebUI (worker rows, pickers,
// provider options, dropdowns). The mark is two borders rotated 45°, drawn in
// the theme's on-accent colour so it stays legible on any accent (DesertEx's
// light yellow gets a dark tick, a dark blue a light one).
import type { CSSProperties } from 'react'
import { useTheme } from '../theme'

export default function CheckBox({ active, size = 13, style, accent, border }: {
  active: boolean
  size?: number
  style?: CSSProperties
  // The checked / unchecked frame colours; the palette's by default.
  accent?: string
  border?: string
}) {
  const { colors } = useTheme()
  const fill = accent ?? colors.accent
  return (
    <span
      aria-hidden="true"
      style={{
        width: size,
        height: size,
        flexShrink: 0,
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        boxSizing: 'border-box',
        border: '1px solid ' + (active ? fill : (border ?? colors.border)),
        borderRadius: 4,
        background: active ? fill : 'transparent',
        ...style,
      }}
    >
      {active && (
        <span
          style={{
            display: 'inline-block',
            width: size * 0.38,
            height: size * 0.72,
            // The long and short edges of a box, rotated -- the classic
            // border-only checkmark. Border colour and width are set
            // separately (not via the `border` shorthand) so the width
            // cannot be reset by the shorthand's own default.
            borderStyle: 'solid',
            borderColor: colors.onAccent,
            borderWidth: '0 2px 2px 0',
            transform: 'rotate(45deg)',
            marginTop: -2,
          }}
        />
      )}
    </span>
  )
}
