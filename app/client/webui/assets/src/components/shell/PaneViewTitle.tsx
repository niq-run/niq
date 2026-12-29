// View header title + switcher menu.
//
// Clicking a pane view's title opens a small menu with the other two pane
// views. The workspace entry expands to the project's workspace workers so a
// workspace detail can be opened directly. Children may contain their own
// controls (the talk title's worker menu); those stop propagation and close
// this menu through PaneViewMenuContext before acting.
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { fontSizes, POPUP_RADIUS, useTheme } from '../../theme'
import { useI18n } from '../../i18n'

export type PaneViewKind = 'talk' | 'files' | 'detail'
export interface PaneViewSwitch {
  workspaces: ReadonlyArray<{ id: string; label?: string }>
  onSelect: (kind: PaneViewKind, workspaceId?: string) => void
}

const PaneViewMenuContext = createContext<{ close: () => void } | null>(null)
export function useClosePaneViewMenu(): () => void {
  const ctx = useContext(PaneViewMenuContext)
  return ctx?.close ?? (() => {})
}

export default function PaneViewTitle({
  current, viewSwitch, accent, children,
}: {
  current: PaneViewKind
  viewSwitch?: PaneViewSwitch
  accent?: boolean
  children: ReactNode
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const [pickingWorkspace, setPickingWorkspace] = useState(false)
  const ref = useRef<HTMLSpanElement>(null)
  const close = useCallback(() => {
    setOpen(false)
    setPickingWorkspace(false)
  }, [])

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (!ref.current?.contains(e.target as Node)) close()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') close() }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open, close])

  if (!viewSwitch) return <>{children}</>

  const labelOf = (kind: PaneViewKind) => (
    kind === 'talk' ? t('emptyPane.talk') : kind === 'files' ? t('emptyPane.files') : t('emptyPane.detail')
  )
  const options = (['talk', 'files', 'detail'] as const).filter(kind => kind !== current)
  const select = (kind: PaneViewKind, workspaceId?: string) => {
    close()
    viewSwitch.onSelect(kind, workspaceId)
  }
  const itemStyle = {
    display: 'flex', alignItems: 'center', gap: 8, padding: '6px 12px',
    fontSize: fontSizes.sm, fontWeight: 400, lineHeight: 1.4,
    color: colors.text, cursor: 'pointer', whiteSpace: 'nowrap' as const,
  }

  return (
    <span
      ref={ref}
      style={{ position: 'relative', display: 'inline-flex', alignItems: 'center', minWidth: 0, maxWidth: '100%' }}
    >
      <span
        role="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={t('paneView.switch')}
        title={t('paneView.switch')}
        data-view-switch-trigger={current}
        className="btn-hover"
        onClick={(e) => {
          e.stopPropagation()
          setPickingWorkspace(false)
          setOpen(v => !v)
        }}
        style={{
          cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center',
          gap: 6, minWidth: 0, maxWidth: '100%', padding: '2px 6px', marginLeft: -6, borderRadius: 4,
          color: accent ? colors.accent : undefined,
        }}
      >
        <PaneViewMenuContext.Provider value={{ close }}>
          {children}
        </PaneViewMenuContext.Provider>
      </span>
      {open && (
        <div
          role="menu"
          data-view-switch-menu={current}
          onClick={(e) => e.stopPropagation()}
          style={{
            position: 'absolute', top: '100%', left: 0, marginTop: 6, zIndex: 60,
            minWidth: 180, maxWidth: 300, maxHeight: 320, overflowY: 'auto',
            background: colors.overlayBg, border: '1px solid ' + colors.border,
            borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)', padding: '6px 0',
            fontWeight: 400, fontSize: fontSizes.sm,
          }}
        >
          {options.map((kind) => {
            if (kind !== 'detail') {
              return (
                <div
                  key={kind}
                  role="menuitem"
                  className="btn-hover"
                  data-view-switch-option={kind}
                  onClick={() => select(kind)}
                  style={itemStyle}
                >
                  <span>{labelOf(kind)}</span>
                </div>
              )
            }
            return (
              <div key="detail">
                <div
                  role="menuitem"
                  aria-expanded={pickingWorkspace}
                  className="btn-hover"
                  data-view-switch-option="detail"
                  onClick={() => setPickingWorkspace(v => !v)}
                  style={itemStyle}
                >
                  <span>{labelOf('detail')}</span>
                  <span
                    aria-hidden="true"
                    style={{
                      marginLeft: 'auto', display: 'inline-flex', color: colors.textDimmed,
                      transform: pickingWorkspace ? 'rotate(90deg)' : undefined,
                      transition: 'transform 0.12s ease',
                    }}
                  >
                    <svg width="10" height="10" viewBox="0 0 10 10" fill="none">
                      <path d="M3.25 1.75 6.75 5l-3.5 3.25" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
                    </svg>
                  </span>
                </div>
                {pickingWorkspace && (
                  <div style={{ borderTop: '1px solid ' + colors.borderLight, marginTop: 4, paddingTop: 4, paddingBottom: 2 }}>
                    <div style={{ padding: '3px 12px 4px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
                      {t('emptyPane.detailPick')}
                    </div>
                    {viewSwitch.workspaces.length === 0 ? (
                      <div style={{ padding: '4px 12px', fontSize: fontSizes.xs, color: colors.textDimmed }}>
                        {t('emptyPane.noWorkers')}
                      </div>
                    ) : viewSwitch.workspaces.map((w) => (
                      <div
                        key={w.id}
                        role="menuitem"
                        className="btn-hover"
                        data-workspace-option={w.id}
                        onClick={() => select('detail', w.id)}
                        style={{
                          display: 'flex', alignItems: 'baseline', gap: 8, padding: '5px 12px 5px 22px',
                          cursor: 'pointer', minWidth: 0, fontSize: fontSizes.sm, color: colors.text,
                        }}
                      >
                        <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                          {w.label || w.id}
                        </span>
                        <span style={{ marginLeft: 'auto', flexShrink: 0, fontSize: fontSizes.xs, color: colors.textDimmed }}>
                          {w.id}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
    </span>
  )
}
