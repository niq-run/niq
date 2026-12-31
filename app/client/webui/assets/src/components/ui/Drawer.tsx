import { useEffect, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import { pushEscape } from './escapeStack'

export interface DrawerProps {
  title: string
  // Accessible name of the close button (the glyph itself is decorative).
  closeLabel: string
  onClose: () => void
  // Panel width in pixels, clamped to the viewport.
  width?: number
  // Padding and gap of the scrolling body.
  bodyStyle?: CSSProperties
  // Action row pinned under the scrolling body.
  footer?: ReactNode
  children: ReactNode
}

// Right-side drawer shell shared by the theme panels: sliding panel over a
// dimmed backdrop, header with title + close, scrolling body and optional
// pinned footer. Escape and backdrop click both close it.
export default function Drawer({
  title,
  closeLabel,
  onClose,
  width = 380,
  bodyStyle,
  footer,
  children,
}: DrawerProps) {
  const { colors } = useTheme()
  useEffect(() => pushEscape(onClose), [onClose])

  return createPortal(
    <div
      className="niq-drawer-backdrop"
      onClick={onClose}
      style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.38)', zIndex: 340 }}
    >
      <div
        className="niq-drawer-panel"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        style={{
          position: 'fixed', top: 0, right: 0, bottom: 0, width: `min(${width}px, 100vw)`,
          display: 'flex', flexDirection: 'column',
          background: colors.panelBg, color: colors.text,
          borderLeft: '1px solid ' + colors.border,
          boxShadow: 'var(--niq-drawer-shadow)',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '14px 16px', borderBottom: '1px solid ' + colors.border, flexShrink: 0 }}>
          <strong style={{ fontSize: fontSizes.md, flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{title}</strong>
          <span
            onClick={onClose}
            className="btn-hover"
            role="button"
            aria-label={closeLabel}
            style={{ cursor: 'pointer', padding: '2px 6px', borderRadius: 4, color: colors.textDim, flexShrink: 0 }}
          >
            {'\u2715'}
          </span>
        </div>

        <div style={{ flex: 1, overflowY: 'auto', display: 'flex', flexDirection: 'column', ...bodyStyle }}>
          {children}
        </div>

        {footer && (
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-end', gap: 8, padding: '10px 16px', borderTop: '1px solid ' + colors.border, flexShrink: 0 }}>
            {footer}
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}
