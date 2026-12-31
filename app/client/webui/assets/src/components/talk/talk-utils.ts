// ── Utility functions for TalkView / EventRow ──

import type { EventPayload } from '../../types'
import type { WorkerChipInfo } from '../../services/references'

// ── Input addressing (@mentions) ──

// MentionTarget is what an @mention needs: a worker's id, plus the declared
// display name (备注名) when it has one.
export interface MentionTarget extends WorkerChipInfo {}

// mentionName is how a worker reads in an @mention: the display name when it
// has one, the id otherwise. It is what the picker shows, what the recipient
// chip lists, and what a pick writes into the draft — so a renamed worker is
// addressed by the name the reader knows, not by an internal id.
export function mentionName(w: MentionTarget): string {
  return (w.label || '').trim() || w.id
}

// mentionNames maps every spelling that addresses a worker to its id, longest
// first. Labels are free text (spaces, Chinese, punctuation), so matching is by
// prefix-longest rather than by a token charset: "@前端 agent 帮我看下" resolves
// the whole label and leaves the sentence alone, while a label that is a prefix
// of another ("ops" / "ops backup") never steals the longer one. The id stays
// addressable even when a label exists, so older drafts keep working.
function mentionNames(workers: MentionTarget[]): { name: string; id: string }[] {
  const out: { name: string; id: string }[] = []
  for (const w of workers) {
    const name = mentionName(w)
    out.push({ name, id: w.id })
    if (name !== w.id) out.push({ name: w.id, id: w.id })
  }
  return out.sort((a, b) => b.name.length - a.name.length)
}

// MentionSpelling is one spelling that addresses a worker (its display label
// or id) paired with the name the chip should show. Shared by the composer's
// @-mention decoration and the transcript's placeholder parser so both resolve
// the same tokens to the same chip label.
export interface MentionSpelling {
  spell: string
  name: string
  // Worker details for the mention chip's hover card.
  worker: WorkerChipInfo
}

export function mentionSpellings(workers: MentionTarget[]): MentionSpelling[] {
  const out: MentionSpelling[] = []
  const workerInfo = (w: MentionTarget): WorkerChipInfo => ({
    id: w.id, label: w.label, type: w.type, description: w.description, tags: w.tags,
  })
  for (const w of workers) {
    const display = mentionName(w)
    const worker = workerInfo(w)
    out.push({ spell: display, name: display, worker })
    if (display !== w.id) out.push({ spell: w.id, name: display, worker })
  }
  return out.sort((a, b) => b.spell.length - a.spell.length)
}

// matchAt returns the worker addressed at text[from] (just past the "@").
function matchAt(text: string, from: number, names: { name: string; id: string }[]) {
  for (const n of names) {
    if (n.name && text.startsWith(n.name, from)) return { id: n.id, length: n.name.length }
  }
  return null
}

// mentionsIn lists the workers @-mentioned in a message, in first-appearance
// order and de-duplicated. Unresolved/@-in-prose tokens do not count, and an @
// glued to a word (an email like a@b.c) is prose, not addressing.
export function mentionsIn(text: string, workers: MentionTarget[]): string[] {
  const names = mentionNames(workers)
  if (names.length === 0) return []
  const out: string[] = []
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== '@') continue
    const prev = text[i - 1]
    if (prev && /[\w.-]/.test(prev)) continue
    const hit = matchAt(text, i + 1, names)
    if (!hit) continue
    if (!out.includes(hit.id)) out.push(hit.id)
    i += hit.length
  }
  return out
}

// mergeTargets unions two recipient lists, keeping first-seen order and
// dropping duplicates. Typing an @mention appends to the recipient set rather
// than replacing it, so a draft can add to the sidebar selection without
// silently dropping it.
export function mergeTargets(base: string[], extra: string[]): string[] {
  const out = [...base]
  for (const id of extra) {
    if (!out.includes(id)) out.push(id)
  }
  return out
}

// mentionPlaceholders rewrites every resolved @mention into an explicit worker
// reference: the display name plus the worker's concrete id, bracketed so the
// model reads it as an entity rather than prose. It is the in-message half of
// addressing -- @ still routes the message (outside single-select mode), but the
// text the model receives names the worker and its id. Unresolved @tokens
// (prose, an email like a@b.c) are left exactly as typed.
export function mentionPlaceholders(text: string, workers: (MentionTarget & { type?: string })[]): string {
  const names = mentionNames(workers)
  if (names.length === 0) return text
  let out = ''
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== '@') { out += text[i]; continue }
    const prev = text[i - 1]
    if (prev && /[\w.-]/.test(prev)) { out += '@'; continue }
    const hit = matchAt(text, i + 1, names)
    if (!hit) { out += '@'; continue }
    const w = workers.find(x => x.id === hit.id)
    // Key=value fields, like a log line or HTTP parameters: the id is the
    // identity (names are display aliases) and the type says what kind of
    // resource it is -- one shape for every worker kind.
    out += `[worker id=${hit.id}; type=${w?.type || 'worker'}]`
    i += hit.length
  }
  return out
}

// leadingMentions splits the addressing prefix off a message: the run of
// @-mentions at its head, plus the body that follows. It matches the same
// names mentionsIn does (labels included), so addressing a worker by display
// name keeps the prefix out of the message body.
export function leadingMentions(text: string, workers: MentionTarget[]): { ids: string[]; rest: string } {
  const names = mentionNames(workers)
  const ids: string[] = []
  let rest = text
  for (;;) {
    const m = rest.match(/^\s*@/)
    if (!m) break
    const at = m[0].length
    const hit = matchAt(rest, at, names)
    if (!hit) break
    ids.push(hit.id)
    rest = rest.slice(at + hit.length).replace(/^[ \t]+/, '')
  }
  return { ids, rest }
}

// ── Content extraction ──

/**
 * Split a message text into an optional `<system-reminder>…</system-reminder>`
 * block and the remaining user content. Messages without a reminder return
 * `{ reminder: null, content: text }`. The match is non-greedy so only the
 * first block is extracted.
 */
export function splitSystemReminder(
  text: string,
): { reminder: string | null; content: string } {
  const m = text.match(/<system-reminder>([\s\S]*?)<\/system-reminder>/)
  if (!m || m.index === undefined) {
    return { reminder: null, content: text }
  }
  const content = (text.slice(0, m.index) + text.slice(m.index + m[0].length)).replace(/^\n+|\n+$/g, '')
  return { reminder: m[1].trim(), content }
}

// inputContent extracts a worker.input event's message body (text) and its
// attachments for rendering. A payload carrying a structured "content" array
// yields the joined text blocks plus the image/file blocks as attachments; a
// plain-text event (payload.text, no content array) yields that text with no
// attachments.
//
// Returns the joined plain text and the ordered attachment list; media blocks
// (image base64, file paths) are not text and are returned as attachments.
// The legacy <attachment> text envelope is no longer produced or parsed.
//
// Each block maps:
//	text  -> appended to text
//	image -> attachment {kind:'image', mime, data, name}
//	file  -> attachment {kind:'file', name, path, size}
//	other -> appended to text if it carries text
//
export function inputContent(evt: EventPayload): { text: string; attachments: ParsedAttachment[] } {
  const content = evt.payload?.content
  if (!Array.isArray(content)) {
    // Plain-text event: no structured content, no attachments.
    return { text: getInputText(evt), attachments: [] }
  }
  let text = ''
  const attachments: ParsedAttachment[] = []
  for (const c of content) {
    const blk = c as { type?: string; text?: string; name?: string; mime?: string; data?: string; path?: string; size?: number }
    switch (blk?.type) {
      case 'text':
        if (blk.text) text += (text ? '\n' : '') + blk.text
        break
      case 'image':
        if (blk.data) attachments.push({ kind: 'image', mime: blk.mime || 'image/png', data: blk.data.replace(/\s+/g, ''), name: blk.name, size: Number(blk.size) || 0 })
        break
      case 'file':
        if (blk.path) attachments.push({ kind: 'file', name: blk.name || blk.path, path: blk.path, size: Number(blk.size) || 0 })
        break
      default:
        // Unknown block type: fall through to text if it carried any.
        if (blk?.text) text += (text ? '\n' : '') + blk.text
    }
  }
  return { text, attachments }
}

// isAgentNarrativeType reports whether a type is a talk-adapted agent-bridge
// narrative (see views/talk/agentEvents.ts): a coding agent's thinking or answer.
export function isAgentNarrativeType(type: string): boolean {
  return isAgentResponseType(type) || type === 'pi.thinking' || type === 'codex.thinking'
}

// isAgentResponseType is a coding agent's final answer: it is conversation
// content, so it renders as its own row instead of folding into the process run.
export function isAgentResponseType(type: string): boolean {
  return type === 'pi.response' || type === 'codex.response'
}

// getContentText returns the text content of an event, for events that carry a
// content array that is not the input envelope (e.g. reason responses).
export function getContentText(evt: EventPayload): string {
  if (evt.type === 'reason.thinking' || evt.type === 'reason.response' || isAgentNarrativeType(evt.type)) {
    const content = evt.payload?.content
    return Array.isArray(content) ? content.filter(Boolean).join('\n') : ''
  }
  return ''
}

export function getInputText(evt: EventPayload): string {
  return (evt.payload?.text as string) || ''
}

// ── Renderable input content ──

// ParsedAttachment is one media block of a structured input's "content" array:
// an image carried inline as base64, or a file referenced by path on disk.
export interface ParsedAttachment {
  kind: 'image' | 'file'
  mime?: string
  data?: string // image: base64
  name?: string
  path?: string // file
  size?: number
}

// ── Type checks ──

export function isToolEvent(type: string): boolean {
  return type === 'request.completed' || type === 'request.failed' || type === 'request.rejected' || type === 'request.canceled' || type === 'request.progressed' || type === 'request.cancel'
}

// isToolResult reports whether a type is a terminal answer to an invocation —
// the only events that carry the request_id of the call they answer. It is the
// pairing half of the request protocol: request.cancel / request.progressed
// are lifecycle events, not answers.
export function isToolResult(type: string): boolean {
  return type === 'request.completed' || type === 'request.failed' || type === 'request.rejected' || type === 'request.canceled'
}

// isToolInvocation reports whether an event is a tool-call card: a domain-typed
// event (the capability's own name, e.g. "read", "bash", "elapse", or a meta
// extension like "context.compress") that the reason worker published with a
// request_id set, answered later by a request.* reply. Everything that has its
// own dedicated renderer (user input, reasoning output, timers, approvals,
// cancels) is NOT an invocation.
export function isToolInvocation(type: string): boolean {
  // Agent-bridge narrative renders as thinking/answer blocks, not tool cards.
  if (isAgentNarrativeType(type)) return false
  switch (type) {
    case 'worker.input':
    case 'worker.abort':
    case 'worker.retry':
    case 'timer.timeout':
    case 'request.cancel':
    case 'request.progressed':
    case 'request.completed':
    case 'request.failed':
    case 'request.rejected':
    case 'request.canceled':
    case 'reason.start':
    case 'reason.end':
    case 'reason.interrupted':
    case 'reason.thinking':
    case 'reason.response':
    case 'approval.request':
    case 'approval.decision':
    case 'elicitation.request':
    case 'elicitation.response':
      return false
    default:
      return true
  }
}

// ── Tool helpers ──

// toolSummary is the card title: the event type, in brackets. Every event is
// rendered as a card, so there is nothing to classify — a capability is invoked
// under its own event type and the payload is the argument object itself.
export function toolSummary(evt: EventPayload): string {
  return `[${evt.type}]`
}

export function toolCallId(evt: EventPayload): string {
  return evt.request_id || ''
}

export function toolContent(evt: EventPayload, formatted: boolean): string {
  const format = (v: any): string =>
    formatted ? JSON.stringify(v, null, 2) : JSON.stringify(v)
  if (evt.type === 'request.progressed') {
    const payload = evt.payload
    if (typeof payload?.partial === 'string') return payload.partial
    if (typeof payload?.text === 'string') return payload.text
    if (typeof payload?.message === 'string') return payload.message
    return ''
  }
  if (evt.type === 'request.completed') {
    const result = evt.payload?.result
    if (typeof result === 'string') {
      if (formatted) {
        try {
          const parsed = JSON.parse(result)
          return JSON.stringify(parsed, null, 2)
        } catch { /* not JSON, return as-is */ }
      }
      return result
    }
    if (result) return format(result)

    // No "result" wrapper: the payload IS the reply (the bus rule for object
    // replies). program.run answers { output, log? }, workspace.readImg answers
    // { content: [...] } — without this fallback the talk view showed the
    // arguments and an empty result.
    const payload = evt.payload
    if (!payload || Object.keys(payload).length === 0) return ''
    if (Array.isArray(payload.content)) return formatContentBlocks(payload.content, formatted)
    return format(payload)
  }
  if (evt.type === 'request.failed') {
    const err = evt.payload?.error
    if (err) return String(err)
    return ''
  }
  if (evt.type === 'request.canceled') {
    const payload = evt.payload
    if (payload?.result !== undefined) {
      const result = payload.result
      return typeof result === 'string' ? result : format(result)
    }
    if (typeof payload?.error === 'string' && payload.error) return payload.error
    if (typeof payload?.status === 'string' && payload.status) return payload.status
    if (typeof payload?.reason === 'string' && payload.reason) return payload.reason
    return ''
  }
  if (evt.type === 'request.rejected') {
    const reason = evt.payload?.reason
    if (reason) return String(reason)
    return ''
  }
  // Any other event: the payload IS the argument object — there is no wrapper
  // to unwrap.
  const args = evt.payload
  if (!args || Object.keys(args).length === 0) return ''
  return format(args)
}

// toolSource returns the program source a code-running tool call carries. The
// bus puts it in `source`; some callers spell it `script`. A tool card shows
// that as code, not as an escaped one-line string inside JSON — it is the
// interesting half of a `run` call, and it is what a reader scans for.
export function toolSource(evt: EventPayload): string {
  // Only the code-running tool: other calls can legitimately carry a `source`
  // argument (a file to copy, an import path) that must stay in the JSON.
  if (isToolResult(evt.type) || (evt.type !== 'run' && !evt.type.endsWith('.run'))) return ''
  const p = evt.payload || {}
  const src = p.source ?? p.script
  return typeof src === 'string' ? src : ''
}

// toolArgs is the invocation's payload minus the source: the leftover knobs
// (timeout, program name, ...) that still belong under the code.
export function toolArgs(evt: EventPayload, formatted: boolean): string {
  const p = evt.payload
  if (!p) return ''
  const rest: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(p)) {
    if (k !== 'source' && k !== 'script') rest[k] = v
  }
  if (Object.keys(rest).length === 0) return ''
  return formatted ? JSON.stringify(rest, null, 2) : JSON.stringify(rest)
}

// formatContentBlocks renders a multi-modal reply without dumping base64: text
// blocks are joined, other blocks are summarized (the full payload is still in
// the event log).
function formatContentBlocks(blocks: any[], formatted: boolean): string {
  const parts: string[] = []
  for (const b of blocks) {
    const blk = b as { type?: string; text?: string; mime?: string; data?: string; name?: string; path?: string }
    if (blk?.type === 'text' && typeof blk.text === 'string') {
      parts.push(blk.text)
    } else if (blk?.type === 'image') {
      const bytes = typeof blk.data === 'string' ? Math.floor((blk.data.length * 3) / 4) : 0
      parts.push(`[image ${blk.mime || 'image'}${bytes ? `, ~${bytes} bytes` : ''}]`)
    } else if (blk?.type === 'file') {
      parts.push(`[file ${blk.name || blk.path || ''}]`.trim())
    } else {
      parts.push(JSON.stringify(blk))
    }
  }
  return parts.join(formatted ? '\n\n' : '\n')
}

// ── Event type → color ──
//
// Colour encodes outcome, not family, so the stream can be scanned for what
// finished and what broke:
//
//   reason.*            → purple  (checked first: reasoning stays purple even
//                                  when it is interrupted)
//   *.failed / .rejected / .error → red
//   *.completed / .done / .succeeded → green
//   request.* / tool.* / *.request / *.call → yellow  (a call in flight)
//   everything else     → grey    (lifecycle / infrastructure)
//
// Failure and completion match the suffix, so they also cover worker-specific
// families (e.g. mcp.tool.call.failed), and are tested before the request rule
// so request.completed / request.failed land in green / red, not yellow.

const FAILED_SUFFIXES = ['.failed', '.rejected', '.error', '.errored']
const COMPLETED_SUFFIXES = ['.completed', '.done', '.succeeded', '.success', '.finished']

function endsWithAny(type: string, suffixes: string[]): boolean {
  return suffixes.some(s => type.endsWith(s))
}

export function getTypeColor(type: string, colors: import('../../theme').Palette): string {
  if (type.startsWith('reason.')) return colors.eventType.reason
  if (endsWithAny(type, FAILED_SUFFIXES)) return colors.eventType.failed
  if (endsWithAny(type, COMPLETED_SUFFIXES)) return colors.eventType.completed
  if (
    type.startsWith('request.') ||
    type.startsWith('tool.') ||
    type.endsWith('.request') ||
    type.endsWith('.call')
  ) return colors.eventType.request
  return colors.eventType.other
}

// ── Event summary text ──

export function summaryText(evt: EventPayload): string {
  const p = evt.payload
  if (!p) return ''
  if (p.text) {
    if (evt.type === 'worker.input') return 'text=...'
    return typeof p.text === 'string' ? ellipsis(p.text, 120) : ''
  }
  if (p.result)
    return typeof p.result === 'string' ? ellipsis(p.result, 120) : ''
  if (p.name) {
    return String(p.name) + (p.status ? ` [${p.status}]` : '')
  }
  if (p.error) return `error: ${ellipsis(String(p.error), 80)}`
  if (p.summary) return ellipsis(p.summary, 120)
  // Fallback: show first 2 non-empty fields, replace content with ...
  const parts: string[] = []
  if ('content' in p) {
    parts.push('content=...')
  }
  for (const [k, v] of Object.entries(p)) {
    if (k === 'worker_id' || k === 'call_id' || k === 'content') continue
    const vs = typeof v === 'string' ? v : JSON.stringify(v)
    if (vs && vs.length > 0 && vs !== '{}' && vs !== '[]') {
      parts.push(`${k}=${ellipsis(vs, 60)}`)
      if (parts.length >= 2) break
    }
  }
  return parts.join(', ')
}

// ── Worker type → color (for the worker-type tag) ──
//
// Three groups, not a colour per type: every built-in worker shares one tone,
// reason gets its own, and every external (third-party) worker shares one. The
// tag's text already names the type, so colour only has to separate the
// groups — which keeps the palette calm.

const BUILTIN_TYPES = new Set([
  'host',
  'timer',
  'directory',
  'history',
  'program',
  'user',
])

export function getWorkerTypeColor(type: string, colors: import('../../theme').Palette): string {
  // Swap the reason (BaseReasonWorker) and system-builtin tag hues: reason
  // takes the neutral blue, while the generic built-ins carry the purple.
  if (type === 'reason') return colors.typeTag.builtin
  // Workspace carries the warm yellow; MCP and niq have their own hues, and
  // unknown third-party types get a distinct teal instead of sharing
  // workspace's yellow.
  if (type === 'workspace') return colors.typeTag.external
  if (type === 'mcp') return colors.typeTag.mcp
  if (type === 'niq') return colors.typeTag.niq
  if (type === 'credential') return colors.typeTag.reason
  if (BUILTIN_TYPES.has(type)) return colors.typeTag.reason
  return colors.typeTag.other
}

// ── Target summary (truncate to 14 chars) ──

export function targetSummary(s: string): string {
  if (s.length <= 14) return s
  return s.slice(0, 14) + '\u2026'
}

// ── Truncation ──

function ellipsis(s: string, n: number): string {
  if (s.length <= n) return s
  return s.slice(0, n) + '…'
}

// oneLine collapses whitespace/newlines into a single line and ellipsizes it.
export function oneLine(s: string, n: number): string {
  const flat = s.replace(/\s+/g, ' ').trim()
  return ellipsis(flat, n)
}

// flatten collapses whitespace/newlines into a single line without truncating.
// Use with CSS text-overflow:ellipsis for a trailing ellipsis at the edge.
export { ellipsis }

// ── Context usage meta (reason.response) ──

// UsageSection is one categorized part of a round's prompt, as reported by the
// reason worker in meta.usage.breakdown. Key is a stable wire identifier the
// panel maps to a localized label; tokens is that part's share of the round's
// input (rescaled by the worker so the parts add up to the reported counts).
export interface UsageSection {
  key: string
  tokens: number
}

// UsageMeta is the context usage a reason worker reports on its response, taken
// from the meta.usage payload it attaches to reason.response. Absent when the
// provider reported no usage (or the field is malformed).
export interface UsageMeta {
  input: number
  output: number
  total: number
  cacheRead: number
  cacheCreation: number
  // cacheReported distinguishes "provider reported cache accounting, and it was
  // 0" from "provider said nothing about caching". Only the former should
  // render a 0% row.
  cacheReported: boolean
  // cacheHitPercent is 0..100 of cacheRead/total-prompt, computed by the worker
  // (adapters normalize the prompt count so the ratio is provider-comparable).
  // 0 when the provider reported no cache read.
  cacheHitPercent: number
  // model is the model that produced the round ("" when unknown). It rides in
  // the same usage payload, so a response is self-describing about its origin.
  model: string
  contextWindow: number
  // contextPercent is 0..100 of total/contextWindow, unrounded so small
  // occupancies survive; 0 when the window is unknown.
  contextPercent: number
  // breakdown is the prompt's composition (system prompt, programs, tools,
  // messages, this round's output). Empty when the worker reported none (older
  // events, or a round with nothing to attribute).
  breakdown: UsageSection[]
}

// getUsageMeta extracts the context usage carried in a reason.response event's
// meta payload. Returns undefined when the response carries none.
export function getUsageMeta(evt: EventPayload): UsageMeta | undefined {
  const meta = evt.payload?.meta
  if (!meta || typeof meta !== 'object') return undefined
  const u = (meta as Record<string, any>).usage
  if (!u || typeof u !== 'object') return undefined
  const input = Number(u.input_tokens) || 0
  const output = Number(u.output_tokens) || 0
  const total = Number(u.total_tokens) || (input + output)
  const cacheRead = Number(u.cache_read_tokens) || 0
  const cacheCreation = Number(u.cache_creation_tokens) || 0
  const cacheReported = typeof u.cache_read_tokens === 'number'
  const cacheHitPercent = Number(u.cache_hit_percent) || 0
  const model = typeof u.model === 'string' ? u.model : ''
  const contextWindow = Number(u.context_window) || 0
  const contextPercent = contextWindow > 0
    ? (total / contextWindow) * 100
    : 0
  return {
    input, output, total, cacheRead, cacheCreation, cacheReported, cacheHitPercent, model, contextWindow, contextPercent,
    breakdown: parseBreakdown(u.breakdown),
  }
}

// RoundMeta is the per-round observability annotation a reason worker attaches
// to reason.response's meta: this LLM request's wall clock, its time-to-first
// token, and how many tool calls the round dispatched. tool_calls == 0 means the
// round dispatched none — the app layer reads that as a terminal round; niq
// itself attaches no turn semantics to it. Returns undefined when the event
// carries no duration (older events, or a non-reason response).
export interface RoundMeta {
  durationMs: number
  // ttftMs is 0 when the provider never streamed a token.
  ttftMs: number
  toolCalls: number
}

export function getRoundMeta(evt: EventPayload): RoundMeta | undefined {
  const meta = evt.payload?.meta
  if (!meta || typeof meta !== 'object') return undefined
  const m = meta as Record<string, any>
  const durationMs = Number(m.duration_ms)
  if (!Number.isFinite(durationMs)) return undefined
  const ttftMs = Number(m.ttft_ms)
  const toolCalls = Number(m.tool_calls)
  return {
    durationMs,
    ttftMs: Number.isFinite(ttftMs) ? ttftMs : 0,
    toolCalls: Number.isFinite(toolCalls) ? toolCalls : 0,
  }
}

// formatDuration renders a single request's wall clock: milliseconds under a
// second, one decimal up to a minute, then the same m/h roll-up as a turn.
export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return ''
  if (ms < 1000) return `${Math.round(ms)}ms`
  const s = ms / 1000
  if (s < 60) return `${Math.round(s * 10) / 10}s`
  return formatElapsed(s)
}

// parseBreakdown decodes the optional sections array, dropping malformed
// entries rather than showing a broken panel.
function parseBreakdown(raw: any): UsageSection[] {
  if (!Array.isArray(raw)) return []
  const out: UsageSection[] = []
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue
    const key = (item as Record<string, any>).key
    const tokens = Number((item as Record<string, any>).tokens)
    if (typeof key !== 'string' || !key || !(tokens > 0)) continue
    out.push({ key, tokens })
  }
  return out
}

// formatCompact abbreviates a token count for display as thousands: 1000+
// becomes "NK" rounded to the nearest thousand (128000 → "128K", 1200000 →
// "1200K", 1290 → "1K"). Values below 1000 stay raw.
export function formatCompact(n: number): string {
  if (n < 1000) return String(n)
  return Math.round(n / 1000) + 'K'
}

// formatPercent renders a 0..100 percentage with two decimals: a cache hit rate
// of 99.88% must not read as "100%" (which would claim a full hit for a round
// that still sent fresh tokens), and a fractional occupancy is worth the
// precision. Rounding never reaches 100 for a value just short of it — that
// band is capped at 99.99 — while exactly 100 keeps its clean form.
export function formatPercent(p: number): string {
  if (p === 100) return '100'
  const capped = p < 100 ? Math.min(99.99, p) : p
  return (Math.round(capped * 100) / 100).toFixed(2)
}

// UsageParts is the usage label split ready for rendering with a drawn
// vertical bar: left = context-window size + occupancy percent, right = this
// round's input/output token breakdown. Either side may be empty. meta carries
// the full usage (with its breakdown) for the detail panel when the label is
// clicked.
export interface UsageParts {
  left: string
  right: string
  meta?: UsageMeta
}

// getUsageParts renders the context usage of a response as i18n-localized text
// split into the two sides of a vertical separator (window/percent | in/out).
// Returns empty parts when the response carries no usage.
// Events are immutable once they reach the client, so the display parts of one
// event never change for a given translator (`t` is stable per language). The
// cache keeps the returned object's identity stable across renders: rows and
// trailers receive it as a prop, and a fresh object on every live event would
// defeat their memo comparison and re-render every tool card / usage label.
const usagePartsCache = new WeakMap<EventPayload, { t: unknown; parts: UsageParts }>()

export function getUsageParts(evt: EventPayload, t: (key: any, vars?: Record<string, string | number>) => string): UsageParts {
  const hit = usagePartsCache.get(evt)
  if (hit && hit.t === t) return hit.parts
  const m = getUsageMeta(evt)
  if (!m) {
    const parts: UsageParts = { left: '', right: '' }
    usagePartsCache.set(evt, { t, parts })
    return parts
  }
  // One line under the reply: which model answered, how full its window is,
  // and how much of the prompt the cache served. The token halves and the
  // window size live in the panel the line opens.
  const left = [
    m.model,
    m.contextWindow > 0 ? formatPercent(m.contextPercent) + '%' : '',
    m.cacheReported ? t('talk.usage.cacheRate', { pct: formatPercent(m.cacheHitPercent) }) : '',
  ].filter(Boolean).join(' \u00b7 ')
  const parts: UsageParts = { left, right: '', meta: m }
  usagePartsCache.set(evt, { t, parts })
  return parts
}

// ── Usage since one event (the trigger → its LLM calls) ──

// TurnUsage is the LLM cost that one trigger (a message, or a timer firing) has
// accumulated so far: every call it set off, with the prompt cache applied.
//
// niq has no "turn" concept in the core — a trace is a causal chain, and a
// timer/peer event carries the trace it was born under — so the boundary is the
// conversation itself: counting opens at a trigger event and closes at the next
// one. Totals are per worker; a fan-out send is read as one conversation per
// worker, never summed across them.
export interface TurnUsage {
  rounds: number
  // input is the summed prompt size of the rounds (cached tokens included).
  input: number
  // cached is the part of input served from the prompt cache.
  cached: number
  // output is the summed generated tokens.
  output: number
  // spent is what the rounds actually consumed: the uncached prompt plus the
  // generated tokens. Cache reads are excluded (they are discounted, not free,
  // so this is a token count, not money).
  spent: number
  // elapsed is the wall-clock seconds from the trigger that opened the turn to
  // its last completed round. Derived in the frontend from event timestamps.
  elapsed: number
  // startAt/startId/startType identify the trigger the elapsed time and totals
  // are measured from. A reader can override this in the UI with an earlier
  // worker.input; the override carries that input's identity here too.
  startAt: number
  startId: string
  startType: string
  // items is one entry per round, oldest first: the detail behind the totals.
  items: TurnRound[]
}

// TurnRound is one completed reasoning call: the LLM request the trigger paid
// for. Its numbers are exactly that call's own usage (not cumulative).
export interface TurnRound {
  // id of the reason.end event it came from (stable React key).
  id: string
  // at is the end event's timestamp (unix milliseconds).
  at: number
  input: number
  cached: number
  output: number
  spent: number
  cachePercent: number
  model: string
}

// Trigger events that open a new turn: a message to the worker (a human's, or
// an agent's), and a timer firing.
const TURN_TRIGGERS = new Set(['worker.input', 'timer.timeout'])

export const isTurnTrigger = (type: string) => TURN_TRIGGERS.has(type)

// The only event types computeTurnUsage reads: the triggers that open/close a
// turn, the response that carries the chip, and the end event with the usage.
// The turn-usage backfill queries just these, so a page is a few KB instead of
// a hundred full conversation rows.
export const TURN_USAGE_EVENT_TYPES = [...TURN_TRIGGERS, 'reason.response', 'reason.end']

// computeTurnUsage walks the conversation in order and returns the running totals
// for each worker, keyed by the response event that should carry them: the round
// that CLOSED the turn. A turn ends when a worker's round dispatches no tool
// calls (the per-round marker meta.tool_calls == 0), so the totals ride on that
// terminal response instead of merely the last response seen — the two coincide
// in the normal flow, but the marker keeps the chip off a stray intermediate
// reply when a turn ends abnormally (abort/timeout). niq itself has no turn
// concept; this is purely an app-level read of the round marker. Responses
// without the marker (older events) fall back to the previous "last response"
// rule so historical conversations still show their chip.
//
// A turn whose trigger is not in the walked list is left out entirely. Loading a
// history page can start in the middle of a turn, and a total that begins there
// would present a partial subtotal as the turn's cost; the chip appears once the
// trigger row itself is loaded.
//
// Only reason.end is counted: one per LLM call, with that call's usage. A call's
// reason.response carries the same numbers, so counting both would double it;
// counting only responses would miss every tool-only call.
export function computeTurnUsage(events: EventPayload[]): Record<string, TurnUsage> {
  const out: Record<string, TurnUsage> = {}
  // Per worker accumulator for the turn being walked, plus the response that
  // will display it (advanced to each newer response of the same worker).
  let turn = new Map<string, TurnUsage & { lastResponse?: string; startedAt: number }>()
  // The trigger that opened the current turn; 0 means the walk started in the
  // middle of one (the trigger is older than the loaded window). Elapsed time is
  // measured from it to the turn's last completed round.
  let turnStart = 0
  let turnStartId = ''
  let turnStartType = ''

  // acc returns (creating) the accumulator for a worker. It is created on a
  // response too: a round publishes reason.response BEFORE its reason.end, so
  // the response that a turn's first round must be remembered on arrives before
  // any usage is counted.
  const acc = (wid: string) => {
    let u = turn.get(wid)
    if (!u) {
      u = {
        rounds: 0, input: 0, cached: 0, output: 0, spent: 0, elapsed: 0,
        startAt: 0, startId: '', startType: '', items: [], startedAt: turnStart,
      }
      turn.set(wid, u)
    }
    return u
  }

  const flush = () => {
    for (const u of turn.values()) {
      // No trigger inside the window: this is a fragment of a turn, not the
      // turn, so it carries no chip (see the function comment).
      if (u.lastResponse && u.rounds > 0 && u.startedAt > 0) {
        const start = u.startedAt
        const end = u.items[u.items.length - 1]?.at ?? 0
        out[u.lastResponse] = {
          rounds: u.rounds, input: u.input, cached: u.cached, output: u.output, spent: u.spent,
          // The stamps are milliseconds; the chip reads in seconds.
          elapsed: Math.max(0, end - start) / 1000,
          startAt: start, startId: turnStartId, startType: turnStartType,
          items: u.items,
        }
      }
    }
    turn = new Map()
  }

  for (const evt of events) {
    if (isTurnTrigger(evt.type)) {
      flush()
      turnStart = evt.timestamp
      turnStartId = evt.id
      turnStartType = evt.type
      continue
    }
    const wid = evt.worker_id
    if (evt.type === 'reason.response') {
      // Attach the totals to the response of the round that closed the turn: the
      // one whose round dispatched no tool calls. Responses that carried tool
      // calls (or the marker is missing on older events) do not take the chip.
      const round = getRoundMeta(evt)
      if (!round || round.toolCalls === 0) {
        acc(wid).lastResponse = evt.id
      }
      continue
    }
    if (evt.type !== 'reason.end') continue
    const usage = getUsageMeta(evt)
    if (!usage) continue
    const u = acc(wid)
    const spent = Math.max(0, usage.input - usage.cacheRead) + usage.output
    u.rounds += 1
    u.input += usage.input
    u.cached += usage.cacheRead
    u.output += usage.output
    u.spent += spent
    u.items.push({
      id: evt.id,
      at: evt.timestamp,
      input: usage.input,
      cached: usage.cacheRead,
      output: usage.output,
      spent,
      cachePercent: usage.input > 0 ? (usage.cacheRead / usage.input) * 100 : 0,
      model: usage.model,
    })
  }
  flush()
  return out
}

// TurnInput is one earlier input message offered as an alternative timing
// start for a response's "since this event" summary.
export interface TurnInput {
  id: string
  // Index in the displayed event list at scan time (used only to scope options
  // to messages before a response's default trigger).
  index: number
  timestamp: number
  // One-line preview for the picker; empty for attachment-only inputs.
  text: string
  hasAttachments: boolean
  // Full stored body (system reminders included) and sender, so the reply's
  // quote block can show this message itself when it is picked as the turn's
  // start instead of the default trigger.
  fullText?: string
  workerId?: string
}

export interface TurnInputScan {
  inputs: TurnInput[]
  // Number of inputs that precede the default trigger of each terminal
  // response. Those are the earlier messages the picker can offer.
  earlierCountByResponse: Record<string, number>
}

const turnInputPreviewCache = new WeakMap<EventPayload, { text: string; hasAttachments: boolean; fullText: string; workerId: string }>()

function turnInputPreview(evt: EventPayload): { text: string; hasAttachments: boolean; fullText: string; workerId: string } {
  const cached = turnInputPreviewCache.get(evt)
  if (cached) return cached
  const parsed = inputContent(evt)
  const body = splitSystemReminder(parsed.text).content
  const preview = {
    text: oneLine(body, 48),
    hasAttachments: parsed.attachments.length > 0,
    fullText: parsed.text,
    workerId: evt.worker_id,
  }
  turnInputPreviewCache.set(evt, preview)
  return preview
}

// buildTurnInputScan collects every visible worker.input in order and records,
// for each response that can show a turn chip, how many inputs came before its
// default trigger. One pass; previews are cached per event object so streaming
// updates do not re-serialize every attachment or message body.
export function buildTurnInputScan(events: EventPayload[]): TurnInputScan {
  const inputs: TurnInput[] = []
  const earlierCountByResponse: Record<string, number> = {}
  let cutoff = 0
  let hasTrigger = false
  for (let i = 0; i < events.length; i++) {
    const evt = events[i]
    if (isTurnTrigger(evt.type)) {
      hasTrigger = true
      if (evt.type === 'worker.input') {
        const preview = turnInputPreview(evt)
        inputs.push({
          id: evt.id,
          index: i,
          timestamp: evt.timestamp,
          text: preview.text,
          hasAttachments: preview.hasAttachments,
          fullText: preview.fullText,
          workerId: preview.workerId,
        })
        // The trigger itself is the current start, so earlier choices are the
        // inputs before it (not including this one).
        cutoff = inputs.length - 1
      } else {
        cutoff = inputs.length
      }
      continue
    }
    if (evt.type === 'reason.response') {
      const round = getRoundMeta(evt)
      if (!round || round.toolCalls === 0) {
        earlierCountByResponse[evt.id] = hasTrigger ? cutoff : 0
      }
    }
  }
  return { inputs, earlierCountByResponse }
}

// computeTurnUsageFromInput recalculates a response's "since this event"
// totals from an earlier worker.input instead of its default trigger. The
// endpoint stays the same as the response's default turn (the round that closed
// the turn, before the next trigger), so selecting an earlier message only
// extends the start of the window; it never pulls in later turns.
export function computeTurnUsageFromInput(events: EventPayload[], responseId: string, startId: string): TurnUsage | null {
  let responseIdx = -1
  let startIdx = -1
  for (let i = 0; i < events.length; i++) {
    if (events[i].id === responseId) responseIdx = i
    if (events[i].id === startId) startIdx = i
  }
  if (responseIdx < 0 || startIdx < 0 || startIdx >= responseIdx) return null
  const responseEvt = events[responseIdx]
  const startEvt = events[startIdx]
  if (responseEvt.type !== 'reason.response' || startEvt.type !== 'worker.input') return null
  const roundMeta = getRoundMeta(responseEvt)
  if (roundMeta && roundMeta.toolCalls !== 0) return null

  let endIdx = events.length
  for (let i = responseIdx + 1; i < events.length; i++) {
    if (isTurnTrigger(events[i].type)) { endIdx = i; break }
  }
  const workerId = responseEvt.worker_id
  const items: TurnRound[] = []
  let input = 0
  let cached = 0
  let output = 0
  let spent = 0
  for (let i = startIdx + 1; i < endIdx; i++) {
    const evt = events[i]
    if (evt.type !== 'reason.end' || evt.worker_id !== workerId) continue
    const usage = getUsageMeta(evt)
    if (!usage) continue
    const rSpent = Math.max(0, usage.input - usage.cacheRead) + usage.output
    input += usage.input
    cached += usage.cacheRead
    output += usage.output
    spent += rSpent
    items.push({
      id: evt.id,
      at: evt.timestamp,
      input: usage.input,
      cached: usage.cacheRead,
      output: usage.output,
      spent: rSpent,
      cachePercent: usage.input > 0 ? (usage.cacheRead / usage.input) * 100 : 0,
      model: usage.model,
    })
  }
  if (items.length === 0) return null
  const lastAt = items[items.length - 1].at
  return {
    rounds: items.length,
    input,
    cached,
    output,
    spent,
    elapsed: Math.max(0, lastAt - startEvt.timestamp) / 1000,
    startAt: startEvt.timestamp,
    startId: startEvt.id,
    startType: startEvt.type,
    items,
  }
}

// The latest completed LLM round's usage per worker, read from the reason.end
// events the timeline already holds. One reason.end per LLM call — tool-call
// rounds included, which publish no reason.response — so the composer's
// context readout can follow each round as it lands without asking the worker
// again. `at` is the event's timestamp (unix milliseconds).
export interface RoundUsagePoint {
  usage: UsageMeta
  at: number
}

export function latestRoundUsages(events: EventPayload[]): Record<string, RoundUsagePoint> {
  const out: Record<string, RoundUsagePoint> = {}
  for (const evt of events) {
    if (evt.type !== 'reason.end' || !evt.worker_id) continue
    const usage = getUsageMeta(evt)
    if (!usage) continue
    out[evt.worker_id] = { usage, at: evt.timestamp }
  }
  return out
}

// ── Find referenced input event by trace_id ──

/**
 * Given a response event, finds the worker.input event it is answering and
 * return its text, worker id and event id, or null.
 *
 * A linked/broadcast exchange shares ONE trace_id across many worker.input
 * events, so we can't just pick the first match (that would quote the oldest
 * message in the trace). Instead walk the timeline in order and keep the LAST
 * worker.input at-or-before this response — i.e. the specific message directly
 * before it. The array is chronologically sorted, so stopping when we reach the
 * response's own row guarantees we only look at inputs that precede it (and
 * stays correct even when timestamps tie).
 */
// ── Time formatting ──

const pad2 = (n: number) => String(n).padStart(2, "0")

// One formatter for the whole page: toLocaleTimeString re-resolves locale,
// calendar and time zone (building a fresh Intl.DateTimeFormat) on every call,
// and rows call formatTime on each of their renders while a reply streams.
const clockFormatter = new Intl.DateTimeFormat(undefined, {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
})

// The clock alone, in the reader's own time zone.
function clock(d: Date): string {
  return clockFormatter.format(d)
}

// Full timestamp for the event detail panel and for hover titles. Timestamps
// come off the bus in Unix milliseconds, so they go to Date as they are.
export function formatDateTime(ts: number): string {
  const d = new Date(ts)
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${clock(d)}`
}

// Row timestamps: today reads as the clock alone (most of the list is today),
// anything older gains its date, and a previous year also the year — so a long
// history is readable without opening each event.
export function formatTime(ts: number): string {
  const d = new Date(ts)
  const now = new Date()
  const time = clock(d)
  if (d.toDateString() === now.toDateString()) return time
  const monthDay = `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`
  return d.getFullYear() === now.getFullYear()
    ? `${monthDay} ${time}`
    : `${d.getFullYear()}-${monthDay} ${time}`
}

// formatElapsed renders a turn's wall-clock seconds compactly: sub-second
// rounds read "<1s" rather than a distracting decimal, and longer ones roll up
// to minutes / hours. Callers convert the bus's millisecond spans first.
export function formatElapsed(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 1) return '<1s'
  const whole = Math.round(seconds)
  if (whole < 60) return `${whole}s`
  const m = Math.floor(whole / 60)
  const s = whole % 60
  if (m < 60) return s ? `${m}m ${s}s` : `${m}m`
  const h = Math.floor(m / 60)
  // Seconds stay at hour scale: a running counter must keep ticking, and the
  // last unit is what makes "still going" visible at a glance.
  return `${h}h ${m % 60}m ${s}s`
}
