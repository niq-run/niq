// Dedicated workspace view — the pane surface for a workspace worker.
//
// This is a purpose-built home for workspace-specific capabilities (mounts,
// git state, and later files/terminal/diff views), independent of the generic
// WorkerDetail. The current simplified version lists mounts, per-directory git
// branches, and diff addition/deletion totals.
import type { ReactNode } from 'react'
import ViewHeader from '../../components/shell/ViewHeader'
import PaneViewTitle, { type PaneViewSwitch } from '../../components/shell/PaneViewTitle'
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import type { WorkerInfo } from '../../types'
import { useWorkspaceViewData } from './useWorkspaceViewData'
import WorkspaceMounts from './WorkspaceMounts'
import WorkspaceBranches from './WorkspaceBranches'
import WorkspaceDiffStats from './WorkspaceDiffStats'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

interface WorkspaceViewProps {
  worker: WorkerInfo
  paneIndex: 0 | 1
  focused?: boolean
  nav?: ReactNode
  viewSwitch?: PaneViewSwitch
  onClose: () => void
}

export default function WorkspaceView({ worker, paneIndex, focused = false, nav, viewSwitch, onClose }: WorkspaceViewProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const data = useWorkspaceViewData(worker)
  const online = worker.online !== false
  const title = worker.label || worker.id || t('workspaceView.title')

  return (
    <div
      data-workspace-view=""
      data-pane-index={paneIndex}
      style={{
        position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column',
        overflow: 'hidden', background: colors.bg, color: colors.text,
      }}
    >
      <ViewHeader
        title={(
          <PaneViewTitle current="detail" viewSwitch={viewSwitch} accent={focused}>
            {title}
          </PaneViewTitle>
        )}
        after={nav}
        hideSidebarReveal={paneIndex === 1}
        right={(
          <>
            <span
              role="button"
              aria-label={t('workspaceView.refresh')}
              title={t('workspaceView.refresh')}
              className="btn-hover"
              onClick={data.refresh}
              style={{
                cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center',
                gap: 5, height: 24, padding: '0 8px', borderRadius: 4,
                color: colors.textMuted, fontSize: fontSizes.xs, whiteSpace: 'nowrap',
              }}
            >
              <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
                <path d="M10 5.25A4.25 4.25 0 1 0 9.1 8.8M10 2.5v2.75H7.25" stroke="currentColor" strokeWidth="1.25" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
              <span>{t('workspaceView.refresh')}</span>
            </span>
            <span
              role="button"
              aria-label={t('workspaceView.close')}
              title={t('workspaceView.close')}
              className="btn-hover"
              onClick={onClose}
              style={{
                cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center',
                justifyContent: 'center', height: 24, padding: '0 9px', borderRadius: 4, color: colors.textMuted,
              }}
            >
              <svg width="10" height="10" viewBox="0 0 10 10" fill="none" aria-hidden="true">
                <path d="M1.5 1.5l7 7M8.5 1.5l-7 7" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
              </svg>
            </span>
          </>
        )}
      />

      <div style={{ flex: 1, minHeight: 0, overflowY: 'auto', background: colors.bg }}>
        <div style={{
          width: '100%', maxWidth: 1080, margin: '0 auto', padding: '16px 22px 28px',
          display: 'flex', flexDirection: 'column', gap: 14, boxSizing: 'border-box',
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, flexWrap: 'wrap' }}>
            <span style={{ fontFamily: MONO, fontSize: fontSizes.sm, color: colors.text }}>
              {worker.id}
            </span>
            <span style={{
              display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: fontSizes.xs,
              color: online ? colors.textDimmed : colors.textDimmed,
            }}>
              <span style={{
                width: 6, height: 6, borderRadius: '50%', flexShrink: 0,
                background: online ? colors.toolCompleted : colors.textDimmed,
              }} />
              {online ? t('workspaceView.online') : t('workspaceView.offline')}
            </span>
          </div>

          {data.error && (
            <div style={{
              padding: '10px 12px', borderRadius: 6, border: '1px solid ' + colors.toolFailed,
              color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5,
            }}>
              {t('workspaceView.error', { error: data.error })}
            </div>
          )}

          {data.loading ? (
            <div style={{
              display: 'flex', alignItems: 'center', justifyContent: 'center', gap: 8,
              padding: '56px 16px', color: colors.textDimmed, fontSize: fontSizes.sm,
            }}>
              <span className="niq-spinner" style={{ width: 14, height: 14, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
              <span>{t('workspaceView.loading')}</span>
            </div>
          ) : (
            <>
              {data.gitError && (
                <div style={{
                  padding: '10px 12px', borderRadius: 6, border: '1px solid ' + colors.toolFailed,
                  color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5,
                }}>
                  {t('workspaceView.gitError', { error: data.gitError })}
                </div>
              )}
              <WorkspaceMounts mounts={data.mounts} primary={data.primary} loading={false} />
              <WorkspaceBranches mounts={data.mounts} repos={data.repos} />
              <WorkspaceDiffStats repos={data.repos} />
            </>
          )}
        </div>
      </div>
    </div>
  )
}
