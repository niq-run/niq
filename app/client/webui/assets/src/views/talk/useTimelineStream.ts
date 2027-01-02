// One conversation's timeline, as an instance.
//
// The stream, the event list, the paging cursor, the "no more" latch and the
// live-window cap all belong to one subscription. Split view mounts two of
// these, so the panes share nothing: each has its own SSE, its own list and its
// own scroll guard. That is what makes them independent -- no shared scope to
// union, no shared list for one pane to page under the other, no cross-pane
// anchors.
//
// The caller still owns everything around it: which workers a pane watches,
// the composer, the sidebar.
import { useCallback, useEffect, useRef, useState } from 'react'
import { loadEventsBefore } from '../../services/api'
import type { EventPayload } from '../../types'
import { getRoundMeta } from '../../components/talk/talk-utils'
import { isVisibleRow } from './timeline'
import { createStreamFinalizer, isStreamDelta } from './streaming'

// One history page, and the frame size older events are merged in. A single
// 100-row commit spends ~100ms mounting rows and parsing markdown (a visible
// hitch, worse at 120Hz); the scroll anchor holds across the chunks, so the
// reader stays put while history fills in.
const HISTORY_PAGE = 100
const HISTORY_CHUNK = 10
// The first screen only needs enough events to cover the viewport; the view's
// short-timeline backfill pages more in automatically when it does not. Pulling
// a full 100-event page up front made opening a conversation wait for, and
// parse, far more history than is visible.
const INITIAL_HISTORY_PAGE = 40
const EMPTY_EVENTS: EventPayload[] = []

// Round-watchdog bookkeeping: delivered live but never persisted, and never
// worth showing. Keep this in sync with the Go constant.
const WATCHDOG_REQUEST_PREFIX = 'niq_wd_'
export function isWatchdogNoise(evt: EventPayload): boolean {
  return !!evt.request_id && evt.request_id.startsWith(WATCHDOG_REQUEST_PREFIX)
}

// mergeEvents folds incoming events into an existing timeline: dedupe by id,
// then sort by (timestamp, id) so the order is the one the server would have
// sent.
function mergeEvents(existing: EventPayload[], incoming: EventPayload[]): EventPayload[] {
  const seen = new Set(existing.map((e) => e.id))
  const out = existing.slice()
  for (const e of incoming) {
    if (seen.has(e.id)) continue
    seen.add(e.id)
    out.push(e)
  }
  out.sort((a, b) => a.timestamp - b.timestamp || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
  return out
}

export interface TimelineStreamConfig {
  // The stream may open: a project is attached, running, and no management
  // panel covers the view.
  enabled: boolean
  // The project's API base.
  base: string
  // Subscription scope. An empty worker list leaves the filter off entirely,
  // unless workerTypes names worker types to include (the server resolves them
  // to the workers of those types).
  workers: string[]
  workerTypes?: string[]
  roles?: string[]
  trace?: string
  types?: string[]
  exclude?: string[]
  // What the initial history pull and the "load earlier" pager ask for.
  history: { workers: string[]; workerTypes?: string[]; types: string[]; exclude: string[]; roles?: string[]; trace?: string }
  // Identity of the subscription. A change re-subscribes; with keepAcrossScope
  // the loaded timeline survives it (the view filters rows itself) as long as
  // the non-scope part of the key (keepSuffix: response-only, streaming, fold)
  // did not change.
  key: string
  keepAcrossScope?: boolean
  keepSuffix?: string
  // The human's worker id: its transient housekeeping queries are not rows.
  humanId: string
  // Live-window cap: past trimHigh events, cut down to trimLow while the
  // reader is following.
  trimHigh: number
  trimLow: number
  // A reply that ends a turn (no tool calls): the app announces it.
  onTerminalReply?: (evt: EventPayload) => void
  // The rebuilt timeline drops what was selected in it.
  onRebuild?: () => void
  // The most recent send, for the re-pull diagnostic.
  recentSend?: () => { t: number; text: string } | null
}

export interface TimelineStream {
  events: EventPayload[]
  loadMore: () => Promise<boolean>
  hasOlder: boolean
  // True until the first history page for the current subscription has been
  // answered (or the stream failed): the talk view shows its loading dots
  // instead of "no messages yet" while this is set.
  initialLoading: boolean
  // Bumped every time the timeline is rebuilt for a new subscription (a
  // conversation switch, a filter change). The view fades its content in on
  // each bump; the events never remount it, so scroll state survives.
  scopeSeq: number
  // The reader is pinned to the bottom of this timeline.
  setFollowing: (v: boolean) => void
  deliveries: Record<string, string[]>
}

export function useTimelineStream(cfg: TimelineStreamConfig): TimelineStream {
  const [events, setEvents] = useState<EventPayload[]>([])
  const [noMore, setNoMore] = useState(false)
  // Which subscription key's first history page has been settled (answered or
  // failed). Comparing it with the current key during render means a brand-new
  // subscription — including the very first paint before the effect runs — is
  // already "loading": the view's dots appear immediately instead of flashing
  // the "no messages yet" line until an effect has had a chance to run.
  const [loadedKey, setLoadedKey] = useState<string | null>(null)
  // Which subscription key the state's `events`/`noMore` belong to. Reading a
  // changed key before the effect below has rebuilt the list would otherwise
  // hand the previous conversation's events to the new scope for one render
  // and let the scrolling view trigger paging against the old anchor.
  const [eventsKey, setEventsKey] = useState<string | null>(null)
  const [scopeSeq, setScopeSeq] = useState(0)
  const [deliveries, setDeliveries] = useState<Record<string, string[]>>({})
  const eventsRef = useRef<EventPayload[]>([])
  const eventsKeyRef = useRef<string | null>(null)
  const seenRef = useRef<Set<string>>(new Set())
  const noMoreRef = useRef(false)
  const loadingMoreRef = useRef(false)
  // Incremented for every stream subscription (and its cleanup) so an async
  // history page started under one subscription can never merge into another.
  const streamGenRef = useRef(0)
  // Following guards the live-window trim: a trim must never run while the
  // reader is scrolled up, or it would shift their viewport.
  const followingRef = useRef(true)
  // What the current subscription covers, so a change that only adds a
  // conversation can keep the loaded events.
  const scopeRef = useRef({ suffix: '', key: '' })
  // The worker set of the current subscription, to tell a conversation switch
  // from a mere re-render (see scopeSeq).
  const workersRef = useRef('')
  const workersPrimedRef = useRef(false)
  const keyRef = useRef(cfg.key)
  keyRef.current = cfg.key
  const sseOpenAtRef = useRef(0)
  const sseReconnectsRef = useRef(0)
  const sseLastEvtAtRef = useRef(0)
  const deliveriesRef = useRef<Record<string, string[]>>({})
  // The latest config, for callbacks that must stay stable across renders.
  const cfgRef = useRef(cfg)
  cfgRef.current = cfg

  const setFollowing = useCallback((v: boolean) => { followingRef.current = v }, [])
  const markNoMore = useCallback((v: boolean) => {
    noMoreRef.current = v
    setNoMore((prev) => (prev === v ? prev : v))
  }, [])

  // Bound the live list: applied inline in the append commit, so growth and
  // trim are one render and never flash an oversized list. The dropped events
  // are older history still in the store, so the "no older history" latch is
  // cleared to let the reader page them back.
  //
  // The window counts DURABLE events only. Stream deltas (thinking/text deltas)
  // never render as rows: counting them let a long in-flight
  // reply push committed conversation history out of the window, even though
  // the DOM it added was one live block. Deltas of a finalized phase are
  // pruned when the terminal event lands (see the stream handler), so what is
  // left in the list is the live tail's frames plus the durable window.
  const trimLive = useCallback((list: EventPayload[]): EventPayload[] => {
    const { trimHigh, trimLow, key } = cfgRef.current
    if (!followingRef.current || list.length <= trimHigh) return list
    // Only the talk view consumes deltas into live blocks; the events view
    // renders every frame as its own table row, so there they count as durable.
    const talk = key.startsWith('talk-')
    const durableOf = (e: EventPayload) => !talk || !isStreamDelta(e)
    let durable = 0
    for (const e of list) if (durableOf(e)) durable++
    if (durable <= trimHigh) return list
    // Keep roughly trimLow durable events from the tail, then walk back to a
    // visible row so a folded run is never cut in half.
    let keep = 0
    let start = list.length
    while (start > 0 && keep < trimLow) {
      start--
      if (durableOf(list[start])) keep++
    }
    while (start > 0 && !isVisibleRow(list[start])) start--
    if (start <= 0) return list
    markNoMore(false)
    return list.slice(start)
  }, [markNoMore])

  useEffect(() => {
    const conf = cfgRef.current
    if (!conf.enabled) return
    const myKey = conf.key
    const myGen = ++streamGenRef.current

    const params = new URLSearchParams()
    for (const id of conf.workers) params.append('worker', id)
    for (const wt of conf.workerTypes ?? []) params.append('worker_type', wt)
    for (const role of conf.roles ?? []) params.append('role', role)
    if (conf.trace) params.set('trace', conf.trace)
    for (const t of conf.types ?? []) params.append('type', t)
    for (const t of conf.exclude ?? []) params.append('exclude', t)
    const url = conf.base + `/api/stream?${params}`

    // A key change normally clears the timeline immediately: the incoming
    // stream has a different scope, so no stale rows may flash before history
    // arrives. The exception is a change of the worker set alone: the view
    // filters rows by its own worker set, so rows the stream no longer covers
    // are simply not rendered, while keeping them lets the reader keep their
    // scroll position instead of being emptied and refilled.
    // A change of the watched worker set is a conversation switch even when
    // the loaded events are kept across it: the view fades its content in.
    const workersKey = conf.workers.join(',')
    if (!workersPrimedRef.current) {
      // The first subscription is the initial load, not a switch.
      workersPrimedRef.current = true
      workersRef.current = workersKey
    } else if (workersRef.current !== workersKey) {
      workersRef.current = workersKey
      setScopeSeq((n) => n + 1)
    }
    const suffix = conf.keepSuffix ?? ''
    const prev = scopeRef.current
    const kept = !!conf.keepAcrossScope && prev.key.startsWith('talk-') && myKey.startsWith('talk-') && prev.suffix === suffix
    scopeRef.current = { suffix, key: myKey }
    if (!kept) {
      setEvents([])
      eventsRef.current = []
      seenRef.current.clear()
      followingRef.current = true
      setDeliveries({})
      deliveriesRef.current = {}
      cfgRef.current.onRebuild?.()
    }
    // The stream now owns `eventsRef` for this key: mark the state as current
    // for the new key and clear the previous conversation's "no older" latch
    // so the first history page can backfill normally.
    eventsKeyRef.current = myKey
    setEventsKey(myKey)
    markNoMore(false)
    // A re-subscription (e.g. the stream was disabled while a panel was open)
    // starts its history pull over; clearing the key marks it loading until the
    // new watermark is answered.
    setLoadedKey(null)

    // Page backwards from the watermark to fill history. Merged into whatever
    // the live stream already delivered (the watermark event itself arrives
    // this way) instead of wiping: events consumed between connect and this
    // response are newer than the history page and would be lost.
    const loadInitialHistory = async (watermark: string) => {
      if (!watermark) {
        if (keyRef.current === myKey && streamGenRef.current === myGen) setLoadedKey(myKey)
        return
      }
      try {
        const older = (await loadEventsBefore(watermark, INITIAL_HISTORY_PAGE, conf.history)) as EventPayload[]
        if (keyRef.current !== myKey || streamGenRef.current !== myGen) return
        const filtered = older.filter((e) => e.type !== 'event.delivered' && !isWatchdogNoise(e))
        const merged = mergeEvents(eventsRef.current, filtered)
        eventsRef.current = merged
        setEvents(merged)
        // Diagnostic: after a history re-pull (initial load or a reconnect
        // re-fetch), report whether the most recent send is present again.
        const ls = cfgRef.current.recentSend?.()
        if (ls && Date.now() - ls.t < 60_000) {
          const found = merged.some((e) => e.type === 'worker.input' &&
            typeof e.payload?.text === 'string' && (e.payload.text as string).includes(ls.text))
          console.warn(`[stream-diag] re-pull: recent-send=${found ? 'found' : 'MISSING'} sent='${ls.text}' evts=${merged.length}`)
        }
      } catch { /* a failed pull leaves the live timeline as it is */ }
      finally {
        if (keyRef.current === myKey && streamGenRef.current === myGen) setLoadedKey(myKey)
      }
    }

    // The browser's EventSource reconnects on its own only while every attempt
    // gets 200 + text/event-stream. A non-200 (the control-plane proxy's 502
    // while the project restarts, say) fails it for good, so reconnection is
    // driven here: a CLOSED source reconnects on a capped backoff, onopen
    // resets it. The `src !== es` guard drops a stale source's late events.
    let es: EventSource | null = null
    let disposed = false
    let retry = 0
    let retryTimer = 0

    // Housekeeping queries the UI sends while a detail panel is open (the
    // worker contract, a readme) and their replies: never timeline rows.
    const talkStream = myKey.startsWith('talk-')
    const uiQueryIds = new Set<string>()
    const isUiHousekeeping = (evt: EventPayload): boolean => {
      if (evt.worker_id === conf.humanId &&
        (evt.transient === true || evt.type === 'worker.discover' || evt.type === 'worker.readme')) {
        if (evt.request_id) {
          uiQueryIds.add(evt.request_id)
          if (uiQueryIds.size > 200) {
            const oldest = uiQueryIds.values().next().value
            if (oldest) uiQueryIds.delete(oldest)
          }
        }
        return true
      }
      return !!evt.request_id && uiQueryIds.has(evt.request_id)
    }

    // Talk stream: which stream phases have already published their terminal
    // event. Once a trace's thinking phase has a reason.thinking, its
    // thinking_delta frames can never be displayed again (computeStreamingTraces
    // ignores deltas after the terminal); likewise reason.text_delta after
    // reason.response. request.progressed is durable and is not pruned here.
    // Dropping those frames when the terminal lands keeps the timeline (and the
    // per-render scans over it) proportional to durable events instead of
    // session-lifetime delta traffic. Seeded from the current timeline so a
    // kept-across-scope / reconnected subscription keeps the verdict.
    const finalizer = createStreamFinalizer(talkStream ? eventsRef.current : [])

    const connect = () => {
      if (disposed) return
      const src = new EventSource(url)
      es = src
      src.onopen = () => {
        if (disposed || src !== es) return
        retry = 0
        sseOpenAtRef.current = Date.now()
        sseReconnectsRef.current += 1
        // A (re)open is a clean new stream: the watermark re-pull that follows
        // rebuilds the seen set from recent history, so nothing the old
        // connection consumed but never rendered stays swallowed.
        seenRef.current = new Set()
        deliveriesRef.current = {}
        setDeliveries({})
        const ls = cfgRef.current.recentSend?.()
        console.debug(
          `[stream-diag] SSE opened ${url} reconnect#${sseReconnectsRef.current}` +
            (ls ? ` (${Math.round((Date.now() - ls.t) / 1000)}s since last send)` : ''),
        )
      }
      src.onerror = () => {
        if (disposed || src !== es) return
        if (keyRef.current === myKey) {
          setLoadedKey(myKey)
          const now = Date.now()
          const ls = cfgRef.current.recentSend?.()
          const rsName = src.readyState === 1 ? 'OPEN' : src.readyState === 2 ? 'CLOSED' : 'CONNECTING'
          const up = sseOpenAtRef.current ? `${Math.round((now - sseOpenAtRef.current) / 1000)}s up` : '0s up'
          const sinceEvt = sseLastEvtAtRef.current
            ? `${Math.round((now - sseLastEvtAtRef.current) / 1000)}s since last event`
            : 'no event yet'
          const sinceSend = ls ? `${Math.round((now - ls.t) / 1000)}s since last send ("${ls.text}")` : 'no recent send'
          console.warn(
            `[stream-diag] SSE ERROR at ${new Date().toISOString()} readyState=${rsName}(${src.readyState}) ${up}, ${sinceEvt}, ${sinceSend}, reconnect#${sseReconnectsRef.current}`,
          )
        }
        if (src.readyState === EventSource.CLOSED) {
          src.close()
          if (es === src) es = null
          const delay = Math.min(30_000, 1000 * 2 ** Math.min(retry, 5))
          retry += 1
          retryTimer = window.setTimeout(connect, delay)
        }
      }
      const recordLiveEvent = () => { sseLastEvtAtRef.current = Date.now() }
      const onWatermark = (e: MessageEvent) => loadInitialHistory(e.data as string)
      src.addEventListener('watermark', onWatermark)
      src.onmessage = (msg) => {
        if (src !== es) return
        recordLiveEvent()
        const evt = JSON.parse(msg.data) as EventPayload
        if (evt.type === 'event.delivered') {
          const eventId = evt.payload?.event_id as string | undefined
          const recipients = evt.payload?.recipients as string[] | undefined
          if (eventId && recipients) {
            const prev = deliveriesRef.current[eventId]
            if (prev && prev.length === recipients.length && prev.every((v, i) => v === recipients[i])) return
            deliveriesRef.current = { ...deliveriesRef.current, [eventId]: recipients }
            setDeliveries(deliveriesRef.current)
          }
          return
        }
        if (seenRef.current.has(evt.id)) return
        if (talkStream && isUiHousekeeping(evt)) return
        if (isWatchdogNoise(evt)) return
        // Talk stream: a delta whose phase already finalized can never render;
        // drop it on arrival and remember its id so redelivery stays ignored.
        if (talkStream && finalizer.isDeadDelta(evt)) {
          seenRef.current.add(evt.id)
          return
        }
        // In-order delivery is the common case: append without the full sort.
        // Only a genuinely out-of-order event falls back to mergeEvents.
        const before = eventsRef.current
        const last = before[before.length - 1]
        const inOrder = !!last && (
          evt.timestamp > last.timestamp ||
          (evt.timestamp === last.timestamp && evt.id > last.id)
        )
        let next: EventPayload[]
        if (inOrder) {
          next = before.concat([evt])
          seenRef.current.add(evt.id)
        } else {
          next = mergeEvents(before, [evt])
          seenRef.current = new Set(next.map((e) => e.id))
        }
        // A terminal event retires the deltas that built its live block: drop
        // them from the same commit (no second render, no visual change — the
        // terminal payload carries the committed content).
        if (talkStream && finalizer.finalizeFrom(evt)) {
          next = next.filter((e) => !finalizer.isDeadDelta(e))
        }
        const trimmed = trimLive(next)
        if (trimmed !== next) {
          next = trimmed
          seenRef.current = new Set(next.map((e) => e.id))
        }
        eventsRef.current = next
        setEvents(next)
        // A response with no tool calls is the model saying "this turn is
        // done": announce it.
        if (evt.type === 'reason.response' && (getRoundMeta(evt)?.toolCalls ?? 0) === 0) {
          cfgRef.current.onTerminalReply?.(evt)
        }
      }
    }

    connect()

    return () => {
      disposed = true
      if (streamGenRef.current === myGen) streamGenRef.current++
      window.clearTimeout(retryTimer)
      if (es) es.close()
    }
    // The key encodes the scope and every filter that changes the subscription;
    // base and enabled are the rest. Other config fields are read at run time.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cfg.key, cfg.enabled, cfg.base, markNoMore, trimLive])

  // Pull one older page. The caller (the scrolling view) holds its own anchor
  // across the chunks.
  const loadMore = useCallback(async (): Promise<boolean> => {
    if (loadingMoreRef.current || noMoreRef.current) return false
    // The scope may have changed during the render that triggered paging:
    // never page the previous conversation's anchor with the new scope's
    // history filter. The effect below replaces events and bumps the gen.
    const myKey = keyRef.current
    const myGen = streamGenRef.current
    if (eventsKeyRef.current !== myKey) return false
    const oldest = eventsRef.current[0]?.id
    if (!oldest) return false
    const history = cfgRef.current.history
    loadingMoreRef.current = true
    try {
      const older = (await loadEventsBefore(oldest, HISTORY_PAGE, history)) as EventPayload[]
      if (keyRef.current !== myKey || streamGenRef.current !== myGen) return false
      // Fewer than a full page means the store has nothing older that matches.
      if (older.length < HISTORY_PAGE) markNoMore(true)
      const filtered = older.filter((e) => e.type !== 'event.delivered')
      if (filtered.length === 0) {
        // Nothing visible merged, so `oldest` will not advance and the next
        // call would fetch this same page forever: this is the end.
        markNoMore(true)
        return false
      }
      for (let i = 0; i < filtered.length; i += HISTORY_CHUNK) {
        if (keyRef.current !== myKey || streamGenRef.current !== myGen) return false
        const chunk = filtered.slice(i, i + HISTORY_CHUNK)
        const merged = mergeEvents(eventsRef.current, chunk)
        eventsRef.current = merged
        setEvents(merged)
        if (i + HISTORY_CHUNK < filtered.length) {
          // Let the browser paint this chunk before the next commit.
          await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))
        }
      }
      return true
    } catch {
      return false
    } finally {
      loadingMoreRef.current = false
    }
  }, [markNoMore])

  const initialLoading = cfg.enabled && loadedKey !== cfg.key
  const eventsForScope = eventsKey === cfg.key ? events : EMPTY_EVENTS
  return { events: eventsForScope, loadMore, hasOlder: eventsKey === cfg.key && !noMore, initialLoading, scopeSeq, setFollowing, deliveries }
}
