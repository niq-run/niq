import type { CSSProperties } from 'react'
import SegmentedControl from '../ui/SegmentedControl'
import { fontSizes, READING_FONT_SIZE, useTheme } from '../../theme'
import { type StringKey, useI18n } from '../../i18n'

// Reading-size range, shared by the presets, the slider and Cmd/Ctrl+wheel.
// Wider than the original four steps so a reader can go both smaller and much
// larger without leaving the comfort range of the app.
export const FONT_SCALE_MIN = 0.7
export const FONT_SCALE_MAX = 2
export const FONT_SCALE_STEP = 0.05

// Reading body size at a given scale (at 100% this is READING_FONT_SIZE).
export function readingFontSizePx(scale: number): number {
  return Math.round(READING_FONT_SIZE * scale)
}

// Compact readout for the font-size controls: percentage plus the actual
// reading text size in px, e.g. "100% · 16px".
export function formatReadingFontSize(scale: number): string {
  return `${Math.round(scale * 100)}% · ${readingFontSizePx(scale)}px`
}

// The text sizes offered wherever the app lets a reader pick one: multipliers
// over the standard reading size (READING_FONT_SIZE, 16px at 100%). The labels
// are localized, the multipliers are not (they are what gets persisted).
export const FONT_SCALES: { value: number; label: StringKey }[] = [
  { value: 0.9, label: 'view.fontSize.small' },
  { value: 1, label: 'view.fontSize.standard' },
  { value: 1.25, label: 'view.fontSize.large' },
  { value: 1.5, label: 'view.fontSize.xlarge' },
]

// FontSizeChoices is the size picker shared by the conversation's view-settings
// popover and the full-screen reader's corner control, so the two surfaces
// offer the same quick presets and the same continuous slider. The preset
// matching the current multiplier is filled; a value set by the slider or
// Cmd+wheel between steps fills none, which is why the callers show the
// percentage too.
export default function FontSizeChoices({ value, onChange, hint }: {
  value: number
  onChange: (n: number) => void
  // Optional contextual tooltip for the slider; defaults to the talk hint.
  hint?: string
}) {
  const { t } = useI18n()
  const { colors } = useTheme()
  const clamped = Math.min(FONT_SCALE_MAX, Math.max(FONT_SCALE_MIN, value))
  // A between-steps scale matches no option, so nothing is filled: pass the
  // scaled value itself and let it match nothing.
  const matched = FONT_SCALES.find((o) => Math.abs(clamped - o.value) < 0.01)
  const fill = ((clamped - FONT_SCALE_MIN) / (FONT_SCALE_MAX - FONT_SCALE_MIN)) * 100
  const sliderVars = {
    '--slider-accent': colors.accent,
    '--slider-track': colors.border,
    '--slider-thumb-ring': colors.overlayBg,
    '--slider-fill': fill + '%',
  } as CSSProperties
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8, width: '100%', minWidth: 220 }}>
      <SegmentedControl
        ariaLabel={t('view.fontSize')}
        size="sm"
        // Content-sized, not filled: four English labels (Small / Standard /
        // Large / Larger) cannot share a narrow popover's width without clipping.
        value={matched ? String(matched.value) : ''}
        onChange={(v) => onChange(Number(v))}
        options={FONT_SCALES.map((o) => ({ value: String(o.value), label: t(o.label) }))}
      />
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <span aria-hidden="true" style={{ color: colors.textDimmed, fontSize: fontSizes.xs, lineHeight: 1, flexShrink: 0 }}>A</span>
        <input
          type="range"
          className="niq-font-slider"
          aria-label={t('view.fontSize')}
          title={hint ?? t('view.fontSize.hint')}
          min={FONT_SCALE_MIN}
          max={FONT_SCALE_MAX}
          step={FONT_SCALE_STEP}
          value={clamped}
          onChange={(e) => onChange(Math.round(Number(e.target.value) * 100) / 100)}
          style={sliderVars}
        />
        <span aria-hidden="true" style={{ color: colors.textDimmed, fontSize: fontSizes.base, lineHeight: 1, flexShrink: 0 }}>A</span>
      </div>
    </div>
  )
}
