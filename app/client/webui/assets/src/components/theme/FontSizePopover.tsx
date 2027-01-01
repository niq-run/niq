// Compact text-size trigger + popover for reading surfaces outside the talk
// view (for example the Markdown file preview). Reuses the shared
// FontSizeChoices presets/slider so every reader offers the same scale range.
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { fontSizes, POPUP_RADIUS, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import FontSizeChoices, { formatReadingFontSize } from './FontSizeChoices'
import TextButton from '../ui/TextButton'
import { pushEscape } from '../ui/escapeStack'

export default function FontSizePopover({ value, onChange, zIndex = 400 }: {
  value: number
  onChange: (n: number) => void
  zIndex?: number
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const [anchor, setAnchor] = useState<{ cx: number; top: number } | null>(null)
  const [shift, setShift] = useState(0)
  const ref = useRef<HTMLSpanElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const toggle = () => {
    if (open) { setOpen(false); return }
    const r = ref.current?.getBoundingClientRect()
    if (!r) return
    setAnchor({ cx: r.left + r.width / 2, top: r.bottom + 6 })
    setShift(0)
    setOpen(true)
  }

  useLayoutEffect(() => {
    if (!open) { setShift(0); return }
    const el = panelRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const margin = 8
    const overRight = r.right - (window.innerWidth - margin)
    const overLeft = margin - r.left
    setShift(overRight > 0 ? -overRight : overLeft > 0 ? overLeft : 0)
  }, [open])

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (ref.current?.contains(target) || panelRef.current?.contains(target)) return
      setOpen(false)
    }
    const onResize = () => setOpen(false)
    document.addEventListener('mousedown', onDown)
    window.addEventListener('resize', onResize)
    // Push on the shared Escape stack so a popover opened inside a fullscreen
    // reader closes first, leaving the reader up.
    const popEscape = pushEscape(() => setOpen(false))
    return () => {
      document.removeEventListener('mousedown', onDown)
      window.removeEventListener('resize', onResize)
      popEscape()
    }
  }, [open])

  return (
    <span ref={ref} style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0 }}>
      <TextButton
        band
        onClick={toggle}
        title={t('view.fontSize')}
        style={{ color: colors.textMuted }}
      >
        <span
          data-font-size-trigger=""
          aria-label={t('view.fontSize')}
          style={{ display: 'inline-flex', alignItems: 'baseline', gap: 5 }}
        >
          <span style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace', fontSize: fontSizes.sm }}>
            Aa
          </span>
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, fontVariantNumeric: 'tabular-nums' }}>
            {formatReadingFontSize(value)}
          </span>
        </span>
      </TextButton>
      {open && anchor && createPortal(
        <div
          ref={panelRef}
          data-font-size-popover=""
          style={{
            position: 'fixed', top: anchor.top, left: 0,
            transform: `translateX(calc(${anchor.cx}px - 50% + ${shift}px))`,
            zIndex, width: 'max-content', minWidth: 220, maxWidth: 'calc(100vw - 16px)',
            padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 8,
            background: colors.overlayBg, border: '1px solid ' + colors.border,
            borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
          }}
        >
          <span style={{ color: colors.textMuted, fontSize: fontSizes.sm, whiteSpace: 'nowrap' }}>
            {t('view.fontSize')}
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 6, fontVariantNumeric: 'tabular-nums' }}>
              {formatReadingFontSize(value)}
            </span>
          </span>
          <FontSizeChoices value={value} onChange={onChange} hint={t('filePreview.fontSize.hint')} />
        </div>,
        document.body,
      )}
    </span>
  )
}
