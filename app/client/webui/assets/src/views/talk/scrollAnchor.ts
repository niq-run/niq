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

// HOLD_MS bounds one anchor's life. Local pages land in milliseconds, but the
// UI is routinely used over a remote/slow link: expiring before the response
// lands lets the prepended page shift the viewport (and re-trigger the loader).
// Keep the hold long enough to outlast a slow round trip; a reader who moves
// updates the anchor, and this only guards against a lost response.
const HOLD_MS = 60_000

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
// A serializable snapshot for keeping the reader's place across a view that
// must remount (single pane -> left pane of a fresh split): the logical block
// key and its viewport offset survive the width reflow of its rows.
export interface ScrollRestore {
  selector: string | null
  offset: number
  scrollTop: number
  scrollHeight: number
}

function elementSelectorPath(root: HTMLElement, el: Element): string | null {
  const parts: string[] = []
  let cur: Element | null = el
  while (cur && cur !== root) {
    const parent: Element | null = cur.parentElement
    if (!parent) return null
    const tag = cur.tagName.toLowerCase()
    let index = 1
    for (let sib = cur.previousElementSibling; sib; sib = sib.previousElementSibling) {
      if (sib.tagName.toLowerCase() === tag) index += 1
    }
    parts.unshift(`${tag}:nth-of-type(${index})`)
    cur = parent
  }
  if (!cur || parts.length === 0) return null
  return ':scope > ' + parts.join(' > ')
}

export function captureScrollRestore(scroller: HTMLElement | null): ScrollRestore | null {
  if (!scroller) return null
  const scRect = scroller.getBoundingClientRect()
  const viewTop = scRect.top
  const viewBottom = scRect.bottom
  // Prefer a visible rendered content block (paragraph, list item, code block,
  // diagram, ...) over the coarse zero-height row marker: inside a tall reply
  // the same row spans several screens, and a narrower split pane reflows its
  // text. Keeping the visible paragraph at the same viewport offset preserves
  // the actual reading place across the single -> split remount.
  const blocks = scroller.querySelectorAll(
    '.md-content h1, .md-content h2, .md-content h3, .md-content h4, .md-content h5, .md-content h6,' +
    ' .md-content p, .md-content li, .md-content pre, .md-content blockquote, .md-content table, .md-content .niq-mermaid',
  )
  let chosen: { el: Element; top: number; bottom: number; height: number } | null = null
  let nearestBelow: { el: Element; top: number; bottom: number; height: number } | null = null
  for (const el of blocks) {
    const r = el.getBoundingClientRect()
    if (r.height <= 0 || r.bottom <= viewTop + 1 || r.top >= viewBottom) continue
    const item = { el, top: r.top, bottom: r.bottom, height: r.height }
    if (r.top <= viewTop + 1) {
      // Deepest/first block crossing the viewport top: the text the reader is
      // looking at right now.
      if (!chosen || r.top > chosen.top || (r.top === chosen.top && r.height < chosen.height)) chosen = item
    } else if (!nearestBelow || r.top < nearestBelow.top) {
      nearestBelow = item
    }
  }
  const target = chosen ?? nearestBelow
  const selector = target ? elementSelectorPath(scroller, target.el) : null
  if (target && selector) {
    return {
      selector,
      offset: target.top - viewTop,
      scrollTop: scroller.scrollTop,
      scrollHeight: scroller.scrollHeight,
    }
  }
  const anchor = captureScrollAnchor(scroller, '[data-block-key]')
  if (!anchor) return null
  return {
    selector: anchor.selector,
    offset: anchor.offset,
    scrollTop: anchor.scrollTop,
    scrollHeight: anchor.scrollHeight,
  }
}

export function applyScrollRestore(scroller: HTMLElement | null, restore: ScrollRestore | null): void {
  if (!scroller || !restore) return
  const row = restore.selector ? scroller.querySelector(restore.selector) as HTMLElement | null : null
  if (row) {
    const scrollerTop = scroller.getBoundingClientRect().top
    const contentTop = row.getBoundingClientRect().top - scrollerTop + scroller.scrollTop
    scroller.scrollTop = Math.max(0, contentTop - restore.offset)
    return
  }
  // The block was folded away or is not rendered: fall back to the old pixel
  // position (clamped to the new scroll range).
  scroller.scrollTop = Math.min(restore.scrollTop, Math.max(0, scroller.scrollHeight - scroller.clientHeight))
}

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
    // place to hold, instead of pulling them back. Refresh the hold window:
    // an active reader can keep waiting on a slow remote page for a while.
    a.offset = rowTop - scrollerTop
    a.scrollTop = current
    a.scrollHeight = scroller.scrollHeight
    a.deadline = Date.now() + HOLD_MS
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
