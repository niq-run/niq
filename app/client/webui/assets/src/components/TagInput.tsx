import { useRef, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'

interface TagInputProps {
  value: string[]
  onChange: (next: string[]) => void
  // Tags already used in the project: offered as one-click chips, so a new unit
  // can join an existing group instead of inventing a near-duplicate spelling.
  suggestions?: string[]
  placeholder?: string
}

// TagInput is the tag field of the create forms: committed tags render as chips
// inside the field itself, and typing a word plus Enter adds another. Clicking a
// suggestion below the field fills its tag in as a chip.
export default function TagInput({ value, onChange, suggestions = [], placeholder }: TagInputProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [draft, setDraft] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)

  const commit = () => {
    const tag = draft.trim()
    setDraft('')
    if (!tag) return
    if (value.includes(tag)) return
    onChange([...value, tag])
  }

  const remove = (tag: string) => onChange(value.filter((x) => x !== tag))

  const unused = suggestions.filter((s) => !value.includes(s))

  return (
    <div>
      <div
        onClick={() => inputRef.current?.focus()}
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
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ',' || e.key === '，') {
              e.preventDefault()
              commit()
            } else if (e.key === 'Backspace' && draft === '' && value.length > 0) {
              e.preventDefault()
              onChange(value.slice(0, -1))
            }
          }}
          onBlur={commit}
          placeholder={value.length === 0 ? placeholder : ''}
          style={{
            flex: '1 1 90px', minWidth: 90,
            background: 'transparent', border: 'none', outline: 'none',
            color: colors.text, fontSize: fontSizes.sm, padding: '2px 0',
          }}
        />
      </div>
      {unused.length > 0 && (
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 6, marginTop: 6 }}>
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('tagInput.existing')}</span>
          {unused.map((tag) => (
            <span
              key={tag}
              onClick={() => onChange([...value, tag])}
              className="btn-hover"
              style={{
                cursor: 'pointer', userSelect: 'none',
                padding: '1px 6px', borderRadius: 4,
                border: '1px solid ' + colors.border,
                color: colors.textDim, fontSize: fontSizes.xs, lineHeight: '16px',
              }}
            >
              {tag}
            </span>
          ))}
        </div>
      )}
    </div>
  )
}
