import JsonImportDialog from '../ui/JsonImportDialog'
import { useI18n } from '../../i18n'
import { parseMcpServersJSON, type ImportedMcpServer } from './mcp-utils'

// McpJsonImportDialog turns a pasted MCP configuration into server rows. It
// understands the `{"mcpServers": {...}}` wrapper most providers publish, a
// plain array, and a single server object.
export default function McpJsonImportDialog({ onClose, onImport }: {
  onClose: () => void
  onImport: (servers: ImportedMcpServer[]) => void
}) {
  const { t } = useI18n()
  return (
    <JsonImportDialog
      title={t('mcp.import.title')}
      label={t('mcp.import.label')}
      hint={t('mcp.import.hint')}
      placeholder={'{\n  "mcpServers": {\n    "github": { "url": "https://api.githubcopilot.com/mcp", "headers": { "Authorization": "Bearer ${vault://github}" } }\n  }\n}'}
      cancelLabel={t('mcp.import.cancel')}
      submitLabel={t('mcp.import.do')}
      textAreaStyle={{ minHeight: 190 }}
      parse={(text) => {
        const parsed = parseMcpServersJSON(text)
        if (parsed.error) return { error: t('mcp.import.error') }
        return { value: parsed.servers }
      }}
      onImport={onImport}
      closeAfterImport
      onClose={onClose}
    />
  )
}
