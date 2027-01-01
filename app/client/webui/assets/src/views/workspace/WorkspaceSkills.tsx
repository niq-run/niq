// Skills tab of the dedicated workspace view: asks the workspace worker for the
// SKILL.md entries under its mounts (skills, optionally restricted to one
// mounted directory), with a local text filter and a mount selector.
import { useEffect, useMemo, useState } from 'react'
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import type { WorkerInfo, WorkerSkill } from '../../types'
import { fetchWorkerSkills } from '../../services/api'
import { SelectInput, TextInput } from '../../components/ui/Form'
import WorkspaceSection from './WorkspaceSection'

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

  return (
    <WorkspaceSection
      id="skills"
      title={t('workspaceView.skills.title')}
      icon={(
        <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path d="M8 1.5l2.1 4.25 4.7.68-3.4 3.3.8 4.67L8 12.2l-4.2 2.2.8-4.67-3.4-3.3 4.7-.68z" stroke="currentColor" strokeWidth="1.2" strokeLinejoin="round" />
        </svg>
      )}
      aside={(
        <>
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{filtered.length}</span>
          {online && (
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
          )}
        </>
      )}
    >
      {!online ? (
        <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.offline')}
        </div>
      ) : loading ? (
        <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.skills.loading')}
        </div>
      ) : error ? (
        <div style={{ padding: '12px 14px', color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5 }}>
          {t('workspaceView.skills.failed', { error })}
        </div>
      ) : (
        <>
          <div style={{
            display: 'flex', gap: 8, padding: '10px 14px',
            borderBottom: '1px solid ' + colors.borderLight, flexWrap: 'wrap',
          }}>
            {mounts.length > 1 && (
              <div style={{ flex: '0 1 300px', minWidth: 180 }}>
                <SelectInput
                  value={mountFilter}
                  options={mountOptions}
                  onChange={setMountFilter}
                  searchable
                  searchPlaceholder={t('workspaceView.skills.filterMount')}
                  title={t('workspaceView.skills.filterMount')}
                />
              </div>
            )}
            <div style={{ flex: '1 1 180px', minWidth: 160 }}>
              <TextInput
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={t('workspaceView.skills.searchPlaceholder')}
                spellCheck={false}
                style={{ height: 34, minHeight: 34, padding: '0 10px', fontSize: fontSizes.sm }}
              />
            </div>
          </div>
          {filtered.length === 0 ? (
            <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
              {t('workspaceView.skills.empty')}
            </div>
          ) : filtered.map((s, i) => (
            <div
              key={s.path || s.name}
              data-workspace-skill={s.name}
              style={{
                padding: '9px 14px',
                borderTop: i > 0 ? '1px solid ' + colors.borderLight : undefined,
                minWidth: 0,
              }}
            >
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
            </div>
          ))}
        </>
      )}
    </WorkspaceSection>
  )
}
