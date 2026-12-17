import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { createWorker, fetchProgramDetail, fetchPrograms, fetchWorkerMounts } from '../services/api'
import type { CreateWorkerResult, ProgramInfo, WorkerInfo } from '../types'
import { formStyles, buttonStyles, Field, TextInput } from '../components/Form'
import ChoicePills from '../components/ChoicePills'
import ProgramPicker from '../components/ProgramPicker'
import WorkspacePicker from '../components/WorkspacePicker'
import Modal from '../components/Modal'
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
      if (type === 'coding' && workspaceIds.size > 0) {
        params.workspaces = Array.from(workspaceIds)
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
              <WorkspacePicker
                workspaces={workspaceWorkers}
                selected={workspaceIds}
                onToggle={toggleWorkspace}
                liveMounts={mounts}
                height={232}
                emptyText={t('unit.create.workspace.empty')}
              />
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
                <ProgramPicker
                  programs={programs}
                  loading={programsLoading}
                  selected={selectedPrograms}
                  onToggle={toggleProgram}
                  filter={programFilter}
                  onFilterChange={setProgramFilter}
                />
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
