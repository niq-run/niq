// Composer trigger detection.
//
// Trigger menus (@ mention, / command) open only when their trigger
// character is actually typed into the composer. They do not re-open
// for trigger characters that are merely present in restored drafts or
// re-exposed by deleting text, so editing/deleting around a trigger that
// the user already dismissed never resurrects a popup.
export interface ComposerEdit {
  // Text inserted by this document change ('' for pure deletions).
  insertedText: string
}

export type ComposerTriggerKind = 'mention' | 'command'

export interface ComposerTrigger {
  kind: ComposerTriggerKind
  char: string
  // Index of the trigger character in the value after the edit.
  pos: number
  // Query text immediately after the trigger (typing normally inserts just the
  // trigger character; the picker owns the query field afterwards).
  query: string
}

interface TriggerDef {
  kind: ComposerTriggerKind
  char: string
  // Optional stricter boundary for future triggers (start of draft or after
  // whitespace), so trigger characters inside words/URLs stay ordinary text.
  tokenStartOnly?: boolean
}

const COMPOSER_TRIGGERS: readonly TriggerDef[] = [
  { kind: 'mention', char: '@' },
  // A slash is a command trigger only at the start of the draft or after
  // whitespace, so paths and URLs stay ordinary prose.
  { kind: 'command', char: '/', tokenStartOnly: true },
]

export function detectComposerTrigger(
  value: string,
  caret: number,
  edit: ComposerEdit | undefined,
): ComposerTrigger | null {
  if (!edit || edit.insertedText.length !== 1) return null
  const def = COMPOSER_TRIGGERS.find(d => d.char === edit.insertedText)
  if (!def) return null
  if (caret <= 0 || value[caret - 1] !== def.char) return null
  const pos = caret - 1
  if (def.tokenStartOnly && pos > 0 && !/\s/.test(value[pos - 1])) return null
  return { kind: def.kind, char: def.char, pos, query: '' }
}
