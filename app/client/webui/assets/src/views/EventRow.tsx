import { memo } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { type EventPayload } from '../types'
import { getTypeColor, summaryText, formatTime } from '../components/talk/talk-utils'

interface EventRowProps {
  evt: EventPayload;
  selected: boolean;
  // Receives the row's event id so the parent can hand the same stable
  // callback to every row (a per-row arrow would defeat the memo below).
  onSelect: (id: string) => void;
  onOpenWorker: (id: string) => void;
  deliveries: Record<string, string[]>;
  workerTypes: Record<string, string>;
  isMobile: boolean;
}

// Memoized: the events list can hold hundreds of rows, and App re-renders on
// every live stream event. Without this, each delta re-rendered (and
// re-summarized) every row in the table.
function EventRow({
  evt,
  selected,
  onSelect,
  onOpenWorker,
  deliveries,
  workerTypes,
  isMobile,
}: EventRowProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const time = formatTime(evt.timestamp)
  const typeColor = getTypeColor(evt.type, colors)
  const recipients = deliveries[evt.id] || evt.recipients
  const reception = recipients
    ? recipients.join(", ")
    : evt.target_worker_id
      ? evt.target_worker_id
      : ""
  const content = summaryText(evt)
  const workerType = workerTypes[evt.worker_id] || ""

  // Table cells: nowrap + ellipsis. maxWidth:0 lets flexible columns truncate.
  // Vertical padding matches the worker list for a looser, consistent feel;
  // mobile rows are taller so they are easy to tap.
  const cell: React.CSSProperties = {
    padding: isMobile ? "16px 6px" : "10px 6px",
    borderBottom: "1px solid " + colors.eventRowBorder,
    verticalAlign: "top",
    whiteSpace: "nowrap",
    overflow: "hidden",
    textOverflow: "ellipsis",
    maxWidth: 0,
  }

  // Event type as a rounded tag with a tinted background.
  const tag: React.CSSProperties = {
    display: "inline-block",
    padding: "0 6px",
    borderRadius: 4,
    fontSize: fontSizes.xs,
    lineHeight: "16px",
    color: typeColor,
    background: typeColor + "1f",
    border: "1px solid " + typeColor + "55",
    whiteSpace: "nowrap",
  }

  // Worker type: plain dim text next to the worker ID.
  const workerTypeChip: React.CSSProperties = {
    marginLeft: 6,
    color: colors.textDimmed,
    fontSize: fontSizes.xs,
    whiteSpace: "nowrap",
  }

  return (
    <tr
      data-evt-id={evt.id}
      onClick={() => onSelect(evt.id)}
      className={"event-row" + (selected ? " selected" : "")}
      style={{ cursor: "pointer", userSelect: "none" }}
    >
      <td style={{ ...cell, color: colors.textDimmed, fontSize: fontSizes.md, whiteSpace: "nowrap" }}>{time}</td>
      <td style={{ ...cell, fontSize: fontSizes.md }} title={evt.type}>
        <span style={tag}>{evt.type}</span>
      </td>
      <td style={{ ...cell, fontSize: fontSizes.md }}>
        {/* Worker ID: dotted underline, click to filter this source's events */}
        <span
          onClick={(e) => { e.stopPropagation(); onOpenWorker(evt.worker_id) }}
          title={t('workers.viewEvents.tooltip', { id: evt.worker_id })}
          style={{ color: colors.text, textDecoration: "underline dotted", cursor: "pointer" }}
        >
          {evt.worker_id}
        </span>
        {workerType && <span style={workerTypeChip}>[{workerType}]</span>}
      </td>
      <td style={{ ...cell, color: colors.textDimmed, fontSize: fontSizes.md }} title={reception}>
        {reception || '\u2014'}
      </td>
      <td style={{ ...cell, color: colors.textDimmed, fontSize: fontSizes.md }} title={content}>{content || '\u2014'}</td>
    </tr>
  )
}

export default memo(EventRow)
