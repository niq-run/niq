import { useState } from 'react'
import Modal from '../ui/Modal'
import { Field, TextArea } from '../ui/Form'
import TextButton from '../ui/TextButton'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { parseWorkerJson } from './workerJson'

// WorkerJsonImportDialog accepts a workers.json worker declaration (or a
// README-provided JSON config) and hands the parsed object to the create form
// prefilled; nothing is created until the user confirms that form.
export default function WorkerJsonImportDialog({ onClose, onImport }: {
  onClose: () => void
  onImport: (raw: Record<string, unknown>) => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [text, setText] = useState('')
  const [error, setError] = useState('')

  const run = () => {
    const parsed = parseWorkerJson(text)
    if (parsed.error || !parsed.raw) {
      const key = parsed.error ?? 'invalidJson'
      setError(t(`workers.jsonImport.error.${key}`))
      return
    }
    onImport(parsed.raw)
  }

  return (
    <Modal
      onClose={onClose}
      title={t('workers.jsonImport.title')}
      width={560}
      footer={(
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 10 }}>
          <TextButton onClick={onClose}>{t('wd.cancel')}</TextButton>
          <TextButton tone="accent" disabled={!text.trim()} onClick={run}>{t('workers.jsonImport.next')}</TextButton>
        </div>
      )}
    >
      <Field label={t('workers.jsonImport.label')} hint={t('workers.jsonImport.hint')}>
        <TextArea
          value={text}
          onChange={(e) => { setText(e.target.value); setError('') }}
          placeholder={'{\n  "id": "my-worker",\n  "type": "reason",\n  "placement": "in-process",\n  "label": "My Worker",\n  "tags": ["ops"],\n  "params": {\n    "provider": "opencode",\n    "model": "deepseek-v4.1-flash"\n  }\n}'}
          style={{ minHeight: 220, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}
          autoFocus
        />
      </Field>
      {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm, marginTop: 8 }}>{error}</div>}
    </Modal>
  )
}
