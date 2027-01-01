import { useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { useTheme, fontSizes, viewHeaderHeight, withAlphaColor, SIDEBAR_SLIDE_MS, SIDEBAR_SLIDE_EASE } from '../../theme'
import { isMacOS } from '../../shortcuts'
import { isMacDesktopApp } from '../../services/desktop'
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
// `accent` paints the header's own bottom border in the sidebar highlight
// colour instead of the neutral divider -- the same 1px line, just coloured:
// in a split view it matches the active sidebar row and marks which pane the
// sidebar and the composer are acting on.
export default function ViewHeader({ title, count, after, right, center, leading, contentWidth, accent, hideSidebarReveal }: {
  title: ReactNode
  count?: number
  after?: ReactNode
  // A render function receives the inner row width so a view can fold its
  // header actions into an overflow menu when the pane becomes narrow.
  right?: ReactNode | ((rowWidth: number) => ReactNode)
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
  const macChrome = isMacOS()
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
  // macOS compact chrome owns a single persistent toggle rendered by App; the
  // old in-header reveal button remains for other platforms.
  const autoLead = reveal.hidden && !hideSidebarReveal && !macChrome
    ? <SidebarRevealButton onClick={reveal.show} />
    : null
  const lead = leading ?? autoLead
  // Sidebar-folded layout for the compact macOS chrome: the traffic lights and
  // persistent toggle occupy the left edge (only on the left/main header, never
  // the right split pane), so reserve their space and let it transition with
  // the sidebar slide.
  const macCollapsed = macChrome && reveal.folded && !hideSidebarReveal
  // The macOS desktop shell overlays native traffic lights on the window's
  // top-left; when the sidebar is folded they sit over this header, so leave
  // room for them before the persistent toggle and title.
  const nativeMacControls = macCollapsed && isMacDesktopApp()
  const leadLeft = nativeMacControls ? 90 : 10
  // The button's 36px hover box (90..126) and the title's 6px left hover bleed
  // meet at 126 without overlapping when the title text starts at 132.
  const requiredPadLeft = nativeMacControls ? 132 : macCollapsed ? 48 : (lead ? 48 : 24)
  const headerRef = useRef<HTMLDivElement>(null)
  const [headerWidth, setHeaderWidth] = useState(0)
  useLayoutEffect(() => {
    const el = headerRef.current
    if (!el) return
    const measure = () => setHeaderWidth(prev => (prev === el.clientWidth ? prev : el.clientWidth))
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  // A centered fixed-width row has its own left margin. Only grow the header's
  // left padding when the folded toggle would actually overlap that row; when
  // there is enough room the title keeps its column alignment instead of being
  // pushed right and leaving an extra blank gap next to the toggle.
  let headerPadLeft = requiredPadLeft
  if (macChrome && macCollapsed && headerWidth > 0 && contentWidth) {
    const px = /^(\d+(?:\.\d+)?)px$/.exec(contentWidth.trim())
    if (px) {
      const column = parseFloat(px[1])
      const naturalLeft = Math.max(24, (headerWidth - column) / 2)
      if (naturalLeft >= requiredPadLeft) {
        headerPadLeft = 24
      } else if (headerWidth - requiredPadLeft - 24 >= column) {
        headerPadLeft = Math.max(24, 2 * requiredPadLeft - headerWidth + 24 + column)
      }
    }
  }
  const row: CSSProperties = { display: 'flex', alignItems: 'center', gap: 10, height: '100%', minWidth: 0 }
  let rowWidth = Math.max(0, headerWidth - headerPadLeft - 24)
  if (contentWidth) {
    const px = /^(\d+(?:\.\d+)?)px$/.exec(contentWidth.trim())
    if (px) rowWidth = Math.min(rowWidth, parseFloat(px[1]))
  }
  const renderedRight = typeof right === 'function' ? right(rowWidth) : right
  // The title takes every pixel available before the fixed action group, and
  // only clips when it would otherwise run into those controls. A flex container
  // here (instead of a plain block wrapping an inline-flex title) avoids
  // WebKit resolving percentage max-widths against a shrink-to-fit width and
  // collapsing long titles to their min-content width.
  const titleSlotStyle: CSSProperties = { fontWeight: 600, display: 'flex', alignItems: 'center', flex: '0 1 auto', minWidth: 0 }
  // The leading button comes and goes with the sidebar, so the title's left
  // inset and the button itself move on the sidebar's own slide instead of
  // jumping: the title glides over as the panel folds away (and back).
  const SLIDE = `${SIDEBAR_SLIDE_MS}ms ${SIDEBAR_SLIDE_EASE}`
  return (
    <div
      ref={headerRef}
      data-view-header=""
      {...(isMacDesktopApp() ? { 'data-tauri-drag-region': '' } : {})}
      style={{
      position: 'relative',
      height: viewHeaderHeight(), flexShrink: 0, boxSizing: 'border-box',
      background: headerBg,
      borderBottom: '1px solid ' + (accent ? colors.sidebarAccent : colors.border),
      fontSize: macChrome ? fontSizes.lg : fontSizes.xl + 2, color: colors.text,
      // The same gutters as the talk scroller and composer, plus room for the
      // leading button (and the folded-sidebar traffic lights on macOS) so the
      // title never sits under them.
      padding: `0 24px 0 ${headerPadLeft}px`,
      transition: `padding-left ${SLIDE}`,
    }}>
      <div style={{
        position: 'absolute', left: leadLeft, top: 0, height: '100%',
        display: 'flex', alignItems: 'center', zIndex: 1,
        opacity: lead ? 1 : 0,
        transform: lead ? 'none' : 'translateX(-6px)',
        transition: `left ${SLIDE}, opacity ${SLIDE}, transform ${SLIDE}`,
        pointerEvents: lead ? undefined : 'none',
      }}>
        {lead}
      </div>
      <div
        {...(isMacDesktopApp() ? { 'data-tauri-drag-region': '' } : {})}
        style={contentWidth ? { ...row, width: '100%', maxWidth: contentWidth, margin: '0 auto' } : row}
      >
        <ViewBackButton />
        <strong style={titleSlotStyle}>{title}</strong>
        {count !== undefined && <span style={{ color: colors.textMuted, fontSize: macChrome ? fontSizes.sm : fontSizes.md, flexShrink: 0 }}>({count})</span>}
        {after}
        <span style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, flexShrink: 0 }}>{renderedRight}</span>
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
