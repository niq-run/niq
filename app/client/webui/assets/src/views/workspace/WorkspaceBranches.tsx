// Workspace branches section: each mounted directory grouped with the git
// repositories found under it and their current branch (or a clear non-repo
// placeholder when a mount has no repository).
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import type { WorkspaceRepoGit } from './workspaceGit'
import WorkspaceSection from './WorkspaceSection'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

export default function WorkspaceBranches({ mounts, repos }: {
  mounts: string[]
  repos: WorkspaceRepoGit[]
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const repoCount = repos.length
  return (
    <WorkspaceSection
      id="branches"
      title={t('workspaceView.branches.title')}
      icon={(
        <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.3" aria-hidden="true">
          <circle cx="4" cy="3" r="1.5" />
          <circle cx="4" cy="13" r="1.5" />
          <circle cx="12" cy="5" r="1.5" />
          <path d="M4 4.5v7M12 6.5c0 3-8 1.5-8 5" strokeLinecap="round" />
        </svg>
      )}
      aside={<span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{repoCount}</span>}
    >
      {mounts.map((mount, mi) => {
        const mountRepos = repos.filter((repo) => repo.mount === mount)
        if (mountRepos.length === 0) {
          return (
            <div
              key={mount}
              data-workspace-branch-mount={mount}
              style={{
                display: 'flex', alignItems: 'flex-start', gap: 10, padding: '8px 14px',
                borderTop: mi > 0 ? '1px solid ' + colors.borderLight : undefined, minWidth: 0,
              }}
            >
              <span style={{
                flex: 1, minWidth: 0, fontFamily: MONO, fontSize: fontSizes.sm, lineHeight: 1.5,
                color: colors.textDim, overflowWrap: 'anywhere',
              }}>
                {mount}
              </span>
              <span style={{ flexShrink: 0, fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.7 }}>
                {t('workspaceView.branches.none')}
              </span>
            </div>
          )
        }
        return mountRepos.map((repo, ri) => (
          <div
            key={repo.path}
            data-workspace-repo={repo.path}
            data-workspace-branch={repo.branch}
            style={{
              display: 'flex', alignItems: 'flex-start', gap: 10, padding: '8px 14px',
              borderTop: mi > 0 || ri > 0 ? '1px solid ' + colors.borderLight : undefined, minWidth: 0,
            }}
          >
            <span style={{ flexShrink: 0, display: 'inline-flex', alignItems: 'center', gap: 5 }}>
              <span style={{
                padding: '1px 7px', borderRadius: 4, border: '1px solid ' + colors.accentBorder,
                background: colors.accentBg, color: colors.accent, fontFamily: MONO,
                fontSize: fontSizes.xs, lineHeight: '16px', whiteSpace: 'nowrap',
              }}>
                {repo.branch || '—'}
              </span>
            </span>
            <span
              title={repo.path}
              style={{
                flex: 1, minWidth: 0, fontFamily: MONO, fontSize: fontSizes.xs, lineHeight: 1.65,
                color: colors.textDimmed, overflowWrap: 'anywhere', wordBreak: 'break-word', textAlign: 'right',
              }}
            >
              {repo.path}
            </span>
          </div>
        ))
      })}
      {mounts.length === 0 && (
        <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.branches.empty')}
        </div>
      )}
    </WorkspaceSection>
  )
}
