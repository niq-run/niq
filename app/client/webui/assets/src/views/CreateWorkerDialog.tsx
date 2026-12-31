import { useEffect, useRef, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { copyText } from '../services/clipboard'
import { downloadBlob } from '../services/download'
import { createWorker, busURL, fetchPrograms, fetchProgramDetail, fetchProviders } from '../services/api'
import { isReasonFamilyType, type CreateWorkerResult, type ProgramInfo, type ProviderOption, type WorkerInfo } from '../types'
import PermissionPanel from '../components/security/PermissionPanel'
import CheckBox from '../components/CheckBox'
import Dropdown from '../components/ui/Dropdown'
import { ModelPicker, providerOptionsFromConfig } from '../components/ui/ModelPicker'
import Modal from '../components/ui/Modal'
import { formStyles, buttonStyles } from '../components/ui/Form'
import TagInput from '../components/ui/TagInput'
import SuggestInput from '../components/ui/SuggestInput'
import { buildWorkerPrefill, workerPrefillSelectedPrograms } from '../components/worker/workerJson'
import ProgramPicker from '../components/worker/ProgramPicker'
import WorkspacePicker from '../components/worker/WorkspacePicker'
import type { PublishRow, SubscribeRow } from '../components/security/AllowEditors'
import { defaultAllow, samePublish, sameSubscribe, type AllowDefaults, type WorkerCreateMode } from '../allowDefaults'
import { isValidWorkerId } from '../ids'

interface CreateWorkerDialogProps {
  open: boolean
  onClose: () => void
  onCreated: (r: CreateWorkerResult) => void
  // busHost/busPort describe the event bus an external/remote worker connects
  // to, used to render the connect configuration for remote workers.
  busHost?: string
  busPort?: number
  // When set, the dialog is a BUILDER: submit hands the form's body object to
  // onBuild instead of creating a live worker (the template drawer uses this
  // to append a worker entry into the template's JSON). The form and its
  // validation are exactly the same — only the destination differs.
  onBuild?: (body: Record<string, unknown>) => void
  // Live worker list for the permission module's "pick a worker's published
  // events" helper. Optional: the module fetches the list itself when absent.
  workers?: WorkerInfo[]
  // Optional workers.json declaration / README JSON config to prefill the form.
  initialWorker?: Record<string, unknown> | null
}

// Managed worker types offered by the form. host/interface are infrastructure the
// assembly owns — creating them from the UI is not a thing. timer, directory,
// history and program are built-in infrastructure workers owned by the
// assembly, so they cannot be created manually here. niq is a worker whose
// backend is another niq instance.
const MANAGED_TYPES = ['reason', 'workspace', 'niq', 'mcp'] as const

// The form opens on a managed reason worker; its permission drafts start from
// that type's backend defaults (see allowDefaults.ts).
const INITIAL_MODE: WorkerCreateMode = 'managed'
const INITIAL_TYPE = 'reason'
const INITIAL_ALLOW = defaultAllow(INITIAL_MODE, INITIAL_TYPE)

// parseNiqConfig turns the far-side bus's copyable worker config (KEY=value
// lines, as rendered by that bus for a created remote worker) into a map.
const parseNiqConfig = (s: string): Record<string, string> => {
  const out: Record<string, string> = {}
  for (const line of s.split('\n')) {
    const i = line.indexOf('=')
    const k = line.slice(0, i).trim()
    const v = line.slice(i + 1).trim()
    if (i > 0 && k) out[k] = v
  }
  return out
}

// CreateWorkerDialog is the workers-view "create worker" form: it persists a
// declaration into project.json (plus workers/<id>/config.json for a managed
// worker) and launches it — external processes directly, managed workers via
// the host worker's spawn event. A centered overlay on both desktop and
// mobile: the trigger is a header pill (no anchor for a dropdown) and the form
// is far larger than a picker list.
export default function CreateWorkerDialog({ open, onClose, onCreated, busHost, busPort, onBuild, workers, initialWorker }: CreateWorkerDialogProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const prefill = initialWorker ? buildWorkerPrefill(initialWorker) : null
  const initialMode: WorkerCreateMode = prefill?.mode ?? INITIAL_MODE
  const initialType = prefill ? (prefill.type || INITIAL_TYPE) : INITIAL_TYPE
  const initialEffType = prefill ? initialType : INITIAL_TYPE
  const initialAllow = prefill ? defaultAllow(initialMode, initialEffType) : INITIAL_ALLOW
  const importedPrograms = prefill?.importedPrograms ?? {}
  const [mode, setMode] = useState<'managed' | 'external' | 'remote'>(initialMode)
  const [type, setType] = useState(initialType)
  const [extType, setExtType] = useState(prefill?.extType ?? '')
  const [id, setId] = useState(prefill?.id ?? '')
  const [provider, setProvider] = useState(prefill?.provider ?? '')
  const [model, setModel] = useState(prefill?.model ?? '')
  const [reasoningEffort, setReasoningEffort] = useState(prefill?.effort ?? '')
  const [contextWindow, setContextWindow] = useState(prefill?.contextWindow ?? 0)
  // Provider catalog for the three-level provider/model/effort picker.
  const [providerOptions, setProviderOptions] = useState<ProviderOption[]>([])
  const [providersLoading, setProvidersLoading] = useState(false)
  const [providersError, setProvidersError] = useState('')
  // Reason prompt/behavior comes from programs; workspaces bind the worker to
  // workspace workers.
  const [programs, setPrograms] = useState<ProgramInfo[]>(prefill?.programInfos ?? [])
  const [programsLoading, setProgramsLoading] = useState(false)
  const [selectedPrograms, setSelectedPrograms] = useState<Set<string>>(() => workerPrefillSelectedPrograms(prefill))
  const [programFilter, setProgramFilter] = useState<'all' | 'instruction' | 'playbook'>('all')
  const [workspaceIds, setWorkspaceIds] = useState<Set<string>>(() => new Set(prefill?.workspaceIds ?? []))
  const [rootDir, setRootDir] = useState(prefill?.rootDir ?? '')
  const [command, setCommand] = useState(prefill?.command ?? '')
  const [cwd, setCwd] = useState(prefill?.cwd ?? '')
  // Environment variables for an external process: an editable key/value list
  // (not a KEY=value text blob), so a value containing '=' or newlines can be
  // entered without ambiguity.
  const [envRows, setEnvRows] = useState<{ key: string; value: string }[]>(prefill?.envRows ?? [])
  // Allow-list drafts: the same row shapes the worker detail's permission tab
  // edits, rendered by the shared 订阅发布管理 module. They open on the current
  // type's backend defaults, so what the form shows is what the worker gets.
  const [subscriptions, setSubscriptions] = useState<SubscribeRow[]>(prefill?.subscriptions ?? initialAllow.subscribe)
  const [publish, setPublish] = useState<PublishRow[]>(prefill?.publish ?? initialAllow.publish)
  // MCP (managed worker): the remote servers as a JSON list.
  const [mcpServersText, setMcpServersText] = useState(prefill?.mcpServersText ?? '')
  const [mcpAllowedTools, setMcpAllowedTools] = useState(prefill?.mcpAllowedTools ?? '')
  const [ephemeral, setEphemeral] = useState(prefill?.ephemeral ?? false)
  const [niqConfig, setNiqConfig] = useState(prefill?.niqConfig ?? '')
  const [niqRecipient, setNiqRecipient] = useState(prefill?.niqRecipient ?? '')
  const [workerLabel, setWorkerLabel] = useState(prefill?.label ?? '')
  const [tags, setTags] = useState<string[]>(prefill?.tags ?? [])
  const [description, setDescription] = useState(prefill?.description ?? '')
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')
  // All three form sections start open and fold from their headings.
  const [basicOpen, setBasicOpen] = useState(true)
  const [configOpen, setConfigOpen] = useState(true)
  const [permissionsOpen, setPermissionsOpen] = useState(true)
  const [result, setResult] = useState<CreateWorkerResult | null>(null)
  const [copied, setCopied] = useState(false)
  // Connect-config format shown for a freshly created remote worker: the
  // env block niw consumes, or a ready-to-use interface-worker JSON file.
  const [configFormat, setConfigFormat] = useState<'niw' | 'cli'>('niw')

  // The permission drafts follow the selected worker kind/type: switching type
  // re-seeds them from that type's defaults, but only while the rows are still
  // untouched — a hand-edited allow list is never silently thrown away.
  const effectiveType = mode === 'managed' ? type : extType.trim()
  const allowKey = mode + ':' + effectiveType
  const allowRef = useRef<{ key: string; value: AllowDefaults }>({
    key: initialMode + ':' + initialEffType,
    value: initialAllow,
  })
  useEffect(() => {
    if (allowRef.current.key === allowKey) return
    const next = defaultAllow(mode, effectiveType)
    const prev = allowRef.current.value
    setPublish((cur) => (samePublish(cur, prev.publish) ? next.publish : cur))
    setSubscriptions((cur) => (sameSubscribe(cur, prev.subscribe) ? next.subscribe : cur))
    allowRef.current = { key: allowKey, value: next }
  }, [allowKey, mode, effectiveType])

  // Load the provider catalog when the dialog opens, so the reason model
  // picker offers the same provider/model/effort choices as the composer.
  useEffect(() => {
    if (!open) return
    let alive = true
    setProvidersLoading(true)
    setProvidersError('')
    fetchProviders()
      .then((cfg) => {
        if (!alive) return
        const opts = providerOptionsFromConfig(cfg)
        setProviderOptions(opts)
        const wanted = typeof cfg?.active === 'string' && opts.some((x) => x.name === cfg.active)
          ? cfg.active
          : (opts[0]?.name || '')
        setProvider((prev) => prev || wanted)
        setModel((prev) => {
          if (prev) return prev
          const opt = opts.find((x) => x.name === (provider || wanted))
          return opt?.default || opt?.models?.[0] || ''
        })
        setReasoningEffort((prev) => prev || 'medium')
      })
      .catch((e) => { if (alive) setProvidersError(String((e as Error)?.message || e)) })
      .finally(() => { if (alive) setProvidersLoading(false) })
    return () => { alive = false }
  }, [open])

  // Load the project's preset programs when the dialog opens, so a reason
  // worker can seed the same programs the backend actually reads.
  useEffect(() => {
    if (!open) return
    let alive = true
    setProgramsLoading(true)
    fetchPrograms()
      .then((list) => {
        if (!alive) return
        const next = list.filter((p) => p.form_type !== 'script' && !!p.content_type)
        for (const p of prefill?.programInfos ?? []) {
          if (!next.some((x) => x.name === p.name)) next.push(p)
        }
        setPrograms(next)
      })
      .catch(() => { /* keep any prefilled programs */ })
      .finally(() => { if (alive) setProgramsLoading(false) })
    return () => { alive = false }
  }, [open])

  if (!open) return null

  const isExternal = mode === 'external'
  const isRemote = mode === 'remote'
  const isManaged = mode === 'managed'
  const effType = effectiveType

  const { input, label, field } = formStyles(colors)
  // Field captions sit a step below the larger section headings in hierarchy.
  const fieldLabel: React.CSSProperties = { ...label, color: colors.textDim }
  const btn = buttonStyles(colors)
  const pill = (active: boolean): React.CSSProperties => ({
    cursor: 'pointer',
    userSelect: 'none',
    border: '1px solid ' + (active ? colors.accent : colors.border),
    borderRadius: 4,
    padding: '3px 12px',
    fontSize: fontSizes.sm,
    color: active ? colors.accent : colors.textDim,
    background: active ? colors.bg : undefined,
  })

  // buildBody assembles the worker declaration from the form fields — the
  // shared core of both destinations (create a live worker / append to a
  // template's workers). Returns null after recording a validation note.
  const buildBody = (programsPayload?: Array<Record<string, unknown>>): Record<string, unknown> | null => {
    if (!effType) { setNote(t('workers.create.errType')); return null }
    if (!isValidWorkerId(id.trim())) { setNote(t('workers.create.errId')); return null }
    if (isExternal && !command.trim()) { setNote(t('workers.create.errCommand')); return null }

    // All construction parameters live in ONE params bag. The form's typed
    // fields are a frontend convenience only; they are lowered here. Any
    // imported extra params survive while the prefilled mode/type is active.
    const params: Record<string, unknown> = prefill?.extraParams && prefill.extraKey === mode + ':' + effType
      ? { ...prefill.extraParams }
      : {}
    const env: Record<string, string> = {}
    for (const row of envRows) {
      const k = row.key.trim()
      if (k) env[k] = row.value
    }
    const placement = isManaged ? 'in-process' : isRemote ? 'unmanaged-process' : 'managed-process'
    const body: Record<string, unknown> = {
      type: effType,
      id: id.trim(),
      placement,
    }
    // Display metadata: label (the name shown instead of the id), slash-path
    // tags (grouping) and a purpose note.
    if (workerLabel.trim()) body.label = workerLabel.trim()
    if (tags.length > 0) body.tags = tags
    if (description.trim()) body.description = description.trim()
    if (isManaged) {
      if (isReasonFamilyType(effType)) {
        if (provider.trim()) params.provider = provider.trim()
        if (model.trim()) params.model = model.trim()
        if (reasoningEffort) params.reasoning_effort = reasoningEffort
        if (contextWindow > 0) params.context_window = contextWindow
        if (programsPayload && programsPayload.length > 0) params.programs = programsPayload
        if (workspaceIds.size > 0) params.workspaces = Array.from(workspaceIds)
      }
      if (effType === 'workspace' && rootDir.trim()) {
        params.mounts = [rootDir.trim()]
      }
      if (effType === 'mcp') {
        let servers: unknown[] = []
        if (mcpServersText.trim()) {
          try {
            const parsed = JSON.parse(mcpServersText)
            if (!Array.isArray(parsed)) { setNote(t('workers.create.mcpJsonErr')); return null }
            for (const s of parsed) {
              if (!s || typeof s !== 'object' || !(s as any).name || !(s as any).url) {
                setNote(t('workers.create.mcpJsonErr')); return null
              }
            }
            servers = parsed
          } catch {
            setNote(t('workers.create.mcpJsonErr')); return null
          }
        }
        const allowedTools = mcpAllowedTools.split(',').map(x => x.trim()).filter(Boolean)
        params.servers = servers
        if (allowedTools.length > 0) params.allowed_tools = allowedTools
      }
    } else if (isExternal) {
      body.command = command.trim().split(/\s+/)
      if (cwd.trim()) body.cwd = cwd.trim()
      // A managed-process worker's params ARE its child environment.
      Object.assign(params, env)
    }
    if (isManaged && effType === 'niq') {
      const c = parseNiqConfig(niqConfig)
      if (c.NIQ_BUS_URL) params.remote_url = c.NIQ_BUS_URL
      if (c.NIQ_WORKER_ID) params.remote_worker_id = c.NIQ_WORKER_ID
      if (c.NIQ_WORKER_CREDENTIAL) params.remote_credential = c.NIQ_WORKER_CREDENTIAL
      if (niqRecipient.trim()) params.recipient = niqRecipient.trim()
      if (!params.remote_url || !params.remote_worker_id) {
        setNote(t('workers.create.niqErr'))
        return null
      }
    }
    // A remote worker may be session-only: ephemeral is a spawn option and the
    // project asks the gateway for an in-memory credential bound to the
    // connection. Persistent credentials use the gateway default TTL (180d)
    // and are managed on the Credentials page.
    if (isRemote && ephemeral) body.ephemeral = true
    if (Object.keys(params).length > 0) body.params = params
    const subs = subscriptions.filter((r) => r.type.trim() !== '')
    const pubs = publish.filter((r) => r.type.trim() !== '')
    if (subs.length > 0) {
      body.subscriptions = subs.map((r) => ({ type: r.type.trim(), source: r.source.trim() || '*' }))
    }
    if (pubs.length > 0) {
      body.publish = pubs.map((r) => ({ type: r.type.trim(), target: r.target.trim() || '*' }))
    }
    return body
  }

  const submit = async () => {
    if (busy) return
    setNote('')
    // Resolve selected preset programs before assembling the body: instruction
    // programs carry their body, playbooks are named by metadata alone (same
    // contract as the sidebar's CreateUnitDialog).
    let programsPayload: Array<Record<string, unknown>> | undefined
    if (isManaged && isReasonFamilyType(effType) && selectedPrograms.size > 0) {
      const chosen = programs.filter((p) => selectedPrograms.has(p.name))
      const withBody = chosen.filter((p) => p.content_type === 'instruction' && !importedPrograms[p.name])
      let details: Array<{ name: string; body: string }> = []
      try {
        details = await Promise.all(withBody.map((p) => fetchProgramDetail(p.name).then((d) => ({ name: d.name, body: d.body })).catch(() => ({ name: p.name, body: '' }))))
      } catch { details = [] }
      const bodyByName = new Map(details.map((d) => [d.name, d.body]))
      programsPayload = chosen.map((p) => {
        if (importedPrograms[p.name]) return importedPrograms[p.name]
        return {
          name: p.name,
          content_type: p.content_type,
          ...(p.description ? { description: p.description } : {}),
          ...(p.content_type === 'instruction' ? { content: bodyByName.get(p.name) ?? '' } : {}),
        }
      })
    }
    const body = buildBody(programsPayload)
    if (!body) return

    // Builder mode (template drawer): hand the body over, nothing is launched.
    if (onBuild) {
      onBuild(body)
      return
    }

    setBusy(true)
    try {
      const r = await createWorker(body)
      onCreated(r)
      // Remote workers have no live lifecycle to direct the user to; instead
      // surface the connect configuration (bus URL + id + credential) so the
      // third party can copy it and connect on its own. The credential is
      // returned once here and is no longer stored in the worker identity.
      if (r.remote) {
        setConfigFormat('niw')
        setCopied(false)
        setResult(r)
      } else {
        onClose()
      }
    } catch (e) {
      setNote((e as Error)?.message || 'create failed')
    } finally {
      setBusy(false)
    }
  }

  // The connect info is offered in the two shapes a remote worker can consume:
  // niw's env block (the same NIQ_BUS_URL / NIQ_WORKER_ID / NIQ_WORKER_CREDENTIAL
  // convention the supervisor injects) and an @niq.run/interface-worker credential
  // file. Both describe the same identity.
  const busBase = busURL(busPort)

  const niwConfig = (): string => [
    `NIQ_BUS_URL=${busBase}`,
    `NIQ_WORKER_ID=${result?.id ?? ''}`,
    `NIQ_WORKER_CREDENTIAL=${result?.credential ?? ''}`,
    `# type=${result?.type ?? ''}`,
  ].join('\n')

  // A complete credential file (one source named after the worker), so it can
  // be dropped in as ~/.niq/workers/interface-worker/instances/<name>/worker.json or merged with `config import`.
  const interfaceConfig = (): string => {
    const id = result?.id || 'worker'
    return JSON.stringify({
      version: 1,
      default_source: id,
      sources: {
        [id]: {
          bus_url: busBase,
          worker_id: id,
          credential: result?.credential ?? '',
          ...(result?.type ? { type: result.type } : {}),
        },
      },
    }, null, 2)
  }

  const activeConfig = (): string => (configFormat === 'cli' ? interfaceConfig() : niwConfig())

  const copyConfig = async () => {
    try {
      await copyText(activeConfig())
      setCopied(true)
      setNote('')
    } catch {
      setNote(t('workers.create.copyFailed'))
    }
  }

  // Downloading is the interface-worker JSON file, regardless of which format is
  // being previewed: that is the file a machine can drop in or merge.
  const downloadConfig = () => {
    const id = result?.id || 'worker'
    downloadBlob(`niq-interface-${id}.json`, new Blob([interfaceConfig()], { type: 'application/json' }))
  }

  const copyCredential = async () => {
    try {
      await copyText(result?.credential ?? '')
      setCopied(true)
      setNote('')
    } catch {
      setNote(t('workers.create.copyFailed'))
    }
  }

  const modeTabs: Array<{ value: 'managed' | 'external' | 'remote'; label: string }> = [
    { value: 'managed', label: t('workers.create.managed') },
    { value: 'external', label: t('workers.create.external') },
    ...(!onBuild ? [{ value: 'remote' as const, label: t('workers.create.remote') }] : []),
  ]
  const workspaceWorkers = (workers ?? []).filter((w) => w.type === 'workspace')
  const toggleProgram = (name: string) => {
    setSelectedPrograms((prev) => {
      const next = new Set(prev)
      if (next.has(name)) next.delete(name)
      else next.add(name)
      return next
    })
  }
  const toggleWorkspace = (wid: string) => {
    setWorkspaceIds((prev) => {
      const next = new Set(prev)
      if (next.has(wid)) next.delete(wid)
      else next.add(wid)
      return next
    })
  }
  const collapsibleHeading = (label: string, open: boolean, onToggle: () => void) => (
    <div
      role="button"
      aria-expanded={open}
      onClick={onToggle}
      style={{
        display: 'flex', alignItems: 'center', gap: 6,
        cursor: 'pointer', userSelect: 'none',
        fontSize: fontSizes.lg, fontWeight: 600, color: colors.text,
        marginBottom: open ? 16 : 0,
      }}
    >
      <span>{label}</span>
      <svg
        aria-hidden
        width="12" height="12" viewBox="0 0 12 12" fill="none"
        style={{
          flexShrink: 0, color: colors.textDimmed,
          transform: open ? 'rotate(90deg)' : 'none',
          transition: 'transform 0.12s',
        }}
      >
        <path
          d="M4.5 2.5 8 6l-3.5 3.5"
          stroke="currentColor"
          strokeWidth="1.4"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    </div>
  )

  return (
    <Modal
      onClose={onClose}
      title={onBuild ? t('templates.addWorker.title') : t('workers.create.title')}
      width={460}
      footer={(
        <>
          {/* Pinned action row. */}
          <div style={{ flexShrink: 0 }}>
            {result ? (
              /* Remote worker created: just a close to dismiss the config card. */
              <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
                <span
                  onClick={onClose}
                  className="btn-hover"
                  style={{ cursor: 'pointer', border: '1px solid ' + colors.accent, borderRadius: 4, padding: '4px 14px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
                >
                  {t('wd.done')}
                </span>
              </div>
            ) : (
              <div style={{ display: 'flex', gap: 8 }}>
                <span
                  onClick={submit}
                  className="btn-hover"
                  style={{ ...btn.accent, cursor: busy ? 'default' : 'pointer', opacity: busy ? 0.6 : 1 }}
                >
                  {busy ? t('workers.create.saving') : onBuild ? t('templates.addWorker.submit') : isRemote ? t('workers.create.submitRemote') : t('workers.create.submit')}
                </span>
                <span
                  onClick={onClose}
                  className="btn-hover"
                  style={btn.ghost}
                >
                  {t('wd.cancel')}
                </span>
              </div>
            )}
          </div>
        </>
      )}
    >
        {/* Mode selector: how this worker is hosted. Once a remote worker is
            created, only its copyable connect configuration remains — the
            used-up form is hidden. */}
        {!result && (<>
        {/* First-level tabs: how the worker is hosted (managed / external /
            remote). Once a remote worker is created, only its copyable connect
            configuration remains — the used-up form is hidden. */}
        <div
          role="tablist"
          aria-label={t('workers.create.title')}
          className="tab-scroll"
          style={{
            display: 'flex', gap: 2, whiteSpace: 'nowrap',
            overflowX: 'auto', overflowY: 'hidden',
            borderBottom: '1px solid ' + colors.border,
            marginBottom: 10,
          }}
        >
          {modeTabs.map(({ value, label }) => {
            const on = mode === value
            return (
              <span
                key={value}
                role="tab"
                aria-selected={on}
                className="btn-hover"
                onClick={() => { setMode(value); setNote(''); setResult(null) }}
                style={{
                  cursor: 'pointer', padding: '6px 10px', flexShrink: 0,
                  userSelect: 'none', fontSize: fontSizes.sm,
                  borderBottom: '2px solid ' + (on ? colors.accent : 'transparent'),
                  marginBottom: -1,
                  color: on ? colors.text : colors.textDim,
                }}
              >
                {label}
              </span>
            )
          })}
        </div>
        {collapsibleHeading(t('workers.create.section.basic'), basicOpen, () => setBasicOpen((v) => !v))}
        {basicOpen && (<>
        <div style={field}>
          <label style={fieldLabel}>{t('workers.create.type')}</label>
          {isExternal || isRemote ? (
            <SuggestInput
              value={extType}
              onChange={(v) => { setExtType(v); setNote('') }}
              suggestions={['workspace', 'niq', 'mcp']}
              placeholder={t('workers.create.typePlaceholder')}
            />
          ) : (
            <Dropdown size="field" value={type} onChange={setType} style={input} options={MANAGED_TYPES} />
          )}
        </div>
        <div style={field}>
          <label style={fieldLabel}>{t('workers.create.id')}</label>
          <input style={input} value={id} onChange={e => setId(e.target.value)} />
        </div>

        {/* Display metadata: shared by every worker kind and type. */}
        <div style={field}>
          <label style={fieldLabel}>{t('workers.create.label')}</label>
          <input style={input} value={workerLabel} onChange={e => setWorkerLabel(e.target.value)} />
        </div>
        <div style={field}>
          <label style={fieldLabel}>{t('workers.create.description')}</label>
          <input style={input} value={description} onChange={e => setDescription(e.target.value)} />
        </div>
        <div style={field}>
          <label style={fieldLabel}>{t('workers.create.tags')}</label>
          <TagInput
            value={tags}
            onChange={setTags}
            suggestions={Array.from(new Set((workers ?? []).flatMap(w => w.tags ?? []))).sort()}
            placeholder={t('workers.create.tags.placeholder')}
          />
        </div>
        </>)}

        <div style={{ marginTop: 18 }}>
          {collapsibleHeading(t('workers.create.section.config'), configOpen, () => setConfigOpen((v) => !v))}
          {configOpen && (<>
        {isManaged && isReasonFamilyType(effType) && (
          <>
            <div style={field}>
              <label style={fieldLabel}>{t('workers.create.model')}</label>
              <ModelPicker
                providers={providerOptions}
                provider={provider}
                model={model}
                effort={reasoningEffort}
                contextWindow={contextWindow}
                loading={providersLoading}
                error={providersError}
                onChange={(next) => {
                  setProvider(next.provider)
                  setModel(next.model)
                  setReasoningEffort(next.effort)
                  setContextWindow(next.contextWindow)
                }}
              />
            </div>
            <div style={field}>
              <label style={fieldLabel}>{t('workers.create.programs')}</label>
              <ProgramPicker
                programs={programs}
                loading={programsLoading}
                selected={selectedPrograms}
                onToggle={toggleProgram}
                filter={programFilter}
                onFilterChange={setProgramFilter}
                height={180}
              />
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 4, lineHeight: 1.5 }}>
                {t('workers.create.programsHint')}
              </div>
            </div>
            {workspaceWorkers.length > 0 && (
              <div style={field}>
                <label style={fieldLabel}>{t('workers.create.workspaces')}</label>
                <WorkspacePicker
                  workspaces={workspaceWorkers}
                  selected={workspaceIds}
                  onToggle={toggleWorkspace}
                  height={160}
                />
              </div>
            )}
          </>
        )}
        {isManaged && effType === 'workspace' && (
          <div style={field}>
            <label style={fieldLabel}>{t('workers.create.rootDir')}</label>
            <input style={input} value={rootDir} onChange={e => setRootDir(e.target.value)} />
          </div>
        )}

        {isManaged && effType === 'niq' && (
          <>
            <div style={field}>
              <label style={fieldLabel}>{t('workers.create.niqConfig')}</label>
              <textarea
                style={{ ...input, resize: 'vertical', minHeight: 72 }}
                value={niqConfig}
                onChange={e => setNiqConfig(e.target.value)}
                placeholder={t('workers.create.niqConfigPlaceholder')}
              />
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 4, lineHeight: 1.5 }}>
                {t('workers.create.niqHint')}
              </div>
            </div>
            <div style={field}>
              <label style={fieldLabel}>{t('workers.create.niqRecipient')}</label>
              <input style={input} value={niqRecipient} onChange={e => setNiqRecipient(e.target.value)} placeholder="reason.local" />
            </div>
          </>
        )}

        {isManaged && effType === 'mcp' && (
          <>
            <div style={field}>
              <label style={fieldLabel}>MCP servers (JSON array)</label>
              <textarea
                style={{ ...input, resize: 'vertical', minHeight: 96, fontFamily: 'monospace' }}
                value={mcpServersText}
                onChange={e => setMcpServersText(e.target.value)}
                placeholder={'[{"name":"github","url":"https://api.githubcopilot.com/mcp","protocol":"streamable-http","headers":{"Authorization":"Bearer ${env://GITHUB_TOKEN}"}}]'}
              />
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 4, lineHeight: 1.5 }}>
                {'Each entry: name, url, optional protocol / headers. Header values may reference secrets as env://NAME, vault://NAME or file:///path (inline as ${env://NAME}).'}
              </div>
            </div>
            <div style={field}>
              <label style={fieldLabel}>Allowed tools (optional)</label>
              <input
                style={input}
                value={mcpAllowedTools}
                onChange={e => setMcpAllowedTools(e.target.value)}
                placeholder="comma-separated tool names; empty = all"
              />
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 4, lineHeight: 1.5 }}>
                {'If set, only these tools (by name) are listed and callable.'}
              </div>
            </div>
          </>
        )}

        {isExternal && (
          <>
            <div style={field}>
              <label style={fieldLabel}>{t('workers.create.command')}</label>
              <input style={input} value={command} onChange={e => setCommand(e.target.value)} placeholder="npx -y some-worker" />
            </div>
            <div style={field}>
              <label style={fieldLabel}>{t('workers.create.cwd')}</label>
              <input style={input} value={cwd} onChange={e => setCwd(e.target.value)} />
            </div>
            <div style={field}>
              <label style={fieldLabel}>{t('workers.create.env')}</label>
              {envRows.map((row, i) => (
                <div key={i} style={{ display: 'flex', gap: 6, marginBottom: 6, alignItems: 'center' }}>
                  <input
                    style={{ ...input, width: 'auto', flex: '0 0 40%' }}
                    value={row.key}
                    placeholder={t('workers.create.env.key')}
                    onChange={e => setEnvRows(envRows.map((r, j) => j === i ? { ...r, key: e.target.value } : r))}
                  />
                  <input
                    style={{ ...input, width: 'auto', flex: 1, minWidth: 0 }}
                    value={row.value}
                    placeholder={t('workers.create.env.value')}
                    onChange={e => setEnvRows(envRows.map((r, j) => j === i ? { ...r, value: e.target.value } : r))}
                  />
                  <span
                    onClick={() => setEnvRows(envRows.filter((_, j) => j !== i))}
                    className="btn-hover"
                    title={t('wd.remove')}
                    style={{ cursor: 'pointer', color: colors.textDimmed, fontSize: fontSizes.md, userSelect: 'none', padding: '0 4px' }}
                  >
                    {'\u2715'}
                  </span>
                </div>
              ))}
              <span
                onClick={() => setEnvRows([...envRows, { key: '', value: '' }])}
                className="btn-hover"
                style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 10px', color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none' }}
              >
                {t('wd.add')}
              </span>
            </div>
          </>
        )}

        {isRemote && (
          <div style={field}>
            <div
              onClick={() => setEphemeral((v) => !v)}
              style={{ display: 'flex', alignItems: 'center', gap: 8, cursor: 'pointer', userSelect: 'none' }}
            >
              <CheckBox active={ephemeral} />
              <span style={{ fontSize: fontSizes.sm, color: colors.text }}>{t('workers.create.ephemeral')}</span>
            </div>
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 4, lineHeight: 1.5 }}>
              {t('workers.create.ephemeralHint')}
            </div>
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 4, lineHeight: 1.5 }}>
              {t('workers.create.credentialTtlNote')}
            </div>
          </div>
        )}
          </>)}
        </div>

        <div style={{ marginTop: 18 }}>
          {collapsibleHeading(t('workers.create.section.permissions'), permissionsOpen, () => setPermissionsOpen((v) => !v))}
          {permissionsOpen && (<>
        {/* Subscription / publish grants: one module for all three worker
            kinds, behind a single 权限管理 button that opens its own dialog. */}
        <div style={field}>
          <PermissionPanel
            publish={publish}
            subscribe={subscriptions}
            onPublishChange={setPublish}
            onSubscribeChange={setSubscriptions}
            workers={workers}
          />
        </div>
          </>)}
        </div>
        </>)}

       {note && (
          <div style={{ fontSize: fontSizes.sm, color: colors.toolFailed, marginBottom: 10, lineHeight: 1.5, wordBreak: 'break-all' }}>{note}</div>
        )}

        {/* Connect configuration for a freshly-created remote worker: a detail
            card with the credential and the connect info in either the niw
            env-block or the interface-worker JSON shape (the JSON is also
            downloadable). The form fields are replaced by this block once
            created. */}
        {result && (
          <div style={{ marginBottom: 12, padding: '10px 12px', background: colors.detailBg, borderRadius: 4 }}>
            <div style={{ fontSize: fontSizes.sm, color: colors.textDim, marginBottom: 8, lineHeight: 1.5 }}>
              {t('workers.create.remoteConfig.desc')}
            </div>
            <div style={{ fontSize: fontSizes.xs, color: colors.warn, marginBottom: 8, lineHeight: 1.5 }}>
              {t('workers.create.remoteOneTimeHint')}
            </div>
            {/* Copyable worker id + credential. */}
            <div style={{ display: 'flex', gap: 8, alignItems: 'center', marginBottom: 8, flexWrap: 'wrap' }}>
              <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('wd.id')}:</span>
              <code style={{ fontSize: fontSizes.xs, color: colors.text, background: colors.bg, border: '1px solid ' + colors.border, borderRadius: 4, padding: '2px 6px' }}>{result.id}</code>
              <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('wd.credential')}:</span>
              <code style={{ fontSize: fontSizes.xs, color: colors.text, background: colors.bg, border: '1px solid ' + colors.border, borderRadius: 4, padding: '2px 6px', wordBreak: 'break-all' }}>{result.credential}</code>
              <span
                onClick={copyCredential}
                className="btn-hover"
                style={{ cursor: 'pointer', border: '1px solid ' + colors.border, borderRadius: 4, padding: '2px 8px', color: colors.textDim, fontSize: fontSizes.xs, userSelect: 'none' }}
              >
                {t('workers.create.copyCredential')}
              </span>
            </div>
            <div style={{ display: 'flex', gap: 6, alignItems: 'center', marginBottom: 6, flexWrap: 'wrap' }}>
              <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{t('workers.create.configFormat')}</span>
              <span onClick={() => { setConfigFormat('niw'); setCopied(false) }} style={pill(configFormat === 'niw')}>
                {t('workers.create.configFormat.niw')}
              </span>
              <span onClick={() => { setConfigFormat('cli'); setCopied(false) }} style={pill(configFormat === 'cli')}>
                {t('workers.create.configFormat.cli')}
              </span>
            </div>
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 4, lineHeight: 1.5 }}>
              {configFormat === 'cli' ? t('workers.create.remoteConfig.cliHint') : t('workers.create.remoteConfig.sdk')}
            </div>
            <pre style={{ margin: 0, padding: 8, background: colors.bg, border: '1px solid ' + colors.border, borderRadius: 4, fontSize: fontSizes.xs, color: colors.text, whiteSpace: 'pre-wrap', wordBreak: 'break-all', lineHeight: 1.6 }}>{activeConfig()}</pre>
            <div style={{ display: 'flex', gap: 8, alignItems: 'center', marginTop: 8, flexWrap: 'wrap' }}>
              <span
                onClick={copyConfig}
                className="btn-hover"
                style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 12px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
              >
                {t('workers.create.copyConfig')}
              </span>
              <span
                onClick={downloadConfig}
                className="btn-hover"
                style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 12px', color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none' }}
              >
                {t('workers.create.downloadConfig')}
              </span>
              {copied && (
                <span style={{ fontSize: fontSizes.xs, color: colors.toolCompleted }}>{t('workers.create.copied')}</span>
              )}
            </div>
          </div>
        )}
    </Modal>
  )
}

