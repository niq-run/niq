// Talk view row components: one component per event type, plus the shared
// WorkerBadge (speaker label) and the RowCtx carrying the colors/l10n/lookups/
// callbacks they read. TalkView computes the cheap per-row facts (alignment +
// whether to show the avatar) and hands each event to the matching row.
import { memo, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import remarkFilePaths from '../../components/talk/remarkFilePaths'
import { fontSizes, withAlphaColor } from '../../theme'
import { makeMdComponents, filePreviewUrlTransform } from '../../components/talk/MarkdownComponents'
import CollapsibleCode from '../../components/ui/CollapsibleCode'
import TextButton from '../../components/ui/TextButton'
import ThinkingBlock from '../../components/talk/ThinkingBlock'
import ResponseBlock from '../../components/talk/ResponseBlock'
import RetryButton from '../../components/talk/RetryButton'
import SystemReminderBlock from '../../components/talk/SystemReminderBlock'
import ImageLightbox from '../../components/media/ImageLightbox'
import {
  isToolResult, toolContent, toolSummary, toolSource, toolArgs,
  formatTime, splitSystemReminder, inputContent, getRoundMeta,
  type UsageParts, type TurnUsage, type TurnInput,
} from '../../components/talk/talk-utils'
import UsageLabel from '../../components/talk/UsageLabel'
import { copyText } from '../../services/clipboard'
import type { EventPayload, InvalidToolCallPayload } from '../../types'
import WorkerBadge from './WorkerBadge'
import MentionTarget from './MentionTarget'
import type { RowCtx } from './RowCtx'
import PlaceholderChip from '../../components/talk/PlaceholderChip'
import { referenceHoverContent, imageHoverContent, fileHoverContent, workerHoverContent } from '../../components/talk/placeholderChipStyle'
import { parsePlaceholders, resolveReferenceInfo, type ReferenceInfo } from '../../services/references'

// ── Row rendering ──
// Each talk event renders as one self-contained row component (below). They
// share the RowCtx (see RowCtx.ts) carrying the colors/l10n/lookups/callbacks
// and the two per-row facts (alignment + whether to show the avatar), so the
// main render loop in TalkView reduces to "pick a row component and hand it
// the context" instead of an inline wall of JSX per event type.

// rowBox is the outer block of a row. Centered: ONE column, as wide as its cap,
// centred, shared by both sides (only the avatar's edge tells them apart).
// Otherwise a right row stays full width and right-aligns its bubble, while a
// left row hugs its start.
//
// `capped` marks the rows whose BODY has no width of its own (the response card
// and the system notices fill the row), so the cap has to live here. Bubble rows
// carry their own maxWidth via cardBox — capping the row as well would apply the
// column twice (70% of 70%).
export function rowBox(ctx: RowCtx, alignRight = false, capped = false): CSSProperties {
  if (ctx.centered) {
    return { width: '100%', maxWidth: ctx.columnMax, marginLeft: 'auto', marginRight: 'auto', textAlign: 'left' }
  }
  const box: CSSProperties = { textAlign: alignRight ? 'right' : 'left' }
  if (capped) box.maxWidth = ctx.columnMax
  return box
}

// cardBox is the bubble inside that row. It never applies the column cap twice:
// the row already carries it, so the bubble takes the row's full width (up to
// its own cap). Both sides use the same fixed column width in non-centred mode
// — a left bubble that shrink-wraps its content reads ragged next to the
// right-hand messages, and tool cards end up visibly narrower than replies.
function cardBox(ctx: RowCtx, alignRight: boolean): CSSProperties {
  if (ctx.centered) return { width: '100%', maxWidth: '100%', boxSizing: 'border-box' }
  return { width: '100%', maxWidth: ctx.columnMax, marginLeft: alignRight ? 'auto' : undefined, boxSizing: 'border-box' }
}

// RowBadge is the shared "avatar row for a speaker switch" wrapper used by
// most row components. Returns null when no badge is warranted.
export function RowBadge({ ctx, workerId, showBadge, alignRight, extraPad = false }: {
  ctx: RowCtx
  workerId: string
  showBadge: boolean
  alignRight?: boolean
  extraPad?: boolean
}) {
  if (!showBadge) return null
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginTop: extraPad ? 16 : undefined, marginBottom: 6, justifyContent: alignRight ? 'flex-end' : 'flex-start' }}>
      <WorkerBadge id={workerId} show={true} humanId={ctx.humanId} isReason={ctx.isReason} isPartner={ctx.isPartner} onMention={ctx.onMention} onOpenDetail={ctx.onOpenDetail} onAddFilter={ctx.onAddFilter} onFocusWorker={ctx.onFocusWorker} displayName={ctx.displayName} alignRight={alignRight} />
    </div>
  )
}

// Height of one thumbnail in a message's image strip (px).
const THUMB_H = 140

// The echoed user message carries the exact text that was sent: reference
// sentences, mid-body @-mentions and pasted image/file tokens. Replace all of
// them with the same placeholder chips the composer shows; plain messages keep
// the markdown renderer.
type TranscriptImage = { src: string; name?: string; size?: number }
type TranscriptFile = { name?: string; path: string; size?: number }

function InputMessageBody({ content, dark, colors, t, mentions, imageByNo, fileByNo, collapsed = false }: {
  content: string
  dark: boolean
  colors: RowCtx['colors']
  t: RowCtx['t']
  mentions: RowCtx['mentionSpellings']
  imageByNo: Record<number, TranscriptImage>
  fileByNo: Record<number, TranscriptFile>
  collapsed?: boolean
}) {
  const md = makeMdComponents(dark, colors)
  const parts = parsePlaceholders(content, mentions)
  if (parts.length === 1 && parts[0].type === 'text') {
    return <Markdown remarkPlugins={[remarkGfm, remarkFilePaths]} urlTransform={filePreviewUrlTransform} components={md}>{content}</Markdown>
  }
  return (
    // A block wrapper keeps the first chip on its own line below an optional
    // system-reminder caption (which is inline-flex), matching Markdown's <p>.
    // A roomier line-height (plus each chip's own vertical margin) leaves
    // clear breathing room between wrapped lines that carry chips.
    <div style={{ display: 'block', wordBreak: 'break-word', lineHeight: collapsed ? 1.5 : 1.85 }}>
      {parts.map((p, i) => {
        if (p.type === 'text') {
          return <span key={i} style={{ whiteSpace: 'pre-wrap' }}>{p.text}</span>
        }
        if (p.type === 'mention') {
          const kindLabel = '@' + t('talk.worker')
          const worker = p.worker
          return (
            <PlaceholderChip
              key={i}
              kindLabel={kindLabel}
              name={p.name}
              dataKind="mention"
              sentence={p.raw}
              colors={colors}
              hover={worker ? () => workerHoverContent(worker, kindLabel, t) : undefined}
            />
          )
        }
        if (p.type === 'image') {
          const img = imageByNo[p.n]
          return (
            <PlaceholderChip
              key={i}
              kindLabel={t('talk.image.kind')}
              name={`#${p.n}`}
              dataKind="image"
              sentence={p.raw}
              colors={colors}
              hover={() => imageHoverContent({
                noun: t('talk.image.kind'),
                n: p.n,
                raw: p.raw,
                src: img?.src,
                name: img?.name,
                size: img?.size,
              }, t)}
            />
          )
        }
        if (p.type === 'file') {
          const file = fileByNo[p.n]
          return (
            <PlaceholderChip
              key={i}
              kindLabel={t('talk.file.kind')}
              name={`#${p.n}`}
              dataKind="file"
              sentence={p.raw}
              colors={colors}
              hover={() => fileHoverContent({
                n: p.n,
                raw: p.raw,
                name: file?.name || file?.path,
                path: file?.path,
                size: file?.size,
              }, t)}
            />
          )
        }
        const kindLabel = p.kind === 'skill' ? t('talk.skill') : t('talk.program')
        const info: ReferenceInfo = resolveReferenceInfo({
          kind: p.kind,
          kindLabel,
          name: p.name,
          meta: p.meta,
          worker: p.worker,
          sentence: p.sentence,
        })
        return (
          <PlaceholderChip
            key={i}
            kindLabel={kindLabel}
            name={p.name}
            meta={p.meta}
            dataKind={p.kind}
            sentence={p.sentence}
            colors={colors}
            hover={() => referenceHoverContent(info, t)}
          />
        )
      })}
    </div>
  )
}

function InputRow({ evt, alignRight, showBadge, ctx }: { evt: EventPayload; alignRight: boolean; showBadge: boolean; ctx: RowCtx }) {
  const { colors, t } = ctx
  // The rendered message body comes from the structured "content" array.
  const parsed = inputContent(evt)
  const { reminder, content } = splitSystemReminder(parsed.text)
  // Long human messages clamp to a few lines (four) with a soft right fade and
  // offer an explicit expand/collapse toggle only when the content overflows
  // that preview.
  const [expanded, setExpanded] = useState(false)
  const [overflowing, setOverflowing] = useState(false)
  const bodyRef = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (expanded) return
    const el = bodyRef.current
    if (!el) return
    // A line can be a couple of px taller than the clamped box (an inline
    // chip's lift/border); require at least half a line of overflow so an
    // exactly-four-line message never shows a pointless toggle.
    const measure = () => {
      const lineHeight = parseFloat(getComputedStyle(el).lineHeight) || 21
      setOverflowing(el.scrollHeight > el.clientHeight + Math.max(4, lineHeight * 0.5))
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    // The clamp keeps el's own height fixed while collapsed, so observe the
    // full body too: a width change that rewraps the message across the clamp
    // must still re-measure even though el keeps its preview height.
    if (el.firstElementChild) ro.observe(el.firstElementChild)
    return () => ro.disconnect()
  }, [content, expanded, ctx.fontScale])
  // Which image the full-screen viewer is showing, if any, plus the clicked
  // thumbnail's rect so the viewer can zoom out of that exact frame.
  const [zoom, setZoom] = useState<{ index: number; origin?: { left: number; top: number; width: number; height: number } } | null>(null)
  const rawMode = (evt.payload?.input_mode as string) || 'append'
  const modeKey = rawMode === 'interrupt' ? 'interrupt' : rawMode === 'schedule' ? 'schedule' : 'append'
  // Recipients: the single target the pre-multi-target bus stamped, or (for a
  // multi-target send) the full recipient list the engine recorded. An event
  // with neither is a legacy broadcast.
  const targets = evt.target_worker_id
    ? [evt.target_worker_id]
    : (evt.recipients ?? [])
  // Attachments split by kind: images go to the strip, everything else is a
  // plain file chip.
  const images = parsed.attachments
    .filter((a) => a.kind === 'image')
    .map((a) => ({ src: `data:${a.mime};base64,${a.data}`, alt: a.name || 'attachment', name: a.name, size: a.size }))
  // Match each "[图片 #N]" token to its staged image. Images are staged in
  // ascending #N order, so pairing sorted token numbers with attachment order
  // stays correct even after a picture in the middle was removed.
  const imageByNo: Record<number, TranscriptImage> = {}
  const tokenNos: number[] = []
  const tokenRe = /\[(?:图片|Image) #(\d+)\]/g
  for (let m: RegExpExecArray | null; (m = tokenRe.exec(content)) !== null;) {
    const n = Number(m[1])
    if (!tokenNos.includes(n)) tokenNos.push(n)
  }
  tokenNos.sort((a, b) => a - b)
  tokenNos.forEach((n, i) => { if (images[i]) imageByNo[n] = images[i] })
  const fileAttachments: TranscriptFile[] = parsed.attachments
    .filter((a) => a.kind === 'file')
    .map((a) => ({ name: a.name || a.path || '', path: a.path || '', size: a.size }))
  const files = fileAttachments.map((a) => a.name || a.path)
  // Match each "[文件 #N]" token to its staged file the same way images pair
  // with their tokens: both sides are in staging order, ascending by #N.
  const fileByNo: Record<number, TranscriptFile> = {}
  const fileTokenNos: number[] = []
  const fileTokenRe = /\[(?:文件|File) #(\d+)\]/g
  for (let m: RegExpExecArray | null; (m = fileTokenRe.exec(content)) !== null;) {
    const n = Number(m[1])
    if (!fileTokenNos.includes(n)) fileTokenNos.push(n)
  }
  fileTokenNos.sort((a, b) => a - b)
  fileTokenNos.forEach((n, i) => { if (fileAttachments[i]) fileByNo[n] = fileAttachments[i] })
  return (
    <div key={evt.id} data-evt-id={evt.id} data-align={alignRight ? 'right' : undefined} style={{ marginBottom: 6, ...rowBox(ctx, alignRight) }}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div
        style={{
          minWidth: 0,
          // Centered: one full-width column for both sides; otherwise the
          // bubble takes the row's column width and the row's textAlign places it.
          ...cardBox(ctx, alignRight),
          textAlign: 'left',
          // One surface for every message, and one neutral border for both
          // sides: the accent outline on the human's own bubbles made them read
          // as highlighted, not just as messages.
          background: ctx.contentInputBg,
          border: '1px solid ' + colors.border,
          padding: alignRight ? '10px 14px' : '6px 10px',
          // A message body is reading text, so it follows the view's text size;
          // everything else in the row (badges, time, trace link) stays fixed.
          fontSize: Math.round((alignRight ? fontSizes.base : fontSizes.sm) * ctx.fontScale),
          lineHeight: 1.5,
          // Body text one step below the chrome's full brightness: the bubble is
          // the largest block of text on screen, and at full contrast it glared
          // against the (now) composer-toned surface.
          color: colors.textMuted,
          boxSizing: 'border-box',
        }}
      >
        <div style={{ marginBottom: 4, display: 'flex', alignItems: 'baseline', gap: 6, justifyContent: alignRight ? 'flex-end' : 'flex-start', flexWrap: 'wrap', rowGap: 4 }}>
          {targets.length > 0 ? (
            <>
              {/* Both sides of "sender → receiver" are worker labels with the
                  same avatar gestures: click for details, ⌘/Ctrl+click to
                  mention, right-click/long-press for the worker menu. */}
              <MentionTarget id={evt.worker_id} ctx={ctx} arrow={false} bold />
              {targets.map((id, idx) => (
                <MentionTarget key={id} id={id} ctx={ctx} arrow={idx === 0} />
              ))}
            </>
          ) : (
            <span style={{ fontSize: fontSizes.sm, color: colors.accent, fontWeight: 'bold' }}>{t('talk.broadcast')}</span>
          )}
          {modeKey && <span title={t(`mode.${modeKey}.hint`)} style={{ fontSize: fontSizes.xs, color: colors.textDimmed, userSelect: 'none' }}>{t(`mode.${modeKey}`)}</span>}
          {/* On the human's own (right-side) messages the call chain rides the
              first line, just left of the time, instead of a line at the bottom:
              it is metadata of the message, and the bottom line broke the
              bubble's reading flow. Left-side rows keep their footer. */}
          {alignRight && evt.trace_id && (
            <span
              onClick={() => ctx.onTraceClick(evt.trace_id!)}
              style={{ cursor: 'pointer', fontSize: fontSizes.xs, color: colors.textDimmed, textDecoration: 'underline', textDecorationStyle: 'dotted' }}
              title={t('talk.trace.tooltip')}
            >
              {t('talk.trace')}
            </span>
          )}
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
        </div>
        <div className="md-content">
          {reminder && <SystemReminderBlock reminder={reminder} />}
          {content ? (
            <>
              <div
                ref={bodyRef}
                data-input-message-body=""
                data-collapsed={!expanded && overflowing ? '' : undefined}
                style={{
                  // line-clamp clips at complete line boundaries, so paragraph
                  // margins cannot leave a half-visible trailing line in the
                  // four-line preview.
                  ...(!expanded ? {
                    display: '-webkit-box',
                    WebkitBoxOrient: 'vertical',
                    WebkitLineClamp: 4,
                    overflow: 'hidden',
                  } : {}),
                  ...(!expanded && overflowing ? {
                    WebkitMaskImage: 'linear-gradient(to right, #000 calc(100% - 28px), transparent)',
                    maskImage: 'linear-gradient(to right, #000 calc(100% - 28px), transparent)',
                  } : {}),
                }}
              >
                <InputMessageBody content={content} dark={ctx.dark} colors={colors} t={t} mentions={ctx.mentionSpellings} imageByNo={imageByNo} fileByNo={fileByNo} collapsed={!expanded} />
              </div>
              {(overflowing || expanded) && (
                <span data-input-message-toggle="" style={{ display: 'inline-flex', marginTop: 2 }}>
                  <TextButton
                    size="xs"
                    tone="dim"
                    title={expanded ? t('talk.inputMessage.collapse') : t('talk.inputMessage.expand')}
                    // Cancel the button's horizontal padding on the left so the
                    // label stays flush with the message text; the hover band
                    // still extends into the padding when hovered.
                    style={{ marginLeft: -6 }}
                    onClick={(e) => {
                      e.stopPropagation()
                      setExpanded((v) => !v)
                    }}
                  >
                    {expanded ? t('talk.inputMessage.collapse') : t('talk.inputMessage.expand')}
                  </TextButton>
                </span>
              )}
            </>
          ) : null}
        </div>
        {parsed.attachments.length > 0 && (
          <div style={{ marginTop: 6 }}>
            {/* Images: a horizontally scrollable strip of fixed-height thumbs.
                A full-height image used to dominate the message; the strip keeps
                the row compact and the thumbnails click through to the viewer. */}
            {images.length > 0 && (
              <div style={{ display: 'flex', gap: 8, overflowX: 'auto', paddingBottom: 2 }}>
                {images.map((img, i) => (
                  <img
                    key={i}
                    src={img.src}
                    alt={img.alt}
                    title={t('talk.image.open')}
                    onClick={(e) => {
                      const r = e.currentTarget.getBoundingClientRect()
                      setZoom({
                        index: i,
                        origin: { left: r.left, top: r.top, width: r.width, height: r.height },
                      })
                    }}
                    style={{
                      height: THUMB_H, width: 'auto', maxWidth: 520, flexShrink: 0,
                      objectFit: 'cover', borderRadius: 4, border: '1px solid ' + colors.border,
                      cursor: 'zoom-in', display: 'block',
                    }}
                  />
                ))}
              </div>
            )}
            {files.length > 0 && (
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginTop: images.length > 0 ? 6 : 0 }}>
                {files.map((f, i) => (
                  <span key={i} title={f} style={{ fontSize: fontSizes.sm, color: colors.textDim, border: '1px solid ' + colors.border, borderRadius: 4, padding: '2px 8px' }}>{'\uD83D\uDCC4 ' + f}</span>
                ))}
              </div>
            )}
            {zoom !== null && (
              <ImageLightbox images={images} index={zoom.index} origin={zoom.origin} onClose={() => setZoom(null)} />
            )}
          </div>
        )}
        {evt.trace_id && !alignRight && (
          <div style={{ marginTop: 6 }}>
            <span onClick={() => ctx.onTraceClick(evt.trace_id!)} style={{ cursor: 'pointer', fontSize: fontSizes.sm, color: colors.textDimmed, textDecoration: 'underline', textDecorationStyle: 'dotted' }} title={t('talk.trace.tooltip')}>{t('talk.trace')}</span>
          </div>
        )}
      </div>
    </div>
  )
}

// EventDetailLink opens a row's event in the detail drawer. Small and quiet so
// it reads as metadata next to the timestamp; rows that already own a click (a
// tool card toggles) stop propagation so the link does not fold the card.
function EventDetailLink({ evt, ctx }: { evt: EventPayload; ctx: RowCtx }) {
  const { colors, t } = ctx
  if (!ctx.onShowEvent) return null
  return (
    <span
      onClick={(e) => { e.stopPropagation(); ctx.onShowEvent!(evt) }}
      className="btn-hover"
      title={t('talk.eventDetail.hint')}
      style={{ cursor: 'pointer', color: colors.textDimmed, fontSize: fontSizes.xs, padding: '1px 6px', borderRadius: 4, userSelect: 'none', whiteSpace: 'nowrap' }}
    >
      {t('talk.eventDetail')}
    </span>
  )
}

function AbortRow({ evt, alignRight, showBadge, ctx }: { evt: EventPayload; alignRight: boolean; showBadge: boolean; ctx: RowCtx }) {
  const { colors, t } = ctx
  // An abort is a human-originated message to one worker ("stop what you are
  // doing"), so it reads like a message: the same sender @ addressee header, in
  // the same bubble, with a lifecycle line saying what it did below it.
  const target = ctx.addressee(evt)
  return (
    <div key={evt.id} data-evt-id={evt.id} style={{ marginBottom: 6, ...rowBox(ctx, alignRight) }}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div
        style={{
          ...cardBox(ctx, alignRight),
          textAlign: 'left',
          boxSizing: 'border-box',
          // Same surface and cue as every other message bubble (see InputRow):
          // one background, a theme-blue border on the addressed side.
          background: ctx.contentInputBg,
          border: '1px solid ' + (alignRight ? colors.accent : colors.border),
          padding: ctx.tPad,
          fontSize: ctx.tFontSize,
          lineHeight: 1.5,
          color: colors.textDim,
        }}
      >
        <div style={{ marginBottom: 4, display: 'flex', alignItems: 'baseline', gap: 6, justifyContent: alignRight ? 'flex-end' : 'flex-start', flexWrap: 'wrap', rowGap: 4 }}>
          <MentionTarget id={evt.worker_id} ctx={ctx} arrow={false} bold />
          {target && <MentionTarget id={target} ctx={ctx} />}
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
          <EventDetailLink evt={evt} ctx={ctx} />
        </div>
        <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }} title={t('talk.abort.hint')}>
          <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.textDim, flexShrink: 0, opacity: 0.5 }} />
          {/* The instruction itself reads at message-body weight: this bubble is
              what the sender put in, not a system annotation about it. */}
          <span style={{ color: colors.text, fontSize: ctx.tFontSize }}>{t('talk.abort')}</span>
        </div>
      </div>
    </div>
  )
}



// RetryRequestRow is the card for a worker.retry control event: the human (or
// a peer) asked the worker to re-run its last failed round. Same message shape
// as an abort, with the retry cue instead of stop.
function RetryRequestRow({ evt, alignRight, showBadge, ctx }: { evt: EventPayload; alignRight: boolean; showBadge: boolean; ctx: RowCtx }) {
  const { colors, t } = ctx
  const target = ctx.addressee(evt)
  return (
    <div key={evt.id} data-evt-id={evt.id} style={{ marginBottom: 6, ...rowBox(ctx, alignRight) }}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div
        style={{
          ...cardBox(ctx, alignRight),
          textAlign: 'left',
          boxSizing: 'border-box',
          background: ctx.contentInputBg,
          border: '1px solid ' + (alignRight ? colors.accent : colors.border),
          padding: ctx.tPad,
          fontSize: ctx.tFontSize,
          lineHeight: 1.5,
          color: colors.textDim,
        }}
      >
        <div style={{ marginBottom: 4, display: 'flex', alignItems: 'baseline', gap: 6, justifyContent: alignRight ? 'flex-end' : 'flex-start', flexWrap: 'wrap', rowGap: 4 }}>
          <MentionTarget id={evt.worker_id} ctx={ctx} arrow={false} bold />
          {target && <MentionTarget id={target} ctx={ctx} />}
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
          <EventDetailLink evt={evt} ctx={ctx} />
        </div>
        <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }} title={t('talk.retry.hint')}>
          <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.accent, flexShrink: 0, opacity: 0.7 }} />
          <span style={{ color: colors.text, fontSize: ctx.tFontSize }}>{t('talk.retry')}</span>
        </div>
      </div>
    </div>
  )
}

function CancelRow({ evt, ctx }: { evt: EventPayload; ctx: RowCtx }) {
  const { colors, t } = ctx
  const dir = ctx.directionOf(evt)
  return (
    <div key={evt.id} style={{ marginBottom: 6, ...rowBox(ctx, false, true) }}>
      <div style={{ border: '1px solid ' + colors.border, background: ctx.contentBg, padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim }}>
        <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', rowGap: 4, columnGap: 8 }}>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, whiteSpace: 'nowrap' }}>
            <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.textDim, flexShrink: 0, opacity: 0.5 }} />
            <span>{t('talk.tool.cancelled')}</span>
          </span>
          {dir && <span style={{ ...ctx.itemSep, color: colors.textDimmed, whiteSpace: 'nowrap' }}>{dir}</span>}
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto', whiteSpace: 'nowrap' }}>{formatTime(evt.timestamp)}</span>
          <EventDetailLink evt={evt} ctx={ctx} />
        </div>
      </div>
    </div>
  )
}

function ReasonBoundaryRow({ evt, ctx, label }: { evt: EventPayload; ctx: RowCtx; label: string }) {
  const { colors } = ctx
  return (
    <div key={evt.id} style={{ marginBottom: 6, ...rowBox(ctx, false, true) }}>
      <div style={{ border: '1px solid ' + colors.border, background: ctx.contentBg, padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
            <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.eventType.reason, flexShrink: 0, opacity: 0.5 }} />
            <span>{label}</span>
          </span>
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
          <EventDetailLink evt={evt} ctx={ctx} />
        </div>
      </div>
    </div>
  )
}

function ReasonStartRow({ evt, ctx }: { evt: EventPayload; ctx: RowCtx }) {
  const { t } = ctx
  return <ReasonBoundaryRow evt={evt} ctx={ctx} label={t('talk.reasoning.started')} />
}

function InterruptedRow({ evt, ctx }: { evt: EventPayload; ctx: RowCtx }) {
  const { colors, t } = ctx
  const reason = (evt.payload?.reason as string) || ''
  const preserved = (evt.payload?.preserved_chars as number) || 0
  return (
    <div key={evt.id} style={{ marginBottom: 6, ...rowBox(ctx, false, true) }}>
      <div style={{ border: '1px solid ' + colors.border, background: ctx.contentBg, padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
            <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.textDim, flexShrink: 0, opacity: 0.5 }} />
            <span>{t('talk.reasoning.interrupted')}</span>
          </span>
          {reason && (
            <>
              <span style={{ color: colors.textDimmed, opacity: 0.6 }}>|</span>
              <span style={{ color: colors.textDimmed }}>{reason}</span>
            </>
          )}
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
          <EventDetailLink evt={evt} ctx={ctx} />
        </div>
        {preserved > 0 && <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginTop: 4 }}>{t('talk.charsPreserved', { n: preserved })}</div>}
      </div>
    </div>
  )
}

// RateLimitedRow is the visible notice of a 429 backoff round (reason.end with
// stop_reason=rate_limited): the round wrote nothing and is waiting for the
// retry timer, so the notice offers the same retry action to skip the wait.
function RateLimitedRow({ evt, showBadge, ctx, retryable }: { evt: EventPayload; showBadge: boolean; ctx: RowCtx; retryable?: boolean }) {
  const { colors, t } = ctx
  return (
    <div key={evt.id} data-evt-id={evt.id} style={{ marginBottom: 6, ...rowBox(ctx, false, true) }}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} extraPad />
      <div style={{ border: '1px solid ' + colors.border, background: ctx.contentBg, padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
            <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.toolFailed, flexShrink: 0, opacity: 0.6 }} />
            <span>{t('talk.rateLimited')}</span>
          </span>
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
          <EventDetailLink evt={evt} ctx={ctx} />
        </div>
        {retryable && (
          <div style={{ display: 'flex', gap: 8, marginTop: 10 }}>
            <RetryButton workerId={evt.worker_id} />
          </div>
        )}
      </div>
    </div>
  )
}

function ThinkingRow({ evt, showBadge, ctx, streaming = false }: { evt: EventPayload; showBadge: boolean; ctx: RowCtx; streaming?: boolean }) {
  return (
    <div key={evt.id + '-thinking-' + ctx.thinkingExpanded} style={{ ...rowBox(ctx, false, true) }}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} extraPad />
      <ThinkingBlock evt={evt} defaultExpanded={ctx.thinkingExpanded} streaming={streaming} />
    </div>
  )
}

function ResponseRowInner({ evt, showBadge, ctx, quote, quotePending, turnUsage, turnInputs, turnInputCount, turnStartId, turnDefaultStartAt, turnDefaultStartId, turnDefaultStartType, onPickTurnStart, fetchOlderInputs, retryable, streaming = false, showTimestamp = true, stickyTop = 0 }: { evt: EventPayload; showBadge: boolean; ctx: RowCtx; quote?: { text: string; workerId: string; evtId: string }; quotePending?: boolean; turnUsage?: TurnUsage; turnInputs?: TurnInput[]; turnInputCount?: number; turnStartId?: string; turnDefaultStartAt?: number; turnDefaultStartId?: string; turnDefaultStartType?: string; onPickTurnStart?: (responseId: string, startId: string) => void; fetchOlderInputs?: (beforeId: string) => Promise<TurnInput[]>; retryable?: boolean; streaming?: boolean; showTimestamp?: boolean; stickyTop?: number }) {
  // The quote is resolved by TalkRows against the full list; it is absent while
  // the trigger sits outside the loaded window.
  const ref = quote
  // Only the terminal reply (tool_calls == 0) cites the trigger. A mid-turn
  // reply — folded into the process run — is not the answer to the trigger, so
  // it carries no quoted-input block; regardless of whether it is expanded.
  // Responses without the marker (historical events) keep the previous quote.
  const round = getRoundMeta(evt)
  const quoteIt = !round || round.toolCalls === 0
  return (
    <div
      key={evt.id}
      data-evt-id={evt.id}
      data-response-row=""
      // opt+click goes back to the top of the reply card itself, not the quoted
      // trigger above it, leaving a small gap above the card. Claiming the
      // mousedown keeps the gesture from also starting a text selection; shift
      // is left alone -- on macOS it extends the previous click's selection.
      // Links and the footer's controls keep their clicks.
      onMouseDown={(e) => {
        if (e.altKey && e.button === 0 && !(e.target as Element | null)?.closest?.('a[href], [data-response-footer], [data-response-actions], button')) e.preventDefault()
      }}
      onClick={(e) => {
        if (!e.altKey || (e.target as Element | null)?.closest?.('a[href], [data-response-footer], [data-response-actions], button')) return
        e.preventDefault()
        ctx.scrollToEvent(evt.id, 8, '[data-response-card]')
      }}
      style={{ ...rowBox(ctx, false, true) }}
    >
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} extraPad />
      <ResponseBlock
        evt={evt}
        quotedText={quoteIt ? ref?.text : undefined}
        quotedWorker={quoteIt ? ref?.workerId : undefined}
        quotedEvtId={quoteIt ? ref?.evtId : undefined}
        quotePending={quoteIt && quotePending}
        onQuoteClick={ctx.scrollToEvent}
        onScrollToTop={() => ctx.scrollToEvent(evt.id, 8, '[data-response-card]')}
        onQuickSend={ctx.onQuickSend && (async (text: string) => {
          // Sending from the full-screen reader must not move the conversation
          // behind it: drop follow before the new events arrive.
          ctx.deactivateFollow?.()
          return ctx.onQuickSend!(text)
        })}
        turnUsage={turnUsage}
        turnInputs={turnInputs}
        turnInputCount={turnInputCount}
        turnStartId={turnStartId}
        turnDefaultStartAt={turnDefaultStartAt}
        turnDefaultStartId={turnDefaultStartId}
        turnDefaultStartType={turnDefaultStartType}
        onPickTurnStart={onPickTurnStart ? (startId) => onPickTurnStart(evt.id, startId) : undefined}
        fetchOlderInputs={fetchOlderInputs}
        retryable={retryable}
        viewShown={ctx.viewShown}
        streaming={streaming}
        showTimestamp={showTimestamp}
        stickyTop={stickyTop}
      />
    </div>
  )
}

// turnSig gives a turn's totals a cheap value identity. computeTurnUsage builds
// fresh objects every render, so comparing the references would re-render every
// response row that carries a tally each time an unrelated event arrives.
function turnSig(u?: TurnUsage): string {
  return u
    ? `${u.rounds}|${u.input}|${u.cached}|${u.output}|${u.spent}|${u.elapsed}|${u.startId}|${u.startAt}|${u.startType}`
    : ''
}
// Earlier candidates are a prefix of the shared input list. New messages after
// a response must not invalidate its memoized row, so compare only the prefix
// that row can actually offer.
function sameTurnInputsPrefix(a?: TurnInput[], b?: TurnInput[], count = 0): boolean {
  if (a === b) return true
  if (!a || !b || count <= 0 || a.length < count || b.length < count) return count <= 0
  for (let i = 0; i < count; i++) {
    if (a[i].id !== b[i].id || a[i].index !== b[i].index || a[i].timestamp !== b[i].timestamp ||
        a[i].text !== b[i].text || a[i].hasAttachments !== b[i].hasAttachments) return false
  }
  return true
}
// allEvents is excluded from the comparison on purpose: a live delta changes the
// events array reference but not any already-committed response's quoted input,
// so we'd otherwise re-render every response (and re-parse its markdown) on
// every event. The quote is recomputed only when the row itself re-renders.
const ResponseRow = memo(ResponseRowInner, (prev, next) =>
  prev.evt === next.evt && prev.showBadge === next.showBadge && prev.ctx === next.ctx &&
  prev.streaming === next.streaming && prev.showTimestamp === next.showTimestamp &&
  prev.stickyTop === next.stickyTop &&
  prev.quote?.evtId === next.quote?.evtId &&
  prev.quotePending === next.quotePending &&
  prev.retryable === next.retryable &&
  prev.turnStartId === next.turnStartId &&
  prev.turnInputCount === next.turnInputCount &&
  prev.turnDefaultStartAt === next.turnDefaultStartAt &&
  prev.turnDefaultStartId === next.turnDefaultStartId &&
  prev.turnDefaultStartType === next.turnDefaultStartType &&
  prev.onPickTurnStart === next.onPickTurnStart &&
  prev.fetchOlderInputs === next.fetchOlderInputs &&
  sameTurnInputsPrefix(prev.turnInputs, next.turnInputs, prev.turnInputCount ?? 0) &&
  turnSig(prev.turnUsage) === turnSig(next.turnUsage),
)

function TimeoutRow({ evt, alignRight, showBadge, ctx }: { evt: EventPayload; alignRight: boolean; showBadge: boolean; ctx: RowCtx }) {
  const { colors, t } = ctx
  // A timeout is sent without a target (see isRightAligned); its payload names
  // the caller it fired for.
  const target = evt.target_worker_id || (typeof evt.payload?.caller_id === 'string' ? evt.payload.caller_id : '')
  return (
    <div key={evt.id} style={{ marginBottom: 6, ...rowBox(ctx, alignRight) }}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div style={{ ...cardBox(ctx, alignRight), textAlign: 'left', boxSizing: 'border-box', background: ctx.contentInputBg, border: '1px solid ' + (alignRight ? colors.accent : colors.border), padding: '8px 12px', fontSize: fontSizes.sm, color: colors.textDim }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <span style={{ color: colors.text }}>{t('talk.timeout')}</span>
          {target && <span style={{ color: colors.textDimmed }}>to: {ctx.displayName(target)}</span>}
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
          <EventDetailLink evt={evt} ctx={ctx} />
        </div>
      </div>
    </div>
  )
}

function ApprovalRowImpl({ evt, alignRight, showBadge, decision, segmented, divider, flipped, toggleExpanded, ctx }: { evt: EventPayload; alignRight: boolean; showBadge: boolean; decision?: EventPayload; segmented?: boolean; divider?: boolean; flipped: boolean; toggleExpanded: (key: string) => void; ctx: RowCtx }) {
  const { colors, t } = ctx
  const approved = decision?.type === 'elicitation.response'
    ? decision.payload?.action === 'accept'
    : decision?.payload?.approved === true
  const note = typeof decision?.payload?.note === 'string' ? decision.payload.note : ''
  const requestCtx = evt.type === 'elicitation.request' && evt.payload?.context && typeof evt.payload.context === 'object'
    ? evt.payload.context
    : evt.payload ?? {}
  // A pending request starts open — it is asking for a decision. Once decided
  // it starts folded: the verdict line still shows under the header, the
  // payload stays one click away. expandedContent holds the ids whose state
  // was flipped from this default, so it means "collapsed" while pending and
  // "expanded" once decided.
  const defaultExpanded = !decision
  const isExpanded = flipped ? !defaultExpanded : defaultExpanded
  const statusColor = decision ? (approved ? colors.toolCompleted : colors.toolFailed) : colors.toolRequested
  // The trigger, not the workspace that forwarded the request: that is who the
  // human is being asked to vouch for. The target path is the other half of
  // the decision.
  const origin = typeof requestCtx?.origin === 'string' && requestCtx.origin !== '' ? requestCtx.origin : evt.worker_id
  const targetPath = typeof requestCtx?.path === 'string' ? requestCtx.path : ''
  const reason = typeof evt.payload?.message === 'string' && evt.payload.message !== ''
    ? evt.payload.message
    : t(requestCtx?.action === 'mount.add' ? 'approval.reason.mount.add' : 'approval.reason.generic')
  // Inside a grouped parent+children frame the children share the outer frame:
  // no own margin/border, just a dashed divider like the other segmented rows.
  // A standalone approval keeps its own accent border and spacing.
  const outerStyle: CSSProperties = segmented
    ? { marginBottom: 0, width: '100%' }
    : { marginTop: 16, marginBottom: 6, ...rowBox(ctx, alignRight) }
  const cardStyle: CSSProperties = segmented
    ? {
        width: '100%', boxSizing: 'border-box', textAlign: 'left',
        padding: ctx.tPad, fontSize: fontSizes.base, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
        borderBottom: divider ? '1px dashed ' + colors.borderLight : 'none',
      }
    : {
        ...cardBox(ctx, alignRight),
        textAlign: 'left', boxSizing: 'border-box',
        background: ctx.contentBg,
        border: '1px solid ' + colors.accent,
        padding: '6px 12px', fontSize: fontSizes.base, lineHeight: 1.5, color: colors.textDim,
      }
  return (
    <div key={evt.id} data-evt-id={evt.id} style={outerStyle}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div data-block="" className={!isExpanded ? 'block-card' : undefined} style={cardStyle}>
        <div
          onClick={() => toggleExpanded(evt.id)}
          style={{
            cursor: 'pointer', userSelect: 'none', display: 'flex', alignItems: 'center', gap: 8,
            ...(isExpanded ? {
              position: 'sticky', top: 27, zIndex: 2,
              margin: '-6px -12px 0', padding: '6px 12px 0',
              background: ctx.contentBg,
            } : null),
          }}
        >
          <span style={{ width: 8, height: 8, borderRadius: 4, background: statusColor, flexShrink: 0, opacity: 0.5 }} />
          <span style={{ color: colors.text, fontWeight: 600 }}>{t('talk.approval.title')}</span>
          <span style={{ fontFamily: 'monospace', color: colors.text, fontSize: fontSizes.sm }}>{origin}</span>
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto' }}>{formatTime(evt.timestamp)}</span>
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{isExpanded ? '\u25BE' : '\u25B8'}</span>
        </div>
        {/* The path and the reason survive the fold: they are what the
            decision is about. Only the payload JSON is expandable. */}
        {targetPath && (
          <div style={{ marginTop: 6, fontFamily: 'monospace', fontSize: fontSizes.sm, color: colors.text, wordBreak: 'break-all' }}>{targetPath}</div>
        )}
        <div style={{ marginTop: 6, fontSize: fontSizes.sm, color: colors.textDim }}>{reason}</div>
        {isExpanded && Object.keys(evt.payload ?? {}).length > 0 && (
          <div style={{ background: ctx.contentBg, border: '1px solid ' + colors.borderLight, padding: '6px 8px', marginTop: 8 }}>
            <CollapsibleCode code={JSON.stringify(evt.payload, null, 2)} language="json" />
          </div>
        )}
        {decision ? (
          <div style={{ marginTop: 8, fontSize: fontSizes.sm, color: approved ? colors.toolCompleted : colors.toolFailed }}>
            {approved ? t('talk.approval.approved') : t('talk.approval.rejected')}{note ? ` · ${note}` : ''}
          </div>
        ) : (
          ctx.onDecide && (
            <div style={{ display: 'flex', gap: 8, marginTop: 10 }}>
              <span onClick={() => ctx.onDecide!(evt.id, true)} className="btn-hover" style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, color: colors.accent, borderRadius: 4, padding: '4px 12px', fontSize: fontSizes.md, userSelect: 'none' }}>{t('talk.approval.approve')}</span>
              <span onClick={() => ctx.onDecide!(evt.id, false)} className="btn-hover" style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, color: colors.textDim, borderRadius: 4, padding: '4px 12px', fontSize: fontSizes.md, userSelect: 'none' }}>{t('talk.approval.reject')}</span>
            </div>
          )
        )}
      </div>
    </div>
  )
}

// formatToolDuration renders a call's span in the units a wait is actually felt
// in: seconds, then minutes and seconds. Same shape in both languages; the
// wording lives in the i18n strings so "1 分 23 秒" is not assembled in code.
// Sub-second spans never reach it — see ToolElapsed.
function formatToolDuration(seconds: number, t: RowCtx['t']): string {
  const whole = Math.max(0, Math.floor(seconds))
  if (whole < 60) return t('duration.sec', { s: whole })
  const m = Math.floor(whole / 60)
  const s = whole % 60
  if (m < 60) return s ? t('duration.minSec', { m, s }) : t('duration.min', { m })
  const h = Math.floor(m / 60)
  return t('duration.hourMin', { h, m: m % 60 })
}

// ToolElapsed is the time badge on a tool card: the call's own span, ticking
// while the reply is out and frozen once it lands. Both ends are event
// timestamps in Unix milliseconds, so the span is exact whether the card was
// watched live or loaded from history — and a sub-second call reads in
// milliseconds instead of rounding away to "under a second".
//
// The tick lives in this child rather than the row: rows are memoized on their
// event, so a per-row clock is what lets a running card count up without
// re-rendering the timeline around it.
function ToolElapsed({ startedAt, endedAt, t, color, size, sep }: {
  startedAt: number
  // undefined while the reply is still out.
  endedAt?: number
  t: RowCtx['t']
  color: string
  size: number
  // The meta row's divider, printed only when the badge itself is: a card with
  // no duration must not leave a dangling "|" behind.
  sep?: ReactNode
}) {
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    if (endedAt !== undefined) return
    // 100ms while it runs: the badge is showing milliseconds at this point, and
    // a once-a-second tick would make them look frozen.
    const id = window.setInterval(() => setNow(Date.now()), 100)
    return () => window.clearInterval(id)
  }, [endedAt])

  const done = endedAt !== undefined
  const spanMs = Math.max(0, (endedAt ?? now) - startedAt)
  const secs = Math.floor(spanMs / 1000)
  // Never "0 毫秒": a sub-second span is at least a millisecond, and a zero
  // would read as "not measured".
  const text = secs < 1
    ? t('duration.ms', { ms: Math.max(1, Math.round(spanMs)) })
    : formatToolDuration(secs, t)
  return (
    <>
      {sep}
      <span style={{ color, fontSize: size, whiteSpace: 'nowrap', fontVariantNumeric: 'tabular-nums' }}>
        {done ? t('tool.time.done', { d: text }) : t('tool.time.running', { d: text })}
      </span>
    </>
  )
}

function ToolRowImpl({ evt, alignRight, showBadge, resultEvt, partial, usage, interrupted, segmented, divider, open, toggleTool, ctx }: { evt: EventPayload; alignRight: boolean; showBadge: boolean; resultEvt?: EventPayload; partial: string; usage?: UsageParts; interrupted?: boolean; segmented?: boolean; divider?: boolean; open: boolean; toggleTool: (key: string) => void; ctx: RowCtx }) {
  const { colors, t, dark, isMobile } = ctx
  const [cancelSent, setCancelSent] = useState(false)
  useEffect(() => { if (resultEvt) setCancelSent(false) }, [resultEvt])
  const canStop = !resultEvt && !interrupted && !!evt.request_id && !isToolResult(evt.type) && !!ctx.onCancelRequest
  const stopButton = canStop ? (
    <span
      role="button"
      title={t('talk.stop.tooltip')}
      onClick={(e) => {
        e.stopPropagation()
        if (cancelSent) return
        setCancelSent(true)
        ctx.onCancelRequest!(evt.request_id!)
      }}
      style={{
        cursor: cancelSent ? 'default' : 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
        color: cancelSent ? colors.textDimmed : colors.toolFailed,
        border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)',
        padding: '0 6px', fontSize: fontSizes.xs,
      }}
    >
      {cancelSent ? t('talk.stopping') : t('talk.stop')}
    </span>
  ) : null
  // Accordion state lives in TalkView and arrives as a per-row boolean: putting
  // it in ctx would replace the shared object on every toggle and re-render the
  // whole memoized timeline.
  const isExpanded = open
  const content = toolContent(evt, isExpanded)
  const mergedResult = resultEvt ? toolContent(resultEvt, isExpanded) : ''
  // A code-running call (`run`) is read as code: its source is the body, the
  // remaining payload is arguments, and the reply is the result. Everything
  // else is still an argument object. One ordered list, one renderer.
  const source = toolSource(evt)
  const args = source ? toolArgs(evt, isExpanded) : ''
  const sections: { label?: string; code: string; language: string; hint?: boolean }[] = []
  if (source) {
    sections.push({ code: source, language: 'javascript' })
    if (args) sections.push({ label: t('talk.arguments'), code: args, language: 'json' })
    if (mergedResult) sections.push({ label: t('talk.result'), code: mergedResult, language: 'json' })
  } else if (resultEvt) {
    sections.push(content
      ? { label: t('talk.arguments'), code: content, language: 'json' }
      : { label: t('talk.arguments'), code: t('talk.arguments.empty'), language: 'json', hint: true })
    if (partial) sections.push({ label: t('talk.progress'), code: partial, language: 'json' })
    sections.push({ label: t('talk.result'), code: mergedResult, language: 'json' })
  } else {
    // An empty argument object is still worth naming: otherwise the expanded
    // call shows a blank 参数 section and looks like the UI dropped the args.
    sections.push(content
      ? { label: t('talk.arguments'), code: content, language: 'json' }
      : { label: t('talk.arguments'), code: t('talk.arguments.empty'), language: 'json', hint: true })
  }
  const contentLen = (source || toolContent(evt, false)).length +
    (resultEvt ? toolContent(resultEvt, false).length : 0)
  const summary = toolSummary(evt)
  const asyncBadge = evt.async ? (
    <span style={{ marginLeft: 4, padding: '0 4px', border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)', color: colors.accentDim, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>
      {t('talk.async')}
    </span>
  ) : null
  const statusColor = resultEvt
    ? resultEvt.type === 'request.completed' ? colors.toolCompleted
    : resultEvt.type === 'request.failed' ? colors.toolFailed
    : colors.textDim
    : evt.type === 'request.completed' ? colors.toolCompleted
    : evt.type === 'request.failed' ? colors.toolFailed
    : evt.type === 'request.rejected' ? colors.textDim
    : evt.request_id ? colors.toolRequested
    : colors.textDimmed
  const toolLabel = isToolResult(evt.type)
    ? evt.type === 'request.completed' ? t('talk.result')
    : evt.type === 'request.failed' ? t('talk.failed')
    : evt.type === 'request.canceled' ? t('talk.canceled')
    : t('talk.rejected')
    : t('talk.call')
  const streamingPartial = !resultEvt ? partial : ''
  const dir = ctx.directionOf(evt, alignRight)
  const segSep = <span style={{ color: colors.textDimmed, opacity: 0.6 }}>|</span>
  // Time spent on the call. Only a calling card has a start to measure from (a
  // result rendered on its own does not), and a call the turn dropped never
  // answered, so it shows no number at all rather than one that keeps climbing.
  // The separator rides with the badge: ToolElapsed decides whether it has a
  // duration to print at all.
  const elapsedBadge = (sep?: ReactNode) => (
    !interrupted && !isToolResult(evt.type) ? (
      <ToolElapsed
        startedAt={evt.timestamp}
        endedAt={resultEvt?.timestamp}
        t={t} color={colors.textDimmed} size={fontSizes.xs} sep={sep}
      />
    ) : null
  )
  // A grouped member (a run block or one of its sub-calls) stacks inside the
  // shared frame: no outer margin, no own border/radius — just a dashed bottom
  // divider (lighter than the frame) so adjacent rows read as one connected box,
  // the shared edge being the divider.
  const outerStyle: CSSProperties = segmented
    ? { marginBottom: 0, width: '100%' }
    : { marginBottom: 6, ...rowBox(ctx, alignRight) }
  // Tool cards carry the page's opaque canvas color as their own background,
  // so they stay readable over a background image/pattern and never let it
  // bleed through their content.
  const cardStyle: CSSProperties = segmented
    ? {
        textAlign: 'left', boxSizing: 'border-box', width: '100%',
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
        borderBottom: divider ? '1px dashed ' + colors.borderLight : 'none',
      }
    : {
        ...cardBox(ctx, alignRight),
        textAlign: 'left', boxSizing: 'border-box',
        border: '1px solid ' + (isExpanded ? colors.accent : colors.border),
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
      }
  return (
    <div key={evt.id} style={outerStyle}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div
        data-block=""
        className={!isExpanded ? 'block-card' : undefined}
        style={cardStyle}
      >
        <div
          onClick={() => toggleTool(evt.id)}
          style={{
            cursor: 'pointer', userSelect: 'none',
            // Expanded argument/result cards can be much taller than the
            // viewport: keep the call header parked at the top (under the
            // sticky run chip at 27px, matching ThinkingBlock's header).
            ...(isExpanded ? {
              position: 'sticky', top: 27, zIndex: 2,
              margin: '-6px -12px 0', padding: '6px 12px 0',
              background: ctx.contentBg,
            } : null),
          }}
        >
          {isMobile ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, whiteSpace: 'nowrap', minWidth: 0, flex: '1 1 auto' }}>
                <span style={{ width: 8, height: 8, borderRadius: 4, background: statusColor, flexShrink: 0, opacity: 0.5 }} />
                <span style={{ color: colors.textDim, fontSize: ctx.tFontSize, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>{toolLabel} {summary}</span>
                {asyncBadge}
              </span>
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, marginLeft: 'auto', flexShrink: 0 }}>
                {stopButton}
                {elapsedBadge()}
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{isExpanded ? '\u25BE' : '\u25B8'}</span>
              </span>
            </div>
          ) : (
            <div className="tool-card-head">
              <div
                style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}
                title={[`${toolLabel} ${summary}`, contentLen > 0 ? t('thinking.chars', { n: contentLen }) : '', dir, formatTime(evt.timestamp)].filter(Boolean).join(' · ')}
              >
                <span className="tool-head-title" style={{ display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
                  <span style={{ width: 8, height: 8, borderRadius: 4, background: statusColor, flexShrink: 0, opacity: 0.5 }} />
                  <span className="tool-head-label" style={{ color: colors.textDim, fontSize: ctx.tFontSize }}>{toolLabel} {summary}</span>
                  {asyncBadge}
                </span>
                {contentLen > 0 && (
                  <span className="tool-opt tool-opt-chars" style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>
                    {segSep}<span>{t('thinking.chars', { n: contentLen })}</span>
                  </span>
                )}
                {dir && (
                  <span className="tool-opt tool-opt-dir" style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>
                    {segSep}<span>{dir}</span>
                  </span>
                )}
                {/* The round that dispatched this call, right before the time. */}
                {usage && (
                  <span className="tool-opt tool-opt-usage">
                    {segSep}<UsageLabel usage={usage} isMobile={false} compact />
                  </span>
                )}
                {!interrupted && !isToolResult(evt.type) && (
                  <span className="tool-opt tool-opt-elapsed">
                    {elapsedBadge(segSep)}
                  </span>
                )}
                <span className="tool-head-right">
                  {stopButton}
                  <span className="tool-opt tool-opt-time" style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{formatTime(evt.timestamp)}</span>
                  <span className="tool-opt tool-opt-detail">
                    <EventDetailLink evt={evt} ctx={ctx} />
                  </span>
                </span>
              </div>
            </div>
          )}
        </div>
        {isMobile && isExpanded && (
          <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', rowGap: 4, columnGap: 8, marginTop: 6, paddingTop: 6, borderTop: '1px solid ' + (dark ? 'rgba(128,128,128,0.2)' : 'rgba(128,128,128,0.15)'), fontSize: fontSizes.sm, color: colors.textDimmed }}>
            {dir && <span style={{ whiteSpace: 'nowrap' }}>{dir}</span>}
            <span style={{ marginLeft: 'auto', display: 'inline-flex', alignItems: 'center', gap: 8, whiteSpace: 'nowrap' }}>
              {usage && <UsageLabel usage={usage} isMobile compact />}
              <span>{formatTime(evt.timestamp)}</span>
              <EventDetailLink evt={evt} ctx={ctx} />
            </span>
          </div>
        )}
        {isExpanded && sections.map((sec, i) => (
          <div
            key={i}
            style={{
              marginTop: i === 0 ? 6 : 10,
              paddingTop: i === 0 ? 6 : 10,
              borderTop: '1px solid ' + (dark ? 'rgba(128,128,128,0.2)' : 'rgba(128,128,128,0.15)'),
            }}
          >
            {sec.label && (
              <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 4, textTransform: 'uppercase', letterSpacing: '0.5px' }}>{sec.label}</div>
            )}
            {sec.hint
              ? <div style={{ fontStyle: 'italic', color: colors.textDimmed, fontSize: fontSizes.sm }}>{sec.code}</div>
              : <CollapsibleCode code={sec.code} language={sec.language} />}
          </div>
        ))}
        {streamingPartial && (
          <div style={{ marginTop: 6, paddingTop: 6, borderTop: '1px solid ' + (dark ? 'rgba(128,128,128,0.2)' : 'rgba(128,128,128,0.15)') }}>
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 4, textTransform: 'uppercase', letterSpacing: '0.5px' }}>{t('talk.progress')}</div>
            <CollapsibleCode code={streamingPartial} language="json" />
            <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginTop: 4, fontStyle: 'italic' }}>⏳ output streaming…</div>
          </div>
        )}
      </div>
    </div>
  )
}

// ProgressRow renders a standalone durable request.progressed event at its
// real position in the timeline. It is intentionally separate from the
// invocation ToolRow: the card can also fold progress via computeToolPartials,
// but the chronological row preserves when the update arrived.
function ProgressRowImpl({ evt, callEvt, alignRight, showBadge, segmented, divider, open, active = false, toggleTool, ctx }: {
  evt: EventPayload
  callEvt?: EventPayload
  alignRight: boolean
  showBadge: boolean
  segmented?: boolean
  divider?: boolean
  open: boolean
  active?: boolean
  toggleTool: (key: string) => void
  ctx: RowCtx
}) {
  const { colors, t, dark } = ctx
  const [cancelSent, setCancelSent] = useState(false)
  useEffect(() => { if (!active) setCancelSent(false) }, [active])
  const canStop = active && !!evt.request_id && !!ctx.onCancelRequest
  const stopButton = canStop ? (
    <span
      role="button"
      title={t('talk.stop.tooltip')}
      onClick={(e) => {
        e.stopPropagation()
        if (cancelSent) return
        setCancelSent(true)
        ctx.onCancelRequest!(evt.request_id!)
      }}
      style={{
        cursor: cancelSent ? 'default' : 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
        color: cancelSent ? colors.textDimmed : colors.toolFailed,
        border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)',
        padding: '0 6px', fontSize: fontSizes.xs,
      }}
    >
      {cancelSent ? t('talk.stopping') : t('talk.stop')}
    </span>
  ) : null
  const content = toolContent(evt, true)
  const summary = callEvt ? toolSummary(callEvt) : toolSummary(evt)
  const target = callEvt?.target_worker_id ? ' → ' + callEvt.target_worker_id : ''
  const outerStyle: CSSProperties = segmented
    ? { marginBottom: 0, width: '100%' }
    : { marginBottom: 6, ...rowBox(ctx, alignRight) }
  const cardStyle: CSSProperties = segmented
    ? {
        textAlign: 'left', boxSizing: 'border-box', width: '100%',
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
        borderBottom: divider ? '1px dashed ' + colors.borderLight : 'none',
      }
    : {
        ...cardBox(ctx, alignRight),
        textAlign: 'left', boxSizing: 'border-box',
        border: '1px solid ' + colors.border,
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
      }
  const sepColor = dark ? 'rgba(128,128,128,0.2)' : 'rgba(128,128,128,0.15)'
  return (
    <div key={evt.id} data-evt-id={evt.id} style={outerStyle}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div data-block="" data-request-progress={evt.request_id || ''} style={cardStyle}>
        <div onClick={() => toggleTool(evt.id)} style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, cursor: 'pointer', userSelect: 'none' }}>
          <span style={{ width: 8, height: 8, borderRadius: 4, background: colors.accent, flexShrink: 0, opacity: 0.6 }} />
          <span style={{ color: colors.textDim, fontSize: ctx.tFontSize, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>
            {t('talk.progress')} {summary}{target}
          </span>
          <span style={{ marginLeft: 'auto', display: 'inline-flex', alignItems: 'center', gap: 8, flexShrink: 0 }}>
            {stopButton}
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{formatTime(evt.timestamp)}</span>
            <EventDetailLink evt={evt} ctx={ctx} />
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{open ? '▾' : '▸'}</span>
          </span>
        </div>
        {open && content && (
          <div style={{ marginTop: 6, paddingTop: 6, borderTop: '1px solid ' + sepColor }}>
            <CollapsibleCode code={content} language="json" foldHeight={160} />
          </div>
        )}
      </div>
    </div>
  )
}

// AsyncResultRow is the standalone terminal event for an async invocation,
// rendered at the completion's real timestamp while the same event still pairs
// into its invocation card through request_id.
function AsyncResultRowImpl({ evt, callEvt, alignRight, showBadge, segmented, divider, open, toggleTool, ctx }: {
  evt: EventPayload
  callEvt?: EventPayload
  alignRight: boolean
  showBadge: boolean
  segmented?: boolean
  divider?: boolean
  open: boolean
  toggleTool: (key: string) => void
  ctx: RowCtx
}) {
  const { colors, t, dark } = ctx
  const content = toolContent(evt, true)
  const label = evt.type === 'request.completed' ? t('talk.result')
    : evt.type === 'request.failed' ? t('talk.failed')
    : evt.type === 'request.canceled' ? t('talk.canceled')
    : t('talk.rejected')
  const summary = callEvt ? toolSummary(callEvt) : toolSummary(evt)
  const target = callEvt?.target_worker_id ? ' → ' + callEvt.target_worker_id : ''
  const statusColor = evt.type === 'request.completed' ? colors.toolCompleted : evt.type === 'request.failed' ? colors.toolFailed : colors.textDim
  const outerStyle: CSSProperties = segmented
    ? { marginBottom: 0, width: '100%' }
    : { marginBottom: 6, ...rowBox(ctx, alignRight) }
  const cardStyle: CSSProperties = segmented
    ? {
        textAlign: 'left', boxSizing: 'border-box', width: '100%',
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
        borderBottom: divider ? '1px dashed ' + colors.borderLight : 'none',
      }
    : {
        ...cardBox(ctx, alignRight),
        textAlign: 'left', boxSizing: 'border-box',
        border: '1px solid ' + colors.border,
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
      }
  const sepColor = dark ? 'rgba(128,128,128,0.2)' : 'rgba(128,128,128,0.15)'
  return (
    <div key={evt.id} data-evt-id={evt.id} style={outerStyle}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div data-block="" data-async-result={evt.request_id || ''} style={cardStyle}>
        <div onClick={() => toggleTool(evt.id)} style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, cursor: 'pointer', userSelect: 'none' }}>
          <span style={{ width: 8, height: 8, borderRadius: 4, background: statusColor, flexShrink: 0, opacity: 0.5 }} />
          <span style={{ color: colors.textDim, fontSize: ctx.tFontSize, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>
            {label} {summary}{target}
          </span>
          <span style={{ padding: '0 4px', border: '1px solid ' + colors.border, borderRadius: 'var(--niq-control-radius)', color: colors.accentDim, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>
            {t('talk.async')}
          </span>
          <span style={{ marginLeft: 'auto', display: 'inline-flex', alignItems: 'center', gap: 8, flexShrink: 0 }}>
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{formatTime(evt.timestamp)}</span>
            <EventDetailLink evt={evt} ctx={ctx} />
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{open ? '▾' : '▸'}</span>
          </span>
        </div>
        {open && content && (
          <div style={{ marginTop: 6, paddingTop: 6, borderTop: '1px solid ' + sepColor }}>
            <CollapsibleCode code={content} language="json" />
          </div>
        )}
      </div>
    </div>
  )
}

// InvalidToolCallRow renders reason.invalid_tool_call: a model tool call that
// failed local validation before dispatch, so there is no target capability
// event and no request.* reply to pair with. It is a terminal failed card of its
// own — no elapsed badge, no result lookup — with the validation error and the
// exact raw arguments (copyable) expanded on demand.
function InvalidToolCallRowImpl({ evt, alignRight, showBadge, segmented, divider, open, toggleTool, ctx }: {
  evt: EventPayload
  alignRight: boolean
  showBadge: boolean
  segmented?: boolean
  divider?: boolean
  open: boolean
  toggleTool: (key: string) => void
  ctx: RowCtx
}) {
  const { colors, t, dark, isMobile } = ctx
  const payload = (evt.payload ?? {}) as Partial<InvalidToolCallPayload>
  const name = typeof payload.name === 'string' ? payload.name : ''
  const error = typeof payload.error === 'string' ? payload.error : payload.error == null ? '' : String(payload.error)
  const rawArgs = typeof payload.raw_arguments === 'string'
    ? payload.raw_arguments
    : payload.raw_arguments == null ? '' : JSON.stringify(payload.raw_arguments, null, 2)
  const callId = typeof payload.call_id === 'string' ? payload.call_id : (evt.request_id || '')
  const [copied, setCopied] = useState(false)
  const copyTimer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(copyTimer.current), [])

  const copyArgs = async () => {
    try { await copyText(rawArgs) } catch { /* clipboard unavailable; still show feedback */ }
    setCopied(true)
    window.clearTimeout(copyTimer.current)
    copyTimer.current = window.setTimeout(() => setCopied(false), 1500)
  }

  const outerStyle: CSSProperties = segmented
    ? { marginBottom: 0, width: '100%' }
    : { marginBottom: 6, ...rowBox(ctx, alignRight) }
  // Same card surface/border as the other process blocks; the failed state
  // lives in the badge and error text rather than a special left rail.
  const cardStyle: CSSProperties = segmented
    ? {
        textAlign: 'left', boxSizing: 'border-box', width: '100%',
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
        borderBottom: divider ? '1px dashed ' + colors.borderLight : 'none',
      }
    : {
        ...cardBox(ctx, alignRight),
        textAlign: 'left', boxSizing: 'border-box',
        border: '1px solid ' + (open ? colors.accent : colors.border),
        padding: ctx.tPad, fontSize: ctx.tFontSize, lineHeight: 1.5, color: colors.textDim,
        background: ctx.contentBg,
      }
  const sepColor = dark ? 'rgba(128,128,128,0.2)' : 'rgba(128,128,128,0.15)'
  const sectionLabel: CSSProperties = {
    fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 4,
    textTransform: 'uppercase', letterSpacing: '0.5px',
  }

  return (
    <div key={evt.id} data-evt-id={evt.id} style={outerStyle}>
      <RowBadge ctx={ctx} workerId={evt.worker_id} showBadge={showBadge} alignRight={alignRight} extraPad />
      <div
        data-block=""
        data-invalid-tool-call=""
        className={!open ? 'block-card' : undefined}
        style={cardStyle}
      >
        <div
          data-invalid-tool-call-head=""
          onClick={() => toggleTool(evt.id)}
          style={{
            cursor: 'pointer', userSelect: 'none',
            ...(open ? {
              position: 'sticky', top: 27, zIndex: 2,
              margin: '-6px -12px 0', padding: '6px 12px 0',
              background: ctx.contentBg,
            } : null),
          }}
        >
          {isMobile ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, whiteSpace: 'nowrap', minWidth: 0, flex: '0 1 auto' }}>
                <span data-invalid-tool-call-dot="" aria-hidden style={{ width: 8, height: 8, borderRadius: 4, background: colors.toolFailed, flexShrink: 0, opacity: 0.5 }} />
                <span data-invalid-tool-call-badge="" className="tool-head-label" style={{ color: colors.textDim, fontSize: ctx.tFontSize }}>
                  {t('talk.invalidToolCall.badge')}
                </span>
              </span>
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, marginLeft: 'auto', flexShrink: 0 }}>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap' }}>{open ? '\u25BE' : '\u25B8'}</span>
              </span>
            </div>
          ) : (
            <div className="tool-card-head">
              <div
                style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}
                title={[t('talk.invalidToolCall.badge'), formatTime(evt.timestamp)].join(' · ')}
              >
                <span className="tool-head-title" style={{ display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
                  <span data-invalid-tool-call-dot="" aria-hidden style={{ width: 8, height: 8, borderRadius: 4, background: colors.toolFailed, flexShrink: 0, opacity: 0.5 }} />
                  <span data-invalid-tool-call-badge="" className="tool-head-label" style={{ color: colors.textDim, fontSize: ctx.tFontSize }}>
                    {t('talk.invalidToolCall.badge')}
                  </span>
                </span>
                <span className="tool-head-right">
                  <span data-invalid-tool-call-time="" className="tool-opt tool-opt-time" style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{formatTime(evt.timestamp)}</span>
                  <span className="tool-opt tool-opt-detail"><EventDetailLink evt={evt} ctx={ctx} /></span>
                </span>
              </div>
            </div>
          )}
        </div>
        {open && (
          <div style={{ marginTop: 8, paddingTop: 8, borderTop: '1px solid ' + sepColor }}>
            {(name || callId) && (
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px 14px', marginBottom: 8, fontSize: fontSizes.xs, color: colors.textDimmed }}>
                {name && (
                  <span>
                    {t('talk.invalidToolCall.name')}{' '}
                    <span style={{ fontFamily: 'monospace', color: colors.text }}>{name}</span>
                  </span>
                )}
                {callId && (
                  <span>
                    {t('talk.invalidToolCall.callId')}{' '}
                    <span data-invalid-tool-call-id="" style={{ fontFamily: 'monospace', color: colors.text }}>{callId}</span>
                  </span>
                )}
              </div>
            )}
            <div style={sectionLabel}>{t('talk.invalidToolCall.error')}</div>
            <div
              data-invalid-tool-call-error=""
              style={{
                whiteSpace: 'pre-wrap', wordBreak: 'break-word',
                fontFamily: 'monospace', fontSize: fontSizes.sm, lineHeight: 1.5,
                color: colors.toolFailed,
                background: withAlphaColor(colors.toolFailed, 0.08),
                border: '1px solid ' + withAlphaColor(colors.toolFailed, 0.35),
                borderRadius: 4, padding: '6px 8px',
              }}
            >
              {error || t('talk.invalidToolCall.error.empty')}
            </div>
            <div style={{ marginTop: 10, paddingTop: 8, borderTop: '1px dashed ' + colors.borderLight }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 4 }}>
                <div style={{ ...sectionLabel, marginBottom: 0 }}>{t('talk.invalidToolCall.rawArguments')}</div>
                {rawArgs && (
                  <TextButton
                    size="xs"
                    tone="dim"
                    onClick={(e) => { e.stopPropagation(); void copyArgs() }}
                    title={t('talk.invalidToolCall.copy.tooltip')}
                    style={{ marginLeft: 'auto' }}
                  >
                    {copied ? t('talk.invalidToolCall.copied') : t('talk.invalidToolCall.copy')}
                  </TextButton>
                )}
              </div>
              {rawArgs ? (
                <div data-invalid-tool-call-raw="">
                  <CollapsibleCode code={rawArgs} language="json" />
                </div>
              ) : (
                <div style={{ fontStyle: 'italic', color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('talk.invalidToolCall.rawArguments.empty')}</div>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}

// Rows are memoized so a live SSE event only re-renders rows whose data
// actually changed (the streaming tail), not all of them — the measured
// bottleneck is per-event full-list script cost, so skipping unchanged rows
// (no markdown re-parse / no element rebuild for that subtree) is the win.
// Simple rows use default shallow compare on { evt, alignRight, showBadge,
// ctx }; the volatile-data rows compare their resolved result/decision/partial
// plus the (memoized, stable) ctx.
const MemoInputRow = memo(InputRow)
const MemoAbortRow = memo(AbortRow)

const MemoTimeoutRow = memo(TimeoutRow)
const MemoCancelRow = memo(CancelRow)
const MemoReasonStartRow = memo(ReasonStartRow)
const MemoInterruptedRow = memo(InterruptedRow)
const MemoThinkingRow = memo(ThinkingRow)
const MemoApprovalRow = memo(ApprovalRowImpl, (p, n) =>
  p.evt === n.evt && p.alignRight === n.alignRight && p.showBadge === n.showBadge &&
  p.decision === n.decision && p.segmented === n.segmented && p.divider === n.divider &&
  p.flipped === n.flipped && p.toggleExpanded === n.toggleExpanded && p.ctx === n.ctx,
)
const MemoToolRow = memo(ToolRowImpl,
  (p, n) =>
    p.evt === n.evt && p.alignRight === n.alignRight && p.showBadge === n.showBadge &&
    p.resultEvt === n.resultEvt && p.partial === n.partial && p.usage === n.usage &&
    p.interrupted === n.interrupted && p.segmented === n.segmented && p.divider === n.divider &&
    p.open === n.open && p.toggleTool === n.toggleTool && p.ctx === n.ctx,
)
const MemoProgressRow = memo(ProgressRowImpl,
  (p, n) =>
    p.evt === n.evt && p.callEvt === n.callEvt && p.alignRight === n.alignRight &&
    p.showBadge === n.showBadge && p.segmented === n.segmented && p.divider === n.divider &&
    p.open === n.open && p.active === n.active && p.toggleTool === n.toggleTool && p.ctx === n.ctx,
)
const MemoAsyncResultRow = memo(AsyncResultRowImpl,
  (p, n) =>
    p.evt === n.evt && p.callEvt === n.callEvt && p.alignRight === n.alignRight &&
    p.showBadge === n.showBadge && p.segmented === n.segmented && p.divider === n.divider &&
    p.open === n.open && p.toggleTool === n.toggleTool && p.ctx === n.ctx,
)
const MemoInvalidToolCallRow = memo(InvalidToolCallRowImpl,
  (p, n) =>
    p.evt === n.evt && p.alignRight === n.alignRight && p.showBadge === n.showBadge &&
    p.segmented === n.segmented && p.divider === n.divider &&
    p.open === n.open && p.toggleTool === n.toggleTool && p.ctx === n.ctx,
)

// Note: response rows are memoized above (ResponseRow) ignoring allEvents on
// purpose, so they don't re-render on every event.
export {
  MemoInputRow as InputRow, MemoAbortRow as AbortRow, RetryRequestRow,
  MemoTimeoutRow as TimeoutRow, MemoCancelRow as CancelRow, MemoReasonStartRow as ReasonStartRow,
  MemoInterruptedRow as InterruptedRow, RateLimitedRow,
  MemoThinkingRow as ThinkingRow, ResponseRow,
  MemoApprovalRow as ApprovalRow, MemoToolRow as ToolRow,
  MemoProgressRow as ProgressRow, MemoAsyncResultRow as AsyncResultRow,
  MemoInvalidToolCallRow as InvalidToolCallRow,
}
