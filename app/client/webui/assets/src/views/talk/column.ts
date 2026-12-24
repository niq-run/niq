import type { ViewSettings } from '../../types'

// The conversation column's width is a fixed reading measure, not a share of
// the talk pane: folding the sidebar must not re-flow the text. Narrow,
// Standard and Wide are pixel widths; Full (the last step) keeps its old
// meaning and fills whatever room the pane has.
export const TALK_WIDTH_NARROW = 720
export const TALK_WIDTH_STANDARD = 880
export const TALK_WIDTH_WIDE = 1040
export const TALK_WIDTH_FULL = 100

// The steps offered by the view settings, widest last.
export const TALK_WIDTHS = [
  { value: TALK_WIDTH_NARROW, label: 'view.width.narrow' as const },
  { value: TALK_WIDTH_STANDARD, label: 'view.width.standard' as const },
  { value: TALK_WIDTH_WIDE, label: 'view.width.wide' as const },
  { value: TALK_WIDTH_FULL, label: 'view.width.full' as const },
]

// A saved width from an older build was a percentage (30-100); 100 already
// meant "full", so only the values below it are remapped onto a fixed step.
export function normalizeTalkWidth(v: number | undefined): number {
  if (v === undefined || !Number.isFinite(v) || v <= 0) return TALK_WIDTH_STANDARD
  if (v > 100) return Math.round(v)
  if (v === 100) return TALK_WIDTH_FULL
  return v >= 80 ? TALK_WIDTH_STANDARD : TALK_WIDTH_NARROW
}

// The conversation column's cap, shared by the message rows, the view header
// and the composer so all three keep the same width. Phones start at Full (see
// loadViewSettings); the setting is the one measure everywhere.
export function talkColumnMax(settings: Pick<ViewSettings, 'talkWidth'>): string {
  const w = normalizeTalkWidth(settings.talkWidth)
  return w === TALK_WIDTH_FULL ? '100%' : w + 'px'
}

// The small readout beside the "Column Width" label: a measure, or the whole
// area for the last step.
export function talkWidthLabel(v: number | undefined): string {
  const w = normalizeTalkWidth(v)
  return w === TALK_WIDTH_FULL ? '100%' : w + 'px'
}
