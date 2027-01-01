// View header title + switcher menu.
//
// Clicking a pane view's title opens the shared PopupMenu with the other two
// pane views, centred under the title. Its workspace entry expands to the
// project's workspace workers so a workspace detail can be opened directly.
import { useCallback, useRef, useState, type ReactNode } from 'react'
import { useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import PopupMenu, { type PopupMenuItem } from '../ui/PopupMenu'

export type PaneViewKind = 'talk' | 'files' | 'detail'
export interface PaneViewSwitch {
  workspaces: ReadonlyArray<{ id: string; label?: string }>
  onSelect: (kind: PaneViewKind, workspaceId?: string) => void
}

export default function PaneViewTitle({
  current, viewSwitch, accent, children, onOpenDetail,
}: {
  current: PaneViewKind
  viewSwitch?: PaneViewSwitch
  accent?: boolean
  children: ReactNode
  // Optional action for the pane's current worker, shown as a menu option
  // under the title so it stays reachable on narrow panes too.
  onOpenDetail?: () => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const [pickingWorkspace, setPickingWorkspace] = useState(false)
  const [anchor, setAnchor] = useState({ x: 0, y: 0 })
  const triggerRef = useRef<HTMLSpanElement>(null)
  const close = useCallback(() => {
    setOpen(false)
    setPickingWorkspace(false)
  }, [])

  if (!viewSwitch) return <>{children}</>

  const labelOf = (kind: PaneViewKind) => (
    kind === 'talk' ? t('emptyPane.talk') : kind === 'files' ? t('emptyPane.files') : t('emptyPane.detail')
  )
  const options = (['talk', 'files', 'detail'] as const).filter(kind => kind !== current)
  const items: PopupMenuItem[] = pickingWorkspace
    ? (viewSwitch.workspaces.length === 0
      ? [{ label: t('emptyPane.noWorkers'), disabled: true }]
      : viewSwitch.workspaces.map((w) => ({
          label: w.label || w.id,
          value: w.label ? w.id : undefined,
          title: w.id,
          onSelect: () => viewSwitch.onSelect('detail', w.id),
        })))
    : [
        ...(onOpenDetail ? [{ key: 'view-detail', label: t('talk.viewWorkerDetail'), onSelect: onOpenDetail }] : []),
        ...options.map((kind) => {
          if (kind === 'detail') {
            return {
              label: labelOf(kind),
              onSelect: () => setPickingWorkspace(true),
              keepOpen: true,
            }
          }
          return { label: labelOf(kind), onSelect: () => viewSwitch.onSelect(kind) }
        }),
      ]

  return (
    <>
      <span
        ref={triggerRef}
        role="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={t('paneView.switch')}
        title={t('paneView.switch')}
        data-view-switch-trigger={current}
        data-context-menu-trigger=""
        className="btn-hover"
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation()
          if (open) {
            close()
            return
          }
          const rect = triggerRef.current?.getBoundingClientRect()
          if (!rect) return
          setAnchor({ x: rect.left + rect.width / 2, y: rect.bottom })
          setPickingWorkspace(false)
          setOpen(true)
        }}
        style={{
          cursor: 'pointer', userSelect: 'none', display: 'flex', alignItems: 'center',
          gap: 6, minWidth: 0, flex: '0 1 auto', padding: '2px 6px',
          marginLeft: -6, borderRadius: 4, color: accent ? colors.sidebarAccent : undefined,
        }}
      >
        <span style={{
          display: 'block', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
        }}>
          {children}
        </span>
      </span>
      {open && (
        <PopupMenu
          x={anchor.x}
          y={anchor.y}
          align="center"
          heading={pickingWorkspace ? t('emptyPane.detailPick') : t('paneView.switch')}
          items={items}
          onClose={close}
        />
      )}
    </>
  )
}
