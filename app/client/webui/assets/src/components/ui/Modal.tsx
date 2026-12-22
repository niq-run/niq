import type { CSSProperties, ReactNode } from 'react'
import { createContext, useContext, useEffect } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import { pushEscape } from './escapeStack'

// The one corner radius every dialog and floating surface uses. Keep it here
// rather than at each call site: the panels are all the same object at
// different widths, and a stray 6 next to an 8 is exactly the sort of drift
// this component exists to stop.
export const MODAL_RADIUS = 8

export interface ModalProps {
  onClose: () => void
  // Standard header: a title (any node), optional controls before the close
  // button. Leave `title` undefined to render no header at all (the content
  // supplies its own, e.g. the worker detail panel).
  title?: ReactNode
  headerExtra?: ReactNode
  // Width in pixels (clamped to the viewport) or any CSS width string.
  width?: number | string
  maxHeight?: string
  height?: number | string
  // Backdrop z-index; the card sits one above it. Omit it and the dialog layers
  // itself above whatever dialog it was opened from (see ModalLayer).
  zIndex?: number
  // A hairline under the header, for dialogs whose body is a plain list rather
  // than a form that already starts with its own section label.
  headerBorder?: boolean
  // Extra fixed band between the header and the scrolling body (the picker's
  // search + filter rows). It does not scroll.
  subHeader?: ReactNode
  // Override the subHeader wrapper padding (e.g. a full-bleed search band).
  subHeaderStyle?: CSSProperties
  // Action row pinned under the scrolling body.
  footer?: ReactNode
  // Body padding: on by default (the standard form inset), off when the body
  // paints its own full-bleed rows.
  padded?: boolean
  // Render children straight into the card: they own the whole surface between
  // the (optional) header and footer, including their own scrolling.
  bare?: boolean
  bodyStyle?: CSSProperties
  cardStyle?: CSSProperties
  children: ReactNode
}

// ModalLayer is the z-index of the dialog a Modal is rendered inside, if any.
// A nested dialog (the params viewer opened from a worker's detail panel) has
// to stack above its host; without this it kept the default layer and came out
// behind the host's own backdrop.
const ModalLayer = createContext(0)

// Modal is the single dialog shell: backdrop, card, header with a close button,
// a scrolling body, and an optional pinned footer. Every dialog in the WebUI
// goes through it so radius, border, shadow, and header metric stay identical.
export default function Modal({
  onClose,
  title,
  headerExtra,
  width = 460,
  maxHeight = '80vh',
  height,
  zIndex,
  headerBorder = false,
  subHeader,
  subHeaderStyle,
  footer,
  padded = true,
  bare = false,
  bodyStyle,
  cardStyle,
  children,
}: ModalProps) {
  const { colors } = useTheme()
  const hasHeader = title !== undefined
  const parentLayer = useContext(ModalLayer)
  const layer = zIndex ?? (parentLayer === 0 ? 90 : parentLayer + 10)

  // Escape closes the topmost dialog only; pushEscape stacks handlers, so a
  // permissions dialog open over a create form closes one layer at a time.
  useEffect(() => pushEscape(onClose), [onClose])

  // A portal: the card is position: fixed, but a dialog opened from inside
  // another dialog would otherwise be laid out against that host (its card is
  // transformed, which makes it the containing block) and clipped by its
  // overflow. Rendering at the document root keeps every dialog in the viewport
  // and above its host, whatever the host's own layout is.
  return createPortal(
    <ModalLayer.Provider value={layer}>
      <div
        onClick={onClose}
        style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.42)', zIndex: layer }}
      />
      <div
        role="dialog"
        aria-modal="true"
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'fixed',
          top: '50%',
          left: '50%',
          transform: 'translate(-50%, -50%)',
          width: typeof width === 'number' ? `min(${width}px, calc(100vw - 32px))` : width,
          maxHeight,
          height,
          display: 'flex',
          flexDirection: 'column',
          overflow: 'hidden',
          background: colors.panelBg,
          border: '1px solid ' + colors.border,
          borderRadius: MODAL_RADIUS,
          boxShadow: 'var(--niq-popup-shadow)',
          zIndex: layer + 1,
          ...cardStyle,
        }}
      >
        {hasHeader && (
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 8,
              flexShrink: 0,
              // More air above the title than below it: the header should read
              // as the top of the dialog, and the body a step away from it.
              padding: '18px 16px 12px',
              borderBottom: headerBorder ? '1px solid ' + colors.border : undefined,
            }}
          >
            <span style={{ color: colors.text, fontSize: fontSizes.md, fontWeight: 600 }}>{title}</span>
            {headerExtra}
            <span
              onClick={onClose}
              className="btn-hover"
              style={{
                marginLeft: 'auto',
                flexShrink: 0,
                cursor: 'pointer',
                border: '1px solid ' + colors.border,
                borderRadius: 4,
                padding: '0 8px',
                color: colors.textDim,
                fontSize: fontSizes.sm,
                lineHeight: '20px',
                userSelect: 'none',
              }}
            >
              {'\u2715'}
            </span>
          </div>
        )}

        {subHeader && (
          // The header's own bottom padding is the gap above this row; a little
          // of its own keeps the title from crowding the filters.
          <div style={{ flexShrink: 0, padding: '8px 16px 12px', ...subHeaderStyle }}>{subHeader}</div>
        )}

        {bare ? (
          children
        ) : (
          <div
            data-modal-body=""
            style={{
              flex: 1,
              minHeight: 0,
              overflowY: 'auto',
              padding: padded ? '4px 16px 14px' : 0,
              ...bodyStyle,
            }}
          >
            {children}
          </div>
        )}

        {footer && (
          <div style={{ flexShrink: 0, padding: '10px 16px', borderTop: '1px solid ' + colors.border }}>
            {footer}
          </div>
        )}
      </div>
    </ModalLayer.Provider>,
    document.body,
  )
}
