// QuickSend is the full-screen reader's corner: a floating button that opens
// a small message box over the page, so a reply can be sent without leaving
// what you were reading. Sending hides the box again and the reader stays
// where it was -- this is a quick aside, not a trip back to the conversation.
import { useEffect, useRef, useState } from 'react'
import { fontSizes, POPUP_RADIUS, useTheme } from '../theme'
import { useI18n } from '../i18n'
import { pushEscape } from './escapeStack'
import TextButton from './TextButton'

export default function QuickSend({ onSend }: {
  // Resolves true when the message went out: the box then clears and closes.
  // False keeps the text (no addressee, or the send failed).
  onSend: (text: string) => Promise<boolean>
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const [sending, setSending] = useState(false)
  const areaRef = useRef<HTMLTextAreaElement>(null)
  const canSend = text.trim().length > 0 && !sending

  // Opening focuses the box, and Escape closes it FIRST: the reader pushed its
  // own handler on mount, this one sits above it while the box is open.
  useEffect(() => {
    if (!open) return
    areaRef.current?.focus()
    return pushEscape(() => setOpen(false))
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
    <div style={{
      position: 'fixed', right: 18, bottom: 52, zIndex: 602,
      display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 8,
    }}>
      {open && (
        <div
          className="fade-in"
          style={{
            width: 'min(460px, calc(100vw - 36px))',
            background: colors.overlayBg,
            border: '1px solid ' + colors.border,
            borderRadius: POPUP_RADIUS,
            boxShadow: '0 10px 30px rgba(0,0,0,0.3)',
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
              resize: 'none', outline: 'none', fontFamily: 'inherit',
              border: '1px solid ' + colors.border, borderRadius: 4,
              background: colors.inputBg, color: colors.text,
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
      <span
        role="button"
        aria-label={t('response.quick.tooltip')}
        title={t('response.quick.tooltip')}
        onClick={() => setOpen(v => !v)}
        className="btn-hover"
        style={{
          cursor: 'pointer', width: 34, height: 34, borderRadius: 17,
          display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
          background: colors.bg, border: '1px solid ' + colors.border,
          color: open ? colors.accent : colors.textMuted,
          boxShadow: '0 2px 8px rgba(0,0,0,0.15)', userSelect: 'none',
        }}
      >
        {/* A pencil: writing a message, not navigating away. */}
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path
            d="M2.5 13.5l1-3.5 7-7a1.4 1.4 0 0 1 2 2l-7 7-3 1.5z"
            stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round"
          />
        </svg>
      </span>
    </div>
  )
}
