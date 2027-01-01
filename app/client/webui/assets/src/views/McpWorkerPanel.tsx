import { useEffect, useMemo, useRef, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { type WorkerInfo, type McpServerInfo, type McpToolInfo } from '../types'
import KeyValueList from '../components/ui/KeyValueList'
import McpJsonImportDialog from '../components/mcp/McpJsonImportDialog'
import SecretInput from '../components/security/SecretInput'
import TagInput from '../components/ui/TagInput'
import TextButton from '../components/ui/TextButton'
import { CONTROL_H, Field, TextInput } from '../components/ui/Form'
import SelectDropdown from '../components/ui/SelectDropdown'
import {
  mcpDeclared,
  mcpServersParam,
  mcpWriteParams,
  isValidMcpURL,
  type DeclaredMcpServer,
} from '../components/mcp/mcp-utils'
import {
  CardHeader,
  Chip,
  MCP_HEADER_KEY_SUGGESTIONS,
  Section,
  cardHeaderRemoveStyle,
  errText,
  hintStyle,
  monoFont,
  preStyle,
} from '../components/mcp/mcp-ui'
import {
  mcpListServers,
  mcpListTools,
  mcpDescribeTool,
  mcpAddServer,
  mcpUpdateServer,
  mcpRemoveServer,
  startWorker,
  restartWorker,
  updateWorkerParams,
  deleteWorker,
} from '../services/api'

// DraftServer is one server being edited. `orig` is the existing server's name
// (undefined for a newly added row); the o* fields are what the draft started
// from, so saving replays only what actually changed.
interface DraftServer {
  key: number
  orig?: string
  name: string
  url: string
  protocol: string
  headers: Record<string, string>
  allowedTools: string[]
  oURL: string
  oProtocol: string
  oHeaders: string
  oAllowed: string
}

let draftKey = 1

// headersKey is the stable identity of a header map, used only to decide whether
// a draft row changed. Key order is irrelevant; values are compared verbatim.
function headersKey(headers: Record<string, string>): string {
  return JSON.stringify(Object.keys(headers).sort().map((k) => [k, headers[k]]))
}

// McpWorkerPanel is one mcp worker: its server set. Every detail is edited
// through one explicit EDIT → SAVE flow. A running worker takes the live bus
// events (add/remove/update); an offline one has only its declaration to edit,
// applied on the next start.
export default function McpWorkerPanel({
  worker,
  isMobile,
  onRefresh,
  onDeleted,
  reloadSignal,
}: {
  worker: WorkerInfo
  isMobile: boolean
  onRefresh?: () => void
  // onDeleted drops the worker from the parent's selection after the delete
  // succeeded; the roster itself refreshes through onRefresh.
  onDeleted?: (id: string) => void
  reloadSignal: number
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const online = worker.online !== false
  const decl = useMemo(() => mcpDeclared(worker.params), [worker.params])

  // The declaration as we persist it back (flat; a legacy nested params.mcp is
  // merged in). A ref so consecutive saves compose instead of racing the poll.
  const paramsRef = useRef<Record<string, unknown>>(mcpWriteParams(worker.params))

  const [servers, setServers] = useState<McpServerInfo[]>(decl.servers)
  const [loading, setLoading] = useState(online)
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState('')
  const [nonce, setNonce] = useState(0)

  // An offline worker cannot answer on the bus: its edits go straight to the
  // declaration and wait for the next start.
  const useDecl = !online
  // A declared-but-stopped worker cannot be restarted into existence: its edits
  // wait for the start button.
  const canRestart = online && !(!!worker.managed && worker.state === 'stopped')

  useEffect(() => {
    if (!online) {
      setServers(decl.servers)
      setLoading(false)
      return
    }
    let cancelled = false
    const run = async () => {
      setLoading(true)
      setError('')
      try {
        const list = await mcpListServers(worker.id)
        if (cancelled) return
        if (!list.ok) throw new Error(list.error || 'mcp.server.list failed')
        setServers(Array.isArray(list.result) ? (list.result as McpServerInfo[]) : [])
      } catch (e) {
        if (!cancelled) setError(errText(e))
      } finally {
        if (!cancelled) setLoading(false)
      }
    }
    void run()
    return () => {
      cancelled = true
    }
    // decl is deliberately not a dependency: its identity changes on every
    // worker-list poll while its meaningful values do not.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [worker.id, online, nonce, reloadSignal])

  // ── draft ──
  const [editing, setEditing] = useState(false)
  const [draftServers, setDraftServers] = useState<DraftServer[]>([])
  const [importOpen, setImportOpen] = useState(false)
  // A per-card counter that asks the header editor to append one empty row.
  const [headerAdd, setHeaderAdd] = useState<Record<number, number>>({})

  const declaredServers = (): DeclaredMcpServer[] => mcpServersParam(paramsRef.current)
  const declaredServer = (name: string): DeclaredMcpServer | undefined =>
    declaredServers().find((d) => d.name === name)

  const startEditing = () => {
    setError('')
    setNote('')
    setDraftServers(
      servers.map((s) => {
        const protocol = s.protocol || 'streamable-http'
        const declared = declaredServer(s.name)
        const headers = { ...(declared?.headers || {}) }
        const allowedTools = [...(declared?.allowedTools || [])]
        return {
          key: draftKey++,
          orig: s.name,
          name: s.name,
          url: s.url || '',
          protocol,
          headers,
          allowedTools,
          oURL: s.url || '',
          oProtocol: protocol,
          oHeaders: headersKey(headers),
          oAllowed: allowedTools.join('\n'),
        }
      }),
    )
    setEditing(true)
  }

  const cancelEditing = () => {
    setEditing(false)
    setError('')
    setNote('')
  }

  const patchDraft = (key: number, patch: Partial<DraftServer>) => {
    setDraftServers((prev) => prev.map((r) => (r.key === key ? { ...r, ...patch } : r)))
  }

  const addDraftServer = () => {
    setDraftServers((prev) => [
      ...prev,
      {
        key: draftKey++,
        name: '',
        url: '',
        protocol: 'streamable-http',
        headers: {},
        allowedTools: [],
        oURL: '',
        oProtocol: 'streamable-http',
        oHeaders: '[]',
        oAllowed: '',
      },
    ])
  }

  // declareAndApply merges a params patch into the declaration, persists it and
  // (unless told otherwise) restarts the worker, since params are build-time
  // input. This is the only editing path an offline worker has.
  const declareAndApply = async (
    patch: Record<string, unknown>,
    opts: { restart?: boolean } = {},
  ): Promise<boolean> => {
    if (busy) return false
    setBusy('save')
    setError('')
    setNote('')
    const next = { ...paramsRef.current, ...patch }
    try {
      await updateWorkerParams(worker.id, next)
      paramsRef.current = next
      if ('servers' in patch && Array.isArray(patch.servers)) setServers(patch.servers as McpServerInfo[])
      let restarted = false
      if (opts.restart !== false && canRestart) {
        try {
          await restartWorker(worker.id)
          restarted = true
        } catch {
          // Persisted but not applied yet — the restart button retries.
        }
      }
      setNote(restarted ? t('mcp.decl.savedRestarted') : t('mcp.decl.saved'))
      onRefresh?.()
      setTimeout(() => setNonce((n) => n + 1), restarted ? 2000 : 300)
      return true
    } catch (e) {
      setError(errText(e))
      return false
    } finally {
      setBusy('')
    }
  }

  // saveEdits validates the draft, then applies it. A failure stops the run with
  // a precise message and keeps the draft open for a retry.
  const saveEdits = async () => {
    if (busy) return
    setError('')
    setNote('')

    const rows = draftServers.filter(
      (r) => r.name.trim() || r.url.trim() || Object.keys(r.headers).length > 0 || r.allowedTools.length > 0,
    )
    const seen = new Set<string>()
    for (const r of rows) {
      const name = r.name.trim()
      const url = r.url.trim()
      if (!name || !url) {
        setError(t('mcp.err.nameUrl'))
        return
      }
      if (!isValidMcpURL(url)) {
        setError(t('mcp.err.url'))
        return
      }
      if (seen.has(name)) {
        setError(t('mcp.errDuplicate', { name }))
        return
      }
      seen.add(name)
    }

    if (useDecl) {
      // The declaration rewrite is the whole change; a missing headers key means
      // "no headers", because the server list is replaced wholesale.
      const out = rows.map((r) => {
        const h = r.headers
        const allowed = r.allowedTools.map((x) => x.trim()).filter(Boolean)
        return {
          name: r.name.trim(),
          url: r.url.trim(),
          protocol: r.protocol,
          ...(Object.keys(h).length > 0 ? { headers: h } : {}),
          ...(allowed.length > 0 ? { allowed_tools: allowed } : {}),
        }
      })
      if (await declareAndApply({ servers: out })) setEditing(false)
      return
    }

    setBusy('save')
    try {
      // Removals first, so a later add can reuse the freed name.
      for (const s of servers) {
        if (seen.has(s.name)) continue
        const r = await mcpRemoveServer(worker.id, s.name)
        if (!r.ok) throw new Error(r.error || 'mcp.server.remove failed')
      }
      for (const r of rows) {
        const name = r.name.trim()
        const hasHeaders = Object.keys(r.headers).length > 0
        const allowed = r.allowedTools.map((x) => x.trim()).filter(Boolean)
        const allowedChanged = allowed.join('\n') !== r.oAllowed
        // A renamed existing server is a remove + add: the old name was removed
        // above, and `mcp.server.update` can only address the current name.
        if (!r.orig || name !== r.orig) {
          const res = await mcpAddServer(worker.id, {
            name,
            url: r.url.trim(),
            protocol: r.protocol,
            ...(hasHeaders ? { headers: r.headers } : {}),
            ...(allowed.length > 0 ? { allowed_tools: allowed } : {}),
          })
          if (!res.ok) throw new Error(res.error || 'mcp.server.add failed')
          continue
        }
        if (
          r.url.trim() === r.oURL &&
          r.protocol === r.oProtocol &&
          headersKey(r.headers) === r.oHeaders &&
          !allowedChanged
        ) {
          continue
        }
        const res = await mcpUpdateServer(worker.id, {
          name,
          url: r.url.trim(),
          protocol: r.protocol,
          // The full maps/lists are sent, so an emptied header list or allowlist
          // clears it.
          headers: r.headers,
          allowed_tools: allowed,
        })
        if (!res.ok) throw new Error(res.error || 'mcp.server.update failed')
      }

      setEditing(false)
      setNote(t('mcp.saved'))
      onRefresh?.()
      setNonce((n) => n + 1)
    } catch (e) {
      setError(errText(e))
    } finally {
      setBusy('')
    }
  }

  // ── tools (read-only, fetched on demand) ──
  const [openServer, setOpenServer] = useState<string | null>(null)
  const [toolsByServer, setToolsByServer] = useState<Record<string, McpToolInfo[]>>({})
  const [toolsBusy, setToolsBusy] = useState('')
  const [toolsErr, setToolsErr] = useState<Record<string, string>>({})
  // Tool definitions are fetched one at a time (mcp.tool.desc), only when the
  // caller expands that tool: the list itself is names and short descriptions.
  const [descByServer, setDescByServer] = useState<Record<string, Record<string, McpToolInfo>>>({})
  const [descBusy, setDescBusy] = useState<Record<string, boolean>>({})
  const [descErr, setDescErr] = useState<Record<string, string>>({})
  const [descOpen, setDescOpen] = useState<Record<string, boolean>>({})

  // loadTools renders a server's list. Expanding uses the worker's cached list
  // (fast); the explicit refresh action asks for a fresh remote fetch, which is
  // also what picks up a fixed credential or a changed server.
  const loadTools = async (name: string, refresh = false) => {
    if (toolsBusy === name) return
    setToolsBusy(name)
    setToolsErr((prev) => ({ ...prev, [name]: '' }))
    try {
      const r = await mcpListTools(worker.id, name, refresh)
      if (!r.ok) throw new Error(r.error || 'mcp.tool.list failed')
      const tools = Array.isArray(r.result) ? (r.result as McpToolInfo[]) : []
      setToolsByServer((prev) => ({ ...prev, [name]: tools }))
      // A refreshed list may carry new schemas: drop the old definitions so an
      // expanded tool fetches the current one.
      setDescByServer((prev) => ({ ...prev, [name]: {} }))
      // A successful tools/list means the worker has a live MCP session for
      // this server. The server list is only a snapshot fetched on open or
      // refresh, so fold that fact back into it: otherwise the status text
      // stays "configured" after a tool list that clearly worked.
      setServers((prev) => prev.map((s) => (
        s.name === name ? { ...s, status: 'connected', tools: tools.length } : s
      )))
    } catch (e) {
      setToolsErr((prev) => ({ ...prev, [name]: errText(e) }))
    } finally {
      setToolsBusy('')
    }
  }

  const loadDesc = async (server: string, tool: string) => {
    const key = server + '\n' + tool
    if (descBusy[key] || descByServer[server]?.[tool]) return
    setDescBusy((prev) => ({ ...prev, [key]: true }))
    setDescErr((prev) => ({ ...prev, [key]: '' }))
    try {
      const r = await mcpDescribeTool(worker.id, server, [tool])
      if (!r.ok) throw new Error(r.error || 'mcp.tool.desc failed')
      // The reply is an array in request order; one name was asked, so its
      // definition is the first item. A per-item error is a failed describe.
      const defs = Array.isArray(r.result) ? (r.result as McpToolInfo[]) : []
      const info = defs[0]
      if (!info) throw new Error('mcp.tool.desc returned no definition')
      if (info.error) throw new Error(info.error)
      setDescByServer((prev) => ({
        ...prev,
        [server]: { ...(prev[server] || {}), [tool]: info },
      }))
    } catch (e) {
      setDescErr((prev) => ({ ...prev, [key]: errText(e) }))
    } finally {
      setDescBusy((prev) => ({ ...prev, [key]: false }))
    }
  }

  const toggleTools = (name: string) => {
    if (openServer === name) {
      setOpenServer(null)
      return
    }
    setOpenServer(name)
    if (!toolsByServer[name] && toolsBusy !== name) void loadTools(name)
  }

  // ── lifecycle ──
  const [lifeBusy, setLifeBusy] = useState(false)
  const stopped = !!worker.managed && worker.state === 'stopped'
  const lifeAction = async () => {
    if (lifeBusy || busy) return
    setLifeBusy(true)
    setError('')
    setNote('')
    try {
      if (stopped) await startWorker(worker.id)
      else await restartWorker(worker.id)
      setNote(stopped ? t('mcp.lifecycle.starting') : t('mcp.lifecycle.restarting'))
      onRefresh?.()
    } catch (e) {
      setError(errText(e))
    } finally {
      setLifeBusy(false)
    }
  }

  // ── delete (two-step: the button only opens the confirmation) ──
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [deleteBusy, setDeleteBusy] = useState(false)
  const doDelete = async () => {
    if (deleteBusy) return
    setDeleteBusy(true)
    setError('')
    setNote('')
    try {
      await deleteWorker(worker.id)
      onDeleted?.(worker.id)
    } catch (e) {
      setError(errText(e))
      setConfirmDelete(false)
    } finally {
      setDeleteBusy(false)
    }
  }

  const cardStyle = {
    border: '1px solid ' + colors.border,
    borderRadius: 'var(--niq-control-radius)',
    background: colors.panelBg,
    padding: 12,
    marginBottom: 8,
  } as const

  return (
    <div style={{ padding: isMobile ? 14 : '16px 20px', display: 'flex', flexDirection: 'column', gap: 12 }}>
      {/* Identity + live status. Actions follow the edit state: an explicit Edit
          first, then Save/Cancel — nothing applies on a bare click. */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
        <span
          title={online ? t('worker.online') : t('worker.offline')}
          style={{ width: 8, height: 8, borderRadius: '50%', flexShrink: 0, background: online ? colors.toolCompleted : colors.textDimmed }}
        />
        <strong style={{ color: colors.text, fontSize: fontSizes.lg }}>{worker.id}</strong>
        <span style={{ color: online ? colors.textDim : colors.textDimmed, fontSize: fontSizes.sm }}>
          {online ? t('worker.online') : t('worker.offline')}
        </span>
        {worker.description && (
          <span style={{ color: colors.textDim, fontSize: fontSizes.sm, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis' }}>
            {'\u00b7 ' + worker.description}
          </span>
        )}
        <span style={{ marginLeft: 'auto', display: 'flex', gap: 4, alignItems: 'center', flexShrink: 0 }}>
          {editing ? (
            <>
              <TextButton band tone="accent" disabled={!!busy} onClick={() => void saveEdits()}>
                {busy ? t('mcp.saving') : t('mcp.save')}
              </TextButton>
              <TextButton band disabled={!!busy} onClick={cancelEditing}>
                {t('mcp.server.cancel')}
              </TextButton>
            </>
          ) : (
            <>
              <TextButton band tone="accent" onClick={startEditing}>{t('mcp.edit')}</TextButton>
              {worker.managed && (
                <TextButton band disabled={lifeBusy || !!busy} onClick={() => void lifeAction()}>
                  {lifeBusy
                    ? (stopped ? t('mcp.lifecycle.starting') : t('mcp.lifecycle.restarting'))
                    : stopped ? t('mcp.lifecycle.start') : t('mcp.lifecycle.restart')}
                </TextButton>
              )}
              <TextButton band onClick={() => setNonce((n) => n + 1)}>{t('workers.refresh')}</TextButton>
              <TextButton band style={{ color: colors.toolFailed }} onClick={() => setConfirmDelete(true)}>
                {t('mcp.delete')}
              </TextButton>
            </>
          )}
        </span>
      </div>

      {confirmDelete && (
        <div
          style={{
            display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap',
            border: '1px solid ' + colors.detailBorder, borderRadius: 'var(--niq-control-radius)',
            background: colors.panelBg, padding: '8px 10px',
          }}
        >
          <span style={{ color: colors.textDim, fontSize: fontSizes.sm }}>
            {t('mcp.delete.confirm', { id: worker.id })}
          </span>
          <span style={{ marginLeft: 'auto', display: 'flex', gap: 4, flexShrink: 0 }}>
            <TextButton
              band
              disabled={deleteBusy}
              style={{ color: colors.toolFailed }}
              onClick={() => void doDelete()}
            >
              {deleteBusy ? t('mcp.deleting') : t('mcp.confirmDelete')}
            </TextButton>
            <TextButton band disabled={deleteBusy} onClick={() => setConfirmDelete(false)}>
              {t('mcp.delete.cancel')}
            </TextButton>
          </span>
        </div>
      )}

      {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5, wordBreak: 'break-word' }}>{error}</div>}
      {note && <div style={{ color: colors.toolCompleted, fontSize: fontSizes.sm, lineHeight: 1.5 }}>{note}</div>}

      {/* Servers: read-only roster, or the editable draft. */}
      <Section
        title={t('mcp.servers.title', { n: editing ? draftServers.length : servers.length })}
        colors={colors}
        right={
          editing ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              <TextButton size="xs" onClick={() => setImportOpen(true)}>{t('mcp.import.button')}</TextButton>
              <TextButton band tone="accent" onClick={addDraftServer}>{t('mcp.server.add')}</TextButton>
            </div>
          ) : undefined
        }
      >
        {!editing && !online && <div style={hintStyle(colors)}>{t('mcp.servers.offline')}</div>}
        {!editing && online && loading && <div style={hintStyle(colors)}>{t('app.loading')}</div>}

        {!editing &&
          !(online && loading) &&
          servers.map((s) => {
            const statusText =
              s.status === 'connected'
                ? t('mcp.status.connected')
                : s.status === 'configured'
                  ? t('mcp.status.configured')
                  : s.status || ''
            const isOpen = openServer === s.name
            const tools = toolsByServer[s.name]
            const declared = declaredServer(s.name)
            const headerCount = Object.keys(declared?.headers || {}).length
            const allowedCount = declared?.allowedTools?.length || 0
            return (
              <div key={s.name} style={cardStyle}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <strong style={{ color: colors.text, fontSize: fontSizes.md }}>{s.name}</strong>
                  {s.protocol && <Chip colors={colors}>{s.protocol}</Chip>}
                  {statusText && <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{statusText}</span>}
                  {typeof s.tools === 'number' && s.tools > 0 && (
                    <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('mcp.toolCount', { n: s.tools })}</span>
                  )}
                  {headerCount > 0 && (
                    <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('mcp.server.headersCount', { n: headerCount })}</span>
                  )}
                  {allowedCount > 0 && (
                    <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('mcp.server.allowedToolsCount', { n: allowedCount })}</span>
                  )}
                  <span style={{ marginLeft: 'auto' }}>
                    <TextButton band tone={isOpen ? 'accent' : 'default'} onClick={() => toggleTools(s.name)}>
                      {isOpen ? t('mcp.server.tools.hide') : t('mcp.server.tools')}
                    </TextButton>
                  </span>
                </div>

                <div style={{ marginTop: 4, fontSize: fontSizes.xs, color: colors.textDim, fontFamily: monoFont, wordBreak: 'break-all' }}>
                  {s.url}
                </div>

                {isOpen && (
                  <div style={{ marginTop: 10, paddingTop: 10, borderTop: '1px solid ' + colors.detailBorder }}>
                    {toolsBusy === s.name ? (
                      <div style={hintStyle(colors)}>{t('mcp.tools.loading')}</div>
                    ) : toolsErr[s.name] ? (
                      <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{toolsErr[s.name]}</div>
                    ) : !tools || tools.length === 0 ? (
                      <div style={hintStyle(colors)}>{t('mcp.tools.none')}</div>
                    ) : (
                      tools.map((tool) => {
                        const dkey = s.name + '\n' + tool.name
                        const desc = descByServer[s.name]?.[tool.name]
                        const expanded = !!descOpen[dkey]
                        return (
                          <div key={tool.name} style={{ marginBottom: 10 }}>
                            <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                              <span
                                role="button"
                                aria-expanded={expanded}
                                className="btn-hover"
                                onClick={() => {
                                  const next = !expanded
                                  setDescOpen((prev) => ({ ...prev, [dkey]: next }))
                                  if (next) void loadDesc(s.name, tool.name)
                                }}
                                style={{
                                  display: 'inline-flex', alignItems: 'center', height: 22,
                                  padding: '0 6px', margin: '0 -6px', borderRadius: 4,
                                  cursor: 'pointer', userSelect: 'none',
                                }}
                              >
                                <code style={{ color: colors.text, fontSize: fontSizes.sm, fontFamily: monoFont, lineHeight: 1 }}>{tool.name}</code>
                              </span>
                              {tool.description && (
                                <span style={{ color: colors.textDim, fontSize: fontSizes.xs, lineHeight: 1.5 }}>{tool.description}</span>
                              )}
                            </div>
                            {expanded && (
                              <div style={{ marginTop: 4 }}>
                                {descBusy[dkey] ? (
                                  <div style={hintStyle(colors)}>{t('mcp.tools.descLoading')}</div>
                                ) : descErr[dkey] ? (
                                  <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{descErr[dkey]}</div>
                                ) : desc ? (
                                  <>
                                    {!!desc.schema && (
                                      <>
                                        <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginTop: 6 }}>{t('mcp.tools.schema')}</div>
                                        <pre style={preStyle(colors)}>{JSON.stringify(desc.schema, null, 2)}</pre>
                                      </>
                                    )}
                                    {!!desc.response && (
                                      <>
                                        <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginTop: 6 }}>{t('mcp.tools.response')}</div>
                                        <pre style={preStyle(colors)}>{JSON.stringify(desc.response, null, 2)}</pre>
                                      </>
                                    )}
                                    {!desc.schema && !desc.response && (
                                      <div style={hintStyle(colors)}>{t('mcp.tools.noSchema')}</div>
                                    )}
                                  </>
                                ) : null}
                              </div>
                            )}
                          </div>
                        )
                      })
                    )}
                    {toolsBusy !== s.name && (
                      <TextButton band onClick={() => void loadTools(s.name, true)}>{t('mcp.tools.refresh')}</TextButton>
                    )}
                  </div>
                )}
              </div>
            )
          })}

        {!editing && !(online && loading) && servers.length === 0 && (
          <div style={hintStyle(colors)}>{t('mcp.servers.none')}</div>
        )}

        {/* Draft: one card per server, all values applied together on Save. */}
        {editing && <div style={{ ...hintStyle(colors), marginBottom: 8 }}>{t('mcp.protocol.note')}</div>}
        {editing &&
          draftServers.map((r) => (
            <div key={r.key} style={cardStyle}>
              <CardHeader
                title={r.orig ? t('mcp.edit.existing') : t('mcp.edit.new')}
                colors={colors}
                marginBottom={12}
                action={(
                  <TextButton
                    style={cardHeaderRemoveStyle(colors)}
                    onClick={() => setDraftServers((prev) => prev.filter((x) => x.key !== r.key))}
                  >
                    {t('mcp.server.remove')}
                  </TextButton>
                )}
              />

              <Field label={t('mcp.server.name')}>
                <TextInput
                  value={r.name}
                  onChange={(e) => patchDraft(r.key, { name: e.target.value })}
                  placeholder="github"
                />
              </Field>

              <Field label={t('mcp.server.url')}>
                <TextInput
                  value={r.url}
                  onChange={(e) => patchDraft(r.key, { url: e.target.value })}
                  placeholder="https://api.githubcopilot.com/mcp"
                />
              </Field>

              <Field
                label={t('mcp.server.headers')}
                hint={useDecl ? t('mcp.server.headers.declHint') : undefined}
                right={
                  <TextButton
                    band
                    tone="accent"
                    style={{ height: CONTROL_H }}
                    onClick={() => setHeaderAdd((prev) => ({ ...prev, [r.key]: (prev[r.key] || 0) + 1 }))}
                  >
                    + {t('providers.field.headerAdd')}
                  </TextButton>
                }
              >
                <KeyValueList
                  value={r.headers}
                  onChange={(h) => patchDraft(r.key, { headers: h })}
                  keyPlaceholder={t('mcp.server.headers.keyPlaceholder')}
                  keySuggestions={MCP_HEADER_KEY_SUGGESTIONS}
                  valuePlaceholder="Bearer ${vault://name}"
                  showAdd={false}
                  addNonce={headerAdd[r.key] || 0}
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
                  value={r.allowedTools}
                  onChange={(tools) => patchDraft(r.key, { allowedTools: tools })}
                  suggestions={(toolsByServer[r.orig || r.name] || []).map((tool) => tool.name)}
                  placeholder={t('mcp.server.allowedToolsPlaceholder')}
                />
              </Field>
            </div>
          ))}

        {editing && draftServers.length === 0 && <div style={hintStyle(colors)}>{t('mcp.servers.none')}</div>}
        {editing && <div style={{ ...hintStyle(colors), marginTop: 8 }}>{t('mcp.servers.editHint')}</div>}
      </Section>

      {importOpen && (
        <McpJsonImportDialog
          onClose={() => setImportOpen(false)}
          onImport={(imported) => {
            setDraftServers((prev) => [
              ...prev,
              ...imported.map((s) => ({
                key: draftKey++,
                name: s.name,
                url: s.url,
                protocol: s.protocol || 'streamable-http',
                headers: s.headers || {},
                allowedTools: s.allowedTools || [],
                oURL: '',
                oProtocol: s.protocol || 'streamable-http',
                oHeaders: '[]',
                oAllowed: (s.allowedTools || []).join('\n'),
              })),
            ])
          }}
        />
      )}
    </div>
  )
}
