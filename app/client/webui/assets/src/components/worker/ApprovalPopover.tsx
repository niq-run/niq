import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import type { ApprovalEntry } from '../../types'

interface ApprovalPopoverProps {
  // Pending requests only (the caller filters decided history out).
  approvals: ApprovalEntry[]
  // Quick decision from the header without leaving the current conversation.
  onDecide?: (id: string, approved: boolean, note?: string) => void | Promise<void>
  // Opens the full approvals view focused on one request, where the complete
  // context/schema and note controls live.
  onOpenApproval?: (id: string) => void
  onOpenApprovals: () => void
}

// ApprovalPopover is the header's approval indicator: a plain text pill that
// opens a compact list right under it with inline approve/reject; clicking an
// item opens the full approvals page focused on that request.
export default function ApprovalPopover({ approvals, onDecide, onOpenApproval, onOpenApprovals }: ApprovalPopoverProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [hoverBtn, setHoverBtn] = useState<string | null>(null)
  const [pos, setPos] = useState<{ left: number; top: number; width: number; maxHeight: number } | null>(null)
  const trigRef = useRef<HTMLSpanElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const decide = async (id: string, approved: boolean) => {
    if (!onDecide || busyId) return
    setBusyId(id)
    try {
      await onDecide(id, approved)
    } catch {
      /* surfaced by the next inbox poll */
    } finally {
      setBusyId(null)
    }
  }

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
    transition: 'background 0.12s',
    userSelect: 'none',
    whiteSpace: 'nowrap',
  })

  return (
    <>
      <span
        ref={trigRef}
        onClick={() => setOpen(v => !v)}
        className={'btn-hover fade-in' + (open ? ' is-active' : '')}
        role="button"
        aria-expanded={open}
        style={{
          // Centred in the header rather than tucked beside the title; the
          // header is the positioned ancestor (ViewHeader's outer row).
          position: 'absolute', left: '50%', transform: 'translateX(-50%)',
          display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
          cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
          // Same 24px hover band as the header's text controls.
          height: 24, boxSizing: 'border-box', padding: '0 8px', borderRadius: 4,
          // Plain text button: no frame; the shared hover band supplies hover.
          border: 'none', fontSize: fontSizes.sm, fontWeight: 400, color: colors.accent,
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
              <div
                key={a.id}
                role="button"
                onClick={() => {
                  setOpen(false)
                  if (onOpenApproval) onOpenApproval(a.id)
                  else onOpenApprovals()
                }}
                className="btn-hover"
                style={{ padding: '10px 12px', borderBottom: '1px solid ' + colors.borderLight, cursor: 'pointer', userSelect: 'none' }}
              >
                <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, minWidth: 0 }}>
                  <strong style={{ color: colors.text, fontSize: fontSizes.sm, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{origin}</strong>
                  {a.action && <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, flexShrink: 0 }}>{a.action}</span>}
                </div>
                {a.path && (
                  <div style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', color: colors.text, fontSize: fontSizes.sm, marginTop: 4, wordBreak: 'break-all' }}>
                    {a.path}
                  </div>
                )}
                {onDecide && (() => {
                  const approveKey = a.id + ':approve'
                  const rejectKey = a.id + ':reject'
                  return (
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginTop: 8, flexWrap: 'wrap' }}>
                      <span
                        role="button"
                        onClick={(e) => { e.stopPropagation(); void decide(a.id, true) }}
                        onMouseEnter={() => setHoverBtn(approveKey)}
                        onMouseLeave={() => setHoverBtn(prev => prev === approveKey ? null : prev)}
                        style={{
                          ...btn(true),
                          background: hoverBtn === approveKey ? 'rgba(128,128,128,0.24)' : 'transparent',
                          opacity: busyId && busyId !== a.id ? 0.5 : 1,
                          pointerEvents: busyId ? 'none' : undefined,
                        }}
                      >
                        {t('talk.approval.approve')}
                      </span>
                      <span
                        role="button"
                        onClick={(e) => { e.stopPropagation(); void decide(a.id, false) }}
                        onMouseEnter={() => setHoverBtn(rejectKey)}
                        onMouseLeave={() => setHoverBtn(prev => prev === rejectKey ? null : prev)}
                        style={{
                          ...btn(false),
                          background: hoverBtn === rejectKey ? 'rgba(128,128,128,0.24)' : 'transparent',
                          opacity: busyId && busyId !== a.id ? 0.5 : 1,
                          pointerEvents: busyId ? 'none' : undefined,
                        }}
                      >
                        {t('talk.approval.reject')}
                      </span>
                    </div>
                  )
                })()}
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
