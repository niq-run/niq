import type { CSSProperties, ReactNode } from 'react'
import { fontSizes, type Palette } from '../../theme'

// Small presentational pieces shared by the MCP roster and its detail panel.
// They live here so the two views agree on button/chip/section styling.

export const monoFont = 'ui-monospace, SFMono-Regular, Menlo, monospace'

export function errText(e: unknown): string {
  return (e as Error)?.message || String(e)
}

// Chip is a small labelled token: a value badge, or a selectable pill while
// editing (onClick present).
export function Chip({
  children,
  colors,
  active,
  onClick,
}: {
  children: ReactNode
  colors: Palette
  active?: boolean
  onClick?: () => void
}) {
  return (
    <span
      onClick={onClick}
      className={onClick ? 'btn-hover' : undefined}
      style={{
        display: 'inline-block',
        padding: '0 6px',
        borderRadius: 4,
        fontSize: fontSizes.xs,
        lineHeight: '18px',
        color: active ? colors.accent : colors.textDim,
        cursor: onClick ? 'pointer' : 'default',
        background: active ? colors.bg : colors.bgLight,
        border: '1px solid ' + (active ? colors.accent : colors.detailBorder),
        whiteSpace: 'nowrap',
        userSelect: 'none',
      }}
    >
      {children}
    </span>
  )
}

// Section is a titled card.
export function Section({
  title,
  right,
  colors,
  children,
}: {
  title: ReactNode
  right?: ReactNode
  colors: Palette
  children: ReactNode
}) {
  return (
    <div style={{ padding: '12px 14px', background: colors.detailBg, border: '1px solid ' + colors.detailBorder, borderRadius: 'var(--niq-control-radius)' }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 10 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.sm, textTransform: 'uppercase', letterSpacing: '0.5px' }}>{title}</span>
        <span style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 8 }}>{right}</span>
      </div>
      {children}
    </div>
  )
}

export function hintStyle(colors: Palette): CSSProperties {
  return { fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.5 }
}

export function preStyle(colors: Palette): CSSProperties {
  return {
    margin: '4px 0 0',
    padding: 8,
    background: colors.bg,
    border: '1px solid ' + colors.detailBorder,
    borderRadius: 4,
    color: colors.textDim,
    fontSize: fontSizes.xs,
    fontFamily: monoFont,
    whiteSpace: 'pre-wrap',
    wordBreak: 'break-word',
    maxHeight: 260,
    overflow: 'auto',
  }
}


// CardHeader is the small header band of an editable card (the MCP server
// cards in the create dialog and the worker's edit panel): a quiet caption on
// the left and a right-aligned action cluster whose text edge sits flush with
// the card's fields (the hover band spills into the card padding).
export function CardHeader({
  title,
  action,
  colors,
  marginBottom = 10,
}: {
  title: ReactNode
  action?: ReactNode
  colors: Palette
  marginBottom?: number
}) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8, minHeight: 24, marginBottom }}>
      <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: '20px' }}>{title}</span>
      {action && (
        <span style={{ marginLeft: 'auto', display: 'inline-flex', alignItems: 'center', height: 24 }}>
          {action}
        </span>
      )}
    </div>
  )
}

// cardHeaderRemoveStyle is the shared danger text-button shape for a card
// header's trailing remove action: 24px tall (matching the header band) and
// nudged right so its text aligns with the fields' right edge.
export function cardHeaderRemoveStyle(colors: Palette): CSSProperties {
  return {
    color: colors.toolFailed,
    height: 24,
    padding: '0 8px',
    marginRight: -8,
  }
}

// Common HTTP header keys offered by the MCP header editor's searchable key
// dropdown; the field still accepts a custom typed key.
export const MCP_HEADER_KEY_SUGGESTIONS = [
  'Authorization',
  'X-API-Key',
  'Content-Type',
  'Accept',
  'User-Agent',
]
