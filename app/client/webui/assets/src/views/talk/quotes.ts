import type { EventPayload } from '../../types'
import { getRoundMeta, inputContent } from '../../components/talk/talk-utils'

// The trigger a terminal response quotes: the human/system input that opened
// its trace. Shared by TalkRows (which renders the quote box) and
// useQuoteBackfill (which resolves triggers outside the loaded window).
export interface QuotedTrigger {
  text: string
  workerId: string
  evtId: string
}

// resolveQuotes pairs each trace's terminal response with the last worker.input
// seen for that trace before it. Both maps are scanned in timeline order from
// the given event list; only the last terminal response of a trace is quoted.
export function resolveQuotes(allEvents: EventPayload[]): {
  lastTerminalByTrace: Map<string, string>
  quoteByResponse: Map<string, QuotedTrigger>
} {
  const lastTerminalByTrace = new Map<string, string>()
  for (const evt of allEvents) {
    if (evt.type !== 'reason.response' || !evt.trace_id) continue
    const round = getRoundMeta(evt)
    if (!round || round.toolCalls === 0) lastTerminalByTrace.set(evt.trace_id, evt.id)
  }
  const quoteByResponse = new Map<string, QuotedTrigger>()
  const lastInput = new Map<string, QuotedTrigger>()
  const quoteFor = new Map<string, { trace: string; quote: QuotedTrigger }>()
  for (const evt of allEvents) {
    if (!evt.trace_id) continue
    if (evt.type === 'worker.input') {
      const text = inputContent(evt).text
      if (text) lastInput.set(evt.trace_id, { text, workerId: evt.worker_id, evtId: evt.id })
    } else if (evt.type === 'reason.response') {
      const q = lastInput.get(evt.trace_id)
      if (q) quoteFor.set(evt.id, { trace: evt.trace_id, quote: q })
    }
  }
  for (const [id, { trace, quote }] of quoteFor) {
    if (lastTerminalByTrace.get(trace) === id) quoteByResponse.set(id, quote)
  }
  return { lastTerminalByTrace, quoteByResponse }
}
