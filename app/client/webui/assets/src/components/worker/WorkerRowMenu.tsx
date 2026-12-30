import ContextMenu, { type ContextMenuItem } from '../ui/ContextMenu'
import { useI18n } from '../../i18n'

interface WorkerRowMenuProps {
  x: number
  y: number
  // How the point anchors the panel. 'point' is the right-click case: the
  // panel's top-left corner lands on the cursor. 'center' is the dots case: the
  // panel hangs centred under them, like the sidebar's other dropdowns.
  anchor?: 'point' | 'center'
  // Asleep = parked by the host's suspend/resume lifecycle (see
  // isWorkerAsleep): the entry reads 唤醒 and resumes it instead of sleeping.
  asleep: boolean
  // Shown when the worker under the cursor is a mentionable talk partner and
  // the selection mode leaves room for another addressee; onMention prefixes
  // the input with an @mention for that worker.
  mentionable?: boolean
  onMention?: () => void
  // Open the worker's detail panel (right-click → view details), optionally
  // landing on a tab.
  onDetail?: () => void
  // Open this worker in the right pane of a split. Passed only in the single
  // view: once the split is open there is nothing to open into.
  onOpenSplit?: () => void
  // Open this worker in a specific pane of an open split.
  onOpenLeft?: () => void
  onOpenRight?: () => void
  // Deep-links the detail panel's Readme tab (same entry the talk badge menu has).
  onReadme?: () => void
  // Deep-links the detail panel's Context tab (usage + model/provider). Passed
  // only for reason-family workers, whose detail panel has that tab.
  onContext?: () => void
  // Rename (备注名): turns the row's name into an inline input.
  onRename?: () => void
  // Resident list only: whether this worker is filed as temporary, and the
  // action that moves it to the other fold (the menu's counterpart to
  // dragging the row across the boundary).
  temporary?: boolean
  onToggleTemporary?: () => void
  // The picker still offers a real pin (it has a pinned group). The sidebar
  // has no pinned section any more: there the same slot is a plain "move to
  // top", a shortcut for dragging.
  pinned?: boolean
  onTogglePin?: () => void
  onMoveTop?: () => void
  // Omitted when the host cannot suspend this worker (protected, builtin,
  // remote, or not started) — the entry then does not appear.
  onToggleSleep?: () => void
  // Optional heading for the centered mobile dialog (usually the worker's name).
  title?: string
  onClose: () => void
}

// Worker row context menu (right-click or trailing dots): 提及 / 查看详情 /
// 在分屏打开 / 自述 / 上下文用量 / 备注名 / 置顶 / 休眠. Rendered through the
// shared ContextMenu, the same component as the header view switcher and split
// button menus.
export default function WorkerRowMenu({ x, y, anchor = 'point', pinned, asleep, mentionable, onMention, onDetail, onOpenSplit, onOpenLeft, onOpenRight, onReadme, onContext, onRename, temporary, onToggleTemporary, onTogglePin, onMoveTop, onToggleSleep, title, onClose }: WorkerRowMenuProps) {
  const { t } = useI18n()
  const items: ContextMenuItem[] = []
  if (mentionable) items.push({ key: 'mention', label: t('badge.menu.mention'), onSelect: () => onMention?.() })
  if (onDetail) items.push({ key: 'detail', label: t('badge.menu.detail'), onSelect: onDetail })
  if (onOpenSplit) items.push({ key: 'openSplit', label: t('badge.menu.openSplit'), onSelect: onOpenSplit })
  if (onOpenLeft) items.push({ key: 'openLeft', label: t('badge.menu.openLeft'), onSelect: onOpenLeft })
  if (onOpenRight) items.push({ key: 'openRight', label: t('badge.menu.openRight'), onSelect: onOpenRight })
  if (onReadme) items.push({ key: 'readme', label: t('badge.menu.readme'), onSelect: onReadme })
  if (onContext) items.push({ key: 'context', label: t('badge.menu.context'), onSelect: onContext })
  if (onRename) items.push({ key: 'rename', label: t('sidebar.rename'), onSelect: onRename })
  if (onToggleTemporary) items.push({ key: 'temporary', label: temporary ? t('sidebar.moveToResident') : t('sidebar.moveToTemporary'), onSelect: onToggleTemporary })
  if (onTogglePin) items.push({ key: 'pin', label: pinned ? t('pinned.unpin') : t('pinned.pin'), onSelect: onTogglePin })
  if (onMoveTop) items.push({ key: 'moveTop', label: t('sidebar.moveTop'), onSelect: onMoveTop })
  if (onToggleSleep) items.push({ key: 'sleep', label: asleep ? t('pinned.wake') : t('pinned.sleep'), onSelect: onToggleSleep, dim: true })

  return (
    <ContextMenu
      x={x}
      y={y}
      items={items}
      anchor={anchor === 'center' ? 'trigger' : 'point'}
      align={anchor === 'center' ? 'center' : 'left'}
      mobileTitle={title}
      mobileWidth={440}
      mobileMaxHeight="82vh"
      zIndex={300}
      itemPadding="5px 12px"
      menuDataAttr="data-worker-menu"
      itemDataAttr="data-worker-menu-idx"
      onClose={onClose}
    />
  )
}
