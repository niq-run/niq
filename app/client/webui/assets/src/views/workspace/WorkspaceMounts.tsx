// Workspace mounts section: the live mounted directories, read-only for now.
// Editing mounts stays in the generic worker tools until this view grows its
// own boundary controls.
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import WorkspaceSection from './WorkspaceSection'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

export default function WorkspaceMounts({ mounts, primary, loading }: {
  mounts: string[]
  primary: string
  loading: boolean
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  return (
    <WorkspaceSection
      id="mounts"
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
      ) : mounts.map((mount, i) => (
        <div
          key={mount}
          data-workspace-mount={mount}
          style={{
            display: 'flex', alignItems: 'flex-start', gap: 8, padding: '8px 14px',
            borderTop: i > 0 ? '1px solid ' + colors.borderLight : undefined,
            minWidth: 0,
          }}
        >
          <span style={{
            flex: 1, minWidth: 0, fontFamily: MONO, fontSize: fontSizes.sm, lineHeight: 1.5,
            color: colors.text, overflowWrap: 'anywhere', wordBreak: 'break-word',
          }}>
            {mount}
          </span>
          {mount === primary && (
            <span style={{
              flexShrink: 0, padding: '1px 6px', borderRadius: 4,
              border: '1px solid ' + colors.accentBorder, background: colors.accentBg,
              color: colors.accent, fontSize: fontSizes.xs, lineHeight: '16px', whiteSpace: 'nowrap',
            }}>
              {t('workspaceView.mounts.primary')}
            </span>
          )}
        </div>
      ))}
    </WorkspaceSection>
  )
}
