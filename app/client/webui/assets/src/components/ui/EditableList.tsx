import type { ReactNode } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { CONTROL_H } from './Form'

export interface EditableListRow {
  key?: string | number
  content: ReactNode
  onRemove?: () => void
  removeTitle?: string
}

interface EditableListProps {
  // Section title on the left of the header row.
  title?: ReactNode
  // Extra header controls between the title and the add action (e.g. the
  // models list's default-model picker and fetch action).
  headerRight?: ReactNode
  // Preset the built-in "+ add" action in the header row.
  addLabel?: string
  onAdd?: () => void
  addTitle?: string
  rows: EditableListRow[]
  emptyText?: ReactNode
  error?: ReactNode
}

// EditableList is the shared auto-growing list container: a section header
// with an optional right-side action cluster and add button, then one
// hairline-separated row per item with an optional framed remove control.
// The models list and the custom-headers editor both use this shape so their
// add/remove affordances and borders stay identical.
export default function EditableList({
  title,
  headerRight,
  addLabel,
  onAdd,
  addTitle,
  rows,
  emptyText,
  error,
}: EditableListProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const hasHeader = title !== undefined || headerRight !== undefined || (onAdd !== undefined && addLabel !== undefined)

  return (
    <div>
      {hasHeader && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 8 }}>
          {title !== undefined && (
            <span style={{ color: colors.text, fontSize: fontSizes.sm, fontWeight: 600 }}>{title}</span>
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
                height: CONTROL_H, padding: '0 8px', borderRadius: 4,
                color: colors.accent, fontSize: fontSizes.sm,
              }}
            >
              + {addLabel}
            </span>
          )}
        </div>
      )}
      {error && (
        <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs, marginBottom: 6 }}>{error}</div>
      )}
      {rows.length === 0 ? (
        emptyText !== undefined && (
          <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{emptyText}</div>
        )
      ) : (
        <div style={{ borderTop: '1px solid ' + colors.border }}>
          {rows.map((row, i) => (
            <div key={row.key ?? i} style={{ borderBottom: '1px solid ' + colors.border }}>
              <div style={{ display: 'flex', gap: 8, alignItems: 'center', padding: '9px 0' }}>
                {row.content}
                {row.onRemove && (
                  <span
                    onClick={row.onRemove}
                    className="btn-hover"
                    title={row.removeTitle ?? t('templates.delete')}
                    style={{
                      cursor: 'pointer', color: colors.textDim, height: CONTROL_H,
                      display: 'inline-flex', alignItems: 'center', padding: '0 8px',
                      borderRadius: 4, userSelect: 'none', flexShrink: 0,
                    }}
                  >
                    ✕
                  </span>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
