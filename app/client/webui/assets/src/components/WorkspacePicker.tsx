// WorkspacePicker: the project's workspace workers as a checkable list.
// Shared by the create-unit dialog (choosing the workspaces a new reason worker
// starts bound to) and the reason worker detail's Workspaces tab (mounting /
// unmounting live workspaces), so both render the same rows, mounts and primary
// marker.
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import type { WorkerInfo } from '../types'

export interface WorkspaceMounts {
  mounts: string[]
  primary?: string
}

interface WorkspacePickerProps {
  // Workspace workers available in this project.
  workspaces: WorkerInfo[]
  // Checked workspace ids.
  selected: Set<string>
  onToggle: (id: string) => void
  // Live mount lists requested from the workers (the declaration's
  // params.mounts is the fallback).
  liveMounts?: Record<string, WorkspaceMounts>
  // Height of the scrolling list box (resizable by its bottom edge).
  height?: number
  emptyText?: string
}

function declaredMounts(w: WorkerInfo): string[] {
  const raw = w.params?.mounts
  return Array.isArray(raw) ? raw.filter((x): x is string => typeof x === 'string' && x.trim() !== '') : []
}

export default function WorkspacePicker({
  workspaces,
  selected,
  onToggle,
  liveMounts,
  height = 232,
  emptyText,
}: WorkspacePickerProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const hint = { color: colors.textDimmed, fontSize: fontSizes.sm, lineHeight: 1.5 }
  if (workspaces.length === 0) {
    return <div style={hint}>{emptyText || t('unit.create.workspace.empty')}</div>
  }
  return (
    <div
      style={{
        border: '1px solid ' + colors.border,
        borderRadius: 4,
        height,
        minHeight: 140,
        maxHeight: 480,
        overflowY: 'auto',
        resize: 'vertical',
      }}
    >
      {workspaces.map((w) => {
        const on = selected.has(w.id)
        const live = liveMounts?.[w.id]
        const declared = declaredMounts(w)
        const dirs = live && live.mounts.length > 0 ? live.mounts : declared
        const primary =
          live?.primary && dirs.includes(live.primary) ? live.primary : (dirs[0] ?? '')
        return (
          <div
            key={w.id}
            onClick={() => onToggle(w.id)}
            style={{
              display: 'flex', alignItems: 'flex-start', gap: 8,
              padding: '7px 10px', cursor: 'pointer',
              background: on ? colors.bg : undefined,
            }}
          >
            <span
              aria-hidden="true"
              style={{
                flexShrink: 0,
                width: 14,
                height: 14,
                marginTop: 2,
                display: 'inline-flex',
                alignItems: 'center',
                justifyContent: 'center',
                borderRadius: 4,
                border: '1px solid ' + (on ? colors.accent : colors.border),
                background: on ? colors.accent : 'transparent',
              }}
            >
              {on && (
                <span
                  style={{
                    display: 'inline-block',
                    width: 4,
                    height: 8,
                    borderStyle: 'solid',
                    borderColor: '#fff',
                    borderWidth: '0 2px 2px 0',
                    transform: 'rotate(45deg)',
                    marginTop: -1,
                  }}
                />
              )}
            </span>
            {/* Name and id on the first line; the mounted directories
                underneath as secondary information. */}
            <span style={{ minWidth: 0, flex: 1 }}>
              <span style={{ display: 'flex', alignItems: 'baseline', gap: 6, minWidth: 0 }}>
                <span style={{ color: colors.text, fontSize: fontSizes.base, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {w.label || w.id}
                </span>
                {w.label && w.label !== w.id && (
                  <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, flexShrink: 0 }}>
                    {w.id}
                  </span>
                )}
              </span>
              {dirs.length > 0 && (
                <span
                  title={dirs.join('\n')}
                  style={{
                    display: 'block', color: colors.textDimmed, fontSize: fontSizes.sm,
                    lineHeight: 1.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                  }}
                >
                  {dirs.map((d, i) => (
                    <span key={d}>
                      {i > 0 && <span style={{ opacity: 0.6 }}> · </span>}
                      <span style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}>{d}</span>
                      {d === primary && (
                        <span style={{ marginLeft: 6, color: colors.accent, fontSize: fontSizes.xs }}>
                          {t('wd.mounts.primary')}
                        </span>
                      )}
                    </span>
                  ))}
                </span>
              )}
            </span>
          </div>
        )
      })}
    </div>
  )
}
