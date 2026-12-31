import ContextMenu, { type ContextMenuItem } from '../ui/ContextMenu'
import { useI18n } from '../../i18n'

interface WorkerBadgeMenuProps {
  x: number
  y: number
  workerId: string
  onDetail: () => void
  onFocus: () => void
  // Optional: land on the worker's Readme tab (a first-level shortcut to the
  // detail panel's tab).
  onReadme?: () => void
  // Optional: land on the worker's Context tab (usage + model/provider). Passed
  // only for reason-family workers, whose detail panel has that tab.
  onContext?: () => void
  // Optional: add the worker to the watched/filtered set. Omitted by callers
  // that have no such action.
  onAddFilter?: () => void
  // Optional: mention the worker into the composer. Offered only when the
  // worker is a mentionable talk partner.
  onMention?: () => void
  onClose: () => void
}

// Context menu on a talk worker label (sender badge, or the `@ recipient` of a
// message): 提及 / 查看详情 / 自述 / 加入筛选 / 只看该 worker. Shares the
// generic ContextMenu panel with the sidebar and header menus.
export default function WorkerBadgeMenu({ x, y, workerId, onDetail, onFocus, onReadme, onContext, onAddFilter, onMention, onClose }: WorkerBadgeMenuProps) {
  const { t } = useI18n()
  const items: ContextMenuItem[] = []
  if (onMention) items.push({ key: 'mention', label: t('badge.menu.mention'), onSelect: onMention })
  items.push({ key: 'detail', label: t('badge.menu.detail'), onSelect: onDetail })
  if (onReadme) items.push({ key: 'readme', label: t('badge.menu.readme'), onSelect: onReadme })
  if (onContext) items.push({ key: 'context', label: t('badge.menu.context'), onSelect: onContext })
  if (onAddFilter) items.push({ key: 'addFilter', label: t('badge.menu.addFilter'), onSelect: onAddFilter })
  items.push({ key: 'focus', label: t('badge.menu.focus', { worker: workerId }), onSelect: onFocus })

  return (
    <ContextMenu
      x={x}
      y={y}
      items={items}
      anchor="point"
      align="left"
      mobileTitle={workerId}
      mobileWidth={440}
      mobileMaxHeight="82vh"
      zIndex={400}
      itemPadding="5px 12px"
      onClose={onClose}
    />
  )
}
