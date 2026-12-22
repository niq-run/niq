import { useState } from 'react'
import Modal from '../ui/Modal'
import { Field, TextArea } from '../ui/Form'
import TextButton from '../ui/TextButton'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { parseMcpServersJSON, type ImportedMcpServer } from './mcp-utils'

// McpJsonImportDialog turns a pasted MCP configuration into server rows. It
// understands the `{"mcpServers": {...}}` wrapper most providers publish, a
// plain array, and a single server object.
export default function McpJsonImportDialog({ onClose, onImport }: {
  onClose: () => void
  onImport: (servers: ImportedMcpServer[]) => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [text, setText] = useState('')
  const [error, setError] = useState('')

  const run = () => {
    const parsed = parseMcpServersJSON(text)
    if (parsed.error) {
      setError(parsed.error)
      return
    }
    onImport(parsed.servers)
    onClose()
  }

  return (
    <Modal
      onClose={onClose}
      title={t('mcp.import.title')}
      width={560}
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 10 }}>
          <TextButton onClick={onClose}>{t('mcp.import.cancel')}</TextButton>
          <TextButton tone="accent" disabled={!text.trim()} onClick={run}>{t('mcp.import.do')}</TextButton>
        </div>
      }
    >
      <Field label={t('mcp.import.label')} hint={t('mcp.import.hint')}>
        <TextArea
          value={text}
          onChange={(e) => { setText(e.target.value); setError('') }}
          placeholder={'{\n  "mcpServers": {\n    "github": { "url": "https://api.githubcopilot.com/mcp", "headers": { "Authorization": "Bearer ${vault://github}" } }\n  }\n}'}
          style={{ minHeight: 190 }}
          autoFocus
        />
      </Field>
      {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{t('mcp.import.error')}</div>}
    </Modal>
  )
}
