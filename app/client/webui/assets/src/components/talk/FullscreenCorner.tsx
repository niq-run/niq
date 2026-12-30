// Shared bottom-right corner for every fullscreen surface (reply reader,
// Markdown table, Mermaid diagram; app-level, split-pane and other-pane). It
// renders the same quick-send input and live working/unread status everywhere.
import { createContext, useContext, useEffect, useRef, useState } from 'react'
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import QuickSend from './QuickSend'
import { useFullscreenLive } from './fullscreenLive'

type QuickSendFn = (text: string) => Promise<boolean>

export const QuickSendContext = createContext<QuickSendFn | undefined>(undefined)

export default function FullscreenCorner({ onSend, onClose, position = 'fixed' }: {
  // Explicit sender; falls back to the one provided by the response card
  // whose markdown owns the table/diagram.
  onSend?: QuickSendFn
  // Close the fullscreen surface when the live status returns to the latest
  // conversation message.
  onClose?: () => void
  position?: 'fixed' | 'absolute'
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const contextSend = useContext(QuickSendContext)
  const send = onSend ?? contextSend
  const live = useFullscreenLive()
  const openingTailRef = useRef(live.tailId)
  const [newSinceOpen, setNewSinceOpen] = useState(false)
  useEffect(() => {
    const tail = live.tailId
    if (!tail) return
    if (openingTailRef.current === undefined) {
      openingTailRef.current = tail
      return
    }
    if (tail !== openingTailRef.current) setNewSinceOpen(true)
  }, [live.tailId])
  const active = live.active
  const unread = live.unread || newSinceOpen
  const liveLabel = active
    ? t('response.fullscreen.live.working')
    : unread
      ? t('response.fullscreen.live.unread')
      : ''
  const liveTitle = active
    ? t('response.fullscreen.live.workingTitle')
    : t('response.fullscreen.live.unreadTitle')
  const returnToLatest = () => { onClose?.(); live.returnToLatest?.() }
  const liveStatus = liveLabel ? (
    <span
      key={`${colors.bg}|${colors.accent}`}
      role="button"
      tabIndex={0}
      className={'btn-hover fullscreen-live-btn' + (active ? ' is-active' : '')}
      data-fullscreen-live=""
      data-state={active ? 'working' : 'unread'}
      data-active={active ? '' : undefined}
      data-unread={unread ? '' : undefined}
      title={liveTitle}
      aria-label={liveTitle}
      onClick={returnToLatest}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          returnToLatest()
        }
      }}
      style={{
        cursor: 'pointer', height: 32, padding: '0 12px', borderRadius: 'var(--niq-control-radius)',
        display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
        background: colors.bg,
        border: '1px solid ' + colors.accent,
        color: colors.accent,
        fontSize: fontSizes.sm, whiteSpace: 'nowrap',
        boxShadow: '0 2px 8px rgba(0,0,0,0.15)', userSelect: 'none',
      }}
    >
      <span className="fullscreen-live-label">{liveLabel}</span>
    </span>
  ) : null

  if (send) return <QuickSend onSend={send} status={liveStatus} position={position} />
  if (!liveStatus) return null
  return (
    <div style={{ position, right: 18, bottom: 18, zIndex: 602, display: 'flex', alignItems: 'center', gap: 8 }}>
      {liveStatus}
    </div>
  )
}
