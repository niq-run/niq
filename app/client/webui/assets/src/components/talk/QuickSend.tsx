// QuickSend is the full-screen reader's corner: a floating button that opens
// a small message box over the page, so a reply can be sent without leaving
// what you were reading. Sending hides the box again and the reader stays
// where it was -- this is a quick aside, not a trip back to the conversation.
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { fontSizes, POPUP_RADIUS, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import { pushEscape } from '../ui/escapeStack'
import TextButton from '../ui/TextButton'
import { useDismissOnOutside } from '../../hooks/useDismissOnOutside'

// The quick box shares the pane composer's draft: its text is the same value
// the main input edits and the same one persisted by the app's draft cache, so
// opening/closing fullscreen or reloading the page keeps both in step. Rows
// only consume this inside the fullscreen overlay, so typing never re-renders
// the conversation.
export const QuickSendDraftContext = createContext<{ text: string; setText: (text: string) => void } | null>(null)

export default function QuickSend({ onSend, status, position = 'fixed' }: {
  // Resolves true when the message went out: the box then clears and closes.
  // False keeps the text (no addressee, or the send failed).
  onSend: (text: string) => Promise<boolean>
  // Optional live cue (working / unread) rendered beside the send button.
  status?: ReactNode
  // Pane-level fullscreen anchors inside the pane layer instead of the viewport.
  position?: 'fixed' | 'absolute'
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const sharedDraft = useContext(QuickSendDraftContext)
  const [localText, setLocalText] = useState('')
  const text = sharedDraft ? sharedDraft.text : localText
  const setText = sharedDraft ? sharedDraft.setText : setLocalText
  const [sending, setSending] = useState(false)
  const areaRef = useRef<HTMLTextAreaElement>(null)
  const floatRef = useRef<HTMLDivElement>(null)
  const canSend = text.trim().length > 0 && !sending

  // Tapping or clicking blank space (the reader behind the box) dismisses the
  // floating message box. The trigger is inside floatRef, so its own click
  // still toggles; the box's controls and textarea are inside too.
  useDismissOnOutside(open, () => setOpen(false), (target) => !!floatRef.current?.contains(target))

  // Opening focuses the box, and Escape closes it FIRST: the reader pushed its
  // own handler on mount, this one sits above it while the box is open.
  useEffect(() => {
    if (!open) return
    areaRef.current?.focus()
    return pushEscape(() => setOpen(false))
  }, [open])

  // Space opens the box while reading. The reader is a read-only surface, so
  // the key has no other job there; Shift+Space still scrolls up (and the
  // wheel/drag work as before). Ignored while something editable has focus, or
  // when another handler already claimed the key.
  useEffect(() => {
    if (open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== ' ' || e.metaKey || e.ctrlKey || e.altKey) return
      if (e.defaultPrevented || e.isComposing) return
      const el = document.activeElement as HTMLElement | null
      if (el && (el.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName))) return
      e.preventDefault()
      setOpen(true)
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [open])

  const send = () => {
    if (!canSend) return
    setSending(true)
    onSend(text).then(ok => {
      setSending(false)
      if (ok) {
        setText('')
        setOpen(false)
      }
    })
  }

  return (
    <div ref={floatRef} style={{
      position, right: 18, bottom: 18, zIndex: 602,
      display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 8,
      width: open ? 'min(460px, calc(100% - 36px))' : undefined,
      maxWidth: 'calc(100% - 36px)',
    }}>
      {open && (
        <div
          className="fade-in"
          style={{
            width: '100%',
            background: colors.overlayBg,
            border: '1px solid ' + colors.border,
            borderRadius: POPUP_RADIUS,
            boxShadow: 'var(--niq-popup-shadow)',
            padding: 10,
            display: 'flex', flexDirection: 'column', gap: 6,
          }}
        >
          <textarea
            ref={areaRef}
            value={text}
            placeholder={t('response.quick.placeholder')}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              // Enter sends, Shift+Enter breaks the line, and an IME
              // composition keeps Enter for itself.
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault()
                send()
              }
            }}
            rows={3}
            style={{
              // No frame of its own: the floating box around it is the one
              // surface, and the text sits directly on it.
              resize: 'none', outline: 'none', fontFamily: 'inherit',
              border: 'none', background: 'transparent', color: colors.text,
              fontSize: fontSizes.md, lineHeight: 1.5, padding: '6px 8px',
            }}
          />
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>
              {t('response.quick.hint')}
            </span>
            <TextButton
              size="xs"
              tone="accent"
              disabled={!canSend}
              onClick={send}
              style={{ marginLeft: 'auto' }}
            >
              {sending ? t('response.quick.sending') : t('response.quick.send')}
            </TextButton>
          </div>
        </div>
      )}
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        {status}
        <span
          role="button"
          aria-label={t('response.quick.tooltip')}
          title={t('response.quick.tooltip')}
          onClick={() => setOpen(v => !v)}
          className="btn-hover"
          style={{
            // A word button rather than a bare icon dot: a frame big enough to
            // hit, sized like the other small controls (32px tall), with the
            // label saying what it does.
            cursor: 'pointer', height: 32, padding: '0 12px', borderRadius: 'var(--niq-control-radius)',
            display: 'inline-flex', alignItems: 'center',
            background: colors.bg, border: '1px solid ' + colors.border,
            color: open ? colors.accent : colors.textMuted,
            fontSize: fontSizes.sm, whiteSpace: 'nowrap',
            boxShadow: '0 2px 8px rgba(0,0,0,0.15)', userSelect: 'none',
          }}
        >
          {t('response.quick.tooltip')}
        </span>
      </div>
    </div>
  )
}
