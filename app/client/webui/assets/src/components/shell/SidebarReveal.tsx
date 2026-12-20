import { createContext, useContext, type CSSProperties } from 'react'
import { useTheme } from '../../theme'
import { useI18n } from '../../i18n'

// The desktop sidebar can be hidden (the logo hides it), and every page
// header needs the one way back. App provides whether the sidebar is hidden
// and how to show it; ViewHeader (and the embedded onboarding band) renders
// the shared button from it, so no page has to remember to pass it down.
export interface SidebarRevealState {
  hidden: boolean
  show: () => void
}

export const SidebarRevealContext = createContext<SidebarRevealState>({ hidden: false, show: () => {} })

export function useSidebarReveal(): SidebarRevealState {
  return useContext(SidebarRevealContext)
}

// Drawn icon: a panel with a left rail, not a glyph (the font's arrow glyphs
// sit off-centre next to the title).
export default function SidebarRevealButton({ onClick, style }: { onClick: () => void; style?: CSSProperties }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  return (
    <span
      role="button"
      aria-label={t('sidebar.show')}
      className="btn-hover"
      onClick={onClick}
      title={t('sidebar.show')}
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
