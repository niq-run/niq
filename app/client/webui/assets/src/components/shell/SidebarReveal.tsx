import { createContext, useContext, type CSSProperties } from 'react'
import { useTheme } from '../../theme'
import { useI18n } from '../../i18n'

// The desktop sidebar can be hidden (the logo hides it), and every page
// header needs the one way back. App provides whether the sidebar is hidden
// and how to show it; ViewHeader (and the embedded onboarding band) renders
// the shared button from it, so no page has to remember to pass it down.
export interface SidebarRevealState {
  hidden: boolean
  // True while the panel is visually folded/folding (including the short
  // mount delay before it starts sliding back in), so chrome that moves with
  // the sidebar starts and finishes on the same frame as the slide.
  folded: boolean
  show: () => void
}

export const SidebarRevealContext = createContext<SidebarRevealState>({ hidden: false, folded: false, show: () => {} })

export function useSidebarReveal(): SidebarRevealState {
  return useContext(SidebarRevealContext)
}

// Drawn icon: a panel with a left rail, not a glyph (the font's arrow glyphs
// sit off-centre next to the title).
export default function SidebarRevealButton({ onClick, style, label }: { onClick: () => void; style?: CSSProperties; label?: string }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const title = label ?? t('sidebar.show')
  return (
    <span
      role="button"
      aria-label={title}
      className="btn-hover"
      onClick={onClick}
      title={title}
      style={{
        cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
        padding: '4px 10px', borderRadius: 4, ...style,
      }}
    >
      <span style={{ position: 'relative', width: 16, height: 12, borderRadius: 2, background: colors.textDimmed }}>
        <span style={{ position: 'absolute', left: 3, top: 0, bottom: 0, width: 2, background: colors.bg }} />
      </span>
    </span>
  )
}
