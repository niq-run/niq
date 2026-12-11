import { useTheme, fontSizes } from '../theme'
import { TextInput } from './Form'
import { CONTROL_H } from './Form'

// KeyValueList is the one editor for a string map (custom headers, query
// parameters, environment maps): a growing list of key/value rows plus a quiet
// "+ add" line. An empty key is dropped, so a half-typed row never ends up in
// the saved config.
export default function KeyValueList({ value, onChange, keyPlaceholder = 'KEY', valuePlaceholder = 'value', addLabel = 'add' }: {
  value: Record<string, string>
  onChange: (next: Record<string, string>) => void
  keyPlaceholder?: string
  valuePlaceholder?: string
  addLabel?: string
}) {
  const { colors } = useTheme()
  // A local, index-keyed view so a row can exist with an empty key while it is
  // being typed: the map alone cannot represent that intermediate state.
  const rows = Object.entries(value)
  const emit = (next: [string, string][]) => {
    const out: Record<string, string> = {}
    for (const [k, v] of next) {
      const key = k.trim()
      if (key) out[key] = v
    }
    onChange(out)
  }
  const setAt = (i: number, key: string, val: string) => {
    const next = rows.map(([k, v], idx) => (idx === i ? [key, val] : [k, v])) as [string, string][]
    emit(next)
  }
  const removeAt = (i: number) => emit(rows.filter((_, idx) => idx !== i) as [string, string][])
  const add = () => emit([...rows, ['', '']] as [string, string][])

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
      {rows.map(([k, v], i) => (
        <div key={i} style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          <TextInput
            value={k}
            onChange={(e) => setAt(i, e.target.value, v)}
            placeholder={keyPlaceholder}
            style={{ flex: '0 0 40%', minWidth: 0, fontFamily: 'monospace', fontSize: fontSizes.sm }}
          />
          <TextInput
            value={v}
            onChange={(e) => setAt(i, k, e.target.value)}
            placeholder={valuePlaceholder}
            style={{ flex: 1, minWidth: 0, fontFamily: 'monospace', fontSize: fontSizes.sm }}
          />
          <span
            onClick={() => removeAt(i)}
            className="btn-hover"
            title="remove"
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
          onClick={add}
          className="btn-hover"
          style={{
            cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center',
            height: CONTROL_H, padding: '0 8px', borderRadius: 4,
            color: colors.accent, fontSize: fontSizes.sm,
          }}
        >+ {addLabel}</span>
      </div>
    </div>
  )
}
