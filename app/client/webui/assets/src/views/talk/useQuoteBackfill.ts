import { useEffect, useMemo, useRef, useState } from 'react'
import type { EventPayload } from '../../types'
import { inputContent } from '../../components/talk/talk-utils'
import { resolveQuotes, type QuotedTrigger } from './quotes'

// useQuoteBackfill resolves the trigger for terminal responses whose input sits
// outside the loaded timeline window. Rather than waiting for the reader to
// scroll into older history, each gap is looked up by its trace and the quote
// is cached in place (the input never enters the timeline).
//
// A response key is present in the result in two shapes:
//   - QuotedTrigger: the trigger was found out of band.
//   - null: the lookup finished and this trace has no worker.input (a timer- or
//     peer-triggered turn), so the row drops its pending placeholder.
// Keys not yet looked up stay absent and keep the existing loading state.
export function useQuoteBackfill(
  relevantEvents: EventPayload[],
  allEvents: EventPayload[],
  fetchTrigger?: (responseId: string, traceId: string) => Promise<EventPayload[]>,
): Record<string, QuotedTrigger | null> {
  const [quotes, setQuotes] = useState<Record<string, QuotedTrigger | null>>({})
  const fetchRef = useRef(fetchTrigger)
  fetchRef.current = fetchTrigger
  const attemptedRef = useRef<Set<string>>(new Set())
  const aliveRef = useRef(true)
  useEffect(() => {
    aliveRef.current = true
    return () => { aliveRef.current = false }
  }, [])

  const { lastTerminalByTrace, quoteByResponse } = useMemo(() => resolveQuotes(allEvents), [allEvents])

  // Terminal responses rendered in this window whose quote is missing both from
  // the loaded events and from an out-of-band lookup. Only the last terminal
  // response of a trace is quoted, matching TalkRows' own pairing.
  const missing: { id: string; trace: string }[] = []
  if (fetchTrigger) {
    const seen = new Set<string>()
    for (const evt of relevantEvents) {
      if (evt.type !== 'reason.response' || !evt.trace_id) continue
      if (lastTerminalByTrace.get(evt.trace_id) !== evt.id) continue
      if (quoteByResponse.has(evt.id)) continue
      if (Object.prototype.hasOwnProperty.call(quotes, evt.id)) continue
      if (seen.has(evt.id)) continue
      seen.add(evt.id)
      missing.push({ id: evt.id, trace: evt.trace_id })
    }
  }
  const missingKey = JSON.stringify(missing)

  useEffect(() => {
    const fetchFn = fetchRef.current
    if (!fetchFn || missingKey === '[]') return
    const pairs = JSON.parse(missingKey) as { id: string; trace: string }[]
    const todo = pairs.filter(({ id }) => {
      if (attemptedRef.current.has(id)) return false
      attemptedRef.current.add(id)
      return true
    })
    if (todo.length === 0) return
    void (async () => {
      for (const { id, trace } of todo) {
        let found: QuotedTrigger | null = null
        try {
          const page = await fetchFn(id, trace)
          let best: EventPayload | undefined
          for (const evt of page) {
            if (evt.type !== 'worker.input' || evt.trace_id !== trace) continue
            if (!best || evt.timestamp > best.timestamp || (evt.timestamp === best.timestamp && evt.id > best.id)) best = evt
          }
          const text = best ? inputContent(best).text : ''
          if (best && text) found = { text, workerId: best.worker_id, evtId: best.id }
        } catch {
          // Let a later event or scope change retry this response.
          attemptedRef.current.delete(id)
          continue
        }
        if (!aliveRef.current) return
        setQuotes((prev) => ({ ...prev, [id]: found }))
      }
    })()
  }, [missingKey])

  return quotes
}
