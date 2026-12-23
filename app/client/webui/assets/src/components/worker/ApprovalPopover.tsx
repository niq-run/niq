import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { isMacOS } from '../../shortcuts'
import type { ApprovalEntry } from '../../types'

interface ApprovalPopoverProps {
  // Pending requests only (the caller filters decided history out).
  approvals: ApprovalEntry[]
  // Opens the full approvals view focused on one request, where the complete
  // context/schema and note controls live.
  onOpenApproval?: (id: string) => void
  onOpenApprovals: () => void
}

// ApprovalPopover is the header's approval indicator: a pill that opens a
// compact list right under it. Each item links into the full approvals page
// focused on that request, where the whole elicitation can be handled.
export default function ApprovalPopover({ approvals, onOpenApproval, onOpenApprovals }: ApprovalPopoverProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const macChrome = isMacOS()
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<{ left: number; top: number; width: number; maxHeight: number } | null>(null)
  const trigRef = useRef<HTMLSpanElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  // Anchor the panel to the pill after it mounts, clamped into the viewport.
  useLayoutEffect(() => {
    if (!open) return
    const el = trigRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const margin = 8
    const width = Math.min(420, window.innerWidth - margin * 2)
    // Centre the panel on the pill, then clamp it into the viewport.
    const centred = r.left + r.width / 2 - width / 2
    const left = Math.max(margin, Math.min(centred, window.innerWidth - width - margin))
    const top = r.bottom + 6
    setPos({ left, top, width, maxHeight: Math.max(120, window.innerHeight - top - margin) })
  }, [open])

  // Outside click / Escape close, in the capture phase so the portaled panel is
  // seen even when an inner surface stops the bubble.
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      const n = e.target as Node
      if (trigRef.current?.contains(n) || panelRef.current?.contains(n)) return
      setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  if (approvals.length === 0) return null

  const btn = (accent: boolean): CSSProperties => ({
    cursor: 'pointer',
    border: '1px solid ' + colors.border,
    borderRadius: 4,
    padding: '3px 10px',
    fontSize: fontSizes.sm,
    lineHeight: '18px',
    color: accent ? colors.accent : colors.textDim,
    background: 'transparent',
    userSelect: 'none',
    whiteSpace: 'nowrap',
  })

  return (
    <>
      <span
        ref={trigRef}
        onClick={() => setOpen(v => !v)}
        className="btn-hover fade-in"
        role="button"
        aria-expanded={open}
        style={{
          // Centred in the header rather than tucked beside the title; the
          // header is the positioned ancestor (ViewHeader's outer row).
          position: 'absolute', left: '50%', transform: 'translateX(-50%)',
          display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
          cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
          padding: macChrome ? '1px 9px' : '2px 10px', borderRadius: 4, lineHeight: macChrome ? '18px' : '22px',
          // The ordinary accent, like the sidebar's pending badge: no tinted
          // surface of its own, just the theme's highlight on the header.
          background: 'transparent', border: '1px solid ' + colors.accent,
          fontSize: fontSizes.sm, fontWeight: 400,
        }}
      >
        <span style={{ color: colors.accent }}>{t('talk.approvalBanner', { n: approvals.length })}</span>
      </span>
      {open && pos && createPortal(
        <div
          ref={panelRef}
          data-popover="approval"
          style={{
            position: 'fixed',
            left: pos.left,
            top: pos.top,
            width: pos.width,
            maxHeight: pos.maxHeight,
            overflowY: 'auto',
            zIndex: 300,
            background: colors.overlayBg,
            border: '1px solid ' + colors.border,
            borderRadius: 6,
            boxShadow: 'var(--niq-popup-shadow)',
          }}
        >
          {approvals.map((a) => {
            const origin = typeof a.payload?.origin === 'string' && a.payload.origin !== '' ? a.payload.origin : a.worker_id
            return (
              <div key={a.id} style={{ padding: '10px 12px', borderBottom: '1px solid ' + colors.borderLight }}>
                <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, minWidth: 0 }}>
                  <strong style={{ color: colors.text, fontSize: fontSizes.sm, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{origin}</strong>
                  {a.action && <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, flexShrink: 0 }}>{a.action}</span>}
                </div>
                {a.path && (
                  <div style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', color: colors.text, fontSize: fontSizes.sm, marginTop: 4, wordBreak: 'break-all' }}>
                    {a.path}
                  </div>
                )}
                <div style={{ display: 'flex', gap: 8, marginTop: 8 }}>
                  <span
                    role="button"
                    onClick={() => {
                      setOpen(false)
                      if (onOpenApproval) onOpenApproval(a.id)
                      else onOpenApprovals()
                    }}
                    className="btn-hover"
                    style={btn(true)}
                  >
                    {t('talk.approvalPopover.review')}
                  </span>
                </div>
              </div>
            )
          })}
          <div
            onClick={() => { setOpen(false); onOpenApprovals() }}
            className="btn-hover"
            style={{ padding: '8px 12px', cursor: 'pointer', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
          >
            {t('talk.approvalPopover.openAll')}
          </div>
        </div>,
        document.body,
      )}
    </>
  )
}
