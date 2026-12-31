// One small chevron control, shared by every "fold this away" affordance: the
// sidebar's edge collapse strip and the composer's height toggle. They used to
// be two different objects (a filled triangle vs. a drawn polyline) at two
// different sizes with two different hover stories; this keeps them identical:
// same box, same background, same hover.
import { useState, type CSSProperties, type MouseEvent, type ReactNode } from 'react'
import { useTheme } from '../../theme'

export type ChevronDirection = 'left' | 'right' | 'up' | 'down'

// The grip's box: a long thin pill along an edge. Every edge control -- the
// fold chevrons, the swap marks, the split handle -- takes these, whether it
// is a ChevronButton or (the sidebar's swap mark) its own span.
export const GRIP_LENGTH = 26
export const GRIP_THICKNESS = 13

const PATHS: Record<ChevronDirection, string> = {
  left: 'M7.5 2.5 4 6l3.5 3.5',
  right: 'M4.5 2.5 8 6l-3.5 3.5',
  up: 'M2.5 7.5 6 4l3.5 3.5',
  down: 'M2.5 4.5 6 8l3.5-3.5',
}

export default function ChevronButton({ direction = 'right', onClick, title, width = GRIP_LENGTH, height = GRIP_THICKNESS, halo, style, onMouseDown, glyph }: {
  direction?: ChevronDirection
  onClick: (e: MouseEvent<HTMLButtonElement>) => void
  title?: string
  // The same flat pill as the section-swap grip, laid along its edge: 26x16
  // when horizontal (composer), 16x26 when vertical (sidebar divider).
  width?: number
  height?: number
  // Opaque ring painted around the button, for a control that sits over
  // scrolling content (the composer's scrollbar): pass the surface colour it
  // covers so the thumb cannot show through the corners.
  halo?: string
  style?: CSSProperties
  onMouseDown?: (e: MouseEvent) => void
  // What sits inside the pill. Omitted, it is the chevron; the split divider
  // passes three dots but keeps the identical box.
  glyph?: ReactNode
}) {
  const { colors } = useTheme()
  const [hover, setHover] = useState(false)
  return (
    <button
      onClick={onClick}
      onMouseDown={onMouseDown}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      title={title}
      aria-label={title}
      style={{
        width,
        height,
        padding: 0,
        flexShrink: 0,
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        background: hover ? colors.bgLighter : colors.bgLight,
        border: '1px solid ' + (hover ? colors.textDim : colors.border),
        borderRadius: 'var(--niq-control-radius)',
        color: hover ? colors.textMuted : colors.textDim,
        cursor: 'pointer',
        userSelect: 'none',
        transition: 'background 0.15s, border-color 0.15s, color 0.15s',
        ...(halo ? { boxShadow: '0 0 0 3px ' + halo } : null),
        ...style,
      }}
    >
      {glyph ?? (
        <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
          <path
            d={PATHS[direction]}
            stroke="currentColor"
            strokeWidth="1.4"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      )}
    </button>
  )
}
