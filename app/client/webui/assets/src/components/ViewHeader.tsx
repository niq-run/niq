import type { CSSProperties, ReactNode } from 'react'
import { useTheme, fontSizes, VIEW_HEADER_HEIGHT } from '../theme'

// Height aligned with the sidebar logo area (16px sidebar padding + 36px
// logo + 4px margin): every view's bottom border sits on the same line as
// the logo area's bottom edge.
// ViewHeader is the shared page header for the main-area views: fixed height,
// text vertically centered, bottom border on the logo line, unified title
// size (talk header size + 2). `after` renders immediately right of the title
// (a status pill), `right` holds the row's action pills at the far edge.
//
// `leading` is pinned to the header's FAR LEFT (absolute), independent of
// centring — a "show sidebar" button lives there. `contentWidth` (centred view)
// caps the title/action row to that width and centres it, so they align to the
// centred conversation column's edges instead of the screen edges.
export default function ViewHeader({ title, count, after, right, leading, contentWidth }: {
  title: string
  count?: number
  after?: ReactNode
  right?: ReactNode
  leading?: ReactNode
  contentWidth?: string
}) {
  const { colors } = useTheme()
  const row: CSSProperties = { display: 'flex', alignItems: 'center', gap: 10, height: '100%', minWidth: 0 }
  return (
    <div style={{
      position: 'relative',
      height: VIEW_HEADER_HEIGHT, flexShrink: 0, boxSizing: 'border-box',
      borderBottom: '1px solid ' + colors.border,
      fontSize: fontSizes.xl + 2, color: colors.text,
      // Centred: no side padding so the capped row lines up with the
      // conversation column exactly. Otherwise the classic 24px gutters, plus
      // room for the leading button so the title never sits under it.
      padding: contentWidth ? 0 : (leading ? '0 24px 0 48px' : '0 24px'),
    }}>
      {leading && (
        <div style={{ position: 'absolute', left: 10, top: 0, height: '100%', display: 'flex', alignItems: 'center', zIndex: 1 }}>
          {leading}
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
