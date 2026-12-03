// Keeping a scrolled viewport steady when content changes above it.
//
// The unit is a visible block (a row or a folded run), marked in the list with
// data-block-key. A folded run is one block no matter how many events it
// contains, so its key and DOM node survive both a live append and an older
// page being prepended. Anchoring on the block marker therefore stays exact
// through the grouping changes that used to disconnect a row anchor.
//
// Whether the scroll position moved by itself tells us the reader scrolled, so
// a correction never fights them (which matters most on touch, where momentum
// keeps the list moving after the finger lifts).
export interface ScrollAnchor {
  row: Element
  // How to re-resolve the same logical block if React remounts its node.
  selector: string | null
  // The block's distance from the scroller's top edge when captured: the
  // screen offset the anchor holds through every later commit.
  offset: number
  // The scroller's scrollTop at the same moment: a different value now means
  // the reader (or a jump) moved, not the content above the row.
  scrollTop: number
  // Content height when captured: the last-resort correction if the anchored
  // block itself is merged into a new one and cannot be re-resolved.
  scrollHeight: number
  // Reconcile only until then, so a request that never returns cannot pin the
  // view to a stale row forever.
  deadline: number
}

// HOLD_MS bounds one anchor's life. History pages and expansions land in well
// under a second locally; this only guards against a lost response.
const HOLD_MS = 3000

// captureScrollAnchor anchors on the first matching element inside the
// scroller. Talk passes the block selector; the events view still passes its
// row selector.
export function captureScrollAnchor(scroller: HTMLElement | null, selector: string): ScrollAnchor | null {
  if (!scroller) return null
  const rows = scroller.querySelectorAll(selector)
  if (rows.length === 0) return null
  // The events view still anchors on its first row; only the talk list's block
  // markers need the stable-block preference below.
  if (!rows[0].hasAttribute('data-block-key')) return captureElementAnchor(rows[0], scroller)
  // Anchor on the first block the reader can actually see, not on some block
  // far above the viewport. A change anywhere between an off-screen anchor and
  // the viewport (a row re-rendering, a run regrouping) would otherwise move
  // the whole visible list while the anchor itself stayed exact.
  const viewTop = scroller.getBoundingClientRect().top
  let chosen: Element | null = null
  for (const row of rows) {
    if (row.getBoundingClientRect().bottom > viewTop + 1) { chosen = row; break }
  }
  if (!chosen) chosen = rows[rows.length - 1]
  return captureElementAnchor(chosen, scroller)
}

// captureElementAnchor does the same for an element already in hand (a folded
// group's chip, which is not a row marker). It picks whichever key the element
// carries so a later remount can be re-found.
export function captureElementAnchor(row: Element | null, scroller: HTMLElement | null): ScrollAnchor | null {
  if (!scroller || !row) return null
  const blockKey = row.getAttribute('data-block-key')
  const anchorKey = row.getAttribute('data-anchor-key')
  const evtId = row.getAttribute('data-evt-id')
  const id = blockKey ?? anchorKey ?? evtId
  const attr = blockKey ? 'data-block-key' : anchorKey ? 'data-anchor-key' : evtId ? 'data-evt-id' : null
  return {
    row,
    selector: id && attr ? `[${attr}="${CSS.escape(id)}"]` : null,
    offset: row.getBoundingClientRect().top - scroller.getBoundingClientRect().top,
    scrollTop: scroller.scrollTop,
    scrollHeight: scroller.scrollHeight,
    deadline: Date.now() + HOLD_MS,
  }
}

// settleScrollAnchor puts the anchored row back where it was, and reports
// whether the anchor is still worth holding (false once the row is gone or the
// wait expired). Call it after every commit; with nothing changed it costs one
// measurement and writes nothing.
export function settleScrollAnchor(scroller: HTMLElement | null, a: ScrollAnchor): boolean {
  if (!scroller || Date.now() > a.deadline) return false
  // A React remount replaces the node even though the logical block is still
  // on screen; re-resolve it by its key before giving up on the anchor.
  if (!a.row.isConnected) {
    const again = a.selector ? scroller.querySelector(a.selector) : null
    if (!again) {
      // The block was merged/rekeyed away. If the content grew above us and the
      // reader has not moved since capture, add that growth back so the old
      // viewport stays put (a pure prepend has grown the scrollable height by
      // exactly the inserted content).
      if (scroller.scrollTop === a.scrollTop && scroller.scrollHeight > a.scrollHeight) {
        scroller.scrollTop = Math.round(scroller.scrollTop + (scroller.scrollHeight - a.scrollHeight))
      }
      return false
    }
    a.row = again
  }
  const scrollerTop = scroller.getBoundingClientRect().top
  const rowTop = a.row.getBoundingClientRect().top
  const current = scroller.scrollTop
  if (current !== a.scrollTop) {
    // The reader moved. Their position wins: take the row's new offset as the
    // place to hold, instead of pulling them back.
    a.offset = rowTop - scrollerTop
    a.scrollTop = current
    a.scrollHeight = scroller.scrollHeight
    return true
  }
  // Absolute target: the row's content coordinate minus the viewport offset it
  // should keep. Recomputing it (rather than adding a delta) means an earlier
  // correction can never leave a residue that the next one stacks on top of.
  const contentTop = rowTop - scrollerTop + current
  const target = contentTop - a.offset
  if (Math.abs(target - current) >= 0.5) scroller.scrollTop = target
  a.scrollTop = scroller.scrollTop
  a.scrollHeight = scroller.scrollHeight
  return true
}
