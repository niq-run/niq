// One split action for full screen: the main segment opens app-level full
// screen and the arrow opens the split-pane option. It follows the composer's
// send/mode control: one outer frame, an explicit 1px hairline between the
// halves, and only the outer corners rounded.
import type { CSSProperties, MouseEvent } from 'react'
import { fontSizes, type Palette } from '../../theme'

interface FullscreenSplitButtonProps {
  colors: Palette
  label: string
  title: string
  menuTitle: string
  menuOpen: boolean
  onPrimary: (e: MouseEvent<HTMLButtonElement>) => void
  onToggleMenu: (e: MouseEvent<HTMLButtonElement>) => void
  style?: CSSProperties
}

export default function FullscreenSplitButton({ colors, label, title, menuTitle, menuOpen, onPrimary, onToggleMenu, style }: FullscreenSplitButtonProps) {
  const segment: CSSProperties = {
    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
    height: '100%', margin: 0, border: 'none', padding: 0,
    background: 'var(--btn-bg, transparent)', color: colors.textDim,
    fontFamily: 'inherit', fontSize: fontSizes.xs, lineHeight: 1,
    whiteSpace: 'nowrap', cursor: 'pointer', flexShrink: 0,
  }
  return (
    <span
      style={{
        display: 'inline-flex', alignItems: 'stretch', flexShrink: 0,
        boxSizing: 'border-box', height: 24,
        border: '1px solid ' + colors.border, borderRadius: 4,
        overflow: 'hidden', ...style,
      }}
    >
      <button
        type="button"
        className="btn-hover"
        onClick={onPrimary}
        title={title}
        style={{ ...segment, padding: '0 8px' }}
      >
        {label}
      </button>
      <span aria-hidden="true" style={{ width: 1, flexShrink: 0, alignSelf: 'stretch', background: colors.border }} />
      <button
        type="button"
        className="btn-hover"
        data-fullscreen-menu=""
        aria-haspopup="menu"
        aria-expanded={menuOpen}
        onMouseDown={(e) => e.stopPropagation()}
        onClick={onToggleMenu}
        title={menuTitle}
        style={{
          ...segment, width: 22,
          background: menuOpen ? colors.bgLight : 'var(--btn-bg, transparent)',
          color: menuOpen ? colors.text : colors.textDim,
        }}
      >
        <svg width="8" height="8" viewBox="0 0 8 8" fill="none" aria-hidden="true" style={{ display: 'block' }}>
          <path d="M1.5 2.75 4 5.25l2.5-2.5" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </button>
    </span>
  )
}
