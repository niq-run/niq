import { useEffect } from 'react'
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
  useEffect(() => {
    if (!focusId) return
    const el = document.getElementById('elicitation-' + focusId)
    if (!el || typeof el.scrollIntoView !== 'function') return
    const raf = requestAnimationFrame(() => {
      el.scrollIntoView({ block: 'center', behavior: 'smooth' })
    })
    return () => cancelAnimationFrame(raf)
  }, [focusId])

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
      <div style={{ flex: 1, minWidth: 0, overflowY: 'auto', padding: isMobile ? 16 : 24 }}>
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
              <ElicitationCard key={e.id} entry={e} onAnswer={onAnswer} />
            ))}
          </>
        )}
      </div>
    </div>
  )
}
