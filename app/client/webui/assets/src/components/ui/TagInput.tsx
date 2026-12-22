import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'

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
  const [pos, setPos] = useState<{ left: number; width: number; top?: number; bottom?: number; maxHeight: number } | null>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const wrapRef = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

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

  const updatePos = () => {
    const r = wrapRef.current?.getBoundingClientRect()
    if (!r) return
    const gap = 4
    const spaceBelow = window.innerHeight - r.bottom - 8
    const spaceAbove = r.top - 8
    const up = spaceBelow < 120 && spaceAbove > spaceBelow
    setPos({
      left: r.left,
      width: r.width,
      maxHeight: Math.min(220, Math.max(80, up ? spaceAbove : spaceBelow)),
      ...(up ? { bottom: window.innerHeight - r.top + gap } : { top: r.bottom + gap }),
    })
  }

  useLayoutEffect(() => {
    if (!open) return
    updatePos()
    const onScroll = () => updatePos()
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', onScroll)
    return () => {
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', onScroll)
    }
  }, [open])

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (wrapRef.current?.contains(target) || panelRef.current?.contains(target)) return
      setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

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
      {panelVisible && createPortal(
        <div
          ref={panelRef}
          onMouseDown={(e) => e.preventDefault()}
          style={{
            position: 'fixed',
            left: pos.left,
            width: pos.width,
            ...(pos.top !== undefined ? { top: pos.top } : { bottom: pos.bottom }),
            maxHeight: pos.maxHeight,
            overflowY: 'auto',
            zIndex: 460,
            background: colors.overlayBg,
            border: '1px solid ' + colors.border,
            borderRadius: POPUP_RADIUS,
            boxShadow: 'var(--niq-popup-shadow)',
            padding: '4px 0',
          }}
        >
          {shown.map((tag) => (
            <div
              key={tag}
              className="btn-hover"
              onClick={() => { commit(tag); setDraft(''); setOpen(true); inputRef.current?.focus() }}
              style={{
                cursor: 'pointer', userSelect: 'none',
                padding: '6px 10px', fontSize: fontSizes.sm, color: colors.text,
                overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
              }}
            >
              {tag}
            </div>
          ))}
        </div>,
        document.body,
      )}
    </div>
  )
}
