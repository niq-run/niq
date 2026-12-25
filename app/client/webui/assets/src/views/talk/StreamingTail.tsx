// The live streaming tail: in-flight reason traces rendered from the delta
// accumulators (see streaming.ts). Each live phase uses the same row geometry,
// badge streak, quote bar and trailing marker as the committed row it will
// become, so terminalizing the response is visually seamless.
import { Fragment, type ReactNode } from 'react'
import ThinkingBlock from '../../components/talk/ThinkingBlock'
import ResponseBlock from '../../components/talk/ResponseBlock'
import type { EventPayload } from '../../types'
import type { RowCtx } from './RowCtx'
import type { StreamTrace } from './streaming'
import type { QuotedTrigger } from './quotes'
import { RowBadge, rowBox } from './rows'

export default function StreamingTail({ traces, ctx, quotes, initialAvatarId, renderTrail }: {
  traces: StreamTrace[]
  ctx: RowCtx
  quotes?: Map<string, QuotedTrigger>
  // Last displayed avatar worker id in the committed rows so the live row's
  // speaker-switch badge matches what the committed row will show.
  initialAvatarId?: string
  renderTrail: (workerId: string, key: string) => ReactNode
}) {
  const rows: Array<{
    key: string
    workerId: string
    showBadge: boolean
    evt: EventPayload
    kind: 'thinking' | 'response'
    quote?: QuotedTrigger
  }> = []
  let liveAvatar = initialAvatarId || ''
  for (const { traceId, thinking, text, workerId, lastTs, thinkingDone, textDone } of traces) {
    const synthetic = (type: 'reason.thinking' | 'reason.response', content: string): EventPayload => ({
      id: `stream-${type}-${traceId}`,
      type,
      worker_id: workerId,
      target_worker_id: '',
      timestamp: lastTs,
      trace_id: traceId,
      payload: { content: [content] },
    })
    const showsAvatar = ctx.isReason(workerId) || ctx.isVisible(workerId) || workerId === ctx.humanId
    const push = (kind: 'thinking' | 'response', textValue: string) => {
      const showBadge = showsAvatar && workerId !== liveAvatar
      if (showBadge) liveAvatar = workerId
      rows.push({
        key: `stream-${kind}-${traceId}`,
        workerId,
        showBadge,
        evt: synthetic(kind === 'thinking' ? 'reason.thinking' : 'reason.response', textValue),
        kind,
        quote: kind === 'response' ? quotes?.get(traceId) : undefined,
      })
    }
    // Only the not-yet-finalized phase streams: once reason.thinking lands the
    // terminal ThinkingRow takes over; same for reason.response.
    if (thinking && !thinkingDone) push('thinking', thinking)
    if (text && !textDone) push('response', text)
  }
  return (
    <>
      {rows.map((row, i) => {
        const next = rows[i + 1]
        const trail = !next || next.workerId !== row.workerId
        const { evt, quote, kind } = row
        return (
          <Fragment key={row.key}>
            <div style={{ ...rowBox(ctx, false, true) }}>
              <RowBadge ctx={ctx} workerId={row.workerId} showBadge={row.showBadge} extraPad />
              {kind === 'thinking' ? (
                <ThinkingBlock evt={evt} defaultExpanded={ctx.thinkingExpanded} streaming />
              ) : (
                <ResponseBlock
                  evt={evt}
                  quotedText={quote?.text}
                  quotedWorker={quote?.workerId}
                  quotedEvtId={quote?.evtId}
                  onQuoteClick={ctx.scrollToEvent}
                  onScrollToTop={() => ctx.scrollToEvent(evt.id, 8, '[data-response-card]')}
                  onQuickSend={ctx.onQuickSend}
                  showTimestamp={false}
                  streaming
                />
              )}
            </div>
            {trail && renderTrail(row.workerId, row.key)}
          </Fragment>
        )
      })}
    </>
  )
}
