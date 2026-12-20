// ExCommandPalette: the Vim-style command line (`:` or `/` in normal mode).
//
// It is not a text insertion menu: choosing a row RUNS a command (stop the
// worker, switch the send mode, set the target, split, toggle the sidebar) and
// closes the palette. Commands may open a second level (the workers to target,
// the send modes) and Backspace on an empty query walks back up.
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import { reactMenuMoveDelta, reactMenuScrollDelta, scrollMenuViewport } from '../../keyboard/menuKeys'

export interface ExItem {
  id: string
  label: string
  // The English word typed after ':' to run this command (shown beside the
  // localized label so the command can be learned or matched by spelling).
  word?: string
  // Extra spellings accepted by the filter without being shown in the row.
  aliases?: string[]
  // Dim second line / right-hand note.
  hint?: string
  // A second level: choosing the item lists these instead of running.
  children?: ExItem[]
  // What a leaf does; the palette closes right after it.
  run?: () => void
  // Live preview while this row is highlighted (color schemes): called when
  // the row becomes active; an optional returned cleanup runs when it stops
  // being active, the level changes, or the palette closes.
  onActive?: () => void | (() => void)
}

interface ExCommandPaletteProps {
  // The ex prefix the user typed: `:` and `/` mean the same thing here.
  prefix: ':' | '/'
  commands: ExItem[]
  onClose: () => void
}

export default function ExCommandPalette({ prefix, commands, onClose }: ExCommandPaletteProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const inputRef = useRef<HTMLInputElement>(null)
  const listRef = useRef<HTMLDivElement>(null)
  const [query, setQuery] = useState('')
  // The command path: empty at the root, one entry per drilled-in command.
  const [path, setPath] = useState<ExItem[]>([])
  const [index, setIndex] = useState(0)
  // Escape walks back up the command tree first (second level → root), and
  // closes the palette only at the root. The shared Escape stack runs in the
  // capture phase, before the input's key handler, so it owns the back step.
  useEffect(() => pushEscape(() => {
    if (path.length > 0) {
      setPath((p) => p.slice(0, -1))
      setQuery('')
      setIndex(0)
    } else {
      onClose()
    }
  }), [path.length, onClose])
  useEffect(() => { inputRef.current?.focus() }, [])

  const level = path.length > 0 ? path[path.length - 1] : null
  const items = useMemo(() => {
    const all = level?.children ?? commands
    const q = query.trim().toLowerCase()
    if (!q) return all
    const compactQ = q.replace(/\s+/g, '')
    const hit = (text?: string) => {
      if (!text) return false
      const low = text.toLowerCase()
      return low.includes(q) || low.replace(/\s+/g, '').includes(compactQ)
    }
    return all.filter((it) =>
      hit(it.label) ||
      hit(it.hint) ||
      hit(it.word) ||
      hit(it.id) ||
      (it.aliases ?? []).some((a) => hit(a)))
  }, [commands, level, query])
  const active = items.length > 0 ? Math.min(Math.max(index, 0), items.length - 1) : -1
  const activeItem = active >= 0 ? items[active] : undefined
  useEffect(() => { setIndex(0) }, [query, path.length])
  // Keep the highlighted row in view while moving with the keyboard. Layout
  // phase so the scroll and the highlight land in the same frame.
  useLayoutEffect(() => {
    listRef.current?.querySelector(`[data-ex-idx="${active}"]`)?.scrollIntoView({ block: 'nearest' })
  }, [active, items.length])
  // Live preview of the highlighted row (e.g. a color scheme). The cleanup of
  // the previous row runs before the next row previews, and on unmount.
  const previewCleanupRef = useRef<(() => void) | null>(null)
  const activeKey = activeItem
    ? path.map((p) => p.id).join('/') + ':' + activeItem.id
    : ''
  useEffect(() => {
    previewCleanupRef.current?.()
    previewCleanupRef.current = null
    if (!activeItem?.onActive) return
    const cleanup = activeItem.onActive()
    if (typeof cleanup === 'function') previewCleanupRef.current = cleanup
    // activeItem is read from the render that produced activeKey.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeKey])
  useEffect(() => () => {
    previewCleanupRef.current?.()
    previewCleanupRef.current = null
  }, [])

  const commit = (it: ExItem | undefined) => {
    if (!it) return
    if (it.children) {
      setPath((p) => [...p, it])
      setQuery('')
      return
    }
    it.run?.()
    onClose()
  }

  const onKey = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing) return
    const key = e.key
    const delta = reactMenuMoveDelta(e)
    const scrollDelta = reactMenuScrollDelta(e)
    if (scrollDelta !== 0) {
      e.preventDefault()
      scrollMenuViewport(listRef.current, scrollDelta, {
        current: active,
        count: items.length,
        getRow: (i) => listRef.current?.querySelector<HTMLElement>(`[data-ex-idx="${i}"]`),
        setCurrent: setIndex,
      })
      return
    }
    if (delta !== 0) {
      e.preventDefault()
      if (items.length) setIndex((i) => (i + delta + items.length) % items.length)
    } else if (key === 'Tab') {
      e.preventDefault()
      if (items.length) setIndex((i) => (i + 1) % items.length)
    } else if (key === 'Enter') {
      e.preventDefault()
      commit(items[active])
    } else if (key === 'Escape') {
      e.preventDefault()
      if (path.length > 0) {
        setPath((p) => p.slice(0, -1))
        setQuery('')
        setIndex(0)
      } else {
        onClose()
      }
    } else if (key === 'Backspace' && query === '' && path.length > 0) {
      e.preventDefault()
      setPath((p) => p.slice(0, -1))
    }
  }

  return createPortal(
    <div
      onClick={onClose}
      style={{
        position: 'fixed', inset: 0, zIndex: 520,
        // Vim's command line does not hide the buffer: a light dim only.
        background: 'rgba(0,0,0,0.28)',
        display: 'flex', alignItems: 'center', justifyContent: 'center', padding: 16,
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={t('ex.title')}
        data-ex-palette=""
        onClick={(e) => e.stopPropagation()}
        style={{
          width: 'min(560px, calc(100vw - 32px))',
          maxHeight: 'min(60vh, 480px)',
          display: 'flex', flexDirection: 'column', overflow: 'hidden',
          background: colors.overlayBg, border: '1px solid ' + colors.border,
          borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
        }}
      >
        {/* The command line itself: the prefix is part of the prompt, the
            query is typed after it (Vim's `:` is the whole point). */}
        <div style={{
          display: 'flex', alignItems: 'center', gap: 6, padding: '12px 14px',
          borderBottom: '1px solid ' + colors.border, flexShrink: 0,
          fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
        }}>
          {path.map((p) => (
            <span key={p.id} style={{ color: colors.textDim, whiteSpace: 'nowrap' }}>
              {p.label}
              <span style={{ color: colors.textDimmed }}>{' '}</span>
            </span>
          ))}
          <span style={{ color: colors.accent, flexShrink: 0 }}>{prefix}</span>
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={onKey}
            spellCheck={false}
            aria-label={t('ex.title')}
            style={{
              flex: 1, minWidth: 0, background: 'transparent', border: 'none', outline: 'none',
              color: colors.text, fontSize: fontSizes.md,
              fontFamily: 'inherit',
            }}
          />
        </div>
        <div ref={listRef} style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: 6 }}>
          {items.length === 0 ? (
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, padding: '10px 10px' }}>
              {t('ex.noMatch')}
            </div>
          ) : items.map((it, i) => {
            const on = i === active
            return (
              <div
                key={it.id}
                data-ex-idx={i}
                data-ex-id={it.id}
                onMouseEnter={() => setIndex(i)}
                onClick={() => commit(it)}
                style={{
                  display: 'flex', alignItems: 'baseline', gap: 8,
                  padding: '7px 10px', borderRadius: 4, cursor: 'pointer',
                  background: on ? colors.selectedBg : 'transparent',
                  color: on ? colors.text : colors.textMuted,
                  fontSize: fontSizes.base, userSelect: 'none',
                }}
              >
                <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{it.label}</span>
                {it.word && (
                  <span style={{
                    color: colors.textDim, fontSize: fontSizes.xs, flexShrink: 0,
                    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                  }}>{it.word}</span>
                )}
                {(it.hint || it.children) && (
                  <span style={{
                    marginLeft: 'auto', flexShrink: 0,
                    display: 'inline-flex', alignItems: 'center', gap: 8,
                  }}>
                    {it.hint && (
                      <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{it.hint}</span>
                    )}
                    {it.children && <span style={{ color: colors.textDimmed }}>{'\u203a'}</span>}
                  </span>
                )}
              </div>
            )
          })}
        </div>
        <div style={{
          flexShrink: 0, padding: '7px 14px', borderTop: '1px solid ' + colors.border,
          color: colors.textDimmed, fontSize: fontSizes.xs,
          fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
        }}>
          {t('ex.hint')}
        </div>
      </div>
    </div>,
    document.body,
  )
}
