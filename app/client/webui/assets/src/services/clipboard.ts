// Text clipboard helper shared by every copy affordance in the WebUI.
//
// The async Clipboard API is unavailable in non-secure contexts and can reject
// when the document is not focused, so fall back to a hidden textarea and throw
// only when both routes fail (callers that surface copy failures rely on it).
function copyTextFallback(text: string): void {
  const area = document.createElement('textarea')
  area.value = text
  area.setAttribute('readonly', '')
  area.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0;'
  document.body.append(area)
  area.select()
  const ok = document.execCommand('copy')
  area.remove()
  if (!ok) throw new Error('clipboard write failed')
}

export async function copyText(text: string): Promise<void> {
  const clipboard = globalThis.navigator?.clipboard as Clipboard | undefined
  if (!clipboard?.writeText) {
    copyTextFallback(text)
    return
  }
  try {
    await clipboard.writeText(text)
  } catch {
    copyTextFallback(text)
  }
}
