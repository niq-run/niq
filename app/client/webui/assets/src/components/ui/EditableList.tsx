import type { CSSProperties, ReactNode } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { CONTROL_H } from './Form'

export interface EditableListRow {
  key?: string | number
  content: ReactNode
  onRemove?: () => void
  removeTitle?: string
  // Optional per-row overrides on top of the list's item styles.
  style?: CSSProperties
  contentStyle?: CSSProperties
  // Extra attributes for the item wrapper (e.g. data-* markers).
  itemProps?: Record<string, string | number | boolean | undefined>
}

interface EditableListProps {
  // Section title on the left of the header row.
  title?: ReactNode
  titleIcon?: ReactNode
  titleStyle?: CSSProperties
  // Extra header controls between the title and the add action (e.g. the
  // models list's default-model picker and fetch action).
  headerRight?: ReactNode
  headerStyle?: CSSProperties
  // Optional content between the header and the list (filters, notes).
  toolbar?: ReactNode
  // Preset the built-in "+ add" action in the header row.
  addLabel?: string
  onAdd?: () => void
  addTitle?: string
  rows: EditableListRow[]
  emptyText?: ReactNode
  emptyStyle?: CSSProperties
  error?: ReactNode
  // Optional content after the list (hints, add forms, pickers).
  footer?: ReactNode
  // "rows" keeps the hairline-separated form rows; "cards" gives every item
  // its own framed surface with the shared radius, for read-only or rich
  // lists like directories, skills, MCP servers and programs.
  variant?: 'rows' | 'cards'
  style?: CSSProperties
  listStyle?: CSSProperties
  itemStyle?: CSSProperties
  itemContentStyle?: CSSProperties
}

// EditableList is the shared auto-growing list container: an optional section
// header with actions, then one entry per item, and optional toolbar/footer
// slots. The default "rows" variant is the hairline-separated model/header row
// shape; "cards" renders each item in the shared bordered card while callers
// can still override item/content styles for richer entries.
export default function EditableList({
  title,
  titleIcon,
  titleStyle,
  headerRight,
  headerStyle,
  toolbar,
  addLabel,
  onAdd,
  addTitle,
  rows,
  emptyText,
  emptyStyle,
  error,
  footer,
  variant = 'rows',
  style,
  listStyle,
  itemStyle,
  itemContentStyle,
}: EditableListProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const hasHeader = title !== undefined || titleIcon !== undefined || headerRight !== undefined || (onAdd !== undefined && addLabel !== undefined)
  const cards = variant === 'cards'

  const baseListStyle: CSSProperties = cards
    ? { display: 'flex', flexDirection: 'column', gap: 8, minWidth: 0 }
    : { borderTop: '1px solid ' + colors.border }
  const baseItemStyle: CSSProperties = cards
    ? {
        border: '1px solid ' + colors.border,
        borderRadius: 'var(--niq-control-radius)',
        background: colors.panelBg,
        minWidth: 0,
      }
    : { borderBottom: '1px solid ' + colors.border }
  const baseItemContentStyle: CSSProperties = cards
    ? { display: 'flex', gap: 8, alignItems: 'flex-start', padding: '10px 14px', minWidth: 0 }
    : { display: 'flex', gap: 8, alignItems: 'center', padding: '9px 0' }
  const baseEmptyStyle: CSSProperties = cards
    ? {
        border: '1px solid ' + colors.border,
        borderRadius: 'var(--niq-control-radius)',
        background: colors.panelBg,
        padding: '12px 14px',
        color: colors.textDimmed,
        fontSize: fontSizes.sm,
        minWidth: 0,
      }
    : { color: colors.textDimmed, fontSize: fontSizes.sm }

  return (
    <div style={style}>
      {hasHeader && (
        <div style={{
          display: 'flex', alignItems: 'center', gap: 8, minWidth: 0,
          // Card-list headers share one height even when one has no add
          // button, so titles stay on the same baseline across tabs.
          minHeight: cards ? CONTROL_H : undefined,
          marginBottom: cards ? 10 : 8,
          ...headerStyle,
        }}>
          {titleIcon !== undefined && (
            <span style={{ display: 'inline-flex', alignItems: 'center', color: colors.textDimmed, flexShrink: 0 }}>
              {titleIcon}
            </span>
          )}
          {title !== undefined && (
            <span style={{ color: colors.text, fontSize: cards ? fontSizes.md : fontSizes.sm, fontWeight: 600, ...titleStyle }}>
              {title}
            </span>
          )}
          <span style={{ flex: 1 }} />
          {headerRight}
          {onAdd && addLabel !== undefined && (
            <span
              onClick={onAdd}
              title={addTitle}
              className="btn-hover"
              style={{
                cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
                display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                height: CONTROL_H, padding: '0 8px', borderRadius: 'var(--niq-control-radius)',
                color: colors.accent, fontSize: fontSizes.sm,
              }}
            >
              + {addLabel}
            </span>
          )}
        </div>
      )}
      {toolbar}
      {error && (
        <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs, marginBottom: 6 }}>{error}</div>
      )}
      {rows.length === 0 ? (
        emptyText !== undefined && (
          <div style={{ ...baseEmptyStyle, ...emptyStyle }}>{emptyText}</div>
        )
      ) : (
        <div style={{ ...baseListStyle, ...listStyle }}>
          {rows.map((row, i) => {
            const content = cards
              ? <div style={{ flex: '1 1 auto', minWidth: 0 }}>{row.content}</div>
              : row.content
            return (
              <div
                key={row.key ?? i}
                {...(row.itemProps as Record<string, unknown>)}
                style={{ ...baseItemStyle, ...itemStyle, ...row.style }}
              >
                <div style={{ ...baseItemContentStyle, ...itemContentStyle, ...row.contentStyle }}>
                  {content}
                  {row.onRemove && (
                    <span
                      onClick={row.onRemove}
                      className="btn-hover"
                      title={row.removeTitle ?? t('templates.delete')}
                      style={{
                        cursor: 'pointer', color: colors.textDim, height: CONTROL_H,
                        display: 'inline-flex', alignItems: 'center', padding: '0 8px',
                        borderRadius: 'var(--niq-control-radius)', userSelect: 'none', flexShrink: 0,
                      }}
                    >
                      ✕
                    </span>
                  )}
                </div>
              </div>
            )
          })}
        </div>
      )}
      {footer}
    </div>
  )
}
