import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { createWorker, fetchProgramDetail, fetchPrograms, fetchWorkerMounts } from '../services/api'
import type { CreateWorkerResult, ProgramInfo, WorkerInfo } from '../types'
import { formStyles, buttonStyles, Field, TextInput } from '../components/Form'
import Modal from '../components/Modal'
import ChoicePills from '../components/ChoicePills'
import TagInput from '../components/TagInput'
import { isValidWorkerId } from '../ids'

type UnitType = 'reason' | 'coding'

interface CreateUnitDialogProps {
  open: boolean
  onClose: () => void
  onCreated: (r: CreateWorkerResult) => void
  // Current worker list: the workspace choices are its `workspace` workers.
  workers: WorkerInfo[]
  archived?: Set<string>
  // Opened from a menu that already knows the shape: the type switch lands on
  // it, and a workspace group hands over its own worker so the pairing is
  // pre-ticked (the group's dots entry).
  initialType?: UnitType
  initialWorkspaceId?: string
}

// CreateUnitDialog is the sidebar's "+" form: a narrow, task-shaped creator for
// the two reason-family unit types. The general CreateWorkerDialog stays the
// full-form escape hatch; this one only asks what the sidebar list needs
// (type, workspace pairing, name) and tucks the rest into 高级选项.
export default function CreateUnitDialog({ open, onClose, onCreated, workers, archived, initialType, initialWorkspaceId }: CreateUnitDialogProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const fs = formStyles(colors)
  const btn = buttonStyles(colors)

  const [type, setType] = useState<UnitType>('coding')
  const [id, setId] = useState('')
  const [workspaceIds, setWorkspaceIds] = useState<Set<string>>(new Set())
  const [displayName, setDisplayName] = useState('')
  const [tags, setTags] = useState<string[]>([])
  const [programs, setPrograms] = useState<ProgramInfo[]>([])
  // Selected program names. Kept separate from `programs` so a refresh never
  // silently drops a selection.
  const [selectedPrograms, setSelectedPrograms] = useState<Set<string>>(new Set())
  const [programsLoading, setProgramsLoading] = useState(false)
  const [programFilter, setProgramFilter] = useState<'all' | 'instruction' | 'playbook'>('all')
  // Live mounts per workspace worker, asked over the bus when the dialog opens.
  // The declaration's params.mounts is the fallback while the reply is in
  // flight (or if the worker is down).
  const [mounts, setMounts] = useState<Record<string, { mounts: string[]; primary?: string }>>({})
  const [advanced, setAdvanced] = useState(false)
  const [advancedHover, setAdvancedHover] = useState(false)
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')

  // Open resets the form (it must not inherit the previous worker's fields) and
  // re-reads the project's programs through the program worker. The fetch is
  // scoped to the open window so a slow reply cannot overwrite a newer one.
  useEffect(() => {
    if (!open) return
    setType(initialType ?? 'coding')
    setId('')
    setWorkspaceIds(initialWorkspaceId ? new Set([initialWorkspaceId]) : new Set())
    setDisplayName('')
    setTags([])
    setSelectedPrograms(new Set())
    setProgramFilter('all')
    setAdvanced(false)
    setNote('')
    setBusy(false)
    let alive = true
    setProgramsLoading(true)
    fetchPrograms()
      .then((list) => {
        if (!alive) return
        // Only prompt programs are seeded into a worker's context; a script
        // program is a tool implementation, not prompt material.
        setPrograms(list.filter((p) => p.form_type !== 'script' && !!p.content_type))
      })
      .catch(() => { if (alive) setPrograms([]) })
      .finally(() => { if (alive) setProgramsLoading(false) })
    return () => { alive = false }
  }, [open])

  // Workspace choices can be a few, each with its own mount list. Ask each
  // worker once per open window; a down worker simply keeps its declared
  // params.mounts.
  const workspaceIDs = workers
    .filter((w) => w.type === 'workspace' && !archived?.has(w.id))
    .map((w) => w.id)
    .join(',')
  useEffect(() => {
    if (!open) return
    setMounts({})
    let alive = true
    for (const id of workspaceIDs.split(',').filter(Boolean)) {
      fetchWorkerMounts(id)
        .then((r) => { if (alive) setMounts((prev) => ({ ...prev, [id]: { mounts: r.mounts ?? [], primary: r.primary } })) })
        .catch(() => { /* keep the declared fallback */ })
    }
    return () => { alive = false }
  }, [open, workspaceIDs])

  if (!open) return null

  const workspaceWorkers = workers.filter((w) => w.type === 'workspace' && !archived?.has(w.id))
  // Workspace pairing is a coding construct: it seeds both the workspace
  // capability and the working directory. A reason unit takes no workspace
  // param, so the whole field is hidden for that type.
  const workspaceEnabled = type === 'coding'

  // The worker's mount list: live when the bus answered, the declaration's
  // params.mounts otherwise. The first (or the primary) mount is the cwd.
  const mountListOf = (w: WorkerInfo): string[] => {
    const live = mounts[w.id]?.mounts
    if (live && live.length > 0) return live
    const declared = w.params?.mounts
    return Array.isArray(declared) ? declared.filter((x): x is string => typeof x === 'string') : []
  }
  const primaryMountOf = (w: WorkerInfo): string => {
    const list = mountListOf(w)
    const primary = mounts[w.id]?.primary
    return primary && list.includes(primary) ? primary : (list[0] ?? '')
  }

  const toggleWorkspace = (wid: string) => {
    if (!workspaceEnabled) return
    setWorkspaceIds((prev) => {
      const next = new Set(prev)
      if (next.has(wid)) next.delete(wid)
      else next.add(wid)
      return next
    })
  }

  const toggleProgram = (name: string) => {
    setSelectedPrograms((prev) => {
      const next = new Set(prev)
      if (next.has(name)) next.delete(name)
      else next.add(name)
      return next
    })
  }

  const check = (active: boolean) => (
    <span
      aria-hidden="true"
      style={{
        flexShrink: 0,
        width: 14,
        height: 14,
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        borderRadius: 2,
        border: '1px solid ' + (active ? colors.accent : colors.border),
        background: active ? colors.accent : 'transparent',
      }}
    >
      {active && (
        <span
          style={{
            display: 'inline-block',
            width: 4,
            height: 8,
            borderStyle: 'solid',
            borderColor: '#fff',
            borderWidth: '0 2px 2px 0',
            transform: 'rotate(45deg)',
            marginTop: -1,
          }}
        />
      )}
    </span>
  )

  const submit = async () => {
    if (busy) return
    setNote('')
    if (!isValidWorkerId(id.trim())) {
      setNote(t('workers.create.errId'))
      return
    }
    setBusy(true)
    try {
      const params: Record<string, unknown> = {}
      if (type === 'coding') {
        // The backend binds one workspace today; the UI keeps the multi-select
        // so a later backend can take the whole set. The first pick wins.
        const first = Array.from(workspaceIds)[0]
        if (first) {
          params.workspace = first
          const ws = workspaceWorkers.find((w) => w.id === first)
          const cwd = ws ? primaryMountOf(ws) : ''
          if (cwd) params.cwd = cwd
        }
      }

      // Seed the chosen programs. Instruction programs contribute their body to
      // the prompt, so their content must travel with the declaration; playbooks
      // are reference-only and are named by metadata alone.
      const chosen = programs.filter((p) => selectedPrograms.has(p.name))
      if (chosen.length > 0) {
        const withBody = chosen.filter((p) => p.content_type === 'instruction')
        const details = await Promise.all(withBody.map((p) => fetchProgramDetail(p.name)))
        const bodyByName = new Map(details.map((d) => [d.name, d.body]))
        params.programs = chosen.map((p) => ({
          name: p.name,
          content_type: p.content_type,
          ...(p.description ? { description: p.description } : {}),
          ...(p.content_type === 'instruction' ? { content: bodyByName.get(p.name) ?? '' } : {}),
        }))
      }

      const body: Record<string, unknown> = {
        type,
        id: id.trim(),
        placement: 'in-process',
      }
      if (displayName.trim()) body.label = displayName.trim()
      if (tags.length > 0) body.tags = tags
      if (Object.keys(params).length > 0) body.params = params

      const r = await createWorker(body)
      onCreated(r)
    } catch (e) {
      setNote((e as Error)?.message || 'create failed')
    } finally {
      setBusy(false)
    }
  }

  // The sidebar is a transformed drawer on mobile, which would re-anchor a
  // fixed child; portal the dialog to the viewport so it centres on the screen.
  return createPortal(
    <Modal
      onClose={onClose}
      title={t('unit.create.title')}
      width={520}
      maxHeight="84vh"
      bodyStyle={{ padding: '4px 16px 12px' }}
      footer={(
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span style={{ flex: 1 }} />
          <span onClick={onClose} className="btn-hover" style={{ ...btn.ghost, lineHeight: '20px' }}>
            {t('unit.create.cancel')}
          </span>
          <span
            onClick={submit}
            className="btn-hover"
            style={{ ...btn.accent, lineHeight: '20px', cursor: busy ? 'default' : 'pointer', opacity: busy ? 0.6 : 1 }}
          >
            {busy ? t('unit.create.submitting') : t('unit.create.submit')}
          </span>
        </div>
      )}
    >
          {/* Type: the two reason-family shapes this sidebar creates. The
              shared control runs at its large size here — this is the first
              decision in the form and should read as one. */}
          <Field
            label={t('unit.create.type')}
            hint={type === 'coding' ? t('unit.create.type.codingHint') : t('unit.create.type.reasonHint')}
          >
            <ChoicePills
              size="lg"
              value={type}
              onChange={setType}
              options={[
                { value: 'reason', label: t('unit.create.type.reason') },
                { value: 'coding', label: t('unit.create.type.coding') },
              ]}
            />
          </Field>

          {/* Name: the worker id. Display metadata lives in the advanced fold. */}
          <Field label={t('unit.create.name')}>
            <TextInput
              value={id}
              onChange={(e) => setId(e.target.value)}
              autoFocus
              onKeyDown={(e) => { if (e.key === 'Enter') submit() }}
            />
          </Field>

          {/* Workspace pairing: coding only. reason units take no workspace
              param, so the field is not rendered for them at all. */}
          {workspaceEnabled && (
            <Field label={t('unit.create.workspace')}>
              {workspaceWorkers.length === 0 ? (
                <div style={{ ...fs.hint, marginTop: 0 }}>{t('unit.create.workspace.empty')}</div>
              ) : (
                <div
                  style={{
                    border: '1px solid ' + colors.border,
                    borderRadius: 4,
                    height: 232,
                    minHeight: 140,
                    maxHeight: 480,
                    overflowY: 'auto',
                    resize: 'vertical',
                  }}
                >
                  {workspaceWorkers.map((w) => {
                    const on = workspaceIds.has(w.id)
                    const dirs = mountListOf(w)
                    const primary = primaryMountOf(w)
                    return (
                      <div
                        key={w.id}
                        onClick={() => toggleWorkspace(w.id)}
                        style={{
                          display: 'flex', alignItems: 'flex-start', gap: 8,
                          padding: '7px 10px', cursor: 'pointer',
                          background: on ? colors.selectedBg : undefined,
                        }}
                      >
                        <span style={{ marginTop: 2 }}>{check(on)}</span>
                        {/* Name and id on the first line; the mounted
                            directories underneath as secondary information. */}
                        <span style={{ minWidth: 0, flex: 1 }}>
                          <span style={{ display: 'flex', alignItems: 'baseline', gap: 8 }}>
                            <span style={{ color: colors.text, fontSize: fontSizes.base, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                              {w.label || w.id}
                            </span>
                            {w.label && w.label !== w.id && (
                              <span style={{ marginLeft: 'auto', color: colors.textDimmed, fontSize: fontSizes.sm, flexShrink: 0 }}>
                                {w.id}
                              </span>
                            )}
                          </span>
                          {dirs.length > 0 && (
                            <span
                              title={dirs.join('\n')}
                              style={{
                                display: 'block', color: colors.textDimmed, fontSize: fontSizes.sm,
                                lineHeight: 1.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                              }}
                            >
                              {dirs.map((d, i) => (
                                <span key={d}>
                                  {i > 0 && <span style={{ opacity: 0.6 }}> · </span>}
                                  <span style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}>{d}</span>
                                  {d === primary && (
                                    <span style={{ marginLeft: 6, color: colors.accent, fontSize: fontSizes.xs }}>
                                      {t('wd.mounts.primary')}
                                    </span>
                                  )}
                                </span>
                              ))}
                            </span>
                          )}
                        </span>
                      </div>
                    )
                  })}
                </div>
              )}
            </Field>
          )}

          {/* Advanced fold: label, program seeding, tags. */}
          <div
            onClick={() => setAdvanced((v) => !v)}
            onMouseEnter={() => setAdvancedHover(true)}
            onMouseLeave={() => setAdvancedHover(false)}
            style={{
              cursor: 'pointer', userSelect: 'none', display: 'flex', alignItems: 'center',
              color: advancedHover ? colors.accent : colors.textDim,
              fontSize: fontSizes.sm, padding: '2px 0', marginBottom: advanced ? 10 : 0,
              transition: 'color 0.12s',
            }}
          >
            {advanced ? t('unit.create.advanced.collapse') : t('unit.create.advanced.expand')}
          </div>

          {advanced && (
            <>
              <Field label={t('unit.create.label')}>
                <TextInput
                  value={displayName}
                  onChange={(e) => setDisplayName(e.target.value)}
                  placeholder={t('unit.create.label.placeholder')}
                />
              </Field>

              <Field label={t('unit.create.programs')}>
                {programsLoading ? (
                  <div style={{ ...fs.hint, marginTop: 0 }}>{t('unit.create.programs.loading')}</div>
                ) : programs.length === 0 ? (
                  <div style={{ ...fs.hint, marginTop: 0 }}>{t('unit.create.programs.empty')}</div>
                ) : (
                  <>
                    {/* Filter by kind: instructions are prompt bodies, playbooks
                        are reference material. */}
                    <ChoicePills
                      value={programFilter}
                      onChange={setProgramFilter}
                      options={[
                        { value: 'all', label: t('unit.create.programs.filter.all') },
                        { value: 'instruction', label: t('unit.create.programs.filter.instruction') },
                        { value: 'playbook', label: t('unit.create.programs.filter.playbook') },
                      ]}
                      style={{ marginBottom: 8 }}
                    />
                    {/* Drag the bottom edge to size the list; the default is
                        tall enough for the usual handful of programs without
                        scrolling. */}
                    <div
                      style={{
                        border: '1px solid ' + colors.border,
                        borderRadius: 4,
                        height: 260,
                        minHeight: 160,
                        maxHeight: 520,
                        overflowY: 'auto',
                        resize: 'vertical',
                      }}
                    >
                    {programs.filter((p) => programFilter === 'all' || p.content_type === programFilter).map((p) => {
                      const on = selectedPrograms.has(p.name)
                      return (
                        <div
                          key={p.name}
                          onClick={() => toggleProgram(p.name)}
                          style={{
                            display: 'flex', alignItems: 'flex-start', gap: 8, padding: '7px 10px',
                            cursor: 'pointer', background: on ? colors.selectedBg : undefined,
                          }}
                        >
                          <span style={{ marginTop: 2 }}>{check(on)}</span>
                          <span style={{ minWidth: 0 }}>
                            <span style={{ color: colors.text, fontSize: fontSizes.base }}>{p.name}</span>
                            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginLeft: 6 }}>
                              {p.content_type === 'instruction' ? t('programs.contentType.instruction') : t('programs.contentType.playbook')}
                            </span>
                            {p.description && (
                              <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, lineHeight: 1.5 }}>{p.description}</div>
                            )}
                          </span>
                        </div>
                      )
                    })}
                    </div>
                  </>
                )}
              </Field>

              <Field label={t('unit.create.tags')}>
                <TagInput
                  value={tags}
                  onChange={setTags}
                  suggestions={Array.from(new Set(workers.flatMap((w) => w.tags ?? []))).sort()}
                  placeholder={t('unit.create.tags.placeholder')}
                />
              </Field>
            </>
          )}

          {note && (
            <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5, marginTop: 2 }}>{note}</div>
          )}
    </Modal>,
    document.body,
  )
}
