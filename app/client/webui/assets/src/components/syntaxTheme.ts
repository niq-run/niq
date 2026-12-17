// Theme-aware Prism highlighting style. Every token color comes from the active
// Palette so code blocks follow custom color schemes instead of staying on the
// fixed vscDarkPlus / oneLight presets.
import type { CSSProperties } from 'react'
import type { Palette } from '../theme'

export function syntaxTheme(colors: Palette): Record<string, CSSProperties> {
  const baseText: CSSProperties = { color: colors.text, textShadow: 'none', background: 'none' }
  const muted = colors.textMuted
  return {
    'code[class*="language-"]': { ...baseText },
    'pre[class*="language-"]': { ...baseText, background: 'transparent' },
    comment: { color: colors.textDimmed, fontStyle: 'italic' },
    prolog: { color: colors.textDimmed },
    doctype: { color: colors.textDimmed },
    cdata: { color: colors.textDimmed },
    punctuation: { color: muted },
    namespace: { opacity: 0.75 },
    property: { color: colors.typeTag.builtin },
    tag: { color: colors.accent },
    boolean: { color: colors.accent },
    number: { color: colors.toolRequested },
    constant: { color: colors.toolRequested },
    symbol: { color: colors.toolRequested },
    deleted: { color: colors.toolFailed },
    selector: { color: colors.toolCompleted },
    'attr-name': { color: colors.typeTag.builtin },
    string: { color: colors.toolCompleted },
    char: { color: colors.toolCompleted },
    builtin: { color: colors.typeTag.reason },
    inserted: { color: colors.toolCompleted },
    operator: { color: muted, background: 'transparent' },
    entity: { color: colors.accent, cursor: 'help' },
    url: { color: colors.accent },
    atrule: { color: colors.accent },
    'attr-value': { color: colors.toolCompleted },
    keyword: { color: colors.accent },
    function: { color: colors.typeTag.builtin },
    'class-name': { color: colors.typeTag.reason },
    regex: { color: colors.toolRequested },
    important: { color: colors.toolFailed, fontWeight: 'bold' },
    bold: { fontWeight: 'bold' },
    italic: { fontStyle: 'italic' },
    variable: { color: muted },
  }
}
