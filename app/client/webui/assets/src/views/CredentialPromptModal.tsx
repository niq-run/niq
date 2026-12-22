import Modal from '../components/ui/Modal'
import { useI18n } from '../i18n'
import ElicitationCard, { type ElicitationAnswer } from '../components/elicitation/ElicitationCard'
import type { ElicitationEntry } from '../types'

interface Props {
  entry: ElicitationEntry | null
  onAnswer: (entry: ElicitationEntry, answer: ElicitationAnswer) => Promise<void> | void
}

// CredentialPromptModal auto-opens for the first pending credential token /
// OAuth device elicitation. It uses the same ElicitationCard renderer as the
// inbox; token values are written directly to the credential store by the
// parent and only secret references travel over the bus.
export default function CredentialPromptModal({ entry, onAnswer }: Props) {
  const { t } = useI18n()
  if (!entry) return null
  const ctx = entry.context ?? {}
  const name = String(ctx.label || ctx.provider || ctx.name || entry.message || t('credentialPrompt.title'))
  const close = () => { void Promise.resolve(onAnswer(entry, { action: 'cancel' })).catch(() => {}) }
  return (
    <Modal onClose={close} title={t('credentialPrompt.heading', { name })} width={460} zIndex={320} padded={false}>
      <div style={{ padding: 16 }}>
        <ElicitationCard entry={entry} onAnswer={onAnswer} embedded />
      </div>
    </Modal>
  )
}
