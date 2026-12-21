// CommandPalette: the WebUI's quick command panel (⌘P / Ctrl+P).
//
// It opens centred over the page, filters as you type and commits on Enter.
// Today the only command source is the worker list: rows are reason workers
// matched by their worker ID, and Enter switches the
// active conversation to the highlighted one. New command kinds can be added
// as extra item groups without changing the shell.
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import { isReasonFamilyType, type WorkerInfo } from '../../types'
import { pushEscape } from '../ui/escapeStack'
import { reactMenuMoveDelta, reactMenuScrollDelta, scrollMenuViewport } from '../../keyboard/menuKeys'

interface CommandPaletteProps {
  open: boolean
  workers: WorkerInfo[]
  // Workers already in the active conversation, marked so a switch is visible.
  selected?: Set<string>
  onClose: () => void
  // Enter on the highlighted worker.
  onPick: (id: string) => void
}

export default function CommandPalette({ open, workers, selected, onClose, onPick }: CommandPaletteProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const listRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)

  // Only reason-family workers, matched by ID (the palette's one command
  // source for now).
  const items = useMemo(() => {
    const q = query.trim().toLowerCase()
    return workers
      .filter((w) => isReasonFamilyType(w.type))
      .filter((w) => q === '' || w.id.toLowerCase().includes(q))
      .sort((a, b) => a.id.localeCompare(b.id))
  }, [workers, query])

  // A fresh opening starts clean; typing resets the highlight to the top.
  useEffect(() => {
    if (!open) return
    setQuery('')
    setActive(0)
    const id = window.setTimeout(() => inputRef.current?.focus(), 0)
    return () => window.clearTimeout(id)
  }, [open])
  useEffect(() => { setActive(0) }, [query])
  // The list changes under the poll (a worker spawned/removed): keep the
  // highlight inside it.
  useEffect(() => {
    setActive((a) => Math.min(a, Math.max(0, items.length - 1)))
  }, [items.length])
  // Keep the highlighted row visible while moving with the keyboard (layout
  // phase keeps scroll and highlight in the same frame).
  useLayoutEffect(() => {
    listRef.current?.querySelector('[data-active="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [active, items.length])
  useEffect(() => {
    if (!open) return
    return pushEscape(onClose)
  }, [open, onClose])

  if (!open) return null

  const move = (d: number) => {
    if (items.length === 0) return
    setActive((a) => (a + d + items.length) % items.length)
  }
  const commit = () => {
    const w = items[active]
    if (w) onPick(w.id)
  }

  return createPortal(
    <div
      onClick={onClose}
      style={{
        position: 'fixed', inset: 0, zIndex: 500,
        background: 'rgba(0,0,0,0.42)',
        display: 'flex', alignItems: 'center', justifyContent: 'center',
        padding: 16,
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={t('palette.title')}
        data-command-palette=""
        onClick={(e) => e.stopPropagation()}
        style={{
          width: 'min(560px, calc(100vw - 32px))',
          maxHeight: 'min(70vh, 520px)',
          display: 'flex', flexDirection: 'column', overflow: 'hidden',
          background: colors.panelBg, border: '1px solid ' + colors.border,
          borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
        }}
      >
        <input
          ref={inputRef}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return
            const key = e.key
            const delta = reactMenuMoveDelta(e)
            const scrollDelta = reactMenuScrollDelta(e)
            if (scrollDelta !== 0) {
              e.preventDefault()
              scrollMenuViewport(listRef.current, scrollDelta, {
                current: active,
                count: items.length,
                getRow: (i) => listRef.current?.querySelector<HTMLElement>(`[data-cmd-idx="${i}"]`),
                setCurrent: setActive,
              })
              return
            }
            if (delta !== 0) {
              e.preventDefault(); move(delta)
            } else if (key === 'Tab') {
              e.preventDefault(); move(e.shiftKey ? -1 : 1)
            } else if (key === 'Enter') {
              e.preventDefault(); commit()
            } else if (key === 'Escape') {
              e.preventDefault(); onClose()
            }
          }}
          placeholder={t('palette.placeholder')}
          spellCheck={false}
          style={{
            flexShrink: 0, width: '100%', boxSizing: 'border-box',
            background: 'transparent', border: 'none', outline: 'none',
            color: colors.text, fontSize: fontSizes.md,
            padding: '14px 16px', borderBottom: '1px solid ' + colors.border,
          }}
        />
        <div ref={listRef} style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: 6 }}>
          {items.length === 0 ? (
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, padding: '10px 10px' }}>
              {t('palette.empty')}
            </div>
          ) : items.map((w, i) => {
            const on = i === active
            const isSel = selected?.has(w.id) ?? false
            return (
              <div
                key={w.id}
                data-cmd-idx={i}
                data-active={on ? 'true' : undefined}
                onMouseMove={() => { if (!on) setActive(i) }}
                onClick={() => onPick(w.id)}
                style={{
                  display: 'flex', alignItems: 'center', gap: 8,
                  padding: '8px 10px', borderRadius: 4, cursor: 'pointer',
                  background: on ? colors.selectedBg : 'transparent',
                  color: on ? colors.text : colors.textMuted,
                  fontSize: fontSizes.base,
                  userSelect: 'none',
                }}
              >
                <span style={{
                  width: 6, height: 6, borderRadius: 3, flexShrink: 0,
                  background: isSel ? colors.accent : 'transparent',
                }} />
                <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {w.id}
                </span>
                {w.label && w.label !== w.id && (
                  <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, flexShrink: 0 }}>
                    {w.label}
                  </span>
                )}
                <span style={{ flex: 1 }} />
                <span style={{
                  flexShrink: 0, color: colors.textDimmed, fontSize: fontSizes.xs,
                  border: '1px solid ' + colors.border, borderRadius: 4, padding: '0 5px', lineHeight: '16px',
                }}>
                  {w.type}
                </span>
              </div>
            )
          })}
        </div>
        <div style={{
          flexShrink: 0, display: 'flex', gap: 12,
          padding: '7px 16px', borderTop: '1px solid ' + colors.border,
          color: colors.textDimmed, fontSize: fontSizes.xs,
        }}>
          <span>{t('palette.hint')}</span>
        </div>
      </div>
    </div>,
    document.body,
  )
}
