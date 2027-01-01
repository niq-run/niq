import { useEffect, useMemo, useRef, useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { type WorkerInfo, type McpServerInfo, type McpToolInfo } from '../../types'
import KeyValueList from '../ui/KeyValueList'
import SecretInput from '../security/SecretInput'
import TagInput from '../ui/TagInput'
import TextButton from '../ui/TextButton'
import { Field, TextArea, TextInput } from '../ui/Form'
import {
  CardHeader,
  Chip,
  cardHeaderRemoveStyle,
  errText,
  hintStyle,
  monoFont,
  preStyle,
  Section,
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

  // ── edit draft ──
  const [editing, setEditing] = useState(false)
  const [draftServers, setDraftServers] = useState<DraftStdioServer[]>([])

  const startEditing = () => {
    setError('')
    setNote('')
    setDraftServers(
      servers.map((s) => {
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
      }),
    )
    setEditing(true)
  }

  const cancelEditing = () => {
    setEditing(false)
    setError('')
    setNote('')
  }

  const patchDraft = (key: number, patch: Partial<DraftStdioServer>) => {
    setDraftServers((prev) => prev.map((r) => (r.key === key ? { ...r, ...patch } : r)))
  }

  const addDraftServer = () => {
    setDraftServers((prev) => [
      ...prev,
      {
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
      },
    ])
  }

  const saveEdits = async () => {
    if (busy || readOnly) return
    setError('')
    setNote('')

    const rows = draftServers.filter(
      (r) => r.name.trim() || r.command.trim() || Object.keys(r.env).length > 0 || r.allowedTools.length > 0,
    )
    const seen = new Set<string>()
    for (const r of rows) {
      const name = r.name.trim()
      const command = r.command.trim()
      if (!name || !command) {
        setError(t('wdmcp.errNameCommand'))
        return
      }
      if (seen.has(name)) {
        setError(t('mcp.errDuplicate', { name }))
        return
      }
      seen.add(name)
    }

    const parsed = rows.map((r) => {
      const allowed = r.allowedTools.map((x) => x.trim()).filter(Boolean)
      const args = r.argsText.split('\n').map((x) => x.replace(/\r$/, '').trim()).filter(Boolean)
      return {
        r,
        name: r.name.trim(),
        command: r.command.trim(),
        args,
        cwd: r.cwd.trim(),
        env: r.env,
        allowed,
      }
    })

    if (!online) {
      setBusy('save')
      try {
        const mcpServers = parsed.map((p) => ({
          name: p.name,
          command: p.command,
          ...(p.args.length > 0 ? { args: p.args } : {}),
          ...(p.cwd ? { cwd: p.cwd } : {}),
          ...(Object.keys(p.env).length > 0 ? { env: p.env } : {}),
          ...(p.allowed.length > 0 ? { allowed_tools: p.allowed } : {}),
        }))
        await updateWorkerParams(worker.id, {
          ...(worker.params || {}),
          mcp_servers: mcpServers,
        })
        setEditing(false)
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

    setBusy('save')
    try {
      // Removals first, so a renamed server frees its old name before the add.
      for (const s of servers) {
        if (seen.has(s.name)) continue
        const r = await mcpRemoveServer(worker.id, s.name)
        if (!r.ok) throw new Error(r.error || 'mcp.server.remove failed')
      }
      for (const p of parsed) {
        if (!p.r.orig || p.name !== p.r.orig) {
          const res = await mcpAddServer(worker.id, {
            name: p.name,
            command: p.command,
            args: p.args,
            ...(p.cwd ? { cwd: p.cwd } : {}),
            env: p.env,
            ...(p.allowed.length > 0 ? { allowed_tools: p.allowed } : {}),
          })
          if (!res.ok) throw new Error(res.error || 'mcp.server.add failed')
          continue
        }
        const changed =
          p.command !== p.r.oCommand ||
          argsText(p.args) !== p.r.oArgs ||
          p.cwd !== p.r.oCwd ||
          envKey(p.env) !== p.r.oEnv ||
          p.allowed.join('\n') !== p.r.oAllowed
        if (!changed) continue
        // Send all editable fields so clearing args/env/allowed_tools/cwd works.
        const res = await mcpUpdateServer(worker.id, {
          name: p.name,
          command: p.command,
          args: p.args,
          cwd: p.cwd,
          env: p.env,
          allowed_tools: p.allowed,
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

  const cardStyle = {
    border: '1px solid ' + colors.detailBorder,
    borderRadius: 6,
    background: colors.panelBg,
    padding: 12,
    marginBottom: 8,
  } as const

  const editingRow = (r: DraftStdioServer) => {
    const d = declaredByName(r.orig || r.name)
    return (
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
      </div>
    )
  }

  return (
    <div style={{ padding: flush ? 0 : '12px 14px', background: 'transparent', borderRadius: 4 }}>
      <Section
        title={t('wdmcp.title', { n: editing ? draftServers.length : servers.length })}
        colors={colors}
        right={
          editing ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              <TextButton size="xs" disabled={!!busy} onClick={addDraftServer}>{t('mcp.server.add')}</TextButton>
              <TextButton band tone="accent" disabled={!!busy} onClick={() => void saveEdits()}>
                {busy ? t('mcp.saving') : t('mcp.save')}
              </TextButton>
              <TextButton band disabled={!!busy} onClick={cancelEditing}>{t('mcp.server.cancel')}</TextButton>
            </div>
          ) : (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              {online && (
                <TextButton size="xs" onClick={() => setNonce((n) => n + 1)}>{t('workers.refresh')}</TextButton>
              )}
              {!readOnly && (
                <TextButton band tone="accent" onClick={startEditing}>{t('mcp.edit')}</TextButton>
              )}
            </div>
          )
        }
      >
        {!online && <div style={{ ...hintStyle(colors), marginBottom: 8 }}>{t('mcp.servers.offline')}</div>}
        {online && loading && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, color: colors.textDimmed, fontSize: fontSizes.sm }}>
            <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
            {t('wdmcp.loading')}
          </div>
        )}
        {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5, wordBreak: 'break-word' }}>{error}</div>}
        {note && <div style={{ color: colors.toolCompleted, fontSize: fontSizes.sm, lineHeight: 1.5, marginBottom: 8 }}>{note}</div>}
        {!loading && !error && !editing && servers.length === 0 && (
          <div style={hintStyle(colors)}>{t('wdmcp.none')}</div>
        )}

        {!editing && !loading && servers.map((s) => {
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
          return (
            <div key={s.name} style={cardStyle}>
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
                <span style={{ marginLeft: 'auto' }}>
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
            </div>
          )
        })}

        {editing && draftServers.map(editingRow)}
        {editing && draftServers.length === 0 && <div style={hintStyle(colors)}>{t('wdmcp.none')}</div>}

        <div style={{ ...hintStyle(colors), marginTop: 8 }}>
          {editing ? t('wdmcp.saveHint') : t('wdmcp.hint')}
        </div>
      </Section>
    </div>
  )
}
