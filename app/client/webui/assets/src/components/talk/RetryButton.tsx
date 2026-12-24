import { useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { retryWorker } from '../../services/api'

// RetryButton asks a worker to re-run its last failed round (worker.retry). It
// is rendered inside the failure block, with the same button shape the
// approval block uses for its actions (border + accent label, 4px 12px).
// Once the request went out it becomes inert; the worker's next reason.start /
// reason.response (or the caller dropping the retryable flag) settles it.
export default function RetryButton({ workerId }: { workerId: string }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [state, setState] = useState<'idle' | 'sending' | 'sent' | 'error'>('idle')
  const disabled = state === 'sending' || state === 'sent'
  const onClick = async () => {
    if (disabled) return
    setState('sending')
    try {
      await retryWorker(workerId)
      setState('sent')
    } catch {
      setState('error')
    }
  }
  const label = state === 'sending' ? t('response.retry.sending')
    : state === 'sent' ? t('response.retry.sent')
    : state === 'error' ? t('response.retry.failed')
    : t('response.retry')
  return (
    <span
      role="button"
      aria-disabled={disabled || undefined}
      onClick={disabled ? undefined : onClick}
      title={t('response.retry.tooltip')}
      className={disabled ? undefined : 'btn-hover'}
      style={{
        cursor: disabled ? 'default' : 'pointer',
        display: 'inline-flex',
        alignItems: 'center',
        border: '1px solid ' + (state === 'error' ? colors.toolFailed : colors.border),
        color: state === 'error' ? colors.toolFailed : colors.accent,
        borderRadius: 4,
        padding: '4px 12px',
        fontSize: fontSizes.md,
        lineHeight: 1.4,
        userSelect: 'none',
        opacity: disabled ? 0.6 : 1,
      }}
    >
      {label}
    </span>
  )
}
