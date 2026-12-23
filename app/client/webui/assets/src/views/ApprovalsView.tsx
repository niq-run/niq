import { useEffect, useRef } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import ViewHeader from '../components/shell/ViewHeader'
import ElicitationCard, { type ElicitationAnswer } from '../components/elicitation/ElicitationCard'
import type { ElicitationEntry } from '../types'

interface ApprovalsViewProps {
  pending: ElicitationEntry[]
  decided: ElicitationEntry[]
  onAnswer: (entry: ElicitationEntry, answer: ElicitationAnswer) => Promise<void> | void
  isMobile: boolean
  focusId?: string | null
}

// ApprovalsView is the unified human-action inbox: pending decision, form and
// URL/OAuth elicitations from all workers on top, with the durable decided
// history below. Each card renders and answers its own mode against
// requested_schema / presentation metadata.
export default function ApprovalsView({ pending, decided, onAnswer, isMobile, focusId }: ApprovalsViewProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const scrollerRef = useRef<HTMLDivElement>(null)
  // A focus jump scrolls the list itself, once, after the target card has
  // rendered and settled its height. Align the card's top near the top edge
  // (not its centre): a tall approval card centred would leave its header off
  // screen and read like the scroll landed on the wrong item.
  const scrolledFocusRef = useRef<string | null>(null)
  useEffect(() => {
    if (!focusId) {
      scrolledFocusRef.current = null
      return
    }
    if (scrolledFocusRef.current === focusId) return
    if (!document.getElementById('elicitation-' + focusId) || !scrollerRef.current) return
    let raf1 = 0
    let raf2 = 0
    raf1 = requestAnimationFrame(() => {
      raf2 = requestAnimationFrame(() => {
        const scroller = scrollerRef.current
        const el = document.getElementById('elicitation-' + focusId)
        if (!scroller || !el) return
        const scrollerRect = scroller.getBoundingClientRect()
        const elRect = el.getBoundingClientRect()
        // Small top inset (< the 10px gap between cards) so the previous card
        // cannot peek above the focused one.
        const top = elRect.top - scrollerRect.top + scroller.scrollTop - 8
        const maxTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight)
        scroller.scrollTo({ top: Math.max(0, Math.min(maxTop, top)), behavior: 'smooth' })
        scrolledFocusRef.current = focusId
      })
    })
    return () => {
      cancelAnimationFrame(raf1)
      cancelAnimationFrame(raf2)
    }
  }, [focusId, pending.length, decided.length])

  return (
    <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      {!isMobile && (
        <ViewHeader
          title={t('elicitations.title')}
          right={pending.length > 0 ? (
            <span style={{ fontSize: fontSizes.sm, color: colors.textDim }}>
              {t('elicitations.pendingCount', { n: pending.length })}
            </span>
          ) : undefined}
        />
      )}
      <div ref={scrollerRef} style={{ flex: 1, minWidth: 0, overflowY: 'auto', padding: isMobile ? 16 : 24 }}>
        {pending.length === 0 && decided.length === 0 && (
          <div style={{ color: colors.textDim, fontSize: fontSizes.md }}>{t('elicitations.empty')}</div>
        )}

        {pending.map((e) => (
          <ElicitationCard
            key={e.id}
            entry={e}
            onAnswer={onAnswer}
            anchorId={'elicitation-' + e.id}
            highlight={focusId === e.id}
          />
        ))}

        {decided.length > 0 && (
          <>
            <div style={{ color: colors.textDim, fontSize: fontSizes.sm, margin: pending.length > 0 ? '22px 0 10px' : '0 0 10px' }}>
              {t('elicitations.history')}
            </div>
            {decided.map((e) => (
              <ElicitationCard
                key={e.id}
                entry={e}
                onAnswer={onAnswer}
                anchorId={'elicitation-' + e.id}
                highlight={focusId === e.id}
              />
            ))}
          </>
        )}
      </div>
    </div>
  )
}
