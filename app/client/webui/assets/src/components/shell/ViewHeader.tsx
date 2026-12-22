import type { CSSProperties, ReactNode } from 'react'
import { useTheme, fontSizes, VIEW_HEADER_HEIGHT, withAlphaColor } from '../../theme'
import SidebarRevealButton, { useSidebarReveal } from './SidebarReveal'
import ViewBackButton from './ViewBack'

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
export default function ViewHeader({ title, count, after, right, center, leading, contentWidth, accent, hideSidebarReveal }: {
  title: ReactNode
  count?: number
  after?: ReactNode
  right?: ReactNode
  // Overlaid in the header's middle without taking part in the row layout, so
  // showing a transient indicator (e.g. loading older history) never shifts the
  // title/actions or changes the header's height.
  center?: ReactNode
  leading?: ReactNode
  contentWidth?: string
  accent?: boolean
  // Drop the automatic "show sidebar" button. In a split, the two panes sit
  // side by side and one reveal is enough: the right pane passes this.
  hideSidebarReveal?: boolean
}) {
  const { colors, background } = useTheme()
  // The header keeps its own original canvas background (not transparent over
  // a background image); when an app-wide background image is on, its alpha
  // follows the sidebar's independent background transparency so the two
  // surfaces reveal the image together.
  const headerBg = withAlphaColor(
    colors.bg,
    background.enabled !== false && background.image && background.scope === 'app' ? background.sidebarOpacity : 1,
  )
  // Every page header gets the "show sidebar" button from the shared context
  // whenever the desktop sidebar is hidden; a caller can still override the
  // leading slot explicitly.
  const reveal = useSidebarReveal()
  const lead = leading ?? (reveal.hidden && !hideSidebarReveal ? <SidebarRevealButton onClick={reveal.show} /> : null)
  const row: CSSProperties = { display: 'flex', alignItems: 'center', gap: 10, height: '100%', minWidth: 0 }
  // The leading button comes and goes with the sidebar, so the title's left
  // inset and the button itself move on the sidebar's own slide instead of
  // jumping: the title glides over as the panel folds away (and back).
  const SLIDE = '220ms cubic-bezier(0.4, 0, 0.2, 1)'
  return (
    <div data-view-header="" style={{
      position: 'relative',
      height: VIEW_HEADER_HEIGHT, flexShrink: 0, boxSizing: 'border-box',
      background: headerBg,
      borderBottom: '1px solid ' + (accent ? colors.accent : colors.border),
      fontSize: fontSizes.xl + 2, color: colors.text,
      // The same gutters as the talk scroller and composer, plus room for the
      // leading button so the title never sits under it.
      padding: `0 24px 0 ${lead ? 48 : 24}px`,
      transition: `padding-left ${SLIDE}`,
    }}>
      <div style={{
        position: 'absolute', left: 10, top: 0, height: '100%',
        display: 'flex', alignItems: 'center', zIndex: 1,
        opacity: lead ? 1 : 0,
        transform: lead ? 'none' : 'translateX(-6px)',
        transition: `opacity ${SLIDE}, transform ${SLIDE}`,
        pointerEvents: lead ? undefined : 'none',
      }}>
        {lead}
      </div>
      <div style={contentWidth ? { ...row, width: '100%', maxWidth: contentWidth, margin: '0 auto' } : row}>
        <ViewBackButton />
        <strong style={{ fontWeight: 600, flexShrink: 0 }}>{title}</strong>
        {count !== undefined && <span style={{ color: colors.textMuted, fontSize: fontSizes.md }}>({count})</span>}
        {after}
        <span style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>{right}</span>
      </div>
      {center != null && (
        <div style={{
          position: 'absolute', inset: 0, display: 'flex', alignItems: 'center', justifyContent: 'center',
          color: colors.textDimmed, pointerEvents: 'none',
        }}>
          {center}
        </div>
      )}
    </div>
  )
}
