import JsonImportDialog from '../ui/JsonImportDialog'
import { useI18n } from '../../i18n'
import { parseWorkerJson } from './workerJson'

// WorkerJsonImportDialog accepts a workers.json worker declaration (or a
// README-provided JSON config) and hands the parsed object to the create form
// prefilled; nothing is created until the user confirms that form.
export default function WorkerJsonImportDialog({ onClose, onImport }: {
  onClose: () => void
  onImport: (raw: Record<string, unknown>) => void
}) {
  const { t } = useI18n()
  return (
    <JsonImportDialog
      title={t('workers.jsonImport.title')}
      label={t('workers.jsonImport.label')}
      hint={t('workers.jsonImport.hint')}
      placeholder={'{\n  "id": "my-worker",\n  "type": "reason",\n  "placement": "in-process",\n  "label": "My Worker",\n  "tags": ["ops"],\n  "params": {\n    "provider": "opencode",\n    "model": "deepseek-v4.1-flash"\n  }\n}'}
      cancelLabel={t('wd.cancel')}
      submitLabel={t('workers.jsonImport.next')}
      textAreaStyle={{ minHeight: 220, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}
      parse={(text) => {
        const parsed = parseWorkerJson(text)
        if (parsed.error || !parsed.raw) {
          const key = parsed.error ?? 'invalidJson'
          return { error: t(`workers.jsonImport.error.${key}`) }
        }
        return { value: parsed.raw }
      }}
      onImport={onImport}
      onClose={onClose}
    />
  )
}
