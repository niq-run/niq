// Shared visual grammar for every inline placeholder chip (skill/program
// reference, @-mention, pasted image/file) and the hover card that shows a
// chip's details. The composer widgets build their DOM directly with these helpers,
// while the transcript's React component reuses the same style objects, so
// both surfaces stay pixel-identical.
import type { CSSProperties } from 'react'
import { fontSizes, POPUP_RADIUS, type Palette } from '../../theme'
import type { StringKey } from '../../i18n'
import type { ReferenceInfo, WorkerChipInfo } from '../../services/references'

export interface ChipParts {
  kindLabel: string
  name: string
  meta?: string
}

export type Translate = (key: StringKey, vars?: Record<string, string | number>) => string

export function chipStyle(colors: Palette): CSSProperties {
  return {
    display: 'inline-flex',
    // Centre every part of the chip inside its own frame, and centre the frame
    // on the text line: baseline alignment pushed the smaller kind/meta labels
    // down relative to the name, so the whole label read low inside the box.
    alignItems: 'center',
    gap: '4px',
    verticalAlign: 'middle',
    maxWidth: '100%',
    padding: '0 6px',
    // Pin the frame to the editor's own line (1.5em at its 16px body size): a
    // chip that grew taller than the line dragged the caret with it, so the
    // caret no longer looked centred on the text beside it.
    height: '1.5em',
    // Horizontal breathing room only: a chip already stands as tall as the
    // text line, and vertical margins pushed the line box taller than the
    // caret, leaving the caret visibly off-centre from the text beside it.
    margin: '0 1px',
    borderRadius: '4px',
    border: '1px solid ' + colors.accentBorder,
    backgroundColor: colors.accentBg,
    color: colors.accent,
    lineHeight: 1.35,
    whiteSpace: 'nowrap',
  }
}

export const chipKindStyle: CSSProperties = {
  fontSize: '0.8em',
  opacity: 0.75,
  flexShrink: 0,
  lineHeight: 1,
}

export const chipNameStyle: CSSProperties = {
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  lineHeight: 1.35,
}

// Reference names (skill/program) are often lowercase Latin without ascenders
// or descenders, so their visual weight sits low inside the centred line box:
// a 1px optical lift centres them. Mention targets ("Alpha 前端", …) already
// centre under plain box alignment, so they keep chipNameStyle unshifted —
// lifting those too made them read high inside the chip.
export const chipNameLiftStyle: CSSProperties = {
  ...chipNameStyle,
  position: 'relative',
  top: '-1px',
}

export function chipMetaStyle(colors: Palette): CSSProperties {
  return {
    fontSize: '0.85em',
    color: colors.textDim,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    lineHeight: 1.35,
  }
}

export function createChipElement(
  colors: Palette,
  parts: ChipParts,
  rootClass: string,
  nameStyle: CSSProperties = chipNameStyle,
): HTMLSpanElement {
  const chip = document.createElement('span')
  chip.className = rootClass
  Object.assign(chip.style, chipStyle(colors))
  const kind = document.createElement('span')
  kind.className = 'cm-ref-kind'
  kind.textContent = parts.kindLabel
  Object.assign(kind.style, chipKindStyle)
  const name = document.createElement('span')
  name.className = 'cm-ref-name'
  name.textContent = parts.name
  Object.assign(name.style, nameStyle)
  chip.append(kind, name)
  if (parts.meta) {
    const meta = document.createElement('span')
    meta.className = 'cm-ref-meta'
    meta.textContent = parts.meta
    Object.assign(meta.style, chipMetaStyle(colors))
    chip.append(meta)
  }
  return chip
}

// ── Hover card ──

export interface HoverField {
  label: string
  value: string
}

export interface HoverCardContent {
  header?: { kind?: string; name: string }
  description?: string
  fields?: HoverField[]
  image?: { src: string; alt?: string }
}

let hoverCard: HTMLDivElement | null = null
let hoverAnchor: HTMLElement | null = null
let hideTimer: number | null = null
// Finishing the trip from a chip to its card takes a few frames; keeping the
// card alive briefly after the pointer leaves lets the pointer cross the gap
// and land on the card instead of seeing it vanish.
const HOVER_HIDE_DELAY_MS = 180

function clearHideTimer() {
  if (hideTimer != null) {
    window.clearTimeout(hideTimer)
    hideTimer = null
  }
}

function hideHoverCardNow(immediate = false) {
  clearHideTimer()
  if (!hoverCard) return
  hoverCard.style.pointerEvents = 'none'
  if (immediate) {
    // Teardown/scroll/resize must not leave a fading card pinned to a moved
    // anchor: skip the transition and vanish at once.
    hoverCard.style.transition = 'none'
    hoverCard.style.opacity = '0'
    hoverCard.style.visibility = 'hidden'
  } else {
    // The stylesheet transition fades opacity over a few frames while
    // visibility stays visible until the fade finishes.
    hoverCard.style.opacity = '0'
    hoverCard.style.visibility = 'hidden'
  }
  hoverAnchor = null
}

function ensureHoverCard(colors: Palette): HTMLDivElement {
  if (hoverCard) return hoverCard
  const el = document.createElement('div')
  el.setAttribute('data-niq-hover-card', '')
  document.body.appendChild(el)
  hoverCard = el
  // Fade in/out without sliding: the card stays positioned at its anchor and
  // only its opacity transitions. Hidden cards are also out of hit-testing.
  Object.assign(el.style, {
    position: 'fixed',
    zIndex: '500',
    opacity: '0',
    visibility: 'hidden',
    pointerEvents: 'none',
    transition: 'opacity 150ms ease, visibility 150ms ease',
  })
  // Keep the palette in sync: the card is recreated without listeners and
  // restyled on every show, so only the base chrome lives here.
  void colors
  // The card itself is interactive: entering it cancels a pending leave, and
  // leaving it dismisses after the same short grace period.
  el.addEventListener('mouseenter', clearHideTimer)
  el.addEventListener('mouseleave', () => hideChipHover())
  // Scrolling or resizing moves the anchor out from under the card; dismiss it
  // rather than leaving a floating card pinned to stale coordinates.
  window.addEventListener('scroll', () => hideChipHover(undefined, true), true)
  window.addEventListener('resize', () => hideChipHover(undefined, true))
  return el
}

function renderHoverCard(el: HTMLDivElement, content: HoverCardContent, colors: Palette) {
  Object.assign(el.style, {
    minWidth: '180px',
    maxWidth: '340px',
    padding: '12px',
    display: 'flex',
    flexDirection: 'column',
    gap: '8px',
    background: colors.overlayBg,
    border: '1px solid ' + colors.border,
    borderRadius: POPUP_RADIUS + 'px',
    boxShadow: 'var(--niq-popup-shadow)',
    color: colors.text,
    fontSize: fontSizes.sm + 'px',
    lineHeight: 1.5,
    boxSizing: 'border-box',
    cursor: 'default',
    // Interactive: the pointer can move onto the card to read/select details.
    overflow: 'visible',
  } as CSSProperties)
  el.replaceChildren()

  if (content.image?.src) {
    const img = document.createElement('img')
    img.src = content.image.src
    img.alt = content.image.alt || ''
    Object.assign(img.style, {
      display: 'block',
      maxWidth: '316px',
      maxHeight: '180px',
      width: 'auto',
      height: 'auto',
      objectFit: 'contain',
      borderRadius: '4px',
      border: '1px solid ' + colors.border,
      background: colors.bg,
    } as CSSProperties)
    el.appendChild(img)
  }

  if (content.header) {
    const head = document.createElement('div')
    Object.assign(head.style, {
      display: 'flex',
      alignItems: 'baseline',
      gap: '6px',
      minWidth: 0,
    } as CSSProperties)
    if (content.header.kind) {
      const kind = document.createElement('span')
      kind.textContent = content.header.kind
      Object.assign(kind.style, {
        fontSize: fontSizes.xs + 'px',
        color: colors.textDim,
        flexShrink: '0',
      } as CSSProperties)
      head.appendChild(kind)
    }
    const name = document.createElement('span')
    name.textContent = content.header.name
    Object.assign(name.style, {
      color: colors.text,
      overflow: 'hidden',
      textOverflow: 'ellipsis',
      whiteSpace: 'nowrap',
    } as CSSProperties)
    head.appendChild(name)
    el.appendChild(head)
  }

  if (content.description) {
    const desc = document.createElement('div')
    desc.textContent = content.description
    Object.assign(desc.style, {
      color: colors.textMuted,
      fontSize: fontSizes.sm + 'px',
      whiteSpace: 'pre-wrap',
      wordBreak: 'break-word',
    } as CSSProperties)
    el.appendChild(desc)
  }

  for (const f of content.fields ?? []) {
    if (!f.value) continue
    const row = document.createElement('div')
    Object.assign(row.style, {
      display: 'flex',
      alignItems: 'baseline',
      gap: '8px',
      fontSize: fontSizes.xs + 'px',
      minWidth: 0,
    } as CSSProperties)
    const label = document.createElement('span')
    label.textContent = f.label
    Object.assign(label.style, { color: colors.textDim, flexShrink: '0' } as CSSProperties)
    const value = document.createElement('span')
    value.textContent = f.value
    Object.assign(value.style, { color: colors.textMuted, wordBreak: 'break-word', minWidth: 0 } as CSSProperties)
    row.append(label, value)
    el.appendChild(row)
  }
}

export function showChipHover(anchor: HTMLElement, content: HoverCardContent, colors: Palette) {
  const el = ensureHoverCard(colors)
  const wasVisible = el.style.visibility === 'visible' && el.style.opacity === '1'
  clearHideTimer()
  hoverAnchor = anchor
  renderHoverCard(el, content, colors)
  const rect = anchor.getBoundingClientRect()
  const w = el.offsetWidth
  const h = el.offsetHeight
  const margin = 8
  let left = rect.left + rect.width / 2 - w / 2
  left = Math.max(margin, Math.min(left, window.innerWidth - w - margin))
  let top = rect.top - h - 8
  let placement: 'top' | 'bottom' = 'top'
  if (top < margin) {
    placement = 'bottom'
    top = rect.bottom + 8
  }
  if (top + h > window.innerHeight - margin) top = Math.max(margin, window.innerHeight - h - margin)
  // The stylesheet's ::before bridge extends from this edge toward the anchor
  // so the pointer stays over the card while crossing the gap.
  el.dataset.placement = placement
  el.style.left = Math.round(left) + 'px'
  el.style.top = Math.round(top) + 'px'
  if (!wasVisible) {
    // Commit the hidden frame, then restore the transition and let opacity
    // ease up to 1. This runs on first reveal and when re-opening mid-fade.
    el.style.transition = 'none'
    el.style.opacity = '0'
    el.style.visibility = 'visible'
    el.style.pointerEvents = 'auto'
    void el.offsetWidth
    el.style.transition = 'opacity 150ms ease, visibility 150ms ease'
  } else {
    el.style.pointerEvents = 'auto'
  }
  el.style.opacity = '1'
  el.style.visibility = 'visible'
}

// hideChipHover schedules the dismissal with a short grace period; when an
// anchor is given, a leave from a different chip is ignored. Pass immediate
// for teardown/scroll/resize where the card must not linger.
export function hideChipHover(anchor?: HTMLElement, immediate = false) {
  if (!hoverCard) return
  if (anchor && hoverAnchor !== anchor) return
  clearHideTimer()
  if (immediate) {
    hideHoverCardNow(true)
    return
  }
  hideTimer = window.setTimeout(() => {
    hideTimer = null
    if (anchor && hoverAnchor !== anchor) return
    hideHoverCardNow()
  }, HOVER_HIDE_DELAY_MS)
}

// ── Hover content builders ──

export function referenceHoverContent(info: ReferenceInfo, t: Translate): HoverCardContent {
  const fields: HoverField[] = []
  if (info.kind === 'skill') {
    fields.push({ label: t('talk.chip.detail.worker'), value: info.worker || info.meta || '' })
  }
  if (info.path) fields.push({ label: t('talk.chip.detail.path'), value: info.path })
  if (info.contentType) fields.push({ label: t('talk.chip.detail.contentType'), value: info.contentType })
  if (info.tags?.length) fields.push({ label: t('talk.chip.detail.tags'), value: info.tags.join(', ') })
  return {
    header: { kind: info.kindLabel, name: info.name },
    description: info.description,
    fields,
  }
}

export function workerHoverContent(info: WorkerChipInfo, kindLabel: string, t: Translate): HoverCardContent {
  const fields: HoverField[] = []
  const name = (info.label || '').trim() || info.id
  if (info.id && info.id !== name) fields.push({ label: t('talk.chip.detail.id'), value: info.id })
  if (info.type) fields.push({ label: t('talk.chip.detail.contentType'), value: info.type })
  if (info.tags?.length) fields.push({ label: t('talk.chip.detail.tags'), value: info.tags.join(', ') })
  return {
    header: { kind: kindLabel, name },
    description: info.description,
    fields,
  }
}

function formatBytes(n?: number): string {
  if (!n || n <= 0) return ''
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

export interface ImageChipInfo {
  noun: string
  n?: number
  raw?: string
  src?: string
  name?: string
  size?: number
}

export function imageHoverContent(info: ImageChipInfo, t: Translate): HoverCardContent {
  const fields: HoverField[] = []
  if (info.name) fields.push({ label: t('talk.chip.detail.file'), value: info.name })
  const size = formatBytes(info.size)
  if (size) fields.push({ label: t('talk.chip.detail.size'), value: size })
  const sentence = info.raw || (info.n ? `[${info.noun} #${info.n}]` : '')
  if (sentence) fields.push({ label: t('talk.chip.detail.sentence'), value: sentence })
  return {
    header: { kind: info.noun, name: info.n ? `#${info.n}` : (info.name || info.noun) },
    fields,
    image: info.src ? { src: info.src, alt: info.name || '' } : undefined,
  }
}

export interface FileChipInfo {
  n?: number
  raw?: string
  name?: string
  path?: string
  size?: number
}

export function fileHoverContent(info: FileChipInfo, t: Translate): HoverCardContent {
  const fields: HoverField[] = []
  // An inline `[文件 #n]` chip is identified by its number, so its name sits
  // in the fields (mirroring the image card); a staged chip has no number and
  // keeps the filename as its header.
  if (info.n && info.name) fields.push({ label: t('talk.chip.detail.file'), value: info.name })
  if (info.path) fields.push({ label: t('talk.chip.detail.path'), value: info.path })
  const size = formatBytes(info.size)
  if (size) fields.push({ label: t('talk.chip.detail.size'), value: size })
  if (info.raw) fields.push({ label: t('talk.chip.detail.sentence'), value: info.raw })
  return {
    header: { kind: t('talk.file.kind'), name: info.n ? `#${info.n}` : (info.name || t('talk.file.kind')) },
    fields,
  }
}
