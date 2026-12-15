import type { CSSProperties, ReactNode } from 'react'
import { useTheme, fontSizes, VIEW_HEADER_HEIGHT } from '../theme'
import SidebarRevealButton, { useSidebarReveal } from './SidebarReveal'

// Height aligned with the sidebar logo area (16px sidebar padding + 36px
// logo + 4px margin): every view's bottom border sits on the same line as
// the logo area's bottom edge.
// ViewHeader is the shared page header for the main-area views: fixed height,
// text vertically centered, bottom border on the logo line, unified title
// size (talk header size + 2). `after` renders immediately right of the title
// (a status pill), `right` holds the row's action pills at the far edge.
//
// `leading` is pinned to the header's FAR LEFT (absolute), independent of
// centring — a "show sidebar" button lives there. `contentWidth` caps the
// title/action row to that width and centres it, so they align to the
// conversation column's edges instead of the screen edges. The header keeps the
// same side gutters as the conversation scroller: a percentage cap must be
// measured against the same inner width, or the two columns drift apart.
// `accent` paints the header's own bottom border in the theme accent instead
// of the neutral divider -- the same 1px line, just coloured: in a split view
// it marks which pane the sidebar and the composer are acting on.
export default function ViewHeader({ title, count, after, right, leading, contentWidth, accent }: {
  title: ReactNode
  count?: number
  after?: ReactNode
  right?: ReactNode
  leading?: ReactNode
  contentWidth?: string
  accent?: boolean
}) {
  const { colors } = useTheme()
  // Every page header gets the "show sidebar" button from the shared context
  // whenever the desktop sidebar is hidden; a caller can still override the
  // leading slot explicitly.
  const reveal = useSidebarReveal()
  const lead = leading ?? (reveal.hidden ? <SidebarRevealButton onClick={reveal.show} /> : null)
  const row: CSSProperties = { display: 'flex', alignItems: 'center', gap: 10, height: '100%', minWidth: 0 }
  return (
    <div style={{
      position: 'relative',
      height: VIEW_HEADER_HEIGHT, flexShrink: 0, boxSizing: 'border-box',
      borderBottom: '1px solid ' + (accent ? colors.accent : colors.border),
      fontSize: fontSizes.xl + 2, color: colors.text,
      // The same gutters as the talk scroller and composer, plus room for the
      // leading button so the title never sits under it.
      padding: lead ? '0 24px 0 48px' : '0 24px',
    }}>
      {lead && (
        <div style={{ position: 'absolute', left: 10, top: 0, height: '100%', display: 'flex', alignItems: 'center', zIndex: 1 }}>
          {lead}
        </div>
      )}
      <div style={contentWidth ? { ...row, width: '100%', maxWidth: contentWidth, margin: '0 auto' } : row}>
        <strong style={{ fontWeight: 600, flexShrink: 0 }}>{title}</strong>
        {count !== undefined && <span style={{ color: colors.textMuted, fontSize: fontSizes.md }}>({count})</span>}
        {after}
        <span style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>{right}</span>
      </div>
    </div>
  )
}
