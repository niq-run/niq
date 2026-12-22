import { useEffect, useRef, useState, type ReactNode } from 'react'
import { fontSizes } from '../../theme'
import { TextInput } from './Form'
import SuggestInput from './SuggestInput'
import EditableList from './EditableList'
import { useI18n } from '../../i18n'

type Row = [string, string]

// KeyValueList is the one editor for a string map (custom headers, query
// parameters, environment maps): a growing list of key/value rows plus an
// add action (owned by the caller, on the field's label row, or the built-in
// one). The rows use the shared EditableList container so the visual shape
// matches the provider model list.
//
// The rows are local state, not a projection of the map: a new row starts empty,
// and an empty key is not representable in the map (it is dropped on the way
// out), so deriving the list from the map made "add" look broken. The local rows
// re-sync whenever the map changes from outside (a JSON edit, another card).
export default function KeyValueList({ value, onChange, title, keyPlaceholder = 'KEY', keySuggestions, valuePlaceholder = 'value', addLabel, showAdd = true, addNonce = 0, renderValue, emptyText }: {
  value: Record<string, string>
  onChange: (next: Record<string, string>) => void
  title?: ReactNode
  keyPlaceholder?: string
  // When provided, the key cell becomes a searchable single-value combobox
  // with these preset keys and still accepts a custom typed key.
  keySuggestions?: string[]
  valuePlaceholder?: string
  addLabel?: string
  // Hide the built-in add action; the caller renders its own (e.g. on the field
  // label row) and asks for a row by bumping addNonce.
  showAdd?: boolean
  addNonce?: number
  // Replace the value cell's input. The key is passed so a caller can shape the
  // value after its header (e.g. Authorization takes a Bearer template).
  renderValue?: (key: string, value: string, onChange: (v: string) => void, placeholder: string) => ReactNode
  // Shown in place of the rows while the list is empty (before the first add).
  emptyText?: ReactNode
}) {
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

  // An external add action bumps addNonce; append one empty row when it does.
  const seenNonce = useRef(addNonce)
  useEffect(() => {
    if (addNonce <= seenNonce.current) return
    seenNonce.current = addNonce
    commit([...rows, ['', '']])
    // commit uses the current rows; only the nonce should trigger this.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [addNonce])

  return (
    <EditableList
      title={title}
      addLabel={showAdd ? (addLabel ?? t('providers.field.headerAdd')) : undefined}
      onAdd={showAdd ? () => commit([...rows, ['', '']]) : undefined}
      emptyText={rows.length === 0 ? emptyText : undefined}
      rows={rows.map(([k, v], i) => ({
        key: i,
        removeTitle: t('providers.field.headerRemove'),
        onRemove: () => commit(rows.filter((_, idx) => idx !== i)),
        content: (
          <>
            {keySuggestions && keySuggestions.length > 0 ? (
              <div style={{ flex: '0 0 40%', minWidth: 0 }}>
                <SuggestInput
                  value={k}
                  onChange={(next) => commit(rows.map((row, idx) => (idx === i ? [next, row[1]] : row) as Row))}
                  suggestions={keySuggestions}
                  placeholder={keyPlaceholder}
                  style={{ fontFamily: 'monospace', fontSize: fontSizes.sm }}
                />
              </div>
            ) : (
              <TextInput
                value={k}
                onChange={(e) => commit(rows.map((row, idx) => (idx === i ? [e.target.value, row[1]] : row) as Row))}
                placeholder={keyPlaceholder}
                style={{ flex: '0 0 40%', minWidth: 0, fontFamily: 'monospace', fontSize: fontSizes.sm }}
              />
            )}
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
          </>
        ),
      }))}
    />
  )
}
