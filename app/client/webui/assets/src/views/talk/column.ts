import { CENTERED_COLUMN_PX, type ViewSettings } from '../../types'

// The conversation column's cap, shared by the message rows, the view header
// and the composer so all three keep the same left/right edges. Phones always
// use the full width; centred mode keeps its fixed measure, but the width
// setting still caps it so the control is never inert.
export function talkColumnMax(settings: Pick<ViewSettings, 'centered' | 'talkWidth'>, isMobile: boolean): string {
  const pct = Math.min(100, Math.max(30, settings.talkWidth ?? 70))
  if (settings.centered) return `min(${CENTERED_COLUMN_PX}px, ${pct}%)`
  return isMobile ? '100%' : pct + '%'
}
