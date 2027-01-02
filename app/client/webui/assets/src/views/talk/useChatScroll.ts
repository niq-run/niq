// useChatScroll owns the scroll container and everything that drives it: the
// follow-to-bottom switch, the mount pin, the follow loop, pagination (one
// page per deliberate gesture + nearTop prefetch) with its prepend anchor, and
// the jump-to-bottom / jump-to-event helpers. Extracted from TalkView so the
// main component is about rendering.
//
// The switch is purely geometric: the reader is either within AT_BOTTOM_PX of
// the end (follow new content, no jump button) or above it (reading history,
// button shown). One threshold, no direction test — "am I near the bottom"
// answers both questions the old gesture bookkeeping tried to infer.
import { useRef, useEffect, useLayoutEffect, useCallback, useState } from 'react'
import type { EventPayload } from '../../types'
import { applyScrollRestore, captureScrollAnchor, settleScrollAnchor, type ScrollAnchor, type ScrollRestore } from './scrollAnchor'
import { STREAM_LAYOUT_EVENT } from '../../services/streamSweep'

// NEAR_TOP_PX caps the prefetch distance. It is scaled down to a third of the
// viewport: a flat 480px is most of a phone's height, so the smallest flick
// already paged history in.
const NEAR_TOP_PX = 480
// A collapsed timeline can fit the viewport even after several history pages.
// Fill a couple of pages automatically on a fresh scope so the first screen is
// not left with only the initial 40-event probe; once the cap is reached the
// explicit top control takes over for further pages.
const INITIAL_AUTO_FILL_PAGES = 2

// nearTopPx is how close to the top the next page is pulled in. Exported so the
// events list uses the same distance.
export function nearTopPx(el: HTMLElement): number {
  return Math.min(NEAR_TOP_PX, Math.round(el.clientHeight / 3))
}

// AT_BOTTOM_PX is "the reader is at the end", in px. Sub-pixel layout leaves
// scrollTop a fraction short of the maximum, so it is a window rather than 0.
export const AT_BOTTOM_PX = 48

// The scroller's class, exported so the rows can find it without a prop chain
// (they anchor a folded row against it). One definition, no string drift.
export const TALK_SCROLL_CLASS = 'talk-scroll'

export function useChatScroll({ relevantEvents, events, onLoadMore, hasOlder = true, scrollToBottomSignal, pinToLatestSignal, onFollowChange, scopeSeq = 0, restoreScroll }: {
  relevantEvents: EventPayload[]
  events: EventPayload[]
  onLoadMore?: () => void | Promise<boolean>
  hasOlder?: boolean
  scrollToBottomSignal?: number
  // A forced "show the newest content" request from a split action (unlike
  // scrollToBottomSignal, this re-pins even a reader who was scrolled up).
  pinToLatestSignal?: number
  onFollowChange?: (following: boolean) => void
  scopeSeq?: number
  // Initial reading position for a remounted pane (single -> split); applied
  // before paint and starts in a scrolled-up, non-following state.
  restoreScroll?: ScrollRestore | null
}) {
  const initialRestoreRef = useRef<ScrollRestore | null>(restoreScroll ?? null)
  const restoringInitially = !!initialRestoreRef.current
  const scrollRef = useRef<HTMLDivElement>(null)
  // The single content wrapper inside the scroller. Observing it (together
  // with the scroller itself) replaces a per-frame rAF size poll, so an idle
  // conversation schedules no work at all while still catching streaming
  // growth, image/font reflows and input-box viewport changes.
  const contentRef = useRef<HTMLDivElement>(null)
  const atBottomRef = useRef(!restoringInitially)
  // App caps the live window (a big top-trim) on an append while the reader is
  // following. Refilling that history immediately would undo the trim and push
  // the list straight back over the same threshold, so the automatic backfill
  // stays off until the reader deliberately scrolls up.
  const trimSuppressRef = useRef(false)
  // The reader has moved away from the bottom on purpose since the last time
  // they were there. Until they come back, history arriving above must not
  // pin them (the same prepend that should keep a fresh view at its tail must
  // not drag someone who is reading).
  const userMovedRef = useRef(false)
  // Measured on the SHARED list, not this view's filtered rows: a trim drops
  // the oldest events, which may leave one pane's rows untouched while another
  // pane's window was what kept the list long. Every pane must see it, or the
  // pane that was unaffected keeps backfilling what the trim just dropped and
  // the two ping-pong.
  const prevEventsLenRef = useRef(events.length)
  const prevEventsLastRef = useRef(events[events.length - 1]?.id)
  const lastScrollTopRef = useRef(0)
  // While the container scrolls itself (smooth jump to bottom / to an event),
  // the scroll events it produces must not be read as the reader moving.
  const programmaticUntilRef = useRef(0)
  const manualRef = useRef(false)
  const manualTimerRef = useRef(0)
  // History paging is one page per deliberate gesture. Once a page is pulled
  // (auto near-top or manual button), paging holds until a NEW upward gesture
  // starts after the request has settled: momentum/scroll events caused by
  // the prepend or by the gesture that started the load cannot chain another
  // page, and the view stays anchored while the page is on its way. The
  // gesture counter is absorbed when a request settles, so gestures that began
  // while loading never re-arm paging.
  const autoPagingHeldRef = useRef(false)
  const manualSeqRef = useRef(0)
  const holdManualSeqRef = useRef(0)
  const loadingRef = useRef(false)
  // Initial short-timeline auto-fill: a fresh scope may pull a couple of pages
  // while the collapsed timeline still fits; a manual load or a scope change
  // ends/resets it.
  const autoFillPagesRef = useRef(0)
  const autoFillActiveRef = useRef(true)
  const markManual = useCallback(() => {
    manualRef.current = true
    manualSeqRef.current++
    window.clearTimeout(manualTimerRef.current)
    manualTimerRef.current = window.setTimeout(() => { manualRef.current = false }, 400)
  }, [])
  const onFollowChangeRef = useRef(onFollowChange)
  onFollowChangeRef.current = onFollowChange
  const [atBottom, setAtBottom] = useState(!restoringInitially)
  // Unread marker for the jump-to-bottom button: set when a new timeline tail
  // lands while the reader is scrolled up, cleared the moment they return to
  // the bottom (following again). A boolean is enough — the button only needs
  // to say "new messages below", not how many.
  const [unread, setUnread] = useState(false)
  // One writer for the switch. The owner is told every time (cheap, and it
  // keeps App's trim gate in sync across view switches); the ref/state only
  // move when the value actually changes, so scrolling stays render-free.
  const setFollow = useCallback((v: boolean) => {
    onFollowChangeRef.current?.(v)
    if (v) setUnread(false)
    if (atBottomRef.current === v) return
    atBottomRef.current = v
    setAtBottom(v)
  }, [])
  const isAtEnd = (el: HTMLElement) => el.scrollHeight - el.scrollTop - el.clientHeight <= AT_BOTTOM_PX
  const snapToBottomNow = () => {
    const sc = scrollRef.current
    if (!sc) return
    prependAnchorRef.current = null
    sc.scrollTop = sc.scrollHeight
    lastScrollTopRef.current = sc.scrollTop
  }
  // The one place that moves the view to the tail while following. The scroll
  // position is ALWAYS pinned directly to the real bottom; smooth streaming
  // movement comes from StreamingText easing the new content's height, not
  // from delaying scrollTop. Any layout jump (scope rebuild, history, resize)
  // therefore lands at the true bottom immediately.
  const pinIfFollowing = useCallback(() => {
    const el = scrollRef.current
    if (!el) return
    if (!atBottomRef.current || manualRef.current) {
      setFollow(isAtEnd(el))
      return
    }
    el.scrollTop = el.scrollHeight
    lastScrollTopRef.current = el.scrollTop
    setFollow(true)
  }, [setFollow])

  // Instant tail jump: the send signal and the mount pin both want "be at the
  // newest row now", without an animation to read scroll events from.
  const jumpToBottom = useCallback(() => {
    setFollow(true)
    userMovedRef.current = false
    prependAnchorRef.current = null
    const el = scrollRef.current
    if (!el) return
    el.scrollTop = el.scrollHeight
    lastScrollTopRef.current = el.scrollTop
  }, [setFollow])

  const lastScrollSignal = useRef(scrollToBottomSignal)
  useEffect(() => {
    // Only a real signal jumps: a caller that hands the pulse to the shown
    // view alone passes undefined to the hidden ones, and that must not read
    // as "a new signal" (it would pin a hidden conversation to its tail).
    if (scrollToBottomSignal === undefined) return
    // The signal appears for the first time (this view was hidden when it was
    // sent): adopt it quietly. Jumping here is what made activating a pane
    // scroll it to the bottom on its own.
    if (lastScrollSignal.current === undefined) { lastScrollSignal.current = scrollToBottomSignal; return }
    if (scrollToBottomSignal === lastScrollSignal.current) return
    lastScrollSignal.current = scrollToBottomSignal
    // Sending a message only re-pins a reader who is already at the tail. A
    // reader scrolled up is reading earlier output, and yanking them to the
    // bottom on send would lose their place for no gain: their sent message is
    // not something they need to see arrive.
    if (!atBottomRef.current) return
    jumpToBottom()
  }, [scrollToBottomSignal, jumpToBottom])

  // Mount pin: land at the newest row before the first paint, unless this
  // pane was remounted to preserve a scrolled-up reading position (split open).
  useLayoutEffect(() => {
    const restore = initialRestoreRef.current
    const el = scrollRef.current
    if (restore && el) {
      applyScrollRestore(el, restore)
      lastScrollTopRef.current = el.scrollTop
      userMovedRef.current = true
      return
    }
    jumpToBottom()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Pre-paint pin: a commit that APPENDS to the timeline is pinned before the
  // browser paints, so the tail never shows a one-frame "kick then settle".
  //
  // A prepend (a history page another pane is driving) must not pin: the
  // reader is not being shown new content, the list just grew above them, and pinning would drag anyone within the at-bottom
  // window back down on every page -- the list that "scrolls itself" while you
  // try to read. The anchor keeps a prepend in place; the tail id tells the two
  // apart.
  const pinnedTailRef = useRef<string | undefined>(undefined)
  // Which timeline tail we last saw, independent of the pin bookkeeping: a
  // change while the reader is scrolled up is a new activity/message below.
  const prevRelevantTailRef = useRef<string | undefined>(undefined)
  const scrollScopeRef = useRef(scopeSeq)
  // A rebuilt timeline (scope/filter switch, initial history, any empty →
  // populated transition) is a replacement, not streaming growth: the next
  // non-empty snapshot must land at the bottom in one pre-paint step. Gliding
  // from the old/zero scrollTop across a rebuilt list is what made a switch
  // look like it jumped to the top and then crawled down forever.
  const scopeSnapRef = useRef(!restoringInitially)
  // On a restored mount the first snapshot is the existing timeline, not an
  // empty -> populated rebuild; initializing the count avoids re-marking it as
  // a scope snap and overriding the restored reading position.
  const prevRelevantCountRef = useRef(restoringInitially ? relevantEvents.length : 0)
  // Switching conversations resets the unread marker and forgets the old tail,
  // so the first event of the newly scoped timeline is never read as unread.
  useLayoutEffect(() => {
    if (scrollScopeRef.current === scopeSeq) return
    scrollScopeRef.current = scopeSeq
    prevRelevantTailRef.current = undefined
    pinnedTailRef.current = undefined
    prevRelevantCountRef.current = 0
    scopeSnapRef.current = true
    userMovedRef.current = false
    manualRef.current = false
    autoPagingHeldRef.current = false
    autoFillPagesRef.current = 0
    autoFillActiveRef.current = true
    holdManualSeqRef.current = manualSeqRef.current
    prependAnchorRef.current = null
    setManualLoad(false)
    setFollow(true)
    setUnread(false)
  }, [scopeSeq, setFollow])
  useLayoutEffect(() => {
    const tail = relevantEvents[relevantEvents.length - 1]?.id
    // Empty → non-empty is a fresh timeline render, even without a scope bump
    // (a response-only / fold toggle clears and refills the same subscription).
    if (tail !== undefined && prevRelevantCountRef.current === 0) scopeSnapRef.current = true
    prevRelevantCountRef.current = relevantEvents.length
    if (scopeSnapRef.current) {
      // Land instantly at the real bottom, before the browser paints. While
      // the new timeline is still empty keep the flag pending so its first
      // history/live snapshot snaps too.
      snapToBottomNow()
      prevRelevantTailRef.current = tail
      pinnedTailRef.current = tail
      if (tail !== undefined) scopeSnapRef.current = false
      return
    }
    const prevTail = prevRelevantTailRef.current
    prevRelevantTailRef.current = tail
    const appended = tail !== pinnedTailRef.current
    pinnedTailRef.current = tail
    // A new tail (not the first snapshot of a scope) while the reader is away
    // from the bottom means something new arrived below.
    if (tail !== undefined && prevTail !== undefined && tail !== prevTail && !atBottomRef.current) {
      setUnread(true)
    }
    if (appended || !userMovedRef.current) pinIfFollowing()
    // Still re-read the distance either way, which keeps the jump-to-bottom
    // button honest when a block grew after the scroll settled.
    else if (scrollRef.current) setFollow(isAtEnd(scrollRef.current))
  }, [relevantEvents, events, pinIfFollowing, setFollow])

  // Follow-to-bottom for layout changes that happen outside a React commit:
  // an image finishing decode, a font swapping in, the input box growing under
  // the scroller. Commits are already pinned by the layout effect; this only
  // runs when a ResizeObserver says the scroller or its content actually
  // changed size, so an idle conversation has no timer/rAF loop at all.
  const sizeObserverRef = useRef<ResizeObserver | null>(null)
  const sizeObserverElRef = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const sc = scrollRef.current
    if (!sc) return
    if (sizeObserverRef.current && sizeObserverElRef.current === sc) return
    sizeObserverRef.current?.disconnect()
    sizeObserverRef.current = null
    sizeObserverElRef.current = sc
    if (typeof ResizeObserver === 'undefined') return
    let lastHeight = sc.scrollHeight
    let lastClient = sc.clientHeight
    let lastTail = pinnedTailRef.current
    const check = () => {
      const el = scrollRef.current
      if (!el) return
      // Both boxes: content growth (streaming) and viewport changes (the input
      // box growing under focus, a window resize) move the bottom, and only the
      // former shows up in scrollHeight. Missing the second is what let a click
      // into the input nudge the conversation.
      const height = el.scrollHeight
      const client = el.clientHeight
      if (height === lastHeight && client === lastClient) return
      // Growth above the tail (a history page, the backfill another pane is
      // driving) is not new content at the end: pinning would drag a reader who
      // is only a few pixels up back to the bottom on every page. The anchor
      // holds their row instead.
      const prepended = height > lastHeight && pinnedTailRef.current === lastTail
      lastHeight = height
      lastClient = client
      lastTail = pinnedTailRef.current
      // A pending history anchor must also absorb layout changes that arrive
      // outside a React commit — a lazily loaded code highlighter, diagram or
      // image above the reader finishing after the page merged. The commit
      // layout effect already ran for the page itself; without this the late
      // growth above the anchor would shift the rows the reader is looking at.
      const pendingAnchor = prependAnchorRef.current
      if (pendingAnchor && !settleScrollAnchor(el, pendingAnchor)) prependAnchorRef.current = null
      if (!prepended || !userMovedRef.current) pinIfFollowing()
    }
    const ro = new ResizeObserver(check)
    ro.observe(sc)
    if (contentRef.current) ro.observe(contentRef.current)
    sizeObserverRef.current = ro
  })
  useEffect(() => () => {
    sizeObserverRef.current?.disconnect()
    sizeObserverRef.current = null
    sizeObserverElRef.current = null
  }, [])

  const loadMoreRef = useRef(onLoadMore)
  loadMoreRef.current = onLoadMore
  // Read inside the stable scroll/wheel callbacks: when the store is exhausted
  // they must stop asking instead of re-entering the loader on every tick.
  const hasOlderRef = useRef(hasOlder)
  hasOlderRef.current = hasOlder

  // The row the reader is looking at, held across a history prepend (and across
  // the live appends that race it). See scrollAnchor.ts for why the anchor is a
  // row rather than a scrollHeight snapshot.
  const prependAnchorRef = useRef<ScrollAnchor | null>(null)
  const captureTopAnchor = (force = false) => {
    // A manual page can start from a short (fitted) timeline where the follow
    // switch says "at bottom" even though the reader clicked/wheeled at the
    // top; that case still needs the anchor.
    if (!force && atBottomRef.current) return
    prependAnchorRef.current = captureScrollAnchor(scrollRef.current, '[data-block-key]')
  }

  // User-initiated paging: a folded timeline can be one row tall, leaving no
  // scrollbar to trigger the over-scroll path. The button/wheel calls this
  // directly and bypasses the one-page-per-gesture automatic latch.
  const [loadingEarlier, setLoadingEarlier] = useState(false)
  const [manualLoad, setManualLoad] = useState(false)
  // Whether the rendered timeline holds any visible block at all. "No blocks"
  // is the honest test for "nothing to show": a timeline can be non-empty and
  // still render nothing (response-only mode hiding a purely process-shaped
  // window, a window of kept-but-invisible lifecycle events), and paging a
  // blank list is what used to pop the "load earlier" control onto an empty
  // conversation. Measured after each commit in a layout effect, so the view
  // learns it before paint instead of flashing an empty state.
  const [hasBlocks, setHasBlocks] = useState(false)
  // Remember the first block element: while it stays connected the timeline
  // still has blocks, so a commit only needs to query the DOM when that block
  // was removed (or none has been seen yet).
  const firstBlockRef = useRef<Element | null>(null)
  const loadEarlier = useCallback(async (): Promise<boolean> => {
    if (loadingRef.current || !loadMoreRef.current || !hasOlderRef.current) return false
    // An explicit request takes over from the initial auto-fill: each manual
    // click should load exactly one page, not chain through the remaining
    // automatic pages.
    autoFillActiveRef.current = false
    loadingRef.current = true
    autoPagingHeldRef.current = true
    holdManualSeqRef.current = manualSeqRef.current
    setLoadingEarlier(true)
    captureTopAnchor(true)
    try {
      // onLoadMore resolves true only when it actually merged a page, so callers
      // (the header prev/next) can page until an older row exists or the store
      // ends. A void/Promise<void> provider just reports false.
      const loaded = (await loadMoreRef.current()) === true
      if (!loaded) autoPagingHeldRef.current = false
      return loaded
    } finally {
      loadingRef.current = false
      holdManualSeqRef.current = manualSeqRef.current
      setLoadingEarlier(false)
    }
  }, [])

  // One rule for paging history: pull the next page when the top of the
  // timeline is within nearTopPx() of the viewport. A timeline shorter than the
  // screen has scrollTop 0, so the same condition covers it. One page per
  // deliberate gesture: once a load starts, automatic paging is held until the
  // request settles and the reader makes a fresh gesture, so slow responses
  // cannot chain pages or drag the viewport around.
  const maybeLoadMore = () => {
    const sc = scrollRef.current
    // A scope transition (empty events while the new history loads) can fire a
    // scroll event when the old content is removed. Paging an empty timeline
    // has no anchor; arming the one-page hold here would latch it and keep the
    // newly arrived first page from auto-backfilling.
    if (!sc || !loadMoreRef.current || loadingRef.current || !hasOlderRef.current || events.length === 0) return
    // A trim just dropped history on purpose; do not immediately page it back.
    // The exception is a trimmed window that does not even fill the screen (a
    // run that folds to one chip): leaving it that way would show blank space
    // and offer no scrollbar to page history back in.
    if (trimSuppressRef.current && sc.scrollHeight > sc.clientHeight + 1) return
    const fits = sc.scrollHeight <= sc.clientHeight + 1
    const nearTop = sc.scrollTop <= nearTopPx(sc)
    const initialFill = fits && autoFillActiveRef.current
    const canAutoFill = initialFill && autoFillPagesRef.current < INITIAL_AUTO_FILL_PAGES
    // A fitted timeline has no scrollbar to make a fresh gesture: auto-fill
    // its first couple of pages, then leave the explicit top control for the
    // rest instead of latching the one-page hold.
    if (initialFill && !canAutoFill) return
    if (autoPagingHeldRef.current && !canAutoFill) return
    if (!nearTop) return
    loadingRef.current = true
    autoPagingHeldRef.current = true
    if (canAutoFill) autoFillPagesRef.current += 1
    else autoFillActiveRef.current = false
    holdManualSeqRef.current = manualSeqRef.current
    setLoadingEarlier(true)
    captureTopAnchor()
    const result = loadMoreRef.current()
    // Do NOT auto-chain another page here: the hold stays latched until a
    // fresh reader gesture, and the loading indicator is cleared as soon as
    // the request settles (the loadingEarlier state update re-runs this layout
    // effect, where the hold branch can offer the manual control if needed).
    // A request that loaded nothing (empty/stale timeline, scope switched) did
    // not consume the gesture, so release the hold instead of latching it.
    void Promise.resolve(result).then((loaded) => {
      if (!loaded) autoPagingHeldRef.current = false
    }).finally(() => {
      loadingRef.current = false
      holdManualSeqRef.current = manualSeqRef.current
      setLoadingEarlier(false)
    })
  }
  const maybeLoadMoreRef = useRef(maybeLoadMore)
  maybeLoadMoreRef.current = maybeLoadMore

  const handleScroll = useCallback(() => {
    const el = scrollRef.current
    if (!el) return
    const curTop = el.scrollTop
    const prevTop = lastScrollTopRef.current
    const movedUp = curTop < prevTop - 1
    const atEnd = isAtEnd(el)
    // A genuine upward movement is the reader asking for history, so the
    // backfill may resume; the cap's own clamp/pin lands at the bottom and is
    // not such a gesture.
    // A real gesture upward (the wheel/pointer marks) counts as moving away;
    // a clamp or a programmatic jump does not. Back at the bottom, the reader
    // is following again and history may pin them.
    if (movedUp && manualRef.current) {
      userMovedRef.current = true
      // Only a fresh upward gesture (started after the previous page settled)
      // re-arms automatic paging; momentum and taps leave the hold latched.
      if (autoPagingHeldRef.current && manualSeqRef.current > holdManualSeqRef.current) {
        autoPagingHeldRef.current = false
      }
    }
    if (atEnd) userMovedRef.current = false
    if (movedUp && !atEnd) {
      // A genuine upward gesture re-opens paging after a trim suppressed it.
      // The per-gesture hold is cleared in markManual (only for a NEW gesture
      // after loading settled).
      trimSuppressRef.current = false
    }
    lastScrollTopRef.current = curTop
    // Absorb the reader's own movement into the anchor as it happens, so a
    // page that lands mid-gesture (touch momentum especially) is still measured
    // against the position they just came to.
    const anchor = prependAnchorRef.current
    if (anchor && !settleScrollAnchor(el, anchor)) prependAnchorRef.current = null
    // A self-driven smooth scroll (button, quote jump) fires scroll events too;
    // the flag is already set for it, so ignore them until it lands.
    if (Date.now() >= programmaticUntilRef.current) {
      if (atEnd) {
        setFollow(true)
      } else if (movedUp || manualRef.current) {
        // Reader-driven upward/downward movement away from the bottom.
        setFollow(false)
      } else if (atBottomRef.current) {
        // We were still following, but the scroll event from our own pin (or
        // a layout reflow such as opening split view / a late font swap) can
        // arrive after the content grew past the written scrollTop. That is
        // not the reader leaving the bottom: re-pin instead of silently
        // dropping follow and leaving a permanent gap.
        el.scrollTop = el.scrollHeight
        lastScrollTopRef.current = el.scrollTop
        setFollow(true)
      } else {
        setFollow(false)
      }
    }
    maybeLoadMoreRef.current?.()
  }, [])

  const scrollToBottom = useCallback(() => {
    setFollow(true)
    // Re-following clears the history-reading latch so an in-flight prepend
    // keeps the view at the tail instead of leaving it hanging above the new
    // bottom once the smooth scroll lands.
    userMovedRef.current = false
    prependAnchorRef.current = null
    programmaticUntilRef.current = Date.now() + 600
    const el = scrollRef.current
    if (el) el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
  }, [setFollow])

  // Explicit "open this pane at the latest" pulse (split action on the
  // jump-to-bottom button): force the tail even if this pane was scrolled up.
  const lastPinSignal = useRef(pinToLatestSignal)
  useEffect(() => {
    if (pinToLatestSignal === undefined) return
    if (lastPinSignal.current === undefined) { lastPinSignal.current = pinToLatestSignal; return }
    if (pinToLatestSignal === lastPinSignal.current) return
    lastPinSignal.current = pinToLatestSignal
    scrollToBottom()
  }, [pinToLatestSignal, scrollToBottom])

  // deactivateFollow turns follow-to-bottom off, so a reader who toggles a block
  // (which changes the timeline height under them) is not yanked to the bottom by
  // the follow loop repinning; they re-follow by scrolling back down.
  const deactivateFollow = useCallback(() => setFollow(false), [setFollow])

  // gap is the breathing room left above the target. A quote jump lands on
  // the event row; reply back-to-top passes a descendant selector (the
  // response card itself) so the quoted trigger above it stays out of view,
  // with a few pixels of breathing room above the card.
  const scrollToEvent = useCallback((evtId: string, gap = 12, selector?: string) => {
    const el = scrollRef.current
    if (!el) return
    const root = el.querySelector(`[data-evt-id="${CSS.escape(evtId)}"]`) as HTMLElement | null
    const target = (selector && root?.querySelector(selector) as HTMLElement | null) || root
    if (!target) return
    const top = target.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop - gap
    // Jumping to a row that is effectively the last one is still "at the end";
    // stopping follow there would leave the jump button showing.
    setFollow(top >= el.scrollHeight - el.clientHeight - AT_BOTTOM_PX)
    programmaticUntilRef.current = Date.now() + 600
    el.scrollTo({ top, behavior: 'smooth' })
  }, [setFollow])

  // Reconcile the prepend anchor after every commit rather than on a guessed
  // one: a live append leaves the anchor row untouched (nothing to do), and the
  // history page moves it exactly once, when it lands. Until then the anchor is
  // kept; once it has done its job it is dropped.
  useLayoutEffect(() => {
    const a = prependAnchorRef.current
    if (a && !settleScrollAnchor(scrollRef.current, a)) prependAnchorRef.current = null
  })

  // The live-window cap trims history off the top while the reader follows: the
  // array shrinks but still ends on the same newest event. Note that so the
  // backfill below does not immediately refill what the cap just dropped.
  useLayoutEffect(() => {
    const len = events.length
    const last = events[len - 1]?.id
    if (len === 0) {
      trimSuppressRef.current = false
      autoFillPagesRef.current = 0
      autoFillActiveRef.current = true
    } else if (len < prevEventsLenRef.current && last === prevEventsLastRef.current) trimSuppressRef.current = true
    prevEventsLenRef.current = len
    prevEventsLastRef.current = last
  })

  // Then re-evaluate the top of the timeline: a live append, a landed page or a
  // collapsed block can all move it into or out of the zone, and a timeline
  // shorter than the screen never scrolls at all. Ordered after the anchor so a
  // pending prepend is settled before a new one is captured.
  useLayoutEffect(() => {
    const sc = scrollRef.current
    if (sc) {
      const fits = sc.scrollHeight <= sc.clientHeight + 1
      const blocks = sc.querySelector('[data-block-key]') !== null
      setManualLoad(fits && blocks)
    }
    if (events.length > 0) maybeLoadMoreRef.current?.()
  })

  // Measure the rendered timeline after every commit. A layout effect, so the
  // answer lands before paint: a conversation that turns out to have nothing
  // visible shows its empty state immediately instead of a blank list frame.
  useLayoutEffect(() => {
    const sc = scrollRef.current
    if (!sc) return
    let any: boolean
    if (firstBlockRef.current && firstBlockRef.current.isConnected && sc.contains(firstBlockRef.current)) {
      any = true
    } else {
      firstBlockRef.current = sc.querySelector('[data-block-key]')
      any = firstBlockRef.current !== null
    }
    setHasBlocks((prev) => (prev === any ? prev : any))
  })

  // StreamingText eases new content height and fires this event in the same
  // task as each height write. Pinning here (before paint) keeps the bottom
  // edge locked while the content grows smoothly; a reader who scrolled up is
  // left untouched and just re-evaluates the follow state.
  useEffect(() => {
    const el = scrollRef.current
    if (!el) return
    const onStreamLayout = (e: Event) => {
      if (atBottomRef.current && !manualRef.current) {
        // A height-growth emitter tells us its delta: advancing scrollTop by
        // that exact amount keeps the bottom pinned without a synchronous
        // scrollHeight read after every per-frame height write. Events without
        // a delta (a commit settling, a replacement) still pin to the real end.
        const growth = (e as CustomEvent<number | undefined>).detail
        if (typeof growth === 'number' && growth > 0) {
          const next = lastScrollTopRef.current + growth
          el.scrollTop = next
          lastScrollTopRef.current = next
        } else {
          el.scrollTop = el.scrollHeight
          lastScrollTopRef.current = el.scrollTop
        }
      } else {
        setFollow(isAtEnd(el))
      }
    }
    el.addEventListener(STREAM_LAYOUT_EVENT, onStreamLayout)
    return () => el.removeEventListener(STREAM_LAYOUT_EVENT, onStreamLayout)
  }, [setFollow])

  return { scrollRef, contentRef, atBottom, unread, hasBlocks, handleScroll, markManual, scrollToBottom, deactivateFollow, scrollToEvent, loadEarlier, loadingEarlier, manualLoad }
}

