// WorkspacePicker: the project's workspace workers as a checkable list.
// Shared by the create-unit dialog (choosing the workspaces a new reason worker
// starts bound to) and the reason worker detail's Workspaces tab (mounting /
// unmounting live workspaces), so both render the same rows, mounts and primary
// marker.
//
// The box sizes itself to its content between a floor and a ceiling: one row
// (or the empty line) at the minimum, growing with each workspace up to the
// cap, and past the cap it scrolls. Its bottom edge stays user-resizable, so a
// long list can be pulled taller than the cap when needed.
import { useLayoutEffect, useRef, useState } from 'react'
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
  // Preferred (maximum) height of the list box. The box hugs its content up
  // to this cap and scrolls beyond it; the user can still drag it taller.
  height?: number
  // Minimum height kept even when empty or holding a single row.
  minHeight?: number
  // Hard ceiling for the manual resize, above the preferred height.
  maxHeight?: number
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
  minHeight = 48,
  maxHeight = 480,
  emptyText,
}: WorkspacePickerProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  // The rows' natural height, measured from the rendered list, so the box
  // grows row by row instead of jumping straight to the cap.
  const listRef = useRef<HTMLDivElement>(null)
  const boxRef = useRef<HTMLDivElement>(null)
  const [contentHeight, setContentHeight] = useState(0)
  // Once the user drags the box taller than the fitted height, that manual
  // height wins: the auto-fit must not snap it back on the next re-render.
  const [manualHeight, setManualHeight] = useState<number | null>(null)
  const empty = workspaces.length === 0
  useLayoutEffect(() => {
    if (empty) { setContentHeight(0); return }
    const el = listRef.current
    if (!el) return
    const measure = () => setContentHeight(el.scrollHeight)
    measure()
    if (typeof ResizeObserver === 'undefined') return
    // Row heights reflow with a narrow pane or the text size, so re-measure
    // when the inner list changes size rather than only when it mounts.
    const ro = new ResizeObserver(measure)
    for (const child of Array.from(el.children)) ro.observe(child)
    ro.observe(el)
    return () => ro.disconnect()
  }, [empty, workspaces])
  // Between the floor and the ceiling the box is exactly as tall as its
  // content (plus the borders); past the cap it stops growing and scrolls.
  const cap = Math.max(height, minHeight)
  const fitted = empty ? minHeight : contentHeight + 2
  const fittedHeight = Math.min(cap, Math.max(minHeight, fitted))
  const boxHeight = manualHeight ?? fittedHeight
  // The bottom edge is resizable; on release keep whatever height the drag
  // left, if it differs from the fitted one.
  const onResizeEnd = () => {
    const h = boxRef.current?.offsetHeight
    if (h && Math.abs(h - fittedHeight) > 2) setManualHeight(h)
    else setManualHeight(null)
  }
  const hint = { color: colors.textDimmed, fontSize: fontSizes.sm, lineHeight: 1.5 }
  return (
    <div
      ref={boxRef}
      role="group"
      aria-label={t('unit.create.workspace')}
      data-workspace-picker=""
      onMouseUp={onResizeEnd}
      style={{
        border: '1px solid ' + colors.border,
        borderRadius: 4,
        height: boxHeight,
        minHeight,
        maxHeight: Math.max(cap, maxHeight),
        overflowY: 'auto',
        resize: 'vertical',
        boxSizing: 'border-box',
      }}
    >
      {empty && (
        <div style={{ ...hint, padding: '12px 10px' }}>
          {emptyText || t('unit.create.workspace.empty')}
        </div>
      )}
      <div ref={listRef}>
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
                    borderColor: colors.onAccent,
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
    </div>
  )
}
