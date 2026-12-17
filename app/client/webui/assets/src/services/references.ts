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
}

const registry = new Map<string, ReferenceInfo>()

export function registerReference(info: ReferenceInfo): void {
  registry.set(info.sentence, info)
}

export function referenceEntries(): ReferenceInfo[] {
  return [...registry.values()]
}

// A reference sentence can appear in a sent message (the transcript echoes the
// exact text that went over the wire). Parse those sentences back into chips so
// the echoed user message shows the same placeholder as the composer did.
export type ReferenceSegment =
  | { type: 'text'; text: string }
  | { type: 'ref'; kind: ReferenceKind; name: string; meta?: string; sentence: string }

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

export function parseReferences(text: string): ReferenceSegment[] {
  const out: ReferenceSegment[] = []
  let last = 0
  referenceSentenceRe.lastIndex = 0
  for (;;) {
    const m = referenceSentenceRe.exec(text)
    if (!m) break
    if (m.index > last) out.push({ type: 'text', text: text.slice(last, m.index) })
    if (m[2] !== undefined) {
      out.push({ type: 'ref', kind: 'skill', name: m[2], meta: chipWorkerMeta(m[1]), sentence: m[0] })
    } else if (m[3] !== undefined) {
      out.push({ type: 'ref', kind: 'skill', name: m[3], meta: chipWorkerMeta(m[4]), sentence: m[0] })
    } else if (m[5] !== undefined) {
      out.push({ type: 'ref', kind: 'program', name: m[5], sentence: m[0] })
    } else if (m[6] !== undefined) {
      out.push({ type: 'ref', kind: 'program', name: m[6], sentence: m[0] })
    }
    last = m.index + m[0].length
  }
  if (last < text.length) out.push({ type: 'text', text: text.slice(last) })
  return out
}
