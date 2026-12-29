// The talk header's title: which worker(s) this conversation is about.
//
// The header names every selected worker by remark name (falling back to the
// id). The title itself is a plain label; PaneViewTitle wraps it with the
// view-switch menu, and the row clips with an ellipsis only when it actually
// runs out of room before the header controls.
import { useTheme } from '../../theme'
import { useI18n } from '../../i18n'

export default function TalkTitle({ ids, labels, accent }: {
  // The selected worker ids, in selection order.
  ids: string[]
  // Display labels by worker id (remark names).
  labels?: Record<string, string>
  // Paints the names in the theme accent: in a split view this marks the pane
  // the sidebar and composer act on (the header line stays neutral).
  accent?: boolean
}) {
  const { colors } = useTheme()
  const { t } = useI18n()

  const nameOf = (id: string) => (labels?.[id] || '').trim() || id
  // No worker selected means the whole bus, not a nameless "Talk" -- but it
  // is still this pane's title, so the active-pane accent applies to it too.
  if (ids.length === 0) {
    return <span style={{ color: accent ? colors.accent : undefined }}>{t('talk.title.all')}</span>
  }

  return (
    <span
      title={t('talk.title.workers')}
      style={{
        display: 'block', flex: '0 1 auto', minWidth: 0, maxWidth: '100%',
        overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
        color: accent ? colors.accent : undefined,
      }}
    >
      {ids.map(nameOf).join(' · ')}
    </span>
  )
}
