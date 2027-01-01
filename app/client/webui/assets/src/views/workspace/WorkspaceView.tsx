// Dedicated workspace view — the pane surface for a workspace worker.
//
// This is a purpose-built home for workspace-specific capabilities (mounts,
// git state, and later files/terminal/diff views), independent of the generic
// WorkerDetail. The current simplified version lists mounts, per-directory git
// branches, and diff addition/deletion totals.
import { useEffect, useState, type ReactNode } from 'react'
import ViewHeader from '../../components/shell/ViewHeader'
import PaneViewTitle, { type PaneViewSwitch } from '../../components/shell/PaneViewTitle'
import { fontSizes, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import type { WorkerInfo } from '../../types'
import { useWorkspaceViewData } from './useWorkspaceViewData'
import WorkspaceDirectories from './WorkspaceDirectories'
import WorkspaceSkills from './WorkspaceSkills'
import WorkspaceMcpSection from '../../components/worker/WorkspaceMcpSection'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

interface WorkspaceViewProps {
  worker: WorkerInfo
  paneIndex: 0 | 1
  focused?: boolean
  nav?: ReactNode
  viewSwitch?: PaneViewSwitch
  onClose: () => void
}

type WorkspaceViewTab = 'directories' | 'skills' | 'mcp'

export default function WorkspaceView({ worker, paneIndex, focused = false, nav, viewSwitch, onClose }: WorkspaceViewProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const data = useWorkspaceViewData(worker)
  const online = worker.online !== false
  const title = worker.label || worker.id || t('workspaceView.title')
  const readOnly = !!(worker.builtin || worker.protected)
  const [tab, setTab] = useState<WorkspaceViewTab>('directories')
  const [visited, setVisited] = useState<Set<WorkspaceViewTab>>(() => new Set(['directories']))
  const [refreshSignal, setRefreshSignal] = useState(0)
  const tabs: { key: WorkspaceViewTab; label: string }[] = [
    { key: 'directories', label: t('workspaceView.tab.directories') },
    { key: 'skills', label: t('workspaceView.tab.skills') },
    { key: 'mcp', label: t('workspaceView.tab.mcp') },
  ]
  useEffect(() => {
    setTab('directories')
    setVisited(new Set(['directories']))
  }, [worker.id])
  const openTab = (k: WorkspaceViewTab) => {
    setTab(k)
    setVisited((prev) => (prev.has(k) ? prev : new Set(prev).add(k)))
  }
  const refreshAll = () => {
    data.refresh()
    setRefreshSignal((n) => n + 1)
  }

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
              onClick={refreshAll}
              style={{
                cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center',
                height: 24, padding: '0 8px', borderRadius: 4,
                color: colors.textMuted, fontSize: fontSizes.xs, whiteSpace: 'nowrap',
              }}
            >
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

          <div
            className="tab-scroll"
            style={{
              display: 'flex', gap: 2, whiteSpace: 'nowrap',
              overflowX: 'auto', overflowY: 'hidden',
              margin: '0 -22px', padding: '0 22px 0 12px',
              borderBottom: '1px solid ' + colors.border,
            }}
          >
            {tabs.map(({ key, label }) => (
              <span
                key={key}
                role="tab"
                aria-selected={tab === key}
                onClick={() => openTab(key)}
                className="btn-hover"
                style={{
                  cursor: 'pointer',
                  padding: '7px 10px',
                  flexShrink: 0,
                  userSelect: 'none',
                  fontSize: fontSizes.sm,
                  borderBottom: '2px solid ' + (tab === key ? colors.accent : 'transparent'),
                  marginBottom: -1,
                  color: tab === key ? colors.text : colors.textDim,
                }}
              >
                {label}
              </span>
            ))}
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
              <div style={{ display: tab === 'directories' ? 'flex' : 'none', flexDirection: 'column', gap: 14 }}>
                {data.gitError && (
                  <div style={{
                    padding: '10px 12px', borderRadius: 6, border: '1px solid ' + colors.toolFailed,
                    color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5,
                  }}>
                    {t('workspaceView.gitError', { error: data.gitError })}
                  </div>
                )}
                <WorkspaceDirectories
                  mounts={data.mounts}
                  primary={data.primary}
                  repos={data.repos}
                  loading={data.loading}
                  onAdd={data.addMount}
                  onRemove={data.removeMount}
                />
              </div>
              {visited.has('skills') && (
                <div style={{ display: tab === 'skills' ? 'flex' : 'none', flexDirection: 'column' }}>
                  <WorkspaceSkills
                    key={worker.id + '-skills'}
                    worker={worker}
                    mounts={data.mounts}
                    refreshSignal={refreshSignal}
                  />
                </div>
              )}
              {visited.has('mcp') && (
                <div style={{ display: tab === 'mcp' ? 'flex' : 'none', flexDirection: 'column' }}>
                  <WorkspaceMcpSection
                    key={worker.id + '-mcp'}
                    worker={worker}
                    onRefresh={refreshAll}
                    readOnly={readOnly}
                    flush
                    reloadSignal={refreshSignal}
                  />
                </div>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  )
}
