import { useEffect, useState, type ReactNode } from 'react'
import { useTheme, fontSizes, type Palette } from '../theme'
import { TextInput, CONTROL_H } from './Form'
import { useI18n } from '../i18n'

type Row = [string, string]

// KeyValueList is the one editor for a string map (custom headers, query
// parameters, environment maps): a growing list of key/value rows plus a quiet
// "+ add" line.
//
// The rows are local state, not a projection of the map: a new row starts empty,
// and an empty key is not representable in the map (it is dropped on the way
// out), so deriving the list from the map made "add" look broken. The local rows
// re-sync whenever the map changes from outside (a JSON edit, another card).
export default function KeyValueList({ value, onChange, keyPlaceholder = 'KEY', valuePlaceholder = 'value', addLabel, renderValue }: {
  value: Record<string, string>
  onChange: (next: Record<string, string>) => void
  keyPlaceholder?: string
  valuePlaceholder?: string
  addLabel?: string
  // Replace the value cell's input. The key is passed so a caller can shape the
  // value after its header (e.g. Authorization takes a Bearer template).
  renderValue?: (key: string, value: string, onChange: (v: string) => void, placeholder: string) => ReactNode
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const toMap = (rows: Row[]): Record<string, string> => {
    const out: Record<string, string> = {}
    for (const [k, v] of rows) {
      const key = k.trim()
      if (key) out[key] = v
    }
    return out
  }
  const [rows, setRows] = useState<Row[]>(() => Object.entries(value))
  const external = JSON.stringify(value)
  const local = JSON.stringify(toMap(rows))
  useEffect(() => {
    if (external === local) return
    setRows(Object.entries(value))
    // Rows are the editor's own state; only an outside change resets them.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [external])

  const commit = (next: Row[]) => {
    setRows(next)
    onChange(toMap(next))
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
      {rows.map(([k, v], i) => (
        <div key={i} style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          <TextInput
            value={k}
            onChange={(e) => commit(rows.map((row, idx) => (idx === i ? [e.target.value, row[1]] : row) as Row))}
            placeholder={keyPlaceholder}
            style={{ flex: '0 0 40%', minWidth: 0, fontFamily: 'monospace', fontSize: fontSizes.sm }}
          />
          <div style={{ flex: 1, minWidth: 0 }}>
            {renderValue ? (
              renderValue(
                k,
                v,
                (next) => commit(rows.map((row, idx) => (idx === i ? [row[0], next] : row) as Row)),
                valuePlaceholder,
              )
            ) : (
              <TextInput
                value={v}
                onChange={(e) => commit(rows.map((row, idx) => (idx === i ? [row[0], e.target.value] : row) as Row))}
                placeholder={valuePlaceholder}
                style={{ fontFamily: 'monospace', fontSize: fontSizes.sm }}
              />
            )}
          </div>
          <span
            onClick={() => commit(rows.filter((_, idx) => idx !== i))}
            className="btn-hover"
            title={t('providers.field.headerRemove')}
            style={{
              cursor: 'pointer', color: colors.textDim, userSelect: 'none', flexShrink: 0,
              height: CONTROL_H, width: 28, display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
              borderRadius: 4,
            }}
          >✕</span>
        </div>
      ))}
      <div>
        <span
          onClick={() => commit([...rows, ['', '']])}
          className="btn-hover"
          style={{
            cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center',
            height: CONTROL_H, padding: '0 8px', borderRadius: 4,
            color: colors.accent, fontSize: fontSizes.sm,
          }}
        >+ {addLabel ?? t('providers.field.headerAdd')}</span>
      </div>
    </div>
  )
}
