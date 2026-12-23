import { createContext, useContext, type CSSProperties } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { isMacOS } from '../../shortcuts'
import { useI18n } from '../../i18n'

// The page header's "return" affordance for a jump out of the Talk view (or a
// project jump into the control plane). App owns the target; every destination
// page gets the same button through ViewHeader and the mobile top bar.
export interface ViewBackState {
  onBack: () => void
  // Optional destination-specific tooltip ("Back to Talk", "Back to <project>").
  title?: string
}

export const ViewBackContext = createContext<ViewBackState | null>(null)

export function useViewBack(): ViewBackState | null {
  return useContext(ViewBackContext)
}

export default function ViewBackButton({ compact = false, style }: {
  compact?: boolean
  style?: CSSProperties
}) {
  const back = useViewBack()
  const { colors } = useTheme()
  const { t } = useI18n()
  if (!back) return null
  const macChrome = isMacOS()
  const title = back.title ?? t('nav.backToTalk')
  return (
    <span
      role="button"
      aria-label={title}
      title={title}
      onClick={(e) => { e.stopPropagation(); back.onBack() }}
      className="btn-hover"
      style={{
        cursor: 'pointer', userSelect: 'none', flexShrink: 0,
        display: 'inline-flex', alignItems: 'center', justifyContent: 'center', gap: 4,
        height: macChrome ? 24 : 28, boxSizing: 'border-box', padding: compact ? '0 8px' : '0 10px',
        border: '1px solid ' + colors.border, borderRadius: 4,
        background: 'transparent', color: colors.textDim,
        fontSize: fontSizes.sm, lineHeight: '18px', whiteSpace: 'nowrap',
        ...style,
      }}
    >
      <span aria-hidden="true">{'\u2190'}</span>
      {!compact && <span>{t('nav.backToTalk')}</span>}
    </span>
  )
}
