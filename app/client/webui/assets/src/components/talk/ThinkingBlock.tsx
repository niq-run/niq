import { useState } from 'react'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { getContentText, formatTime, getRoundMeta, formatDuration } from './talk-utils'
import { makeMdComponents } from './MarkdownComponents'
import type { EventPayload } from '../../types'

interface ThinkingBlockProps {
  evt: EventPayload
  defaultExpanded?: boolean
}

export default function ThinkingBlock({ evt, defaultExpanded = true }: ThinkingBlockProps) {
  const { dark, colors, contentBg } = useTheme()
  const { t } = useI18n()
  const [collapsed, setCollapsed] = useState(!defaultExpanded)
  const text = getContentText(evt)
  // The round's thinking span (time to the last thinking delta), carried on the
  // event's meta. Absent for rounds that never streamed thinking.
  const round = getRoundMeta(evt)
  const durationText = round && round.durationMs > 0 ? formatDuration(round.durationMs) : ''

  const tPad = '6px 12px'
  const tFontSize = fontSizes.base
  const tBorder = '1px solid ' + colors.border

  return (
    <div
      data-block=""
      className={collapsed ? 'block-card' : undefined}
      style={{
        marginBottom: 6,
        borderTop: tBorder,
        borderRight: tBorder,
        borderBottom: tBorder,
        borderLeft: tBorder,
        padding: tPad,
        fontSize: tFontSize,
        lineHeight: 1.5,
        color: colors.textDim,
        // Page canvas so thinking cards stay readable over a background
        // image/pattern, matching tool cards; follows content transparency.
        background: contentBg,
      }}
    >
      <div
        onClick={() => setCollapsed(!collapsed)}
        style={{ cursor: 'pointer', userSelect: 'none', display: 'flex', alignItems: 'center', gap: 8 }}
      >
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
          <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.eventType.reason, flexShrink: 0, opacity: 0.5 }} />
          <span style={{ color: colors.textDim, fontSize: tFontSize }}>{t('thinking.label')}</span>
        </span>
        <span style={{ color: colors.textDimmed, opacity: 0.6 }}>|</span>
        <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('thinking.chars', { n: text.length })}</span>
        {durationText && (
          <>
            <span style={{ color: colors.textDimmed, opacity: 0.6 }}>|</span>
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, whiteSpace: 'nowrap' }}>{t('response.duration', { duration: durationText })}</span>
          </>
        )}
        <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
      </div>
      {!collapsed && text && (
        <div className="md-content thinking-md" style={{ marginTop: 8, padding: '8px 0', borderTop: '1px solid ' + colors.borderLight }}>
          <Markdown remarkPlugins={[remarkGfm]} components={makeMdComponents(dark, colors)}>{text}</Markdown>
        </div>
      )}
    </div>
  )
}
