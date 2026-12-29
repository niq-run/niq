import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS} from '../../theme'
import { useI18n } from '../../i18n'
import { useIsMobile } from '../../hooks/useIsMobile'
import Modal from '../ui/Modal'
import { scrollMenuRow } from '../../keyboard/menuKeys'
import { useMenuNavigation } from '../../keyboard/useMenuNavigation'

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
  // Open this worker's detail view in a split pane instead of a conversation.
  onOpenDetailSplit?: () => void
  onOpenDetailLeft?: () => void
  onOpenDetailRight?: () => void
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

interface MenuEntry {
  key: string
  label: string
  run: () => void
  dim?: boolean
}

// A small context menu anchored at the right-click position, offering 提及
// (mention) for a talk partner, 查看详情 / 查看自述, plus 置顶 (pin) and 休眠
// (sleep — a real suspend over the bus) for a worker row. The view entries read
// exactly like the talk badge menu's, so right-clicking the same worker means
// the same thing in both places. Closes on outside click / Escape; while open,
// ↑/↓ or j/k move the active row and Enter runs it (the sidebar's `m` shortcut
// opens it keyboard-first).
export default function WorkerRowMenu({ x, y, anchor = 'point', pinned, asleep, mentionable, onMention, onDetail, onOpenSplit, onOpenLeft, onOpenRight, onOpenDetailSplit, onOpenDetailLeft, onOpenDetailRight, onReadme, onContext, onRename, temporary, onToggleTemporary, onTogglePin, onMoveTop, onToggleSleep, title, onClose }: WorkerRowMenuProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  const [active, setActive] = useState(0)

  const entries: MenuEntry[] = []
  if (mentionable) entries.push({ key: 'mention', label: t('picker.mention'), run: () => onMention?.() })
  if (onDetail) entries.push({ key: 'detail', label: t('badge.menu.detail'), run: onDetail })
  if (onOpenSplit) entries.push({ key: 'openSplit', label: t('badge.menu.openSplit'), run: onOpenSplit })
  if (onOpenLeft) entries.push({ key: 'openLeft', label: t('badge.menu.openLeft'), run: onOpenLeft })
  if (onOpenRight) entries.push({ key: 'openRight', label: t('badge.menu.openRight'), run: onOpenRight })
  if (onOpenDetailSplit) entries.push({ key: 'openDetailSplit', label: t('badge.menu.openDetailSplit'), run: onOpenDetailSplit })
  if (onOpenDetailLeft) entries.push({ key: 'openDetailLeft', label: t('badge.menu.openDetailLeft'), run: onOpenDetailLeft })
  if (onOpenDetailRight) entries.push({ key: 'openDetailRight', label: t('badge.menu.openDetailRight'), run: onOpenDetailRight })
  if (onReadme) entries.push({ key: 'readme', label: t('badge.menu.readme'), run: onReadme })
  if (onContext) entries.push({ key: 'context', label: t('badge.menu.context'), run: onContext })
  if (onRename) entries.push({ key: 'rename', label: t('sidebar.rename'), run: onRename })
  if (onToggleTemporary) entries.push({ key: 'temporary', label: temporary ? t('sidebar.moveToResident') : t('sidebar.moveToTemporary'), run: onToggleTemporary })
  if (onTogglePin) entries.push({ key: 'pin', label: pinned ? t('pinned.unpin') : t('pinned.pin'), run: onTogglePin })
  if (onMoveTop) entries.push({ key: 'moveTop', label: t('sidebar.moveTop'), run: onMoveTop })
  if (onToggleSleep) entries.push({ key: 'sleep', label: asleep ? t('pinned.wake') : t('pinned.sleep'), run: onToggleSleep, dim: true })
  const handleMenuKey = useMenuNavigation({
    count: entries.length,
    current: active,
    onCurrentChange: (i) => setActive(i),
    letters: true,
    getScroller: () => ref.current,
    getRow: (i) => ref.current?.querySelector<HTMLElement>(`[data-worker-menu-idx="${i}"]`),
  })

  // Measure after mount: the panel's width depends on its longest entry (and on
  // the language), so the anchor math needs the real box.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const margin = 8
    const r = el.getBoundingClientRect()
    const left = anchor === 'center'
      ? Math.max(margin, Math.min(x - r.width / 2, window.innerWidth - r.width - margin))
      : Math.min(x, window.innerWidth - r.width - margin)
    // Below the trigger when it fits, above it otherwise (a row near the
    // sidebar's bottom would otherwise push the panel off screen).
    const top = y + r.height + margin > window.innerHeight
      ? Math.max(margin, y - r.height - 4)
      : y + 4
    setPos({ left, top })
  }, [x, y, anchor])

  useEffect(() => {
    setActive((i) => Math.min(Math.max(i, 0), Math.max(0, entries.length - 1)))
  }, [entries.length])
  useLayoutEffect(() => {
    if (!pos) return
    scrollMenuRow(ref.current, ref.current?.querySelector<HTMLElement>(`[data-worker-menu-idx="${active}"]`), 'nearest')
  }, [active, pos])

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.altKey) return
      if (handleMenuKey(e)) {
        e.preventDefault()
        e.stopPropagation()
        return
      }
      if (e.ctrlKey) return
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        onClose()
        return
      }
      if (e.key === 'Enter') {
        e.preventDefault()
        e.stopPropagation()
        const idx = Math.min(Math.max(active, 0), entries.length - 1)
        const entry = entries[idx]
        if (entry) {
          entry.run()
          onClose()
        }
      }
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [active, entries, onClose, handleMenuKey])

  const item: React.CSSProperties = {
    padding: '5px 12px', cursor: 'pointer', fontSize: fontSizes.sm,
    color: colors.text, whiteSpace: 'nowrap', userSelect: 'none',
  }

  if (isMobile) {
    return (
      <Modal
        onClose={onClose}
        title={title}
        headerBorder={!!title}
        width={440}
        maxHeight="82vh"
        padded={false}
        zIndex={400}
        bodyStyle={{ paddingBottom: 'env(safe-area-inset-bottom)' }}
      >
        <div style={{ display: 'flex', flexDirection: 'column', paddingTop: title ? 0 : 4 }}>
          {entries.map((entry, i) => (
            <div
              key={entry.key}
              className="btn-hover"
              onClick={() => { entry.run(); onClose() }}
              style={{
                ...item,
                padding: '14px 18px',
                fontSize: fontSizes.base,
                color: entry.dim ? colors.textDim : colors.text,
                borderTop: i > 0 || !title ? '1px solid ' + colors.border : undefined,
                ...(i === 0 && !title ? { borderTop: 'none' } : null),
              }}
            >
              {entry.label}
            </div>
          ))}
        </div>
      </Modal>
    )
  }

  return createPortal(
    <div
      ref={ref}
      onClick={(e) => e.stopPropagation()}
      style={{
        position: 'fixed',
        left: pos?.left ?? x,
        top: pos?.top ?? y,
        // Not painted until measured, so it never flashes at the raw point.
        visibility: pos ? 'visible' : 'hidden',
        zIndex: 300, background: colors.overlayBg, border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
        // No vertical padding: the first and last rows sit flush with the panel.
        padding: 0, maxHeight: 'min(70vh, 360px)', overflowY: 'auto', overflowX: 'hidden',
      }}
    >
      {entries.map((entry, i) => (
        <div
          key={entry.key}
          data-worker-menu-idx={i}
          className={i === active ? undefined : 'btn-hover'}
          onMouseEnter={() => setActive(i)}
          onClick={() => { entry.run(); onClose() }}
          style={{
            ...item,
            color: entry.dim ? colors.textDim : colors.text,
            background: i === active ? colors.bgLight : undefined,
          }}
        >
          {entry.label}
        </div>
      ))}
    </div>,
    document.body,
  )
}
