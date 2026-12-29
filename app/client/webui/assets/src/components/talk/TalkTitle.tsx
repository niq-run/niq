// The talk header's title: which worker(s) this conversation is about.
//
// The header names the selected workers by remark name (falling back to the
// id): at most two, the rest folded behind an ellipsis. The title itself is a
// plain label; PaneViewTitle wraps it with the view-switch menu.
import { useTheme } from '../../theme'
import { useI18n } from '../../i18n'

// How many names the title itself shows before folding.
const SHOWN = 2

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
  const more = ids.length > SHOWN

  return (
    <span
      title={t('talk.title.workers')}
      style={{
        display: 'block', maxWidth: 'min(42vw, 420px)', overflow: 'hidden', textOverflow: 'ellipsis',
        whiteSpace: 'nowrap', color: accent ? colors.accent : undefined,
      }}
    >
      {ids.slice(0, SHOWN).map(nameOf).join(' · ')}
      {/* The fold mark is quieter than the names: it is a hint that there is
          more, not another worker. */}
      {more && <span style={{ color: colors.textDimmed }}>{' …'}</span>}
    </span>
  )
}
