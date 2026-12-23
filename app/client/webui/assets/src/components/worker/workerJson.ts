import type { ProgramInfo } from '../../types'
import type { PublishRow, SubscribeRow } from '../security/AllowEditors'

export type WorkerCreateMode = 'managed' | 'external' | 'remote'

export interface WorkerPrefill {
  mode: WorkerCreateMode
  type: string
  extType: string
  id: string
  label: string
  tags: string[]
  description: string
  provider: string
  model: string
  effort: string
  contextWindow: number
  programInfos: ProgramInfo[]
  importedPrograms: Record<string, Record<string, unknown>>
  workspaceIds: Set<string>
  rootDir: string
  command: string
  cwd: string
  envRows: { key: string; value: string }[]
  tokenTtl: string
  niqConfig: string
  niqRecipient: string
  mcpServersText: string
  mcpAllowedTools: string
  // Params the form does not edit directly (events, budgets, approver, …),
  // kept verbatim and merged back when the prefilled type/mode is still active.
  extraParams: Record<string, unknown> | null
  extraKey: string
  publish: PublishRow[] | null
  subscriptions: SubscribeRow[] | null
}

export type WorkerJsonError = 'invalidJson' | 'singleOnly' | 'notObject' | 'placement' | 'params' | 'fields' | 'missing'

function isRecord(v: unknown): v is Record<string, unknown> {
  return !!v && typeof v === 'object' && !Array.isArray(v)
}

// parseWorkerJson accepts the declaration shape stored in workers.json (one
// worker object), plus the common wrappers a README or JSON file may carry: a
// single-element array or {"workers": [one]} / {"worker": {...}}.
export function parseWorkerJson(text: string): { raw?: Record<string, unknown>; error?: WorkerJsonError } {
  let doc: unknown
  try { doc = JSON.parse(text) } catch { return { error: 'invalidJson' } }
  if (Array.isArray(doc)) {
    if (doc.length !== 1) return { error: 'singleOnly' }
    doc = doc[0]
  } else if (isRecord(doc)) {
    if (Array.isArray(doc.workers)) {
      if (doc.workers.length !== 1) return { error: 'singleOnly' }
      doc = doc.workers[0]
    } else if (isRecord(doc.worker) && !('type' in doc)) {
      doc = doc.worker
    }
  }
  if (!isRecord(doc)) return { error: 'notObject' }
  if ('placement' in doc && doc.placement !== undefined && doc.placement !== '') {
    if (typeof doc.placement !== 'string' || !['in-process', 'managed-process', 'unmanaged-process'].includes(doc.placement)) {
      return { error: 'placement' }
    }
  }
  if ('params' in doc && doc.params !== undefined && !isRecord(doc.params)) {
    return { error: 'params' }
  }
  for (const k of ['id', 'type', 'label', 'description', 'cwd'] as const) {
    if (k in doc && doc[k] !== undefined && doc[k] !== null && typeof doc[k] !== 'string') return { error: 'fields' }
  }
  if ('tags' in doc && doc.tags !== undefined) {
    if (!Array.isArray(doc.tags) || doc.tags.some((x) => typeof x !== 'string')) return { error: 'fields' }
  }
  if ('command' in doc && doc.command !== undefined) {
    if (!(typeof doc.command === 'string' || (Array.isArray(doc.command) && doc.command.every((x) => typeof x === 'string')))) {
      return { error: 'fields' }
    }
  }
  if (typeof doc.id !== 'string' || !doc.id.trim() || typeof doc.type !== 'string' || !doc.type.trim()) {
    return { error: 'missing' }
  }
  return { raw: doc }
}

function parsePublishRows(raw: unknown): PublishRow[] | null {
  if (!Array.isArray(raw)) return null
  const rows: PublishRow[] = []
  for (const item of raw) {
    if (typeof item === 'string') rows.push({ type: item, target: '' })
    else if (isRecord(item) && typeof item.type === 'string') {
      rows.push({ type: item.type, target: typeof item.target === 'string' && item.target !== '*' ? item.target : '' })
    }
  }
  return rows
}

function parseSubscribeRows(raw: unknown): SubscribeRow[] | null {
  if (!Array.isArray(raw)) return null
  const rows: SubscribeRow[] = []
  for (const item of raw) {
    if (typeof item === 'string') rows.push({ type: item, source: '*' })
    else if (isRecord(item) && typeof item.type === 'string') {
      rows.push({ type: item.type, source: typeof item.source === 'string' && item.source ? item.source : '*' })
    }
  }
  return rows
}

// buildWorkerPrefill maps a workers.json declaration into the create form's
// fields. Handled keys are lifted into controls; unknown/unedited params survive
// in extraParams so confirming the form does not silently drop them.
export function buildWorkerPrefill(raw: Record<string, unknown>): WorkerPrefill {
  const placement = typeof raw.placement === 'string' && raw.placement ? raw.placement : 'in-process'
  const mode: WorkerCreateMode = placement === 'managed-process' ? 'external' : placement === 'unmanaged-process' ? 'remote' : 'managed'
  const type = typeof raw.type === 'string' ? raw.type : ''
  const id = typeof raw.id === 'string' ? raw.id : ''
  const label = typeof raw.label === 'string' ? raw.label : ''
  const description = typeof raw.description === 'string' ? raw.description : ''
  const tags = Array.isArray(raw.tags) ? raw.tags.filter((t): t is string => typeof t === 'string') : []
  const params = isRecord(raw.params) ? raw.params : {}

  const command = Array.isArray(raw.command)
    ? raw.command.filter((x): x is string => typeof x === 'string').join(' ')
    : typeof raw.command === 'string' ? raw.command : ''
  const cwd = typeof raw.cwd === 'string' ? raw.cwd : ''

  const tokenTtl = typeof raw.token_ttl_seconds === 'number' && Number.isFinite(raw.token_ttl_seconds) && raw.token_ttl_seconds > 0
    ? String(Math.round((raw.token_ttl_seconds / 86400) * 100) / 100)
    : ''

  const importedPrograms: Record<string, Record<string, unknown>> = {}
  const programInfos: ProgramInfo[] = []
  const selectedPrograms = new Set<string>()
  if (mode === 'managed' && type === 'reason' && Array.isArray(params.programs)) {
    for (const p of params.programs) {
      if (!isRecord(p) || typeof p.name !== 'string' || !p.name) continue
      importedPrograms[p.name] = p
      selectedPrograms.add(p.name)
      programInfos.push({
        name: p.name,
        content_type: typeof p.content_type === 'string' ? p.content_type : undefined,
        form_type: typeof p.form_type === 'string' ? p.form_type : 'prompt',
        description: typeof p.description === 'string' ? p.description : undefined,
        tags: Array.isArray(p.tags) ? p.tags.map(String) : undefined,
        locked: typeof p.locked === 'boolean' ? p.locked : undefined,
      })
    }
  }

  const workspaceIds = new Set<string>()
  if (mode === 'managed' && type === 'reason' && Array.isArray(params.workspaces)) {
    for (const w of params.workspaces) if (typeof w === 'string' && w) workspaceIds.add(w)
  }

  const mounts = Array.isArray(params.mounts) ? params.mounts.filter((x): x is string => typeof x === 'string') : []
  const rootDir = mounts[0] || (typeof params.path === 'string' ? params.path : '')

  const envRows: { key: string; value: string }[] = []
  if (mode === 'external') {
    for (const [k, v] of Object.entries(params)) {
      if (typeof v === 'string') envRows.push({ key: k, value: v })
    }
  }

  const niqLines: string[] = []
  if (mode === 'managed' && type === 'niq') {
    if (typeof params.remote_url === 'string' && params.remote_url) niqLines.push('NIQ_BUS_URL=' + params.remote_url)
    if (typeof params.remote_worker_id === 'string' && params.remote_worker_id) niqLines.push('NIQ_WORKER_ID=' + params.remote_worker_id)
    if (typeof params.remote_credential === 'string' && params.remote_credential) niqLines.push('NIQ_WORKER_CREDENTIAL=' + params.remote_credential)
  }

  const mcpServers = mode === 'managed' && type === 'mcp' && Array.isArray(params.servers) ? params.servers : null
  const mcpAllowedTools = mode === 'managed' && type === 'mcp' && Array.isArray(params.allowed_tools)
    ? params.allowed_tools.map(String).join(', ')
    : ''

  const knownByType: Record<string, string[]> = {
    reason: ['provider', 'model', 'reasoning_effort', 'context_window', 'programs', 'workspaces'],
    workspace: ['mounts', 'path'],
    niq: ['remote_url', 'remote_worker_id', 'remote_credential', 'recipient'],
    mcp: ['servers', 'allowed_tools'],
  }
  let extraParams: Record<string, unknown> | null = null
  if (mode === 'managed') {
    const known = new Set(knownByType[type] || [])
    const rest: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(params)) if (!known.has(k)) rest[k] = v
    if (Object.keys(rest).length > 0) extraParams = rest
  }

  return {
    mode,
    type,
    extType: mode === 'managed' ? '' : type,
    id,
    label,
    tags,
    description,
    provider: mode === 'managed' && type === 'reason' && typeof params.provider === 'string' ? params.provider : '',
    model: mode === 'managed' && type === 'reason' && typeof params.model === 'string' ? params.model : '',
    effort: mode === 'managed' && type === 'reason' && typeof params.reasoning_effort === 'string' ? params.reasoning_effort : '',
    contextWindow: mode === 'managed' && type === 'reason' && typeof params.context_window === 'number' && Number.isFinite(params.context_window) && params.context_window > 0
      ? Math.trunc(params.context_window)
      : 0,
    programInfos,
    importedPrograms,
    workspaceIds,
    rootDir,
    command,
    cwd,
    envRows,
    tokenTtl,
    niqConfig: niqLines.join('\n'),
    niqRecipient: mode === 'managed' && type === 'niq' && typeof params.recipient === 'string' ? params.recipient : '',
    mcpServersText: mcpServers ? JSON.stringify(mcpServers, null, 2) : '',
    mcpAllowedTools,
    extraParams,
    extraKey: mode + ':' + type,
    publish: parsePublishRows(raw.publish),
    subscriptions: parseSubscribeRows(raw.subscriptions),
  }
}

export function workerPrefillSelectedPrograms(p: WorkerPrefill | null): Set<string> {
  if (!p) return new Set()
  return new Set(Object.keys(p.importedPrograms))
}
