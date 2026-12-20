import { useEffect, useRef, useState } from 'react'
import type { EventPayload } from '../../types'
import { computeTurnUsage, isTurnTrigger, type TurnUsage } from '../../components/talk/talk-utils'

// MAX_TURN_BACKFILL_EVENTS bounds the walk back to a turn's trigger. One
// history page is 100 events, so this is ten pages: enough to cover a very long
// turn, and a hard stop when the store simply has no trigger (an old slice that
// predates the conversation, or a filter that drops them).
const MAX_TURN_BACKFILL_EVENTS = 1000

// earlier orders events the way the timeline does: by (timestamp, id).
function earlier(a: EventPayload, b: EventPayload): boolean {
  if (a.timestamp !== b.timestamp) return a.timestamp < b.timestamp
  return a.id < b.id
}

// collectTurnSegment pages backwards from `firstId` until it finds the trigger
// that opened the turn, then returns the events from that trigger up to
// `firstId` (oldest first). Null means no trigger within maxEvents, so the turn
// is not a turn this window can complete.
//
// Exported for tests: the paging policy is the part that must not depend on
// React or on the rendered timeline.
export async function collectTurnSegment(
  firstId: string,
  fetchOlder: (beforeId: string) => Promise<EventPayload[]>,
  maxEvents = MAX_TURN_BACKFILL_EVENTS,
): Promise<EventPayload[] | null> {
  const collected: EventPayload[] = []
  let anchor = firstId
  let scanned = 0
  let trigger: EventPayload | null = null
  while (scanned < maxEvents) {
    let page: EventPayload[]
    try {
      page = await fetchOlder(anchor)
    } catch {
      break
    }
    if (!page || page.length === 0) break
    collected.push(...page)
    scanned += page.length
    // The nearest trigger (the latest one before the window) opens the turn the
    // fragment belongs to.
    for (const evt of page) {
      if (isTurnTrigger(evt.type) && (!trigger || earlier(trigger, evt))) trigger = evt
    }
    if (trigger) break
    // Page back from the oldest event of this page; an id that does not advance
    // would loop forever on a server that repeats a page.
    let oldest = page[0]
    for (const evt of page) if (earlier(evt, oldest)) oldest = evt
    if (oldest.id === anchor) break
    anchor = oldest.id
  }
  if (!trigger) return null
  // Events older than the trigger in the same page belong to the previous turn
  // and must not leak into this one.
  return collected
    .filter((evt) => !earlier(evt, trigger!))
    .sort((a, b) => (earlier(a, b) ? -1 : earlier(b, a) ? 1 : 0))
}

// useTurnBackfill recovers the totals of a turn whose trigger is older than the
// loaded window. Loading history can start mid-turn, and computeTurnUsage then
// drops that fragment rather than report a partial subtotal; here the missing
// pages are fetched on the side and only the resulting numbers are handed back
// to the render — the events never enter the timeline, so paging, the scroll
// anchor and the DOM are untouched.
//
// The result is keyed exactly like computeTurnUsage's output (by response id),
// and only contains entries the loaded window cannot produce itself.
export function useTurnBackfill(
  relevantEvents: EventPayload[],
  fetchOlder?: (beforeId: string) => Promise<EventPayload[]>,
): Record<string, TurnUsage> {
  const [usage, setUsage] = useState<Record<string, TurnUsage>>({})
  const fetchRef = useRef(fetchOlder)
  fetchRef.current = fetchOlder
  const eventsRef = useRef(relevantEvents)
  eventsRef.current = relevantEvents

  // The window starts on a trigger => every turn in it is complete.
  const firstId = relevantEvents[0]?.id
  const firstTrigger = relevantEvents.findIndex((e) => isTurnTrigger(e.type))
  const fragmentLength = firstTrigger === 0 ? 0 : relevantEvents.length
  // A fragment with no response or accounting cannot carry a chip even once its
  // trigger is known, so there is nothing to fetch for.
  const fragmentHasUsage = firstTrigger === 0
    ? false
    : relevantEvents.some((e) => e.type === 'reason.response' || e.type === 'reason.end')

  useEffect(() => {
    const clear = () => setUsage((prev) => (Object.keys(prev).length ? {} : prev))
    if (!fetchRef.current || !firstId || fragmentLength === 0 || !fragmentHasUsage) {
      clear()
      return
    }
    let cancelled = false
    void (async () => {
      const segment = await collectTurnSegment(firstId, (id) => fetchRef.current!(id))
      if (cancelled) return
      if (!segment) {
        clear()
        return
      }
      const events = eventsRef.current
      const combined = computeTurnUsage([...segment, ...events])
      const base = computeTurnUsage(events)
      const extra: Record<string, TurnUsage> = {}
      for (const [id, totals] of Object.entries(combined)) {
        if (!base[id]) extra[id] = totals
      }
      if (!cancelled) setUsage(extra)
    })()
    return () => {
      cancelled = true
    }
    // fetchOlder is read through a ref: a new callback identity must not refetch
    // a range that is already being walked.
  }, [firstId, fragmentLength, fragmentHasUsage])

  return usage
}
