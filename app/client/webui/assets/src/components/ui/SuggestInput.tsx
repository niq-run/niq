import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useAnchoredPanel } from '../../hooks/useAnchoredPanel'
import SuggestPanel from './SuggestPanel'

interface SuggestInputProps {
  value: string
  onChange: (next: string) => void
  suggestions?: string[]
  placeholder?: string
  style?: CSSProperties
}

// SuggestInput is a reusable single-value combobox: the field shows the
// selected value directly (no tag/chip styling), clicking opens a searchable
// dropdown of preset choices, and typing a custom value plus Enter picks it.
export default function SuggestInput({ value, onChange, suggestions = [], placeholder, style }: SuggestInputProps) {
  const { colors } = useTheme()
  const [draft, setDraft] = useState(value)
  const [open, setOpen] = useState(false)
  const wrapRef = useRef<HTMLDivElement>(null)

  useEffect(() => { setDraft(value) }, [value])

  const close = () => { setOpen(false); setDraft(value) }

  const commit = (raw?: string) => {
    const next = (raw ?? draft).trim()
    setDraft(next)
    if (next !== value) onChange(next)
  }

  const all = Array.from(new Set(suggestions))
  const q = draft.trim().toLowerCase()
  const querying = q !== '' && q !== value.trim().toLowerCase()
  const shown = all.filter((s) => s !== value && (!querying || s.toLowerCase().includes(q)))

  const { panelRef, pos } = useAnchoredPanel({
    open,
    anchorRef: wrapRef,
    onOutsidePress: () => { commit(); setOpen(false) },
    onEscape: close,
  })

  const panelVisible = open && shown.length > 0 && pos !== null

  return (
    <div ref={wrapRef} style={{ position: 'relative' }}>
      <input
        value={draft}
        onChange={(e) => { setDraft(e.target.value); setOpen(true) }}
        onFocus={() => setOpen(true)}
        onClick={() => setOpen(true)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ',' || e.key === '，') {
            e.preventDefault()
            commit()
            setOpen(false)
          } else if (e.key === 'Escape') {
            e.stopPropagation()
            close()
          }
        }}
        onBlur={() => {
          // Clicking a suggestion prevents blur; an external blur commits the
          // typed value (or empties the field when cleared).
          const next = draft.trim()
          if (next !== value) onChange(next)
          setOpen(false)
        }}
        placeholder={placeholder}
        style={{
          width: '100%', boxSizing: 'border-box',
          minHeight: 34, padding: '6px 12px',
          background: colors.bg,
          border: '1px solid ' + colors.border,
          borderRadius: 4,
          color: colors.text,
          fontSize: fontSizes.md,
          lineHeight: 1.4,
          outline: 'none',
          ...style,
        }}
      />
      {panelVisible && (
        <SuggestPanel
          panelRef={panelRef}
          pos={pos}
          options={shown}
          onPick={(s) => { onChange(s); setDraft(s); setOpen(false) }}
        />
      )}
    </div>
  )
}
