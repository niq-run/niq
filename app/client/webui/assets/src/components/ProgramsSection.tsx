// ProgramsSection: the programs mounted on a reason worker, with attach and
// detach over the bus (program.attach / program.detach).
//
// It only manages this worker's references: attaching picks from the project's
// program registry (nothing about the program itself is edited here), and
// detaching removes the reference without touching the program.
//
// The list is read from the worker's declared params (params.programs); the
// worker's live set is what program.query answers. Runtime attach/detach only
// lands in the worker's state today, so a successful operation is also applied
// to this local list until the declaration catches up.
import { useEffect, useMemo, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { fetchEventsByRequest, fetchProgramDetail, fetchPrograms, sendWorkerEvent } from '../services/api'
import type { ProgramFilter } from './ProgramPicker'
import TextButton from './TextButton'
import ProgramPicker from './ProgramPicker'
import type { EventPayload, ProgramInfo } from '../types'

// ProgramEntry is one mounted program as the params carry it (the subsets of
// program.Program the UI shows).
export interface ProgramEntry {
  name: string
  content_type?: string
  description?: string
  tags?: string[]
  locked?: boolean
  path?: string
}

function readPrograms(params?: Record<string, unknown>): ProgramEntry[] {
  const raw = params?.programs
  if (!Array.isArray(raw)) return []
  const out: ProgramEntry[] = []
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue
    const r = item as Record<string, unknown>
    if (typeof r.name !== 'string') continue
    out.push({
      name: r.name,
      content_type: typeof r.content_type === 'string' ? r.content_type : undefined,
      description: typeof r.description === 'string' ? r.description : undefined,
      tags: Array.isArray(r.tags) ? r.tags.filter((x): x is string => typeof x === 'string') : undefined,
      locked: r.locked === true,
      path: typeof r.path === 'string' ? r.path : undefined,
    })
  }
  return out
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

export default function ProgramsSection({ workerId, params }: { workerId: string; params?: Record<string, unknown> }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const declared = useMemo(() => readPrograms(params), [params])
  const [list, setList] = useState<ProgramEntry[]>(declared)
  useEffect(() => setList(declared), [declared])
  // The attach picker: the project's program registry, filtered by kind.
  const [picking, setPicking] = useState(false)
  const [catalog, setCatalog] = useState<ProgramInfo[]>([])
  const [catalogLoading, setCatalogLoading] = useState(false)
  const [filter, setFilter] = useState<ProgramFilter>('all')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  // '' | 'attach' | 'detach:<name>'
  const [busy, setBusy] = useState('')
  const [note, setNote] = useState<{ kind: 'done' | 'error'; text: string } | null>(null)
  const chip = { fontSize: fontSizes.xs, color: colors.textDim, background: colors.bgChip, borderRadius: 4, padding: '0 6px', lineHeight: '16px', whiteSpace: 'nowrap' as const }

  const openPicker = async () => {
    setPicking((v) => !v)
    setNote(null)
    setSelected(new Set())
    if (picking || catalog.length) return
    setCatalogLoading(true)
    try {
      const all = await fetchPrograms()
      // Prompt programs only: a script program is a tool implementation, not
      // something a reason worker mounts into its prompt.
      setCatalog(all.filter((p) => p.form_type !== 'script' && !!p.content_type))
    } catch (e) {
      setNote({ kind: 'error', text: String((e as Error)?.message || e) })
    } finally {
      setCatalogLoading(false)
    }
  }

  const toggle = (name: string) => setSelected((prev) => {
    const next = new Set(prev)
    if (next.has(name)) next.delete(name)
    else next.add(name)
    return next
  })

  const attach = async () => {
    const chosen = catalog.filter((p) => selected.has(p.name) && !list.some((m) => m.name === p.name))
    if (chosen.length === 0) { setNote({ kind: 'error', text: t('wd.program.pickRequired') }); return }
    setBusy('attach')
    setNote(null)
    const added: ProgramEntry[] = []
    for (const p of chosen) {
      try {
        // An instruction is inlined by the worker, so its body is read from the
        // registry; a playbook stays a pure reference.
        let content = ''
        if (p.content_type === 'instruction') content = (await fetchProgramDetail(p.name)).body
        const payload: Record<string, unknown> = { name: p.name, content_type: p.content_type }
        if (content) payload.content = content
        if (p.description) payload.description = p.description
        if (p.tags?.length) payload.tags = p.tags
        if (p.locked) payload.locked = true
        const reqId = await sendWorkerEvent(workerId, 'program.attach', payload)
        const reply = await awaitReply(reqId)
        if (!reply || reply.type !== 'request.completed') {
          const err = reply?.payload?.error ?? reply?.payload?.reason
          setNote({ kind: 'error', text: `${p.name}: ${String(err || t('wd.program.noReply'))}` })
          continue
        }
        added.push({ name: p.name, content_type: p.content_type, description: p.description, tags: p.tags, locked: p.locked, path: p.name })
      } catch (e) {
        setNote({ kind: 'error', text: `${p.name}: ${String((e as Error)?.message || e)}` })
      }
    }
    if (added.length) {
      setList((prev) => [...prev.filter((x) => !added.some((a) => a.name === x.name)), ...added])
      setNote({ kind: 'done', text: t('wd.program.attached', { name: added.map((a) => a.name).join(', ') }) })
      setSelected(new Set())
      setPicking(false)
    }
    setBusy('')
  }

  const detach = async (p: ProgramEntry) => {
    if (p.locked || busy) return
    setBusy('detach:' + p.name)
    setNote(null)
    try {
      const reqId = await sendWorkerEvent(workerId, 'program.detach', { name: p.name })
      const reply = await awaitReply(reqId)
      if (!reply || reply.type !== 'request.completed') {
        const err = reply?.payload?.error ?? reply?.payload?.reason
        setNote({ kind: 'error', text: String(err || t('wd.program.noReply')) })
        return
      }
      setList((prev) => prev.filter((x) => x.name !== p.name))
      setNote({ kind: 'done', text: t('wd.program.detached', { name: p.name }) })
    } catch (e) {
      setNote({ kind: 'error', text: String((e as Error)?.message || e) })
    } finally {
      setBusy('')
    }
  }

  return (
    <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4, display: 'flex', flexDirection: 'column', gap: 10 }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.base, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
          {t('wd.program.title')}
        </span>
        <span style={{ marginLeft: 'auto' }} />
        <TextButton band onClick={() => { void openPicker() }}>
          {picking ? t('wd.cancel') : t('wd.program.add')}
        </TextButton>
      </div>

      {list.length === 0 && !picking && (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.program.empty')}</div>
      )}

      {list.map((p) => (
        <div key={p.name} style={{ border: '1px solid ' + colors.border, borderRadius: 4, padding: '8px 10px', display: 'flex', gap: 10, alignItems: 'flex-start' }}>
          <div style={{ minWidth: 0, flex: 1, display: 'flex', flexDirection: 'column', gap: 3 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
              <span style={{ color: colors.text, fontSize: fontSizes.md, fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{p.name}</span>
              {p.content_type && <span style={chip}>{p.content_type}</span>}
              {p.locked && <span style={chip}>{t('wd.program.locked')}</span>}
              {(p.tags || []).map((tag) => <span key={tag} style={chip}>{tag}</span>)}
            </div>
            {p.description && <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, lineHeight: 1.5 }}>{p.description}</div>}
          </div>
          <TextButton
            onClick={() => { void detach(p) }}
            disabled={p.locked || !!busy}
            title={p.locked ? t('wd.program.lockedHint') : t('wd.program.detach')}
          >
            {busy === 'detach:' + p.name ? t('wd.updating') : t('wd.program.detach')}
          </TextButton>
        </div>
      ))}

      {picking && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8, borderTop: '1px solid ' + colors.border, paddingTop: 10 }}>
          <ProgramPicker
            programs={catalog}
            loading={catalogLoading}
            selected={selected}
            onToggle={toggle}
            filter={filter}
            onFilterChange={setFilter}
            mounted={new Set(list.map((m) => m.name))}
            mountedTitle={(p) => t('wd.program.exists', { name: p.name })}
            height={220}
          />
          <div style={{ display: 'flex', gap: 10, alignItems: 'center' }}>
            <TextButton band onClick={() => { void attach() }} disabled={busy === 'attach' || selected.size === 0}>
              {busy === 'attach' ? t('wd.updating') : t('wd.program.attachSelected', { n: selected.size })}
            </TextButton>
          </div>
        </div>
      )}

      {note && (
        <div style={{ color: note.kind === 'error' ? colors.toolFailed : colors.toolCompleted, fontSize: fontSizes.sm }}>
          {note.text}
        </div>
      )}
    </div>
  )
}
