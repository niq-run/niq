// Skills tab of the dedicated workspace view: asks the workspace worker for the
// SKILL.md entries under its mounts (skills, optionally restricted to one
// mounted directory), with a local text filter and a mount selector.
import { useEffect, useMemo, useState } from 'react'
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import type { WorkerInfo, WorkerSkill } from '../../types'
import { fetchWorkerSkills } from '../../services/api'
import { SelectInput, TextInput } from '../../components/ui/Form'
import EditableList from '../../components/ui/EditableList'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

export default function WorkspaceSkills({
  worker,
  mounts,
  refreshSignal = 0,
}: {
  worker: WorkerInfo
  mounts: string[]
  refreshSignal?: number
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const online = worker.online !== false
  const [skills, setSkills] = useState<WorkerSkill[]>([])
  const [loading, setLoading] = useState(online)
  const [error, setError] = useState('')
  const [nonce, setNonce] = useState(0)
  const [mountFilter, setMountFilter] = useState('')
  const [query, setQuery] = useState('')

  useEffect(() => {
    if (!online) {
      setSkills([])
      setLoading(false)
      setError('')
      return
    }
    const ac = new AbortController()
    setLoading(true)
    setError('')
    fetchWorkerSkills(worker.id, ac.signal, mountFilter || undefined)
      .then((res) => {
        if (ac.signal.aborted) return
        setSkills(res.skills ?? [])
        setLoading(false)
      })
      .catch((e) => {
        if (ac.signal.aborted || (e as Error)?.name === 'AbortError') return
        setError((e as Error)?.message || 'failed to load skills')
        setLoading(false)
      })
    return () => ac.abort()
  }, [worker.id, online, mountFilter, refreshSignal, nonce])

  const filtered = useMemo(() => {
    const terms = query.toLowerCase().split(/\s+/).filter(Boolean)
    if (terms.length === 0) return skills
    return skills.filter((s) => {
      const hay = (s.name + ' ' + (s.description || '') + ' ' + s.path + ' ' + (s.mount || '')).toLowerCase()
      return terms.every((term) => hay.includes(term))
    })
  }, [skills, query])

  const mountOptions = [
    { value: '', label: t('workspaceView.skills.allMounts') },
    ...mounts.map((m) => ({ value: m, label: m })),
  ]

  const ready = online && !loading && !error
  const rows = ready
    ? filtered.map((s) => ({
        key: s.path || s.name,
        itemProps: { 'data-workspace-skill': s.name },
        content: (
          <>
            <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, minWidth: 0, flexWrap: 'wrap' }}>
              <span style={{ fontFamily: MONO, fontSize: fontSizes.sm, color: colors.text, fontWeight: 600 }}>
                {s.name}
              </span>
              {s.mount && (
                <span
                  title={s.mount}
                  style={{
                    minWidth: 0, maxWidth: '100%', fontFamily: MONO, fontSize: fontSizes.xs,
                    color: colors.textDimmed, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                  }}
                >
                  {s.mount}
                </span>
              )}
            </div>
            {s.description && (
              <div style={{ marginTop: 3, fontSize: fontSizes.xs, color: colors.textDim, lineHeight: 1.5, wordBreak: 'break-word' }}>
                {s.description}
              </div>
            )}
            <div
              title={s.path}
              style={{
                marginTop: 3, fontFamily: MONO, fontSize: fontSizes.xs, color: colors.textDimmed,
                overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
              }}
            >
              {s.path}
            </div>
          </>
        ),
      }))
    : []
  const emptyText = !online
    ? t('workspaceView.offline')
    : loading
      ? t('workspaceView.skills.loading')
      : error
        ? t('workspaceView.skills.failed', { error })
        : t('workspaceView.skills.empty')

  return (
    <section data-workspace-section="skills" style={{ minWidth: 0 }}>
      {/* No outer card around the whole tab: the heading sits directly on the
          page and each skill is its own entry, matching the directories tab. */}
      <EditableList
        variant="cards"
        title={t('workspaceView.skills.title')}
        titleIcon={(
          <svg width="15" height="15" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path d="m15 12-8.373 8.373a1 1 0 1 1-3-3L12 9" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
            <path d="m18 15 4-4" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
            <path d="m21.5 11.5-1.914-1.914A2 2 0 0 1 19 8.172V7l-2.26-2.26a6 6 0 0 0-4.202-1.756L9 2.96l.92.82A6.18 6.18 0 0 1 12 8.4V10l2 2h1.172a2 2 0 0 1 1.414.586L18.5 14.5" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        )}
        titleStyle={{ whiteSpace: 'nowrap' }}
        headerStyle={{ padding: '2px 2px 0' }}
        headerRight={online ? (
          <span
            role="button"
            className="btn-hover"
            onClick={() => setNonce((n) => n + 1)}
            style={{
              cursor: 'pointer', userSelect: 'none', padding: '1px 6px', borderRadius: 4,
              fontSize: fontSizes.xs, lineHeight: '18px', color: colors.textDimmed,
            }}
          >
            {t('workspaceView.refresh')}
          </span>
        ) : undefined}
        toolbar={ready ? (
          <div style={{ display: 'flex', gap: 8, minWidth: 0, flexWrap: 'wrap', marginBottom: 10 }}>
            {mounts.length > 1 && (
              <div style={{ flex: '1 1 240px', minWidth: 0 }}>
                <SelectInput
                  value={mountFilter}
                  options={mountOptions}
                  onChange={setMountFilter}
                  placeholder={t('workspaceView.skills.filterMount')}
                  searchable
                  searchPlaceholder={t('workspaceView.skills.filterMount')}
                  title={t('workspaceView.skills.filterMount')}
                />
              </div>
            )}
            <div style={{ flex: '1 1 240px', minWidth: 0 }}>
              <TextInput
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={t('workspaceView.skills.searchPlaceholder')}
                spellCheck={false}
                style={{ height: 34, minHeight: 34, padding: '0 10px', fontSize: fontSizes.sm }}
              />
            </div>
          </div>
        ) : undefined}
        rows={rows}
        emptyText={emptyText}
        emptyStyle={error ? { color: colors.toolFailed, lineHeight: 1.5 } : undefined}
      />
    </section>
  )
}
