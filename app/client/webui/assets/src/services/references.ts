// Inserted reference sentences and how the composer renders them.
//
// A reference is stored in the draft as the exact sentence that will be sent,
// so the send path needs no expansion step and the message always carries the
// real wording ("Use the \"review\" skill from workspace worker ..."). The
// composer's decoration replaces that sentence with a compact placeholder chip
// for display only; this registry maps each inserted sentence back to the
// label the chip shows. It lives at module scope so the chips survive composer
// remounts (conversation switches) while the draft state does.
export type ReferenceKind = 'skill' | 'program'

export interface ReferenceInfo {
  kind: ReferenceKind
  kindLabel: string
  name: string
  // Optional secondary identity on the chip (the workspace worker for a skill).
  meta?: string
  // The exact text stored in the draft and sent to the worker.
  sentence: string
  // Detail shown in the hover card: description and the resource identity the
  // placeholders stand for. Kept optional so a transcript parsed after a reload
  // still renders the chip from the sentence alone.
  description?: string
  path?: string
  worker?: string
  contentType?: string
  tags?: string[]
}

// lookupReferenceDetails fills hover-card fields for a reference parsed out of
// a sent message: the project program cache and the workspace-worker skill
// cache hold the same metadata the picker showed when the sentence was built.
import { programEntry } from './programs'
import { skillEntry } from './skills'

export function lookupReferenceDetails(kind: ReferenceKind, name: string, workerRaw?: string): Partial<ReferenceInfo> {
  if (kind === 'program') {
    const p = programEntry().programs.find(x => x.name === name)
    if (!p) return {}
    return {
      description: p.description,
      contentType: [p.content_type, p.form_type].filter(Boolean).join(' · ') || undefined,
      tags: p.tags,
    }
  }
  if (!workerRaw) return {}
  const m = /\(([^()]*)\)\s*$/.exec(workerRaw)
  const id = m ? m[1].trim() : workerRaw.trim()
  const sk = skillEntry(id).skills.find(x => x.name === name)
  if (!sk) return { worker: workerRaw }
  return {
    description: sk.description,
    path: sk.path,
    worker: workerRaw,
  }
}

const registry = new Map<string, ReferenceInfo>()

export function registerReference(info: ReferenceInfo): void {
  registry.set(info.sentence, info)
}

// A reference sentence can appear in a sent message (the transcript echoes the
// exact text that went over the wire). Parse those sentences back into chips so
// the echoed user message shows the same placeholder as the composer did.
// Matches both displayed languages of the skill and program sentence templates
// (see talk.skill.insert / talk.program.insert in i18n). Group order mirrors the
// alternatives below.
const referenceSentenceRe =
  /请使用工作区 worker (.+?) 的「([^」]+)」技能。|Use the "([^"]+)" skill from workspace worker (.+?)\.|请使用「([^」]+)」程序。|Use the "([^"]+)" program\./g

// Strip the " (worker-id)" suffix a sentence adds when a worker's display label
// differs from its id, so the chip's secondary label matches the composer's.
function chipWorkerMeta(worker: string): string {
  const label = worker.replace(/\s+\([^()]*\)$/, '').trim()
  return label || worker
}

// ── Transcript / composer placeholder parsing ──
//
// The draft and the echoed user message can contain three kinds of compact
// placeholders (reference sentences, @-mentions, pasted-image tokens). Both
// the editor decoration and the transcript renderer split text on the same
// grammar so every placeholder becomes the same chip.

export type PlaceholderSegment =
  | { type: 'text'; text: string }
  | { type: 'ref'; kind: ReferenceKind; name: string; meta?: string; worker?: string; sentence: string }
  | { type: 'mention'; name: string; raw: string }
  | { type: 'image'; noun: string; n: number; raw: string }

export type PlaceholderNonText = Exclude<PlaceholderSegment, { type: 'text' }>

export interface PlaceholderHit {
  start: number
  end: number
  seg: PlaceholderNonText
}

const imageTokenRe = /\[(图片|Image) #(\d+)\]/g
// placeholderHits locates every compact placeholder token in text (reference
// sentences, pasted-image tokens, @-mentions), sorted by position and with
// earlier/longer hits winning overlaps. Both the composer's decoration scan
// and the transcript's parsePlaceholders consume this one grammar.
export function placeholderHits(
  text: string,
  mentions: { spell: string; name: string }[] = [],
): PlaceholderHit[] {
  const hits: PlaceholderHit[] = []

  // Reference sentences.
  referenceSentenceRe.lastIndex = 0
  for (;;) {
    const m = referenceSentenceRe.exec(text)
    if (!m) break
    if (m[2] !== undefined) {
      hits.push({
        start: m.index, end: m.index + m[0].length,
        seg: { type: 'ref', kind: 'skill', name: m[2], meta: chipWorkerMeta(m[1]), worker: m[1], sentence: m[0] },
      })
    } else if (m[3] !== undefined) {
      hits.push({
        start: m.index, end: m.index + m[0].length,
        seg: { type: 'ref', kind: 'skill', name: m[3], meta: chipWorkerMeta(m[4]), worker: m[4], sentence: m[0] },
      })
    } else if (m[5] !== undefined) {
      hits.push({
        start: m.index, end: m.index + m[0].length,
        seg: { type: 'ref', kind: 'program', name: m[5], sentence: m[0] },
      })
    } else if (m[6] !== undefined) {
      hits.push({
        start: m.index, end: m.index + m[0].length,
        seg: { type: 'ref', kind: 'program', name: m[6], sentence: m[0] },
      })
    }
  }

  // Pasted image reference tokens.
  imageTokenRe.lastIndex = 0
  for (;;) {
    const m = imageTokenRe.exec(text)
    if (!m) break
    hits.push({
      start: m.index, end: m.index + m[0].length,
      seg: { type: 'image', noun: m[1], n: Number(m[2]), raw: m[0] },
    })
  }

  // @-mentions matching the visible partners' display labels or ids.
  if (mentions.length > 0) {
    for (let i = 0; i < text.length; i++) {
      if (text[i] !== '@') continue
      const prev = text[i - 1]
      if (prev && /[\w.-]/.test(prev)) continue
      for (const { spell, name } of mentions) {
        if (!spell || !text.startsWith(spell, i + 1)) continue
        const end = i + 1 + spell.length
        const next = text[end]
        if (next && !/[\s,.;:!?，。；：！？)\]】]/.test(next)) continue
        hits.push({
          start: i, end,
          seg: { type: 'mention', name, raw: text.slice(i, end) },
        })
        i = end - 1
        break
      }
    }
  }

  if (hits.length === 0) return hits
  hits.sort((a, b) => a.start - b.start || (b.end - b.start) - (a.end - a.start))
  const out: PlaceholderHit[] = []
  let last = 0
  for (const h of hits) {
    if (h.start < last) continue
    out.push(h)
    last = h.end
  }
  return out
}

export function parsePlaceholders(
  text: string,
  mentions: { spell: string; name: string }[] = [],
): PlaceholderSegment[] {
  const hits = placeholderHits(text, mentions)
  if (hits.length === 0) return [{ type: 'text', text }]
  const out: PlaceholderSegment[] = []
  let last = 0
  for (const h of hits) {
    if (h.start > last) out.push({ type: 'text', text: text.slice(last, h.start) })
    out.push(h.seg)
    last = h.end
  }
  if (last < text.length) out.push({ type: 'text', text: text.slice(last) })
  return out
}

// resolveReferenceInfo merges a chip's recorded sentence metadata with the
// in-session registry and the live skill/program caches, so a hover card can
// show details even for a message parsed back out of history.
export function resolveReferenceInfo(info: ReferenceInfo): ReferenceInfo {
  const cached = registry.get(info.sentence)
  // The caller's freshly-built fields win (labels follow the current
  // language); the registry only fills in details recorded at insertion time.
  const merged: ReferenceInfo = { ...(cached ?? {}), ...info }
  const extra = lookupReferenceDetails(merged.kind, merged.name, merged.worker ?? merged.meta)
  return {
    ...extra,
    ...merged,
    description: merged.description ?? extra.description,
    path: merged.path ?? extra.path,
    worker: merged.worker ?? extra.worker,
    contentType: merged.contentType ?? extra.contentType,
    tags: merged.tags ?? extra.tags,
  }
}

// referenceBySentence returns the details recorded when the reference was
// inserted in this session, if any. A transcript rendered after a reload falls
// back to the sentence itself and the skill/program caches.
export function referenceBySentence(sentence: string): ReferenceInfo | undefined {
  return registry.get(sentence)
}
