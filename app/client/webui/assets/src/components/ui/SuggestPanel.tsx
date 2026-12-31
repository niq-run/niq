import type { RefObject } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import type { AnchoredPanelPos } from '../../hooks/useAnchoredPanel'

interface SuggestPanelProps {
  panelRef: RefObject<HTMLDivElement | null>
  pos: AnchoredPanelPos
  options: string[]
  onPick: (option: string) => void
}

// SuggestPanel is the portaled suggestion list shared by TagInput and
// SuggestInput: a fixed-position surface anchored under the field, kept from
// blurring the input while an option is clicked.
export default function SuggestPanel({ panelRef, pos, options, onPick }: SuggestPanelProps) {
  const { colors } = useTheme()
  return createPortal(
    <div
      ref={panelRef}
      onMouseDown={(e) => e.preventDefault()}
      style={{
        position: 'fixed',
        left: pos.left,
        width: pos.width,
        ...(pos.top !== undefined ? { top: pos.top } : { bottom: pos.bottom }),
        maxHeight: pos.maxHeight,
        overflowY: 'auto',
        zIndex: 460,
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS,
        boxShadow: 'var(--niq-popup-shadow)',
        padding: '4px 0',
      }}
    >
      {options.map((option) => (
        <div
          key={option}
          className="btn-hover"
          onClick={() => onPick(option)}
          style={{
            cursor: 'pointer', userSelect: 'none',
            padding: '6px 10px', fontSize: fontSizes.sm, color: colors.text,
            overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
          }}
        >
          {option}
        </div>
      ))}
    </div>,
    document.body,
  )
}
