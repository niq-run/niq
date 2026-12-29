// Live streaming markdown renderer shared by live thinking and live reply
// blocks. The streaming and committed states render the same Markdown tree so
// the terminal reason.response swap does not reflow the answer (headings,
// lists, bold text and paragraph spacing are already in their final layout).
//
// Two coordinated effects on newly appended text:
//  1. Height growth: the wrapper around the markdown clips to a displayed
//     height that eases toward the content's natural height each frame. The
//     scroller stays strictly pinned to the bottom, so existing content slides
//     up smoothly while the new text emerges from below at the fixed bottom
//     edge. Speed level 1/2/3 (settings dialog) changes easing factor and cap.
//  2. Mask sweep: the freshly added source range gets a soft, wide CSS mask
//     sweep (duration and angle from the same settings). A rehype pass wraps
//     only the text nodes belonging to the active source ranges in masked
//     spans, so old lines stay still while the appended slice reveals.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { nextRevealHeight, notifyStreamLayout, streamNow, useStreamSweep } from '../../services/streamSweep'
import { makeMdComponents, filePreviewUrlTransform } from './MarkdownComponents'
import remarkFilePaths from './remarkFilePaths'

interface StreamMarkProps {
  text: string
  // True while deltas are still arriving; false on the committed response.
  // Both states render the same markdown tree so switching does not reflow.
  streaming?: boolean
  dark: boolean
  colors: any
  className?: string
  style?: CSSProperties
  // Identifies the streamed block across the live-tail -> committed-row swap so
  // the committed row can resume the live height and mask animations instead of
  // jumping to full height/opaque text (especially when the terminal event
  // arrives right behind the last delta).
  streamKey?: string
  // A freshly opened reader (or other copy of already-streamed text) starts
  // visible instead of replaying the stream reveal from height 0. New deltas
  // arriving afterwards still animate normally.
  staticInitial?: boolean
}

interface ActiveRange {
  start: number
  end: number
  startedAt: number
}

interface StreamHandoff {
  height: number
  highlights: ActiveRange[]
  text: string
  at: number
  // When the latest delta's burst must finish revealing. A replacement
  // inherits it so a remount does not restart or extend the window.
  deadline: number
  // The StreamingText instance that wrote this record. An unmounting
  // instance only clears the entry while it still owns it, so a replacement
  // mounted in the same commit can keep the height going.
  owner: number
}

const HANDOFF_TTL_MS = 2500
const streamHandoffs = new Map<string, StreamHandoff>()
let handoffOwnerSeq = 0

function takeStreamHandoff(key: string): StreamHandoff | null {
  const h = streamHandoffs.get(key)
  if (!h) return null
  streamHandoffs.delete(key)
  return streamNow() - h.at <= HANDOFF_TTL_MS ? h : null
}

const REMARK_PLUGINS = [remarkGfm, remarkFilePaths]

// makeMaskPlugin wraps the portions of markdown text nodes that come from an
// active appended source range in a span carrying the sweep animation. Text
// inside fenced code blocks (pre) is left untouched: the custom code renderer
// reads its children as a string and must not receive React elements.
function makeMaskPlugin(ranges: { start: number; end: number; delayMs: number }[]) {
  return () => (tree: any) => {
    if (ranges.length === 0) return
    const walk = (node: any, inPre: boolean) => {
      if (!node || !Array.isArray(node.children) || node.children.length === 0) return
      const nowPre = inPre || node.tagName === 'pre'
      if (nowPre) return
      const next: any[] = []
      for (const child of node.children) {
        if (child.type !== 'text' || typeof child.value !== 'string' || child.value.length === 0) {
          walk(child, false)
          next.push(child)
          continue
        }
        const value: string = child.value
        const start: number | undefined = child.position?.start?.offset
        const end: number | undefined = child.position?.end?.offset
        if (typeof start !== 'number' || typeof end !== 'number') {
          next.push(child)
          continue
        }
        // Transformed/escaped text can differ in length from its source range;
        // fall back to wrapping the whole node if an active range touches it.
        if (value.length !== end - start) {
          if (ranges.some(r => r.start < end && r.end > start)) {
            next.push({
              type: 'element', tagName: 'span',
              properties: { className: ['stream-text-chunk'] },
              children: [{ type: 'text', value }],
            })
          } else next.push(child)
          continue
        }
        const relevant = ranges.filter(r => r.start < end && r.end > start)
        if (relevant.length === 0) {
          next.push(child)
          continue
        }
        const cuts = new Set<number>([0, value.length])
        for (const r of relevant) {
          const a = Math.max(0, Math.min(value.length, r.start - start))
          const b = Math.max(0, Math.min(value.length, r.end - start))
          if (a < b) { cuts.add(a); cuts.add(b) }
        }
        const points = [...cuts].sort((a, b) => a - b)
        for (let i = 0; i < points.length - 1; i++) {
          const a = points[i]
          const b = points[i + 1]
          if (a === b) continue
          const abs = start + a
          const hit = relevant.find(r => abs >= r.start && abs < r.end)
          const part = value.slice(a, b)
          if (hit) {
            next.push({
              type: 'element', tagName: 'span',
              properties: {
                className: ['stream-text-chunk'],
                // A negative delay resumes the sweep at the right point even
                // if a markdown re-render reconciles this span from scratch.
                style: `animation-delay:-${Math.min(hit.delayMs, 100000)}ms`,
              },
              children: [{ type: 'text', value: part }],
            })
          } else {
            next.push({ type: 'text', value: part })
          }
        }
      }
      node.children = next
    }
    walk(tree, false)
  }
}

export default function StreamingText({ text, streaming = false, dark, colors, className, style, streamKey, staticInitial = false }: StreamMarkProps) {
  const [sweep] = useStreamSweep()
  const sweepRef = useRef(sweep)
  sweepRef.current = sweep
  const sweepVars = {
    '--stream-sweep-ms': sweep.durationMs + 'ms',
    '--stream-sweep-angle': sweep.angleDeg + 'deg',
  } as CSSProperties

  // A row that mounts right after the same stream's previous instance can
  // inherit its last displayed height + active mask ranges and continue
  // smoothly. This covers both the live-tail -> committed-row swap and a live
  // row remounting when TalkRows moves the tail into a newly committed process
  // group (thinking terminalizing while the reply is still streaming).
  const ownerRef = useRef(0)
  if (ownerRef.current === 0) ownerRef.current = ++handoffOwnerSeq
  const [handoff] = useState<StreamHandoff | null>(() => (
    streamKey ? takeStreamHandoff(streamKey) : null
  ))
  const initialHandoffRef = useRef(handoff)
  const staticInitialRef = useRef(staticInitial && !handoff)
  const deadlineRef = useRef(initialHandoffRef.current ? initialHandoffRef.current.deadline : 0)

  const wrapRef = useRef<HTMLDivElement>(null)
  const contentRef = useRef<HTMLDivElement>(null)
  const displayHeightRef = useRef(initialHandoffRef.current ? Math.max(0, initialHandoffRef.current.height) : 0)
  // Natural content height measured on commit (and refreshed by a
  // ResizeObserver for async media/font changes). The per-frame tick reads this
  // instead of calling getBoundingClientRect on the content after writing the
  // wrapper height (which forced a layout read every frame).
  const targetHeightRef = useRef(0)
  const heightRafRef = useRef<number | null>(null)
  const textRef = useRef(text)
  textRef.current = text
  // A replacement (text no longer starts with the previous text) snaps to
  // natural height; appended growth eases. A terminal commit without a handoff
  // snaps; with a handoff it resumes easing from the tail's displayed height.
  const heightModeRef = useRef<'append' | 'replace'>(
    initialHandoffRef.current || (streaming && !staticInitialRef.current) ? 'append' : 'replace',
  )

  // Active appended source ranges for the mask sweep. Kept in a ref so text
  // updates can extend it in the same render that produces the markdown tree.
  const highlightsRef = useRef<ActiveRange[]>(
    initialHandoffRef.current ? initialHandoffRef.current.highlights.map(h => ({ ...h })) : [],
  )
  const prevTextRef = useRef<string | null>(
    initialHandoffRef.current
      ? initialHandoffRef.current.text
      : (streaming && !staticInitialRef.current ? null : text),
  )
  const handoffAppendRef = useRef(!!initialHandoffRef.current)
  const [, bumpExpiry] = useState(0)
  const now = streamNow()
  const prevText = prevTextRef.current
  if (prevText === null) {
    prevTextRef.current = text
    if (streaming && text.length > 0) {
      highlightsRef.current = [{ start: 0, end: text.length, startedAt: now }]
      deadlineRef.current = now + sweepRef.current.durationMs
    }
  } else if (text !== prevText) {
    prevTextRef.current = text
    if (!text.startsWith(prevText)) {
      highlightsRef.current = streaming && text.length > 0
        ? [{ start: 0, end: text.length, startedAt: now }]
        : []
      if (prevText !== '') heightModeRef.current = 'replace'
      if (streaming && text.length > 0) deadlineRef.current = now + sweepRef.current.durationMs
    } else {
      const active = highlightsRef.current.filter(h => now - h.startedAt < sweepRef.current.durationMs)
      if ((streaming || handoffAppendRef.current) && text.length > prevText.length) {
        active.push({ start: prevText.length, end: text.length, startedAt: now })
        // A new delta gives the whole pending burst one fresh window: all
        // unfinished height growth plus this delta must land by this deadline.
        deadlineRef.current = now + sweepRef.current.durationMs
      }
      highlightsRef.current = active.length > 80 ? active.slice(active.length - 60) : active
    }
  } else if (highlightsRef.current.length > 0) {
    highlightsRef.current = highlightsRef.current.filter(h => now - h.startedAt < sweepRef.current.durationMs)
  }
  handoffAppendRef.current = false
  const activeHighlights = highlightsRef.current.filter(h => now - h.startedAt < sweepRef.current.durationMs)

  // Schedule a re-render when the oldest active range's animation ends so its
  // mask span turns back into plain text.
  useEffect(() => {
    if (activeHighlights.length === 0) return
    const earliest = Math.min(...activeHighlights.map(h => h.startedAt + sweep.durationMs))
    const delay = Math.max(0, earliest - (typeof performance !== 'undefined' ? performance.now() : Date.now())) + 24
    const id = window.setTimeout(() => bumpExpiry(v => v + 1), delay)
    return () => window.clearTimeout(id)
  })

  // Record the live state so the committed row that replaces this tail can
  // inherit the same displayed height and still-running mask sweeps.
  const recordHandoff = () => {
    if (!streamKey) return
    // Live rows keep the handoff fresh so a parent move can resume them; a
    // committed row only needs it if it resumed from a handoff itself (its
    // process-group key can change when the turn's response tree changes).
    const keep = streaming || !!initialHandoffRef.current
    if (!keep) return
    const existing = streamHandoffs.get(streamKey)
    if (existing && existing.owner === ownerRef.current) {
      existing.height = displayHeightRef.current
      existing.highlights = highlightsRef.current
      existing.text = textRef.current
      existing.at = streamNow()
      existing.deadline = deadlineRef.current
      return
    }
    streamHandoffs.set(streamKey, {
      height: displayHeightRef.current,
      highlights: highlightsRef.current,
      text: textRef.current,
      at: streamNow(),
      deadline: deadlineRef.current,
      owner: ownerRef.current,
    })
  }

  // Animate clipped height on text commits. The markdown tree keeps its
  // natural layout height; only the wrapper height grows, which clips the new
  // lower content and lets it emerge from below while the scroller pins bottom.
  useLayoutEffect(() => {
    const wrap = wrapRef.current
    const content = contentRef.current
    if (!wrap || !content) return
    const natural = content.getBoundingClientRect().height
    targetHeightRef.current = natural
    const reduce = typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    const replace = heightModeRef.current === 'replace'
    heightModeRef.current = 'append'
    const stop = () => {
      if (heightRafRef.current !== null) {
        cancelAnimationFrame(heightRafRef.current)
        heightRafRef.current = null
      }
    }
    const shouldNotify = streaming || !!initialHandoffRef.current
    const finishNow = () => {
      stop()
      wrap.style.height = ''
      wrap.style.overflow = ''
      const growth = Math.max(0, natural - displayHeightRef.current)
      displayHeightRef.current = natural
      if (shouldNotify) notifyStreamLayout(wrap, growth)
      recordHandoff()
    }
    if (replace || reduce || natural <= displayHeightRef.current + 0.5) {
      finishNow()
      return
    }
    wrap.style.overflow = 'hidden'
    wrap.style.height = displayHeightRef.current + 'px'
    if (shouldNotify) notifyStreamLayout(wrap)
    recordHandoff()
    if (heightRafRef.current !== null) return
    let lastTs = 0
    const tick = () => {
      const w = wrapRef.current
      if (!w) { heightRafRef.current = null; return }
      const now = streamNow()
      const dtMs = lastTs > 0 ? Math.min(100, Math.max(0.5, now - lastTs)) : 16.6667
      lastTs = now
      const target = targetHeightRef.current
      const cur = displayHeightRef.current
      const diff = target - cur
      if (diff <= 0.5) {
        w.style.height = ''
        w.style.overflow = ''
        displayHeightRef.current = target
        heightRafRef.current = null
        notifyStreamLayout(w)
        recordHandoff()
        return
      }
      const next = nextRevealHeight(
        cur, target, dtMs, sweepRef.current.followSpeed, deadlineRef.current, now,
      )
      if (next >= target - 0.5) {
        const growth = Math.max(0, target - cur)
        w.style.height = ''
        w.style.overflow = ''
        displayHeightRef.current = target
        heightRafRef.current = null
        notifyStreamLayout(w, growth)
        recordHandoff()
        return
      }
      const growth = next - cur
      displayHeightRef.current = next
      w.style.height = next + 'px'
      notifyStreamLayout(w, growth)
      recordHandoff()
      heightRafRef.current = requestAnimationFrame(tick)
    }
    heightRafRef.current = requestAnimationFrame(tick)
  }, [text])

  // Keep the animation target current if the rendered content changes height
  // without a text commit (an image finishing decode, a font swap, a diagram).
  useEffect(() => {
    const content = contentRef.current
    if (!content || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => {
      targetHeightRef.current = content.getBoundingClientRect().height
    })
    ro.observe(content)
    return () => ro.disconnect()
  }, [])

  useEffect(() => () => {
    if (heightRafRef.current !== null) cancelAnimationFrame(heightRafRef.current)
  }, [])

  // If this instance unmounts for an unrelated reason (scope switch,
  // navigation, closing a preview), drop its handoff after the commit — unless
  // a replacement mounted in the same commit has already written a newer
  // entry under the same key (a live -> committed swap or a parent move).
  const handoffKeyRef = useRef(streamKey)
  handoffKeyRef.current = streamKey
  useEffect(() => () => {
    const key = handoffKeyRef.current
    if (!key) return
    const owner = ownerRef.current
    window.setTimeout(() => {
      const cur = streamHandoffs.get(key)
      if (cur && cur.owner === owner) streamHandoffs.delete(key)
    }, 0)
  }, [])

  const mdComponents = useMemo(() => makeMdComponents(dark, colors), [dark, colors])
  const ranges = activeHighlights
    .map(h => ({ start: h.start, end: h.end, delayMs: Math.max(0, now - h.startedAt) }))
    .sort((a, b) => a.start - b.start)
  const rehypePlugins = useMemo(
    () => [makeMaskPlugin(ranges)],
    // Rebuild only when the mask ranges actually change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [text, ranges.length, ranges.map(r => `${r.start}:${r.end}:${r.delayMs}`).join(',')],
  )

  return (
    <div
      className={className}
      aria-live={streaming || initialHandoffRef.current ? 'polite' : undefined}
      style={{ ...sweepVars, ...style }}
    >
      <div ref={wrapRef} className="stream-text-height">
        <div ref={contentRef} className="stream-text-content">
          <Markdown remarkPlugins={REMARK_PLUGINS} rehypePlugins={rehypePlugins} urlTransform={filePreviewUrlTransform} components={mdComponents}>{text}</Markdown>
        </div>
      </div>
    </div>
  )
}
