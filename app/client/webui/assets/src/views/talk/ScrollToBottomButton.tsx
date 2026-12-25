// Floating jump-to-bottom: shown while the conversation isn't pinned to the
// bottom. Clicking re-pins so live updates follow again. Two state cues ride
// on the button while it is visible:
//   active — a worker in this conversation is working ("工作中" in the
//            sidebar), shown as an accent glow breathing inside the circle;
//   unread — a new timeline entry arrived while the reader was scrolled up,
//            shown only as a small static accent dot on the circle's border.
//            Reaching the bottom clears it.
import { useState, type CSSProperties } from 'react'
import type { Palette } from '../../theme'
import PopupMenu from '../../components/ui/PopupMenu'

export default function ScrollToBottomButton({ onClick, onSplitOpen, splitOpenLabel, title, colors, bottom = 12, active = false, unread = false }: {
  onClick: () => void
  // Optional split action: right-click opens a one-item menu, Cmd/Ctrl+click
  // runs it directly, so the reader can keep their place and watch new messages
  // in a second pane.
  onSplitOpen?: () => void
  splitOpenLabel?: string
  title: string
  colors: Palette
  // Distance from the bottom edge: the talk composer and the events list sit
  // at slightly different heights.
  bottom?: number
  active?: boolean
  unread?: boolean
}) {
  const cls = 'btn-round scroll-bottom-btn'
    + (active ? ' is-active' : '')
    + (unread ? ' is-unread' : '')
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const closeMenu = () => setMenu(null)
  const openSplit = () => {
    setMenu(null)
    onSplitOpen?.()
  }
  return (
    <>
    <button
      // Restart the breathing pseudo-animation when the palette changes: a
      // theme switch recolours the button while the animation is running.
      key={`${colors.bg}|${colors.accent}`}
      onClick={(e) => {
        if (onSplitOpen && (e.metaKey || e.ctrlKey)) {
          e.preventDefault()
          e.stopPropagation()
          openSplit()
          return
        }
        closeMenu()
        onClick()
      }}
      onContextMenu={(e) => {
        if (!onSplitOpen) return
        e.preventDefault()
        e.stopPropagation()
        setMenu({ x: e.clientX, y: e.clientY })
      }}
      title={title}
      aria-label={title}
      aria-haspopup={onSplitOpen ? 'menu' : undefined}
      className={cls}
      data-scroll-bottom=""
      data-active={active ? '' : undefined}
      data-unread={unread ? '' : undefined}
      style={{
        position: 'absolute', bottom, left: '50%', transform: 'translateX(-50%)',
        width: 36, height: 36, borderRadius: '50%', padding: 0,
        border: '1px solid ' + (active ? colors.accent : colors.border),
        background: colors.bg,
        color: active ? colors.accent : colors.textDim,
        cursor: 'pointer', display: 'flex', alignItems: 'center', justifyContent: 'center',
        boxShadow: '0 2px 8px rgba(0,0,0,0.25)', zIndex: 5,
        ['--niq-scroll-bg' as string]: colors.bg,
      } as CSSProperties}
    >
      {unread && <span className="scroll-bottom-unread" aria-hidden="true" />}
      {/* Drawn arrow — glyph baselines sit off-center in the mono font. */}
      <svg className="scroll-bottom-arrow" width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
        <path d="M7 2v9M3.2 7.6 7 11.4 10.8 7.6" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    </button>
    {menu && onSplitOpen && (
      <PopupMenu
        x={menu.x}
        y={menu.y}
        align="left"
        radius={0}
        zIndex={900}
        items={[{ label: splitOpenLabel ?? '', onSelect: openSplit }]}
        onClose={closeMenu}
      />
    )}
    </>
  )
}
