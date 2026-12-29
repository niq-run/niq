// Workspace directories: one list where each mounted directory shows its git
// branches and diff line counts, with inline remove and add controls. This is
// the gate for future file/terminal/diff detail built on the same workspace
// view data model.
import { useState } from 'react'
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import { CONTROL_H, TextInput, controlButtonStyles } from '../../components/ui/Form'
import type { WorkspaceRepoGit } from './workspaceGit'
import WorkspaceSection from './WorkspaceSection'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

export default function WorkspaceDirectories({
  mounts, primary, repos, loading, onAdd, onRemove,
}: {
  mounts: string[]
  primary: string
  repos: WorkspaceRepoGit[]
  loading: boolean
  onAdd: (path: string) => Promise<{ done: boolean; error?: string }>
  onRemove: (path: string) => Promise<{ done: boolean; error?: string }>
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [path, setPath] = useState('')
  const [busy, setBusy] = useState<'' | 'add' | 'remove'>('')
  const [busyPath, setBusyPath] = useState('')
  const [error, setError] = useState('')
  // Branch pills hug their own text, but share one left edge: the branch
  // column is sized to the longest branch name (in monospace `ch`) so the
  // short ones do not get stretched into wide boxes.
  const maxBranchChars = Math.min(24, repos.reduce(
    (max, repo) => Math.max(max, [...(repo.branch || '—')].length),
    4,
  ))
  const branchColumn = `calc(${maxBranchChars}ch + 18px)`

  const submitAdd = async () => {
    const trimmed = path.trim()
    if (!trimmed || busy) return
    setBusy('add')
    setBusyPath(trimmed)
    setError('')
    const res = await onAdd(trimmed)
    if (res.done) setPath('')
    else setError(res.error || t('workspaceView.mounts.failed'))
    setBusy('')
    setBusyPath('')
  }

  const removeMount = async (mount: string) => {
    if (busy) return
    setBusy('remove')
    setBusyPath(mount)
    setError('')
    const res = await onRemove(mount)
    if (!res.done) setError(res.error || t('workspaceView.mounts.failed'))
    setBusy('')
    setBusyPath('')
  }

  return (
    <WorkspaceSection
      id="directories"
      title={t('workspaceView.mounts.title')}
      icon={(
        <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path d="M1.75 4.25h4.1l1.3 1.5h7.1v6.5H1.75z" stroke="currentColor" strokeWidth="1.25" strokeLinejoin="round" />
        </svg>
      )}
      aside={<span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{mounts.length}</span>}
    >
      {loading && mounts.length === 0 ? (
        <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.loading')}
        </div>
      ) : mounts.length === 0 ? (
        <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.mounts.empty')}
        </div>
      ) : mounts.map((mount, i) => {
        const mountRepos = repos.filter((repo) => repo.mount === mount)
        const removing = busy === 'remove' && busyPath === mount
        // A mount that is itself the git repository (no child repos) shows its
        // branch and diff counts inline beside the directory path, instead of
        // leaving an empty left column on a second line.
        const selfRepo = mountRepos.length === 1 && mountRepos[0].path === mount ? mountRepos[0] : null
        return (
          <div
            key={mount}
            data-workspace-mount={mount}
            style={{
              padding: '9px 14px',
              borderTop: i > 0 ? '1px solid ' + colors.borderLight : undefined, minWidth: 0,
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
              <span style={{ flex: 1, minWidth: 0, display: 'flex', alignItems: 'center', gap: 8 }}>
                <span
                  title={mount}
                  style={{
                    flex: '0 1 auto', minWidth: 0, fontFamily: MONO, fontSize: fontSizes.sm, lineHeight: 1.5,
                    color: colors.text, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                  }}
                >
                  {mount}
                </span>
                {mount === primary && (
                  <span style={{
                    flexShrink: 0, color: colors.textDimmed, fontSize: fontSizes.xs,
                    lineHeight: 1.5, whiteSpace: 'nowrap',
                    textDecoration: 'underline', textDecorationStyle: 'dotted',
                    textDecorationThickness: '1px', textUnderlineOffset: '2px',
                  }}>
                    {t('workspaceView.mounts.primary')}
                  </span>
                )}
                {selfRepo && (
                  <span style={{
                    flexShrink: 0, display: 'inline-flex', alignItems: 'center', gap: 8, minWidth: 0,
                  }}>
                    <span
                      title={selfRepo.branch}
                      style={{
                        maxWidth: 160, boxSizing: 'border-box', padding: '1px 7px', borderRadius: 4,
                        border: '1px solid ' + colors.accentBorder, background: colors.accentBg,
                        color: colors.accent, fontFamily: MONO, fontSize: fontSizes.xs,
                        lineHeight: '16px', textAlign: 'left', whiteSpace: 'nowrap',
                        overflow: 'hidden', textOverflow: 'ellipsis',
                      }}
                    >
                      {selfRepo.branch || '—'}
                    </span>
                    <span style={{
                      display: 'inline-flex', alignItems: 'center', gap: 6,
                      fontFamily: MONO, fontSize: fontSizes.xs, lineHeight: '16px',
                    }}>
                      <span style={{ color: selfRepo.additions > 0 ? colors.toolCompleted : colors.textDimmed }}>
                        +{selfRepo.additions}
                      </span>
                      <span style={{ color: selfRepo.deletions > 0 ? colors.toolFailed : colors.textDimmed }}>
                        -{selfRepo.deletions}
                      </span>
                    </span>
                  </span>
                )}
              </span>
              <span
                role="button"
                aria-label={t('workspaceView.mounts.remove')}
                data-workspace-remove={mount}
                className={(busy === '' ? 'btn-hover' : '')}
                onClick={() => { if (busy === '') void removeMount(mount) }}
                title={t('workspaceView.mounts.remove')}
                style={{
                  flexShrink: 0, padding: '1px 6px', borderRadius: 4, fontSize: fontSizes.xs,
                  lineHeight: '18px', whiteSpace: 'nowrap',
                  color: removing ? colors.toolFailed : colors.textDimmed,
                  cursor: busy === '' ? 'pointer' : 'default',
                  opacity: busy !== '' && !removing ? 0.5 : 1,
                }}
              >
                {removing ? t('workspaceView.mounts.removing') : t('workspaceView.mounts.remove')}
              </span>
            </div>

            {!selfRepo && mountRepos.length === 0 && (
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginTop: 5, minWidth: 0 }}>
                <span
                  title={t('workspaceView.mounts.nonGit')}
                  style={{
                    flex: 1, minWidth: 0, fontSize: fontSizes.xs, color: colors.textDimmed,
                    overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                  }}
                >
                  {t('workspaceView.mounts.nonGit')}
                </span>
              </div>
            )}
            {!selfRepo && mountRepos.map((repo) => {
              const showPath = repo.path !== mount
              return (
                <div
                  key={repo.path}
                  data-workspace-repo={repo.path}
                  data-workspace-branch={repo.branch}
                  style={{
                    display: 'flex', alignItems: 'center', gap: 10, marginTop: 5,
                    minWidth: 0, fontSize: fontSizes.xs,
                  }}
                >
                  <span
                    title={showPath ? repo.path : undefined}
                    style={{
                      flex: 1, minWidth: 0, fontFamily: MONO, fontSize: fontSizes.xs, lineHeight: 1.65,
                      color: colors.textDimmed,
                      overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                    }}
                  >
                    {showPath ? repo.path : ''}
                  </span>
                  <span style={{
                    flexShrink: 0, display: 'grid', gridTemplateColumns: branchColumn + ' 96px', columnGap: 10,
                    alignItems: 'center', minWidth: 0,
                  }}>
                    <span
                      title={repo.branch}
                      style={{
                        justifySelf: 'start', maxWidth: '100%', boxSizing: 'border-box',
                        padding: '1px 7px', borderRadius: 4,
                        border: '1px solid ' + colors.accentBorder, background: colors.accentBg,
                        color: colors.accent, fontFamily: MONO, fontSize: fontSizes.xs,
                        lineHeight: '16px', textAlign: 'left', whiteSpace: 'nowrap',
                        overflow: 'hidden', textOverflow: 'ellipsis',
                      }}
                    >
                      {repo.branch || '—'}
                    </span>
                    <span style={{
                      display: 'grid', gridTemplateColumns: '1fr 1fr', columnGap: 6,
                      fontFamily: MONO, fontSize: fontSizes.xs, lineHeight: '16px',
                    }}>
                      <span style={{ textAlign: 'right', color: repo.additions > 0 ? colors.toolCompleted : colors.textDimmed }}>
                        +{repo.additions}
                      </span>
                      <span style={{ textAlign: 'right', color: repo.deletions > 0 ? colors.toolFailed : colors.textDimmed }}>
                        -{repo.deletions}
                      </span>
                    </span>
                  </span>
                </div>
              )
            })}
          </div>
        )
      })}

      <div style={{
        display: 'flex', flexDirection: 'column', gap: 6, padding: '10px 14px',
        borderTop: '1px solid ' + colors.border,
      }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
          <TextInput
            value={path}
            onChange={(e) => { setPath(e.target.value); setError('') }}
            onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); void submitAdd() } }}
            placeholder={t('workspaceView.mounts.pathPlaceholder')}
            spellCheck={false}
            style={{
              flex: 1, minWidth: 0, width: 'auto', height: CONTROL_H, minHeight: CONTROL_H,
              padding: '0 10px', fontSize: fontSizes.sm,
            }}
          />
          <span
            role="button"
            className={path.trim() === '' || busy !== '' ? undefined : 'btn-hover'}
            onClick={() => { if (path.trim() !== '' && busy === '') void submitAdd() }}
            style={{
              ...controlButtonStyles(colors).accent,
              height: CONTROL_H, padding: '0 14px', fontSize: fontSizes.sm, flexShrink: 0,
              cursor: path.trim() === '' || busy !== '' ? 'default' : 'pointer',
              opacity: path.trim() === '' || busy !== '' ? 0.5 : 1,
            }}
          >
            {busy === 'add' ? t('workspaceView.mounts.adding') : t('workspaceView.mounts.add')}
          </span>
        </div>
        {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{error}</div>}
      </div>
    </WorkspaceSection>
  )
}
