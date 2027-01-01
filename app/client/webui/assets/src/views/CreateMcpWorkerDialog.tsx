import { useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { createWorker } from '../services/api'
import { isValidMcpURL } from '../components/mcp/mcp-utils'
import { buttonStyles, CONTROL_H, Field, TextInput } from '../components/ui/Form'
import KeyValueList from '../components/ui/KeyValueList'
import SecretInput from '../components/security/SecretInput'
import TagInput from '../components/ui/TagInput'
import TextButton from '../components/ui/TextButton'
import EditableList from '../components/ui/EditableList'
import McpJsonImportDialog from '../components/mcp/McpJsonImportDialog'
import Modal from '../components/ui/Modal'
import { isValidWorkerId } from '../ids'
import { CardHeader, cardHeaderRemoveStyle, MCP_HEADER_KEY_SUGGESTIONS } from '../components/mcp/mcp-ui'

interface CreateMcpWorkerDialogProps {
  open: boolean
  onClose: () => void
  // Tag suggestions from existing workers, offered as one-click chips.
  tagSuggestions?: string[]
  // onCreated receives the new worker's id so the caller can select it.
  onCreated: (id: string) => void
}

// One server being composed in the form. `key` is UI-only (a stable React key);
// the worker itself only ever sees name/url/protocol/headers/allowed_tools.
interface DraftServer {
  key: number
  name: string
  url: string
  protocol: string
  headers: Record<string, string>
  allowedTools: string[]
}

let draftKey = 1
function emptyServer(): DraftServer {
  return { key: draftKey++, name: '', url: '', protocol: 'streamable-http', headers: {}, allowedTools: [] }
}

// CreateMcpWorkerDialog is the MCP view's own creation form. It is deliberately
// NOT the generic worker form: an mcp worker's meaningful inputs are its server
// set, so the form composes several servers directly instead of asking for a
// JSON blob (or accepting one via the import dialog).
export default function CreateMcpWorkerDialog({ open, onClose, tagSuggestions = [], onCreated }: CreateMcpWorkerDialogProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [id, setId] = useState('')
  const [description, setDescription] = useState('')
  const [tags, setTags] = useState<string[]>([])
  const [servers, setServers] = useState<DraftServer[]>([emptyServer()])
  const [headerAdd, setHeaderAdd] = useState<Record<number, number>>({})
  const [importOpen, setImportOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')

  if (!open) return null

  const btn = buttonStyles(colors)

  const patchServer = (key: number, patch: Partial<DraftServer>) => {
    setServers((prev) => prev.map((s) => (s.key === key ? { ...s, ...patch } : s)))
  }

  const reset = () => {
    setId('')
    setDescription('')
    setTags([])
    setServers([emptyServer()])
    setNote('')
  }

  const submit = async () => {
    if (busy) return
    setNote('')

    const workerID = id.trim()
    if (!isValidWorkerId(workerID)) {
      setNote(t('workers.create.errId'))
      return
    }

    // Only rows the user actually started filling count; a half-filled row is
    // an error rather than silently dropped.
    const filled = servers.filter(
      (s) => s.name.trim() || s.url.trim() || Object.keys(s.headers).length > 0 || s.allowedTools.length > 0,
    )
    const list: Record<string, unknown>[] = []
    const seen = new Set<string>()
    for (const s of filled) {
      const name = s.name.trim()
      const url = s.url.trim()
      if (!name || !url) {
        setNote(t('mcp.create.errServerFields'))
        return
      }
      if (!isValidMcpURL(url)) {
        setNote(t('mcp.create.errServerUrl', { name }))
        return
      }
      if (seen.has(name)) {
        setNote(t('mcp.create.errDuplicate', { name }))
        return
      }
      seen.add(name)
      const hasHeaders = Object.keys(s.headers).length > 0
      const allowed = s.allowedTools.map((x) => x.trim()).filter(Boolean)
      list.push({
        name,
        url,
        protocol: s.protocol,
        ...(hasHeaders ? { headers: s.headers } : {}),
        ...(allowed.length > 0 ? { allowed_tools: allowed } : {}),
      })
    }

    const params: Record<string, unknown> = { servers: list }
    const body: Record<string, unknown> = { type: 'mcp', id: workerID, placement: 'in-process', params }
    if (tags.length > 0) body.tags = tags
    if (description.trim()) body.description = description.trim()

    setBusy(true)
    try {
      await createWorker(body)
      reset()
      onCreated(workerID)
    } catch (e) {
      setNote((e as Error)?.message || 'create failed')
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      onClose={onClose}
      title={t('mcp.create.title')}
      width={560}
      maxHeight="86vh"
      footer={(
        <div style={{ display: 'flex', gap: 8 }}>
          <span
            onClick={submit}
            className="btn-hover"
            style={{ ...btn.accent, cursor: busy ? 'default' : 'pointer', opacity: busy ? 0.6 : 1 }}
          >
            {busy ? t('mcp.create.saving') : t('mcp.create.submit')}
          </span>
          <span onClick={onClose} className="btn-hover" style={btn.ghost}>
            {t('mcp.server.cancel')}
          </span>
        </div>
      )}
    >
      <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.5, marginBottom: 12 }}>
        {t('mcp.create.intro')} {t('mcp.protocol.note')}
      </div>

      <Field label={t('mcp.create.id')}>
        <TextInput value={id} onChange={(e) => setId(e.target.value)} placeholder="mcp" autoFocus />
      </Field>
      <Field label={t('mcp.create.description')}>
        <TextInput
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder={t('mcp.create.descriptionPlaceholder')}
        />
      </Field>
      <Field label={t('mcp.create.tags')}>
        <TagInput
          value={tags}
          onChange={setTags}
          suggestions={tagSuggestions}
          placeholder={t('unit.create.tags.placeholder')}
        />
      </Field>

      {/* The server set: several per worker, composed one card at a time. */}
      <EditableList
        variant="cards"
        title={t('mcp.create.servers')}
        titleStyle={{ color: colors.textMuted }}
        headerRight={(
          <TextButton tone="accent" onClick={() => setImportOpen(true)}>{t('mcp.import.button')}</TextButton>
        )}
        addLabel={t('mcp.server.add')}
        onAdd={() => setServers((prev) => [...prev, emptyServer()])}
        rows={servers.map((s, i) => ({
          key: s.key,
          content: (
            <>
              <CardHeader
                title={t('mcp.create.serverN', { n: i + 1 })}
                colors={colors}
                action={(
                  <TextButton
                    style={cardHeaderRemoveStyle(colors)}
                    onClick={() => setServers((prev) => prev.filter((x) => x.key !== s.key))}
                  >
                    {t('mcp.create.removeServer')}
                  </TextButton>
                )}
              />

              <Field label={t('mcp.server.name')}>
                <TextInput
                  value={s.name}
                  onChange={(e) => patchServer(s.key, { name: e.target.value })}
                  placeholder="github"
                />
              </Field>

              <Field label={t('mcp.server.url')}>
                <TextInput
                  value={s.url}
                  onChange={(e) => patchServer(s.key, { url: e.target.value })}
                  placeholder="https://api.githubcopilot.com/mcp"
                />
              </Field>

              <Field
                label={t('mcp.server.headers')}
                right={
                  <TextButton
                    band
                    tone="accent"
                    style={{ height: CONTROL_H }}
                    onClick={() => setHeaderAdd((prev) => ({ ...prev, [s.key]: (prev[s.key] || 0) + 1 }))}
                  >
                    + {t('providers.field.headerAdd')}
                  </TextButton>
                }
              >
                <KeyValueList
                  value={s.headers}
                  onChange={(h) => patchServer(s.key, { headers: h })}
                  keyPlaceholder={t('mcp.server.headers.keyPlaceholder')}
                  keySuggestions={MCP_HEADER_KEY_SUGGESTIONS}
                  valuePlaceholder="Bearer ${vault://name}"
                  showAdd={false}
                  addNonce={headerAdd[s.key] || 0}
                  emptyText={t('mcp.server.headers.empty')}
                  renderValue={(key, value, onChange, placeholder) => (
                    <SecretInput
                      value={value}
                      onChange={onChange}
                      placeholder={placeholder}
                      withTemplate
                      defaultTemplate={key.trim().toLowerCase() === 'authorization'}
                      composePlain={(ref) => '${' + ref + '}'}
                      composeTemplate={(ref) => 'Bearer ${' + ref + '}'}
                    />
                  )}
                />
              </Field>

              <Field label={t('mcp.server.allowedTools')} hint={t('mcp.server.allowedToolsHint')}>
                <TagInput
                  value={s.allowedTools}
                  onChange={(tools) => patchServer(s.key, { allowedTools: tools })}
                  placeholder={t('mcp.server.allowedToolsPlaceholder')}
                />
              </Field>
            </>
          ),
        }))}
        itemStyle={{ background: colors.bg }}
        itemContentStyle={{ padding: 12 }}
      />

      {note && <div style={{ fontSize: fontSizes.sm, color: colors.toolFailed, marginTop: 10, lineHeight: 1.5, wordBreak: 'break-word' }}>{note}</div>}

      {importOpen && (
        <McpJsonImportDialog
          onClose={() => setImportOpen(false)}
          onImport={(imported) => {
            setServers((prev) => {
              const kept = prev.filter((r) => r.name.trim() || r.url.trim() || Object.keys(r.headers).length > 0)
              return [
                ...kept,
                ...imported.map((s) => ({
                  key: draftKey++,
                  name: s.name,
                  url: s.url,
                  protocol: s.protocol || 'streamable-http',
                  headers: s.headers || {},
                  allowedTools: s.allowedTools || [],
                })),
              ]
            })
          }}
        />
      )}
    </Modal>
  )
}
