// Floating jump-to-bottom: shown while the conversation isn't pinned to the
// bottom. Clicking re-pins so live updates follow again. Two state cues ride
// on the button while it is visible:
//   active — a worker in this conversation is working ("工作中" in the
//            sidebar), shown as an accent glow breathing inside the circle;
//   unread — a new timeline entry arrived while the reader was scrolled up,
//            shown only as a small static accent dot on the circle's border.
//            Reaching the bottom clears it.
import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { fontSizes, type Palette } from '../../theme'
import { pushEscape } from '../../components/ui/escapeStack'
import { isModifierKeyDown } from '../../shortcuts'

export default function ScrollToBottomButton({ onClick, onSplitOpen, splitOpenLabel, title, colors, bottom = 12, active = false, unread = false }: {
  onClick: () => void
  // Optional split action: right-click swaps the circle for a centered capsule
  // carrying only the split action (no arrow), Cmd/Ctrl+click runs it directly,
  // so the reader can keep their place and watch new messages in a second pane.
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
  const hasSplit = !!onSplitOpen
  const cls = 'btn-round scroll-bottom-btn'
    + (active ? ' is-active' : '')
    + (unread ? ' is-unread' : '')
  const [expanded, setExpanded] = useState(false)
  const rootRef = useRef<HTMLDivElement>(null)
  const closeSplit = () => setExpanded(false)
  const openSplit = () => {
    setExpanded(false)
    onSplitOpen?.()
  }

  useEffect(() => {
    if (!expanded) return
    const onPointerDown = (e: PointerEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setExpanded(false)
    }
    document.addEventListener('pointerdown', onPointerDown, true)
    const releaseEscape = pushEscape(() => setExpanded(false))
    return () => {
      document.removeEventListener('pointerdown', onPointerDown, true)
      releaseEscape()
    }
  }, [expanded])

  return (
    <div
      ref={rootRef}
      // Restart the breathing pseudo-animation when the palette changes: a
      // theme switch recolours the button while the animation is running.
      key={`${colors.bg}|${colors.accent}`}
      onContextMenu={(e) => {
        if (!hasSplit) return
        e.preventDefault()
        e.stopPropagation()
        setExpanded(true)
      }}
      className={cls}
      data-scroll-bottom=""
      data-active={active ? '' : undefined}
      data-unread={unread ? '' : undefined}
      data-expanded={expanded ? '' : undefined}
      style={{
        // Stay centered: the circle becomes a symmetric capsule that grows
        // from the middle instead of shifting to the right.
        position: 'absolute', bottom, left: '50%', transform: 'translateX(-50%)',
        width: 'max-content', height: 36, boxSizing: 'border-box',
        // Closed circle or expanded capsule, both ends stay fully rounded. Do
        // not clip the root: the unread dot sits on the ring's outer edge and
        // must stay visible; the split button clips its own hover fill instead.
        borderRadius: 18,
        border: '1px solid ' + (active ? colors.accent : colors.border),
        background: colors.bg,
        boxShadow: '0 2px 8px rgba(0,0,0,0.25)', zIndex: 5,
        display: 'inline-flex', alignItems: 'stretch',
        userSelect: 'none', WebkitUserSelect: 'none',
        ['--niq-scroll-bg' as string]: colors.bg,
      } as CSSProperties}
    >
      <button
        type="button"
        onClick={(e) => {
          if (hasSplit && isModifierKeyDown(e)) {
            e.preventDefault()
            e.stopPropagation()
            openSplit()
            return
          }
          closeSplit()
          onClick()
        }}
        title={title}
        aria-label={title}
        aria-haspopup={hasSplit ? 'menu' : undefined}
        aria-expanded={hasSplit ? expanded : undefined}
        aria-hidden={expanded || undefined}
        tabIndex={expanded ? -1 : 0}
        className="scroll-bottom-primary"
        style={{
          position: 'relative', height: '100%',
          // Collapse to zero width in place instead of unmounting: the arrow
          // slides out while the label slides in, so the morph stays continuous.
          width: expanded ? 0 : 34, flex: expanded ? '0 0 0px' : '0 0 34px',
          padding: 0, border: 'none', background: 'transparent', overflow: 'hidden',
          opacity: expanded ? 0 : 1,
          pointerEvents: expanded ? 'none' : 'auto',
          color: active ? colors.accent : colors.textDim,
          cursor: 'pointer', display: 'flex', alignItems: 'center', justifyContent: 'center',
          transition: 'width 180ms ease, flex-basis 180ms ease, opacity 120ms ease',
        }}
      >
        {/* Drawn arrow — glyph baselines sit off-center in the mono font. */}
        <svg className="scroll-bottom-arrow" width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
          <path d="M7 2v9M3.2 7.6 7 11.4 10.8 7.6" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </button>
      {hasSplit && (
        <button
          type="button"
          onClick={(e) => {
            e.preventDefault()
            e.stopPropagation()
            openSplit()
          }}
          title={splitOpenLabel}
          aria-label={splitOpenLabel}
          tabIndex={expanded ? 0 : -1}
          aria-hidden={!expanded}
          className="btn-hover scroll-bottom-split"
          onMouseDown={(e) => e.preventDefault()}
          style={{
            width: 'max-content', minWidth: 0, height: '100%', display: 'flex', alignItems: 'center', whiteSpace: 'nowrap',
            userSelect: 'none', WebkitUserSelect: 'none',
            // width auto + max-width animates the action strip open from the
            // circle's right edge and lets the pill hug the translated label.
            maxWidth: expanded ? 180 : 0, padding: expanded ? '0 12px' : 0,
            opacity: expanded ? 1 : 0, overflow: 'hidden',
            border: 'none', background: 'var(--btn-bg, transparent)',
            color: colors.text, fontFamily: 'inherit', fontSize: fontSizes.sm,
            cursor: 'pointer', pointerEvents: expanded ? 'auto' : 'none',
            transition: 'max-width 180ms ease, padding 180ms ease, opacity 120ms ease',
          }}
        >
          {splitOpenLabel}
        </button>
      )}
      {unread && !expanded && <span className="scroll-bottom-unread" aria-hidden="true" />}
    </div>
  )
}
