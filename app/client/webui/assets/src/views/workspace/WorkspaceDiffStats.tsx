// Workspace diff summary: for now the minimal line-count view — additions and
// deletions per git repository plus the workspace total. Full diff content,
// file detail and staging controls can build on WorkspaceRepoGit later.
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import type { WorkspaceRepoGit } from './workspaceGit'
import WorkspaceSection from './WorkspaceSection'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

export default function WorkspaceDiffStats({ repos }: { repos: WorkspaceRepoGit[] }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const totalAdd = repos.reduce((sum, repo) => sum + repo.additions, 0)
  const totalDel = repos.reduce((sum, repo) => sum + repo.deletions, 0)
  const hasChanges = totalAdd + totalDel > 0

  return (
    <WorkspaceSection
      id="diff"
      title={t('workspaceView.diff.title')}
      icon={(
        <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.3" aria-hidden="true">
          <path d="M3 4.5h10M3 11.5h10M8 2v5M5.5 4.5h5M10.5 9L8 11.5 5.5 9" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )}
      aside={(
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, fontFamily: MONO, fontSize: fontSizes.xs }}>
          <span style={{ color: colors.toolCompleted }}>+{totalAdd}</span>
          <span style={{ color: colors.toolFailed }}>-{totalDel}</span>
        </span>
      )}
    >
      {repos.length === 0 ? (
        <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.diff.empty')}
        </div>
      ) : (
        <>
          {!hasChanges && (
            <div style={{ padding: '8px 14px', color: colors.textDimmed, fontSize: fontSizes.xs }}>
              {t('workspaceView.diff.clean')}
            </div>
          )}
          {repos.map((repo, i) => (
            <div
              key={repo.path}
              data-workspace-diff={repo.path}
              style={{
                display: 'flex', alignItems: 'flex-start', gap: 10, padding: '8px 14px',
                borderTop: i > 0 ? '1px solid ' + colors.borderLight : undefined,
                minWidth: 0,
              }}
            >
              <span
                title={repo.path}
                style={{
                  flex: 1, minWidth: 0, fontFamily: MONO, fontSize: fontSizes.xs, lineHeight: 1.65,
                  color: colors.textDimmed, overflowWrap: 'anywhere', wordBreak: 'break-word',
                }}
              >
                {repo.path}
              </span>
              <span style={{
                flexShrink: 0, display: 'inline-flex', alignItems: 'center', gap: 7,
                fontFamily: MONO, fontSize: fontSizes.xs, lineHeight: '16px',
              }}>
                <span style={{ color: colors.toolCompleted }}>+{repo.additions}</span>
                <span style={{ color: colors.toolFailed }}>-{repo.deletions}</span>
              </span>
            </div>
          ))}
        </>
      )}
    </WorkspaceSection>
  )
}
