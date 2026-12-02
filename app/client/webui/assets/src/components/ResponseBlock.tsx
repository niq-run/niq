import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useTheme, fontSizes, useFontScale } from '../theme'
import { useI18n } from '../i18n'
import { formatCompact, formatDateTime, formatElapsed, formatPercent, formatTime, getContentText, oneLine, splitSystemReminder, type TurnUsage } from './talk-utils'
import TurnUsagePopover from './TurnUsagePopover'
import type { UsageAnchor } from './ContextUsagePanel'
import { makeMdComponents } from './MarkdownComponents'
import type { EventPayload } from '../types'

interface ResponseBlockProps {
  evt: EventPayload
  quotedText?: string | null
  quotedWorker?: string | null
  // When set, the quoted box is clickable and jumps to the original event.
  quotedEvtId?: string
  onQuoteClick?: (evtId: string) => void
  // The trigger's accumulated cost, when this reply is the one that shows it
  // (the turn's last response). See computeTurnUsage.
  turnUsage?: TurnUsage
  // The streaming tail is not a real event yet (its synthetic timestamp moves
  // with every delta), so it hides the clock until the response commits.
  showTimestamp?: boolean
}

// TurnChip is the turn's total, drawn on the quoted input (the message that set
// it off) or just above the card when there is no quote. It opens the per-round
// list; the totals alone are what stays visible.
function TurnChip({ turnUsage, colors, t }: {
  turnUsage: TurnUsage
  colors: any
  t: (k: any, vars?: Record<string, string | number>) => string
}) {
  const [anchor, setAnchor] = useState<UsageAnchor | null>(null)
  const ref = useRef<HTMLSpanElement>(null)
  const canOpen = turnUsage.items.length > 0
  const open = () => {
    const r = ref.current?.getBoundingClientRect()
    if (!r || !canOpen) return
    setAnchor({ left: r.left, right: r.right, top: r.top, bottom: r.bottom })
  }
  const pct = turnUsage.input > 0 ? (turnUsage.cached / turnUsage.input) * 100 : 0
  return (
    <>
      <span
        ref={ref}
        // Marks the opener so the popover's outside-click handler does not treat
        // a tap on it as "dismiss".
        data-turn-usage=""
        role={canOpen ? 'button' : undefined}
        className={canOpen ? 'btn-hover' : undefined}
        onClick={canOpen ? (e) => {
          // The quote box navigates on click (jump to the source message); the
          // chip is a control of its own.
          e.stopPropagation()
          if (anchor) setAnchor(null)
          else open()
        } : undefined}
        title={t('turn.tooltip', {
          input: formatCompact(turnUsage.input),
          cached: formatCompact(turnUsage.cached),
          output: formatCompact(turnUsage.output),
          elapsed: formatElapsed(turnUsage.elapsed),
        })}
        style={{
          flexShrink: 0, marginLeft: 'auto', paddingLeft: 8,
          fontSize: fontSizes.xs, color: colors.textDimmed,
          whiteSpace: 'nowrap', fontStyle: 'normal', userSelect: 'none',
          fontVariantNumeric: 'tabular-nums',
          cursor: canOpen ? 'pointer' : undefined, borderRadius: 3,
        }}
      >
        {t('turn.summary', {
          spent: formatCompact(turnUsage.spent),
          pct: formatPercent(pct),
          elapsed: formatElapsed(turnUsage.elapsed),
        })}
      </span>
      {anchor && (
        <TurnUsagePopover turnUsage={turnUsage} anchor={anchor} onClose={() => setAnchor(null)} />
      )}
    </>
  )
}

// copyText writes to the clipboard, falling back to a hidden textarea when the
// async Clipboard API is unavailable (e.g. a non-secure context).
async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    document.execCommand('copy')
    document.body.removeChild(ta)
  }
}

// ResponseCard is the response body: the rendered markdown plus a small copy
// affordance at its bottom-left. Right-clicking (or long-pressing) the card
// opens a menu with the same copy action, so the whole response can be taken
// without hand-selecting the rendered text.
function ResponseCard({ text, timestamp, dark, colors, t }: {
  text: string
  // When the response landed; shown in the footer, at the end of the copy row.
  // Undefined while streaming, when there is no final time yet.
  timestamp?: number
  dark: boolean
  colors: any
  t: (k: any) => string
}) {
  const [copied, setCopied] = useState(false)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const timer = useRef<number | undefined>(undefined)
  const fontScale = useFontScale()

  useEffect(() => () => window.clearTimeout(timer.current), [])

  const copy = async () => {
    await copyText(text)
    setCopied(true)
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => setCopied(false), 1500)
  }

  return (
    <div
      onContextMenu={(e) => { e.preventDefault(); setMenu({ x: e.clientX, y: e.clientY }) }}
      style={{
        // Same message surface as the input bubbles and the composer.
        background: colors.inputBg,
        border: '1px solid ' + colors.border,
        padding: '12px 16px',
        fontSize: Math.round(fontSizes.md * fontScale),
        lineHeight: 1.6,
        // Body text one step below full brightness (see InputRow): the reply is
        // the largest block of text, and full contrast glared on the bubble tone.
        color: colors.replyText,
      }}
    >
      <div className="md-content">
        <Markdown remarkPlugins={[remarkGfm]} components={makeMdComponents(dark, colors)}>{text}</Markdown>
      </div>
      {/* Footer: copy on the left, when the reply landed on the right. */}
      <div style={{ display: 'flex', alignItems: 'baseline', justifyContent: 'space-between', gap: 8, marginTop: 8 }}>
        <span
          onClick={copy}
          className="btn-hover"
          title={t('response.copy.tooltip')}
          style={{
            cursor: 'pointer', userSelect: 'none', fontSize: fontSizes.xs,
            color: copied ? colors.toolCompleted : colors.textDimmed,
          }}
        >
          {copied ? t('response.copied') : t('response.copy')}
        </span>
        {timestamp !== undefined && (
          <span
            title={formatDateTime(timestamp)}
            style={{ fontSize: fontSizes.xs, color: colors.textDimmed, whiteSpace: 'nowrap' }}
          >
            {formatTime(timestamp)}
          </span>
        )}
      </div>
      {menu && (
        <CopyMenu
          x={menu.x} y={menu.y} copied={copied}
          onCopy={copy} onClose={() => setMenu(null)} t={t} colors={colors}
        />
      )}
    </div>
  )
}

// CopyMenu is the right-click menu on a response card: one copy action. Rendered
// through a portal so it escapes the message's stacking context; closes on
// outside click / Escape, mirroring WorkerBadgeMenu.
function CopyMenu({ x, y, copied, onCopy, onClose, t, colors }: {
  x: number
  y: number
  copied: boolean
  onCopy: () => void
  onClose: () => void
  t: (k: any) => string
  colors: any
}) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [onClose])

  const w = typeof window !== 'undefined' ? window.innerWidth : x
  const h = typeof window !== 'undefined' ? window.innerHeight : y
  return createPortal(
    <div
      ref={ref}
      style={{
        position: 'fixed', left: Math.min(x, w - 160), top: Math.min(y, h - 60),
        zIndex: 300, background: colors.bgLight, border: '1px solid ' + colors.border,
        borderRadius: 4, boxShadow: '0 4px 12px rgba(0,0,0,0.18)', padding: '3px 0',
      }}
    >
      <div
        className="btn-hover"
        onClick={() => { onCopy(); onClose() }}
        style={{ padding: '5px 12px', cursor: 'pointer', fontSize: fontSizes.sm, color: colors.text, whiteSpace: 'nowrap', userSelect: 'none' }}
      >
        {copied ? t('response.copied') : t('response.copy')}
      </div>
    </div>,
    document.body,
  )
}

export default function ResponseBlock({ evt, quotedText, quotedWorker, quotedEvtId, onQuoteClick, turnUsage, showTimestamp = true }: ResponseBlockProps) {
  const { dark, colors } = useTheme()
  const { t } = useI18n()
  const text = getContentText(evt)
  const lineColor = dark ? 'rgba(128,128,128,0.3)' : 'rgba(128,128,128,0.25)'
  const quoted = quotedText ? splitSystemReminder(quotedText) : null

  if (!quotedText) {
    return (
      <div style={{ marginBottom: 12 }}>
        {/* No quote (a timer- or peer-triggered turn): the totals still belong
            to this reply, so they ride just above the card instead. */}
        {turnUsage && (
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 4 }}>
            <TurnChip turnUsage={turnUsage} colors={colors} t={t} />
          </div>
        )}
        <ResponseCard text={text} timestamp={showTimestamp ? evt.timestamp : undefined} dark={dark} colors={colors} t={t} />
      </div>
    )
  }

	  return (
		<div style={{ marginBottom: 12 }}>
		  {/* Quote box — shows only the user content (strips the system-reminder),
			  collapsed to one line. Clicking jumps to the original message when it
			  is available in the current list. */}
		  <div
			onClick={quotedEvtId && onQuoteClick ? () => onQuoteClick(quotedEvtId!) : undefined}
			title={quotedEvtId && onQuoteClick ? t('response.jump.tooltip') : undefined}
			style={{
			  // The quoted input is a message too: one surface throughout.
			  background: colors.inputBg,
			  border: '1px solid ' + colors.border,
			  padding: '8px 14px',
			  fontSize: fontSizes.sm,
			  lineHeight: 1.5,
			  color: colors.textDim,
			  fontStyle: 'italic',
			  cursor: quotedEvtId && onQuoteClick ? 'pointer' : undefined,
			  whiteSpace: 'nowrap',
			  overflow: 'hidden',
			  textOverflow: 'ellipsis',
			}}
		  >
			<div style={{ display: 'flex', gap: 6, alignItems: 'baseline', minWidth: 0 }}>
			  {quotedWorker && (
				<span style={{ color: colors.accent, fontWeight: 'bold', flexShrink: 0, fontStyle: 'normal' }}>
				  @{quotedWorker}
				</span>
			  )}
			  {/* The ellipsis must live on the text span itself: text-overflow does
			      not reach into a flex child, so putting it on the box
			      only clipped the quote mid-glyph with no "…". */}
			  <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
			    {quoted && quoted.content ? oneLine(quoted.content, 200) : oneLine(quotedText ?? '', 200)}
			  </span>
			  {/* What this message ended up costing, per round accounting. */}
			  {turnUsage && <TurnChip turnUsage={turnUsage} colors={colors} t={t} />}
			</div>
		  </div>

      {/* Vertical connector line */}
      <div
        style={{
          marginLeft: 12,
          width: 2,
          height: 14,
          background: lineColor,
          borderRadius: 1,
        }}
      />

      {/* Response card */}
      <ResponseCard text={text} timestamp={showTimestamp ? evt.timestamp : undefined} dark={dark} colors={colors} t={t} />
    </div>
  )
}
