// The talk header's title: which worker(s) this conversation is about.
//
// The header used to say a generic "Talk", which said nothing in a split view,
// where each pane watches its own set. It now names the selected workers by
// remark name (falling back to the id): at most two, the rest folded behind an
// ellipsis. A single worker opens its detail directly; multiple workers open a
// dropdown and each item opens that worker's detail.
import { useEffect, useRef, useState } from 'react'
import { fontSizes, useTheme, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'

// How many names the title itself shows before folding.
const SHOWN = 2

export default function TalkTitle({ ids, labels, accent, onOpenDetail }: {
  // The selected worker ids, in selection order.
  ids: string[]
  // Display labels by worker id (remark names).
  labels?: Record<string, string>
  // Paints the names in the theme accent: in a split view this marks the pane
  // the sidebar and composer act on (the header line stays neutral).
  accent?: boolean
  // Opens one worker's detail panel (same target as a worker badge).
  onOpenDetail?: (workerId: string) => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLSpanElement>(null)

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (!ref.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const nameOf = (id: string) => (labels?.[id] || '').trim() || id
  // No worker selected means the whole bus, not a nameless "Talk" -- but it
  // is still this pane's title, so the active-pane accent applies to it too.
  if (ids.length === 0) {
    return <span style={{ color: accent ? colors.accent : undefined }}>{t('talk.title.all')}</span>
  }
  const more = ids.length > SHOWN
  const multiple = ids.length > 1

  return (
    <span ref={ref} style={{ position: 'relative', display: 'inline-flex', alignItems: 'center', minWidth: 0 }}>
      <span
        onClick={() => {
          // One worker: no picker needed, open it directly. Several: pick from
          // the dropdown, whose items each open that worker's detail.
          if (!multiple) {
            setOpen(false)
            onOpenDetail?.(ids[0])
            return
          }
          setOpen(v => !v)
        }}
        className="btn-hover"
        title={t('talk.title.workers')}
        style={{
          // Keep the title text on the conversation column's left border line
          // (the card edge below) while still giving the hover band its 6px
          // inner inset: the padding is paired with an equal negative margin.
          cursor: 'pointer', padding: '2px 6px', marginLeft: -6, borderRadius: 4, userSelect: 'none',
          maxWidth: 'min(42vw, 420px)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
          color: accent ? colors.accent : undefined,
        }}
      >
        {ids.slice(0, SHOWN).map(nameOf).join(' · ')}
        {/* The fold mark is quieter than the names: it is a hint that there is
            more, not another worker. */}
        {more && <span style={{ color: colors.textDimmed }}>{' …'}</span>}
      </span>
      {open && multiple && (
        <div
          style={{
            position: 'absolute', top: '100%', left: 0, marginTop: 6, zIndex: 50,
            minWidth: 180, maxWidth: 360, maxHeight: 280, overflowY: 'auto',
            background: colors.overlayBg, border: '1px solid ' + colors.border,
            borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)', padding: '6px 0',
          }}
        >
          {ids.map((id) => {
            const label = (labels?.[id] || '').trim()
            return (
              <div
                key={id}
                className="btn-hover"
                onClick={() => { setOpen(false); onOpenDetail?.(id) }}
                title={t('talk.title.workerDetail')}
                style={{
                  display: 'flex', alignItems: 'baseline', gap: 8, padding: '4px 12px',
                  fontSize: fontSizes.md, color: colors.text, whiteSpace: 'nowrap', cursor: 'pointer',
                }}
              >
                <span>{label || id}</span>
                {label && (
                  <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{id}</span>
                )}
              </div>
            )
          })}
        </div>
      )}
    </span>
  )
}
