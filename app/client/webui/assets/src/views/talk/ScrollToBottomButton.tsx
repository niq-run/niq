// Floating jump-to-bottom: shown while the conversation isn't pinned to the
// bottom. Clicking re-pins so live updates follow again. Two state cues ride
// on the button while it is visible:
//   active — a worker in this conversation is working ("工作中" in the
//            sidebar), shown as an accent glow breathing inside the circle;
//   unread — a new timeline entry arrived while the reader was scrolled up,
//            shown only as a small static accent dot on the circle's border.
//            Reaching the bottom clears it.
import type { CSSProperties } from 'react'
import type { Palette } from '../../theme'

export default function ScrollToBottomButton({ onClick, title, colors, bottom = 12, active = false, unread = false }: {
  onClick: () => void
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
  return (
    <button
      // Restart the breathing pseudo-animation when the palette changes: a
      // theme switch recolours the button while the animation is running.
      key={`${colors.bg}|${colors.accent}`}
      onClick={onClick}
      title={title}
      aria-label={title}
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
  )
}
