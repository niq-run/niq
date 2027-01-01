import { useEffect, useMemo, useRef, useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { type WorkerInfo, type McpServerInfo, type McpToolInfo } from '../../types'
import KeyValueList from '../ui/KeyValueList'
import SecretInput from '../security/SecretInput'
import TagInput from '../ui/TagInput'
import TextButton from '../ui/TextButton'
import EditableList from '../ui/EditableList'
import { Field, TextArea, TextInput } from '../ui/Form'
import {
  CardHeader,
  Chip,
  errText,
  hintStyle,
  monoFont,
  preStyle,
} from '../mcp/mcp-ui'
import {
  mcpListServers,
  mcpListTools,
  mcpDescribeTool,
  mcpAddServer,
  mcpUpdateServer,
  mcpRemoveServer,
  updateWorkerParams,
} from '../../services/api'

// DeclaredStdioServer is one params.mcp_servers entry as written in the
// workspace worker's declaration. Runtime mcp.server.list does not echo env or
// args (they can carry credentials), so editing reads them from here.
interface DeclaredStdioServer {
  name: string
  command: string
  args: string[]
  cwd: string
  env: Record<string, string>
  allowedTools: string[]
}

function declaredStdioServers(params?: Record<string, unknown>): DeclaredStdioServer[] {
  const raw = params?.mcp_servers
  if (!Array.isArray(raw)) return []
  const out: DeclaredStdioServer[] = []
  for (const item of raw) {
    if (!item || typeof item !== 'object' || Array.isArray(item)) continue
    const s = item as Record<string, unknown>
    if (typeof s.name !== 'string' || !s.name.trim()) continue
    const env: Record<string, string> = {}
    if (s.env && typeof s.env === 'object' && !Array.isArray(s.env)) {
      for (const [k, v] of Object.entries(s.env as Record<string, unknown>)) {
        if (typeof v === 'string') env[k] = v
      }
    }
    out.push({
      name: s.name,
      command: typeof s.command === 'string' ? s.command : '',
      args: Array.isArray(s.args) ? (s.args as unknown[]).map(String) : [],
      cwd: typeof s.cwd === 'string' ? s.cwd : '',
      env,
      allowedTools: Array.isArray(s.allowed_tools) ? (s.allowed_tools as unknown[]).map(String) : [],
    })
  }
  return out
}

interface DraftStdioServer {
  key: number
  orig?: string
  name: string
  command: string
  argsText: string
  cwd: string
  env: Record<string, string>
  allowedTools: string[]
  oName: string
  oCommand: string
  oArgs: string
  oCwd: string
  oEnv: string
  oAllowed: string
}

let draftKey = 1

function envKey(env: Record<string, string>): string {
  return JSON.stringify(Object.keys(env).sort().map((k) => [k, env[k]]))
}

function argsText(args: string[]): string {
  return args.join('\n')
}

// WorkspaceMcpSection is the MCP tab of a workspace worker: it lists the
// worker's local stdio MCP servers (mcp.server.list), lets the user add,
// update and remove them through the same progressive bus events the agent
// uses, and previews each server's tools (mcp.tool.list / mcp.tool.desc).
// An offline worker falls back to editing params.mcp_servers in the
// declaration, applied on the next start.
export default function WorkspaceMcpSection({
  worker,
  onRefresh,
  readOnly = false,
  flush = false,
  reloadSignal = 0,
}: {
  worker: WorkerInfo
  onRefresh?: () => void
  readOnly?: boolean
  // flush removes the outer padding when embedded in a section-based view.
  flush?: boolean
  reloadSignal?: number
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const online = worker.online !== false
  const decl = useMemo(() => declaredStdioServers(worker.params), [worker.params])
  const declKey = useMemo(() => JSON.stringify(decl), [decl])

  const [servers, setServers] = useState<McpServerInfo[]>(() =>
    !online
      ? decl.map((d) => ({ name: d.name, command: d.command, transport: 'stdio', status: 'configured', tools: 0 }))
      : [],
  )
  const [loading, setLoading] = useState(online)
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState('')
  const [nonce, setNonce] = useState(0)

  const declaredByName = (name: string): DeclaredStdioServer | undefined => decl.find((d) => d.name === name)

  useEffect(() => {
    if (!online) {
      setServers(decl.map((d) => ({ name: d.name, command: d.command, transport: 'stdio', status: 'configured', tools: 0 })))
      setLoading(false)
      setError('')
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
    // declKey refreshes the offline fallback when the declaration changes;
    // online reads come from the worker itself.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [worker.id, online, nonce, declKey, reloadSignal])

  // ── direct add / edit / delete ──
  // No global edit mode: adding appends one draft card, editing opens just
  // that server, and deleting applies immediately.
  const [drafts, setDrafts] = useState<DraftStdioServer[]>([])

  const blankDraft = (): DraftStdioServer => ({
    key: draftKey++,
    name: '',
    command: '',
    argsText: '',
    cwd: '',
    env: {},
    allowedTools: [],
    oName: '',
    oCommand: '',
    oArgs: '',
    oCwd: '',
    oEnv: '[]',
    oAllowed: '',
  })

  const serverDraft = (s: McpServerInfo): DraftStdioServer => {
    const d = declaredByName(s.name)
    const command = s.command || d?.command || ''
    const args = d?.args || []
    const cwd = d?.cwd || ''
    const env = { ...(d?.env || {}) }
    const allowed = [...(d?.allowedTools || [])]
    return {
      key: draftKey++,
      orig: s.name,
      name: s.name,
      command,
      argsText: argsText(args),
      cwd,
      env,
      allowedTools: allowed,
      oName: s.name,
      oCommand: command,
      oArgs: argsText(args),
      oCwd: cwd,
      oEnv: envKey(env),
      oAllowed: allowed.join('\n'),
    }
  }

  const addDraftServer = () => {
    if (readOnly || busy) return
    setError('')
    setNote('')
    setDrafts((prev) => [...prev, blankDraft()])
  }

  const editServer = (s: McpServerInfo) => {
    if (readOnly || busy) return
    setError('')
    setNote('')
    setDrafts((prev) => (prev.some((r) => r.orig === s.name) ? prev : [...prev, serverDraft(s)]))
  }

  const cancelDraft = (key: number) => {
    setDrafts((prev) => prev.filter((r) => r.key !== key))
  }

  const patchDraft = (key: number, patch: Partial<DraftStdioServer>) => {
    setDrafts((prev) => prev.map((r) => (r.key === key ? { ...r, ...patch } : r)))
  }

  const declaredPayload = (d: DeclaredStdioServer) => ({
    name: d.name,
    command: d.command,
    ...(d.args.length > 0 ? { args: d.args } : {}),
    ...(d.cwd ? { cwd: d.cwd } : {}),
    ...(Object.keys(d.env).length > 0 ? { env: d.env } : {}),
    ...(d.allowedTools.length > 0 ? { allowed_tools: d.allowedTools } : {}),
  })

  const draftPayload = (r: DraftStdioServer) => {
    const name = r.name.trim()
    const command = r.command.trim()
    const args = r.argsText.split('\n').map((x) => x.replace(/\r$/, '').trim()).filter(Boolean)
    const cwd = r.cwd.trim()
    const allowed = r.allowedTools.map((x) => x.trim()).filter(Boolean)
    return {
      name,
      command,
      args,
      cwd,
      env: r.env,
      allowed,
      body: {
        name,
        command,
        args,
        ...(cwd ? { cwd } : {}),
        env: r.env,
        ...(allowed.length > 0 ? { allowed_tools: allowed } : {}),
      },
    }
  }

  const saveDraft = async (r: DraftStdioServer) => {
    if (busy || readOnly) return
    setError('')
    setNote('')
    const name = r.name.trim()
    const command = r.command.trim()
    if (!name || !command) {
      setError(t('wdmcp.errNameCommand'))
      return
    }
    const duplicate = servers.some((s) => s.name === name && s.name !== r.orig)
      || drafts.some((d) => d.key !== r.key && d.name.trim() === name)
    if (duplicate) {
      setError(t('mcp.errDuplicate', { name }))
      return
    }
    const p = draftPayload(r)
    const isNew = !r.orig
    const isRename = !!r.orig && name !== r.orig

    if (!online) {
      setBusy('save:' + r.key)
      try {
        const existing = decl.map(declaredPayload)
        const next = isNew
          ? [...existing, p.body]
          : existing.map((x) => (x.name === r.orig ? p.body : x))
        await updateWorkerParams(worker.id, {
          ...(worker.params || {}),
          mcp_servers: next,
        })
        setDrafts((prev) => prev.filter((x) => x.key !== r.key))
        setNote(t('wdmcp.offlineSaved'))
        onRefresh?.()
        setNonce((n) => n + 1)
      } catch (e) {
        setError(errText(e))
      } finally {
        setBusy('')
      }
      return
    }

    if (!isNew && !isRename) {
      const unchanged =
        p.command === r.oCommand &&
        argsText(p.args) === r.oArgs &&
        p.cwd === r.oCwd &&
        envKey(p.env) === r.oEnv &&
        p.allowed.join('\n') === r.oAllowed
      if (unchanged) {
        setDrafts((prev) => prev.filter((x) => x.key !== r.key))
        return
      }
    }

    setBusy('save:' + r.key)
    try {
      if (isRename && r.orig) {
        const rem = await mcpRemoveServer(worker.id, r.orig)
        if (!rem.ok) throw new Error(rem.error || 'mcp.server.remove failed')
      }
      if (isNew || isRename) {
        const res = await mcpAddServer(worker.id, p.body)
        if (!res.ok) throw new Error(res.error || 'mcp.server.add failed')
        setNote(t('mcp.server.added'))
      } else {
        const res = await mcpUpdateServer(worker.id, {
          name: p.name,
          command: p.command,
          args: p.args,
          cwd: p.cwd,
          env: p.env,
          allowed_tools: p.allowed,
        })
        if (!res.ok) throw new Error(res.error || 'mcp.server.update failed')
        setNote(t('mcp.saved'))
      }
      setDrafts((prev) => prev.filter((x) => x.key !== r.key))
      onRefresh?.()
      setNonce((n) => n + 1)
    } catch (e) {
      setError(errText(e))
    } finally {
      setBusy('')
    }
  }

  const removeServer = async (s: McpServerInfo) => {
    if (busy || readOnly) return
    setError('')
    setNote('')
    if (!online) {
      setBusy('remove:' + s.name)
      try {
        const next = decl.filter((d) => d.name !== s.name).map(declaredPayload)
        await updateWorkerParams(worker.id, {
          ...(worker.params || {}),
          mcp_servers: next,
        })
        setDrafts((prev) => prev.filter((d) => d.orig !== s.name))
        setNote(t('wdmcp.offlineSaved'))
        onRefresh?.()
        setNonce((n) => n + 1)
      } catch (e) {
        setError(errText(e))
      } finally {
        setBusy('')
      }
      return
    }
    setBusy('remove:' + s.name)
    try {
      const res = await mcpRemoveServer(worker.id, s.name)
      if (!res.ok) throw new Error(res.error || 'mcp.server.remove failed')
      setDrafts((prev) => prev.filter((d) => d.orig !== s.name))
      setNote(t('mcp.server.removed'))
      onRefresh?.()
      setNonce((n) => n + 1)
    } catch (e) {
      setError(errText(e))
    } finally {
      setBusy('')
    }
  }

  // ── tools viewer ──
  const [openServer, setOpenServer] = useState<string | null>(null)
  const [toolsByServer, setToolsByServer] = useState<Record<string, McpToolInfo[]>>({})
  const [toolsBusy, setToolsBusy] = useState('')
  const [toolsErr, setToolsErr] = useState<Record<string, string>>({})
  const [descByServer, setDescByServer] = useState<Record<string, Record<string, McpToolInfo>>>({})
  const [descBusy, setDescBusy] = useState<Record<string, boolean>>({})
  const [descErr, setDescErr] = useState<Record<string, string>>({})
  const [descOpen, setDescOpen] = useState<Record<string, boolean>>({})

  const loadTools = async (name: string, refresh = false) => {
    if (toolsBusy === name) return
    setToolsBusy(name)
    setToolsErr((prev) => ({ ...prev, [name]: '' }))
    try {
      const r = await mcpListTools(worker.id, name, refresh)
      if (!r.ok) throw new Error(r.error || 'mcp.tool.list failed')
      const tools = Array.isArray(r.result) ? (r.result as McpToolInfo[]) : []
      setToolsByServer((prev) => ({ ...prev, [name]: tools }))
      setDescByServer((prev) => ({ ...prev, [name]: {} }))
      setServers((prev) => prev.map((s) => (s.name === name ? { ...s, status: 'connected', tools: tools.length } : s)))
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
      const defs = Array.isArray(r.result) ? (r.result as McpToolInfo[]) : []
      const info = defs[0]
      if (!info) throw new Error('mcp.tool.desc returned no definition')
      if (info.error) throw new Error(info.error)
      setDescByServer((prev) => ({ ...prev, [server]: { ...(prev[server] || {}), [tool]: info } }))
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

  const editingRow = (r: DraftStdioServer) => {
    const d = declaredByName(r.orig || r.name)
    return (
      <>
        <CardHeader
          title={r.orig ? t('mcp.edit.existing') : t('mcp.edit.new')}
          colors={colors}
          marginBottom={12}
          action={(
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
              <TextButton band tone="accent" disabled={!!busy} onClick={() => { void saveDraft(r) }}>
                {busy === 'save:' + r.key ? t('mcp.saving') : t('mcp.save')}
              </TextButton>
              <TextButton band disabled={!!busy} onClick={() => cancelDraft(r.key)}>
                {t('mcp.server.cancel')}
              </TextButton>
            </span>
          )}
        />
        <Field label={t('mcp.server.name')}>
          <TextInput value={r.name} onChange={(e) => patchDraft(r.key, { name: e.target.value })} placeholder="filesystem" />
        </Field>
        <Field label={t('wdmcp.command')}>
          <TextInput value={r.command} onChange={(e) => patchDraft(r.key, { command: e.target.value })} placeholder="npx" />
        </Field>
        <Field label={t('wdmcp.args')} hint={t('wdmcp.argsHint')}>
          <TextArea
            value={r.argsText}
            onChange={(e) => patchDraft(r.key, { argsText: e.target.value })}
            rows={3}
            placeholder={'-y\n@modelcontextprotocol/server-filesystem\n/project/workspace'}
          />
        </Field>
        <Field label={t('wdmcp.cwd')} hint={t('wdmcp.cwdHint')}>
          <TextInput value={r.cwd} onChange={(e) => patchDraft(r.key, { cwd: e.target.value })} placeholder="." />
        </Field>
        <Field label={t('wdmcp.env')} hint={t('wdmcp.envHint')}>
          <KeyValueList
            value={r.env}
            onChange={(env) => patchDraft(r.key, { env })}
            keyPlaceholder={t('wdmcp.envKeyPlaceholder')}
            valuePlaceholder={t('wdmcp.envValuePlaceholder')}
            emptyText={t('wdmcp.envEmpty')}
            renderValue={(_key, value, onChange, placeholder) => (
              <SecretInput
                value={value}
                onChange={onChange}
                placeholder={placeholder}
                withTemplate
                composePlain={(ref) => ref}
                composeTemplate={(ref) => '${' + ref + '}'}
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
        {d && d.name !== r.name.trim() && (
          <div style={{ ...hintStyle(colors), marginTop: -8 }}>{t('wdmcp.renameHint')}</div>
        )}
      </>
    )
  }

  const editingNames = new Set(drafts.map((r) => r.orig).filter((x): x is string => !!x))
  const serverRows = !loading
    ? servers.filter((s) => !editingNames.has(s.name)).map((s) => {
          const statusText = s.status === 'connected'
            ? t('mcp.status.connected')
            : s.status === 'configured'
              ? t('mcp.status.configured')
              : s.status || ''
          const isOpen = openServer === s.name
          const tools = toolsByServer[s.name]
          const d = declaredByName(s.name)
          const commandLine = [s.command || d?.command || '', ...((d?.args || []))].filter(Boolean).join(' ')
          const envCount = Object.keys(d?.env || {}).length
          const allowedCount = d?.allowedTools?.length || 0
          return {
            key: s.name,
            content: (
              <>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                <strong style={{ color: colors.text, fontSize: fontSizes.md }}>{s.name}</strong>
                <Chip colors={colors}>{s.transport || 'stdio'}</Chip>
                {statusText && <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{statusText}</span>}
                {typeof s.tools === 'number' && s.tools > 0 && (
                  <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('mcp.toolCount', { n: s.tools })}</span>
                )}
                {typeof s.pid === 'number' && s.pid > 0 && (
                  <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>pid {s.pid}</span>
                )}
                {envCount > 0 && (
                  <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('wdmcp.envCount', { n: envCount })}</span>
                )}
                {allowedCount > 0 && (
                  <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('mcp.server.allowedToolsCount', { n: allowedCount })}</span>
                )}
                <span style={{ marginLeft: 'auto', display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                  {!readOnly && (
                    <>
                      <TextButton disabled={!!busy} onClick={() => editServer(s)}>{t('mcp.edit')}</TextButton>
                      <TextButton
                        style={{ color: colors.toolFailed }}
                        disabled={!!busy}
                        onClick={() => { void removeServer(s) }}
                      >
                        {busy === 'remove:' + s.name ? t('mcp.server.removing') : t('mcp.server.remove')}
                      </TextButton>
                    </>
                  )}
                  <TextButton band tone={isOpen ? 'accent' : 'default'} disabled={!online} onClick={() => toggleTools(s.name)}>
                    {isOpen ? t('mcp.server.tools.hide') : t('mcp.server.tools')}
                  </TextButton>
                </span>
              </div>
              <div style={{ marginTop: 4, fontSize: fontSizes.xs, color: colors.textDim, fontFamily: monoFont, wordBreak: 'break-all' }}>
                {commandLine || s.command}
              </div>
              {d?.cwd && (
                <div style={{ marginTop: 2, fontSize: fontSizes.xs, color: colors.textDimmed, fontFamily: monoFont }}>
                  cwd: {d.cwd}
                </div>
              )}
              {s.last_error && (
                <div style={{ marginTop: 4, fontSize: fontSizes.xs, color: colors.toolFailed, lineHeight: 1.5, wordBreak: 'break-word' }}>
                  {s.last_error}
                </div>
              )}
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
              </>
            ),
          }
        }) : []
  const draftRows = drafts.map((r) => ({ key: 'draft-' + r.key, content: editingRow(r) }))
  const rows = [...serverRows, ...draftRows]
  const toolbar = (
    <>
      {!online && <div style={{ ...hintStyle(colors), marginBottom: 8 }}>{t('mcp.servers.offline')}</div>}
      {online && loading && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, color: colors.textDimmed, fontSize: fontSizes.sm }}>
          <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
          {t('wdmcp.loading')}
        </div>
      )}
      {note && <div style={{ color: colors.toolCompleted, fontSize: fontSizes.sm, lineHeight: 1.5, marginBottom: 8 }}>{note}</div>}
    </>
  )
  const emptyText = !loading && !error && servers.length === 0 && drafts.length === 0
    ? t('wdmcp.none')
    : undefined

  return (
    <section
      data-workspace-section="mcp"
      style={{ padding: flush ? 0 : '12px 14px', minWidth: 0 }}
    >
      {/* No outer card around the whole MCP tab: the heading and actions sit
          directly on the page, and each server owns its own card (same layout
          as the directories and skills tabs). */}
      <EditableList
        variant="cards"
        title={t('wdmcp.title')}
        titleIcon={(
          <svg width="15" height="15" viewBox="0 0 180 180" fill="none" aria-hidden="true">
            <path d="M23.5996 85.2532L86.2021 22.6507C94.8457 14.0071 108.86 14.0071 117.503 22.6507C126.147 31.2942 126.147 45.3083 117.503 53.9519L70.2254 101.23" stroke="currentColor" strokeWidth="11.0667" strokeLinecap="round" />
            <path d="M70.8789 100.578L117.504 53.952C126.148 45.3083 140.163 45.3083 148.806 53.952L149.132 54.278C157.776 62.9216 157.776 76.9357 149.132 85.5792L92.5139 142.198C89.6327 145.079 89.6327 149.75 92.5139 152.631L104.14 164.257" stroke="currentColor" strokeWidth="11.0667" strokeLinecap="round" />
            <path d="M101.853 38.3013L55.553 84.6011C46.9094 93.2447 46.9094 107.258 55.553 115.902C64.1966 124.546 78.2106 124.546 86.8543 115.902L133.154 69.6025" stroke="currentColor" strokeWidth="11.0667" strokeLinecap="round" />
          </svg>
        )}
        titleStyle={{ whiteSpace: 'nowrap' }}
        headerStyle={{ padding: flush ? '2px 2px 0' : undefined }}
        headerRight={online ? (
          <TextButton size="xs" onClick={() => setNonce((n) => n + 1)}>{t('workers.refresh')}</TextButton>
        ) : undefined}
        addLabel={!readOnly ? t('mcp.server.add') : undefined}
        onAdd={!readOnly ? addDraftServer : undefined}
        addTitle={t('mcp.server.addTitle')}
        toolbar={toolbar}
        error={error || undefined}
        rows={rows}
        emptyText={emptyText}
        itemContentStyle={{ padding: 12 }}
        footer={(
          <div style={{ ...hintStyle(colors), marginTop: 8 }}>
            {drafts.length > 0 ? t('wdmcp.saveHint') : t('wdmcp.hint')}
          </div>
        )}
      />
    </section>
  )
}
