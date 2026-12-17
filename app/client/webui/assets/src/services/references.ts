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
