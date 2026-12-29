import { isMacOS } from '../shortcuts'

// The desktop shell's clipboard bridge.
//
// The WebUI is one build shared by the browser and the Tauri shell, and the
// shell's webview is a system one: on macOS WKWebView a paste that carries a
// picture or a copied file arrives with an empty `clipboardData`, and
// `navigator.clipboard.read()` is refused without a permission the webview
// never grants. The standard way around that is for the host to read the
// pasteboard itself and hand the bytes to the page, which is what
// `read_clipboard_paste` in the shell does (arboard: file list, then image,
// then text).
//
// Nothing here touches the network, and in a browser every entry point is a
// no-op: the DOM paste path already works there.

interface TauriInternals {
  invoke?: (cmd: string, args?: Record<string, unknown>) => Promise<unknown>
}

interface TauriGlobal {
  core?: TauriInternals
  __TAURI_INTERNALS__?: TauriInternals
}

function tauri(): TauriInternals | null {
  const g = globalThis as unknown as TauriGlobal & { __TAURI__?: TauriGlobal }
  const internals = g.__TAURI__?.__TAURI_INTERNALS__ ?? g.__TAURI_INTERNALS__ ?? g.__TAURI__?.core
  return internals && typeof internals.invoke === 'function' ? internals : null
}

/** Whether the page is running inside the desktop shell (Tauri). */
export function isDesktopShell(): boolean {
  return tauri() !== null
}

/** Whether the page runs inside the macOS desktop shell (Tauri). */
export function isMacDesktopApp(): boolean {
  return isDesktopShell() && isMacOS()
}

interface ClipboardFilePayload {
  name: string
  mime: string
  /** base64 of the raw bytes. */
  data: string
}

interface ClipboardPastePayload {
  text?: string | null
  files?: ClipboardFilePayload[]
}

function base64ToBytes(b64: string): Uint8Array<ArrayBuffer> {
  const bin = atob(b64)
  const out = new Uint8Array(new ArrayBuffer(bin.length))
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

/**
 * Read the OS clipboard through the shell. Returns null in a browser, when the
 * command is unavailable (an older shell), or when the clipboard is empty.
 */
export async function readDesktopPaste(): Promise<{ text: string; files: File[] } | null> {
  const bridge = tauri()
  if (!bridge?.invoke) return null
  try {
    const res = (await bridge.invoke('read_clipboard_paste')) as ClipboardPastePayload | null
    if (!res) return null
    const files = (res.files ?? []).map((f) => {
      const bytes = base64ToBytes(f.data)
      return new File([bytes], f.name || 'pasted', { type: f.mime || 'application/octet-stream' })
    })
    return { text: res.text ?? '', files }
  } catch {
    // An older shell without the command, or a pasteboard that refused the
    // read: the caller simply gets no attachment.
    return null
  }
}

/** Text-only clipboard read for the window-focus JSON check: never pulls files
 *  or images off the pasteboard, and runs on the shell's main thread. */
export async function readDesktopClipboardText(): Promise<string | null> {
  const bridge = tauri()
  if (!bridge?.invoke) return null
  try {
    const res = (await bridge.invoke('read_clipboard_paste', { textOnly: true })) as ClipboardPastePayload | null
    return res?.text ?? null
  } catch {
    return null
  }
}

/** Read one local UTF-8 file through the shell for the file:// preview
 *  protocol. Returns null in a browser (no shell bridge). */
export async function readDesktopLocalFile(path: string): Promise<{ content: string } | { error: string } | null> {
  const bridge = tauri()
  if (!bridge?.invoke) return null
  try {
    const res = await bridge.invoke('read_local_file', { path })
    return { content: typeof res === 'string' ? res : String(res ?? '') }
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error ?? '')
    return { error: message || 'failed to read local file' }
  }
}

/**
 * Play a notification tone rendered by the page (base64 WAV) through the
 * desktop shell's native audio player. Returns false in a browser or when the
 * shell is too old to expose the command, so the caller can fall back to Web
 * Audio. The shell's own audio path is used because WKWebView's Web Audio
 * session can stay silent (context running, nodes scheduled, no output) after
 * a sleep or output-route change until the app is restarted.
 */
export async function playDesktopNotificationSound(wavBase64: string): Promise<boolean> {
  const bridge = tauri()
  if (!bridge?.invoke) return false
  try {
    await bridge.invoke('play_notification_sound', { data: wavBase64 })
    return true
  } catch {
    return false
  }
}
