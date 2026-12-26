// Platform helpers for the WebUI's keyboard shortcuts, shared by the global
// key handler and the shortcut help page. One modifier per platform, matching
// the rest of the UI (⌘ on macOS, Ctrl elsewhere).

/** Whether this client runs on macOS (where the modifier is ⌘). */
export function isMacPlatform(): boolean {
  if (typeof navigator === 'undefined') return false
  return /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)
}

/** Whether this is desktop macOS (excludes iPhone/iPad, which share the Mac
 *  user-agent token on some WebKit builds). */
export function isMacOS(): boolean {
  if (typeof navigator === 'undefined') return false
  const ua = navigator.userAgent || ''
  if (/iPhone|iPad|iPod/.test(ua)) return false
  return /Mac/.test(navigator.platform || '') || /Macintosh/.test(ua)
}

/** The modifier as it reads in a hint: "⌘" on macOS, "Ctrl+" elsewhere. */
export function modSymbol(): string {
  return isMacPlatform() ? '⌘' : 'Ctrl+'
}

/** Whether the event target is a field the user is typing into: a shortcut
 *  that is a plain character (like "?") must not steal it from text input. */
export function isEditableTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el || !el.tagName) return false
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable === true
}
