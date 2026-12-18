// WorkspacesSection: the workspace workers mounted on a reason worker. It is
// the same checklist component as the create-unit dialog; Save diffs the
// checked set against the declaration and sends workspace.attach /
// workspace.detach for the changes.
import { useEffect, useMemo, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { fetchEventsByRequest, sendWorkerEvent } from '../services/api'
import { workspaceIdsFromParams } from '../workerSelectorPrefs'
import type { EventPayload, WorkerInfo } from '../types'
import { buttonStyles } from './Form'
import WorkspacePicker from './WorkspacePicker'

interface WorkspacesSectionProps {
  workerId: string
  params?: Record<string, unknown>
  allWorkers: WorkerInfo[]
  onRefresh?: () => void
}

// awaitReply polls the persisted by-request index for a sent event's answer
// (attach/detach are durable requests, so their reply is stored).
async function awaitReply(reqId: string): Promise<EventPayload | null> {
  for (let i = 0; i < 40; i++) {
    if (i > 0) await new Promise((r) => setTimeout(r, 250))
    const evts = await fetchEventsByRequest(reqId).catch(() => [] as EventPayload[])
    const reply = evts.find((e) => e.type === 'request.completed' || e.type === 'request.failed' || e.type === 'request.rejected')
    if (reply) return reply
  }
  return null
}

export default function WorkspacesSection({ workerId, params, allWorkers, onRefresh }: WorkspacesSectionProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const declared = useMemo(() => workspaceIdsFromParams(params), [params])
  const [list, setList] = useState<string[]>(declared)
  const [selected, setSelected] = useState<Set<string>>(() => new Set(declared))
  useEffect(() => {
    setList(declared)
    setSelected(new Set(declared))
  }, [declared])
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState<{ kind: 'done' | 'error'; text: string } | null>(null)

  const workspaces = useMemo(() => {
    const out = allWorkers.filter((w) => w.type === 'workspace')
    const seen = new Set(out.map((w) => w.id))
    for (const id of list) {
      if (!seen.has(id)) out.push({ id, type: 'workspace' })
    }
    return out.sort((a, b) => (a.label || a.id).localeCompare(b.label || b.id))
  }, [allWorkers, list])
  const labelOf = (id: string) => allWorkers.find((w) => w.id === id)?.label || id

  const toggle = (id: string) => setSelected((prev) => {
    const next = new Set(prev)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    return next
  })

  // Keep the existing order, then append newly checked workspaces in display
  // order so a save does not reshuffle the declaration.
  const nextList = useMemo(() => {
    const out = list.filter((id) => selected.has(id))
    const seen = new Set(out)
    for (const w of workspaces) {
      if (selected.has(w.id) && !seen.has(w.id)) {
        out.push(w.id)
        seen.add(w.id)
      }
    }
    return out
  }, [list, selected, workspaces])
  const added = nextList.filter((id) => !list.includes(id))
  const removed = list.filter((id) => !selected.has(id))
  const dirty = added.length > 0 || removed.length > 0

  const save = async () => {
    if (busy || !dirty) return
    setBusy(true)
    setNote(null)
    const applied = [...list]
    const errors: string[] = []
    for (const id of removed) {
      try {
        const reqId = await sendWorkerEvent(workerId, 'workspace.detach', { workspace: id })
        const reply = await awaitReply(reqId)
        if (!reply || reply.type !== 'request.completed') {
          const err = reply?.payload?.error ?? reply?.payload?.reason
          errors.push(`${labelOf(id)}: ${String(err || t('wd.workspace.noReply'))}`)
          continue
        }
        const i = applied.indexOf(id)
        if (i >= 0) applied.splice(i, 1)
      } catch (e) {
        errors.push(`${labelOf(id)}: ${String((e as Error)?.message || e)}`)
      }
    }
    for (const id of added) {
      try {
        const reqId = await sendWorkerEvent(workerId, 'workspace.attach', { workspace: id })
        const reply = await awaitReply(reqId)
        if (!reply || reply.type !== 'request.completed') {
          const err = reply?.payload?.error ?? reply?.payload?.reason
          errors.push(`${labelOf(id)}: ${String(err || t('wd.workspace.noReply'))}`)
          continue
        }
        if (!applied.includes(id)) applied.push(id)
      } catch (e) {
        errors.push(`${labelOf(id)}: ${String((e as Error)?.message || e)}`)
      }
    }
    setList(applied)
    setSelected(new Set(applied))
    if (errors.length > 0) setNote({ kind: 'error', text: errors.join('; ') })
    else setNote({ kind: 'done', text: t('wd.workspace.saved') })
    onRefresh?.()
    setBusy(false)
  }

  return (
    <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4, display: 'flex', flexDirection: 'column', gap: 10 }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.base, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
          {t('wd.workspace.title')}
        </span>
      </div>

      <WorkspacePicker
        workspaces={workspaces}
        selected={selected}
        onToggle={toggle}
        height={232}
        emptyText={t('wd.workspace.availableEmpty')}
      />

      <div style={{ display: 'flex', gap: 10, alignItems: 'center' }}>
        <span
          role="button"
          aria-disabled={(!dirty || busy) || undefined}
          className={(!dirty || busy) ? undefined : 'btn-hover'}
          onClick={() => { void save() }}
          style={{
            ...buttonStyles(colors).accent,
            height: 28, padding: '0 12px', fontSize: fontSizes.sm,
            cursor: (!dirty || busy) ? 'default' : 'pointer',
            opacity: (!dirty || busy) ? 0.6 : 1,
          }}
        >
          {busy ? t('wd.updating') : t('wd.workspace.save')}
        </span>
      </div>

      {note && (
        <div style={{ color: note.kind === 'error' ? colors.toolFailed : colors.toolCompleted, fontSize: fontSizes.sm }}>
          {note.text}
        </div>
      )}
    </div>
  )
}
