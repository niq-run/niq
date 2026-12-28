import { useRef, useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { useAnchoredPanel } from '../../hooks/useAnchoredPanel'
import SuggestPanel from './SuggestPanel'

interface TagInputProps {
  value: string[]
  onChange: (next: string[]) => void
  // Tags already used in the project: offered in a searchable dropdown, so a
  // new unit can join an existing group instead of inventing a duplicate.
  suggestions?: string[]
  placeholder?: string
}

// TagInput is the tag field of the create forms: committed tags render as chips
// inside the field, typing filters the existing-tag dropdown and Enter (or a
// comma) commits a typed tag. The dropdown is portaled so a modal's scrolling
// body cannot clip it.
export default function TagInput({ value, onChange, suggestions = [], placeholder }: TagInputProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [draft, setDraft] = useState('')
  const [open, setOpen] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)
  const wrapRef = useRef<HTMLDivElement>(null)

  const commit = (raw?: string) => {
    const tag = (raw ?? draft).trim()
    if (raw === undefined) setDraft('')
    if (!tag) return
    if (value.includes(tag)) return
    onChange([...value, tag])
  }

  const remove = (tag: string) => onChange(value.filter((x) => x !== tag))

  const allSuggestions = Array.from(new Set(suggestions))
  const unused = allSuggestions.filter((s) => !value.includes(s))
  const q = draft.trim().toLowerCase()
  const shown = q ? unused.filter((s) => s.toLowerCase().includes(q)) : unused

  const { panelRef, pos } = useAnchoredPanel({
    open,
    anchorRef: wrapRef,
    onOutsidePress: () => setOpen(false),
    onEscape: () => setOpen(false),
  })

  // The panel exists only when there is something to pick; typing a query that
  // matches nothing simply hides it and Enter still adds the typed tag.
  const panelVisible = open && shown.length > 0 && pos !== null

  return (
    <div ref={wrapRef} style={{ position: 'relative' }}>
      <div
        onClick={() => { inputRef.current?.focus(); setOpen(true) }}
        style={{
          display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 6,
          boxSizing: 'border-box', minHeight: 38,
          padding: '5px 8px',
          background: colors.bg,
          border: '1px solid ' + colors.border,
          borderRadius: 4,
          cursor: 'text',
        }}
      >
        {value.map((tag) => (
          <span
            key={tag}
            style={{
              display: 'inline-flex', alignItems: 'center', gap: 4,
              padding: '1px 6px', borderRadius: 4,
              background: colors.bgChip, border: '1px solid ' + colors.border,
              color: colors.text, fontSize: fontSizes.sm, lineHeight: '18px',
              userSelect: 'none',
            }}
          >
            {tag}
            <span
              onClick={(e) => { e.stopPropagation(); remove(tag) }}
              title={t('tagInput.remove')}
              className="btn-hover"
              style={{ cursor: 'pointer', color: colors.textDimmed, padding: '0 2px', borderRadius: 4 }}
            >
              {'✕'}
            </span>
          </span>
        ))}
        <input
          ref={inputRef}
          value={draft}
          onChange={(e) => { setDraft(e.target.value); setOpen(true) }}
          onFocus={() => setOpen(true)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ',' || e.key === '，') {
              e.preventDefault()
              commit()
            } else if (e.key === 'Backspace' && draft === '' && value.length > 0) {
              e.preventDefault()
              onChange(value.slice(0, -1))
            } else if (e.key === 'Escape') {
              e.stopPropagation()
              setOpen(false)
            }
          }}
          onBlur={() => { commit(); setOpen(false) }}
          placeholder={value.length === 0 ? placeholder : ''}
          style={{
            flex: '1 1 90px', minWidth: 90,
            background: 'transparent', border: 'none', outline: 'none',
            color: colors.text, fontSize: fontSizes.md, padding: '2px 0',
          }}
        />
      </div>
      {panelVisible && (
        <SuggestPanel
          panelRef={panelRef}
          pos={pos}
          options={shown}
          onPick={(tag) => { commit(tag); setDraft(''); setOpen(true); inputRef.current?.focus() }}
        />
      )}
    </div>
  )
}
