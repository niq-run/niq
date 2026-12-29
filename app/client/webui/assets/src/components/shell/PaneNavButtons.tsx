// Per-pane back/forward controls, rendered directly after a split pane's title.
//
// Each pane owns its own history trail (worker selection, detail pages, file
// preview), so the buttons live in that pane's header rather than in the
// shared chrome. Disabled buttons stay in place so the title row does not
// shift as history grows.
import type { CSSProperties, ReactNode } from 'react'
import { useTheme } from '../../theme'
import { useI18n } from '../../i18n'

export default function PaneNavButtons({
  canBack, canForward, onBack, onForward, paneIndex,
}: {
  canBack: boolean
  canForward: boolean
  onBack: () => void
  onForward: () => void
  paneIndex?: 0 | 1
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const button = (enabled: boolean, title: string, action: 'back' | 'forward', onClick: () => void, icon: ReactNode) => {
    const style: CSSProperties = {
      display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
      width: 24, height: 24, padding: 0, borderRadius: 4, flexShrink: 0,
      cursor: enabled ? 'pointer' : 'default', userSelect: 'none',
      color: enabled ? colors.textMuted : colors.textDimmed,
      opacity: enabled ? 1 : 0.38,
    }
    return (
      <span
        role="button"
        aria-label={title}
        aria-disabled={!enabled}
        data-pane-nav-action={action}
        title={title}
        className={enabled ? 'btn-hover' : undefined}
        onClick={enabled ? onClick : undefined}
        style={style}
      >
        {icon}
      </span>
    )
  }
  const chevron = (dir: 'back' | 'forward') => (
    <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
      <path
        d={dir === 'back' ? 'M8.75 2.5 4.25 7l4.5 4.5' : 'M5.25 2.5 9.75 7l-4.5 4.5'}
        stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"
      />
    </svg>
  )
  return (
    <span
      data-pane-nav={paneIndex === undefined ? '' : String(paneIndex)}
      style={{ display: 'inline-flex', alignItems: 'center', gap: 2, flexShrink: 0 }}
    >
      {button(canBack, t('paneNav.back'), 'back', onBack, chevron('back'))}
      {button(canForward, t('paneNav.forward'), 'forward', onForward, chevron('forward'))}
    </span>
  )
}
