import type { ViewSettings } from '../../types'

// The conversation column's cap, shared by the message rows, the view header
// and the composer so all three keep the same width. Phones and the centred
// layout have no separate cap any more: the width setting is the one measure
// everywhere (a phone starts at 100%, see loadViewSettings).
export function talkColumnMax(settings: Pick<ViewSettings, 'talkWidth'>): string {
  const pct = Math.min(100, Math.max(30, settings.talkWidth ?? 70))
  return pct + '%'
}
