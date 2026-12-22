import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'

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
  const [pos, setPos] = useState<{ left: number; width: number; top?: number; bottom?: number; maxHeight: number } | null>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const wrapRef = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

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
      commit()
      setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') close() }
    document.addEventListener('mousedown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
    // commit/close read the latest draft/value from this render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, draft, value])

  const panelVisible = open && shown.length > 0 && pos !== null

  return (
    <div ref={wrapRef} style={{ position: 'relative' }}>
      <input
        ref={inputRef}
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
          {shown.map((s) => (
            <div
              key={s}
              className="btn-hover"
              onClick={() => {
                onChange(s)
                setDraft(s)
                setOpen(false)
              }}
              style={{
                cursor: 'pointer', userSelect: 'none',
                padding: '6px 10px', fontSize: fontSizes.sm, color: colors.text,
                overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
              }}
            >
              {s}
            </div>
          ))}
        </div>,
        document.body,
      )}
    </div>
  )
}
