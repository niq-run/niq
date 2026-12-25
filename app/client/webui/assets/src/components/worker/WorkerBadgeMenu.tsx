import { useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import Modal from '../ui/Modal'
import { useI18n } from '../../i18n'
import { useIsMobile } from '../../hooks/useIsMobile'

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
// message): 提及 / 查看详情 / 自述 / 加入筛选 / 只看该 worker.
//
// Responsive: on phone (long-press) it renders a full-width bottom sheet with
// large tap targets and a dimmed backdrop; on desktop it is the small menu
// anchored at the cursor. Closes on outside click / backdrop / Escape.
export default function WorkerBadgeMenu({ x, y, workerId, onDetail, onFocus, onReadme, onContext, onAddFilter, onMention, onClose }: WorkerBadgeMenuProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const isMobile = useIsMobile()
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [onClose])

  const item: React.CSSProperties = {
    padding: '14px 20px', cursor: 'pointer', fontSize: isMobile ? fontSizes.base : fontSizes.sm,
    color: colors.text, whiteSpace: 'nowrap', userSelect: 'none', display: 'flex', alignItems: 'center',
  }

  if (isMobile) {
    // Phone: a centered action dialog with large tap targets and a dimmed
    // backdrop (phones have no hover/right-click, so this is the menu).
    const entries: Array<{ key: string; label: string; run: () => void }> = []
    if (onMention) entries.push({ key: 'mention', label: t('badge.menu.mention'), run: onMention })
    entries.push({ key: 'detail', label: t('badge.menu.detail'), run: onDetail })
    if (onReadme) entries.push({ key: 'readme', label: t('badge.menu.readme'), run: onReadme })
    if (onContext) entries.push({ key: 'context', label: t('badge.menu.context'), run: onContext })
    if (onAddFilter) entries.push({ key: 'addFilter', label: t('badge.menu.addFilter'), run: onAddFilter })
    entries.push({ key: 'focus', label: t('badge.menu.focus', { worker: workerId }), run: onFocus })
    return (
      <Modal
        onClose={onClose}
        title={workerId}
        headerBorder
        width={440}
        maxHeight="82vh"
        padded={false}
        zIndex={400}
        bodyStyle={{ paddingBottom: 'env(safe-area-inset-bottom)' }}
      >
        <div style={{ display: 'flex', flexDirection: 'column' }}>
          {entries.map((entry, i) => (
            <div
              key={entry.key}
              className="btn-hover"
              style={{ ...item, borderTop: i > 0 ? '1px solid ' + colors.border : undefined }}
              onClick={() => { entry.run(); onClose() }}
            >
              {entry.label}
            </div>
          ))}
        </div>
      </Modal>
    )
  }

  // Desktop: small menu anchored at the cursor.
  const itemDesktop: React.CSSProperties = { ...item, padding: '5px 12px', fontSize: fontSizes.sm }
  return createPortal(
    <div
      ref={ref}
      onClick={(e) => e.stopPropagation()}
      style={{
        position: 'fixed', left: Math.min(x, (typeof window !== 'undefined' ? window.innerWidth : x) - 160),
        // Five rows now (details / readme / context / filter / focus); keep the
        // panel's bottom inside the viewport when the click lands near the edge.
        top: Math.min(y, (typeof window !== 'undefined' ? window.innerHeight : y) - 150),
        zIndex: 300, background: colors.overlayBg, border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
        padding: 0, overflow: 'hidden',
      }}
    >
      {onMention && (
        <div className="btn-hover" style={itemDesktop} onClick={() => { onMention(); onClose() }}>{t('badge.menu.mention')}</div>
      )}
      <div className="btn-hover" style={itemDesktop} onClick={() => { onDetail(); onClose() }}>{t('badge.menu.detail')}</div>
      {onReadme && (
        <div className="btn-hover" style={itemDesktop} onClick={() => { onReadme(); onClose() }}>{t('badge.menu.readme')}</div>
      )}
      {onContext && (
        <div className="btn-hover" style={itemDesktop} onClick={() => { onContext(); onClose() }}>{t('badge.menu.context')}</div>
      )}
      {onAddFilter && (
        <div className="btn-hover" style={itemDesktop} onClick={() => { onAddFilter(); onClose() }}>{t('badge.menu.addFilter')}</div>
      )}
      <div className="btn-hover" style={itemDesktop} onClick={() => { onFocus(); onClose() }}>{t('badge.menu.focus', { worker: workerId })}</div>
    </div>,
    document.body,
  )
}