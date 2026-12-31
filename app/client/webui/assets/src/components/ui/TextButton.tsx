import type { CSSProperties, MouseEvent, ReactNode } from 'react'
import { fontSizes, useTheme } from '../../theme'

interface TextButtonProps {
  children: ReactNode
  onClick?: (e: MouseEvent<HTMLSpanElement>) => void
  title?: string
  // default: the quiet action tone (dim, brightens on hover). accent: the
  // action colour itself. dim: the quietest, for secondary links.
  tone?: 'default' | 'accent' | 'dim'
  size?: 'xs' | 'sm' | 'md'
  // band: the 24px hover band used by header/row text controls (the same
  // footprint as the view-settings trigger), instead of a tight inline link.
  band?: boolean
  disabled?: boolean
  style?: CSSProperties
}

// TextButton is the app's borderless action: a word that paints the shared hover
// band instead of carrying a frame. Copy, full screen, refresh, the jump into a
// worker's model tab — the small actions that would turn a card into a toolbar
// if each drew its own box. One component keeps their size, padding and hover in
// step; a caller that needs a different rhythm passes `style`.
export default function TextButton({ children, onClick, title, tone = 'default', size = 'sm', band = false, disabled = false, style }: TextButtonProps) {
  const { colors } = useTheme()
  const color = tone === 'accent' ? colors.accent : tone === 'dim' ? colors.textDimmed : colors.textDim
  return (
    <span
      role="button"
      aria-disabled={disabled || undefined}
      onClick={disabled ? undefined : onClick}
      title={title}
      className={disabled ? undefined : 'btn-hover'}
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: 4,
        cursor: disabled ? 'default' : 'pointer',
        userSelect: 'none',
        whiteSpace: 'nowrap',
        fontSize: size === 'xs' ? fontSizes.xs : size === 'md' ? fontSizes.md : fontSizes.sm,
        color: disabled ? colors.textDimmed : color,
        borderRadius: 'var(--niq-control-radius)',
        ...(band ? { height: 24, padding: '0 8px' } : { padding: '1px 6px' }),
        opacity: disabled ? 0.6 : 1,
        ...style,
      }}
    >
      {children}
    </span>
  )
}
