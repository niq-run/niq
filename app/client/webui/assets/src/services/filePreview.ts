// File preview sources and readers.
//
// A preview address is one of two protocols:
//   file:///absolute/path            read directly on the client machine
//   workspace://worker/path          read by the workspace worker's `read` tool
//                                    (relative path; use //path for an absolute
//                                    path inside one of its mounts)
// The pane view itself is generic; this module only resolves addresses to text.
import type { EventPayload } from '../types'
import { getApiBase, sendWorkerEvent } from './api'
import { awaitReply } from './awaitReply'
import { isDesktopShell, readDesktopLocalFile } from './desktop'

export type FilePreviewProtocol = 'file' | 'workspace'
export type FilePreviewRenderType = 'text' | 'markdown' | 'html'

export interface FilePreviewSource {
  /** Canonical URL used as the tab identity. */
  url: string
  protocol: FilePreviewProtocol
  /** Absolute path for file:// or the worker-side path for workspace://. */
  path: string
  /** Present for workspace:// sources. */
  workerId?: string
  title: string
}

function safeDecode(segment: string): string {
  try { return decodeURIComponent(segment) } catch { return segment }
}

export function filePreviewTitleFromPath(path: string): string {
  const clean = path.replace(/[\\/]+$/, '')
  const base = clean.slice(Math.max(clean.lastIndexOf('/'), clean.lastIndexOf('\\')) + 1)
  return base || clean || path
}

function pathToFileUrl(path: string): string {
  let p = path.trim().replace(/\\/g, '/')
  if (/^[A-Za-z]:\//.test(p)) p = '/' + p
  if (!p.startsWith('/')) p = '/' + p
  return 'file://' + p.split('/').map(encodeURIComponent).join('/')
}

function workspaceUrl(workerId: string, path: string): string {
  // A leading slash in the parsed path means the worker gets an absolute path
  // (`workspace://worker//abs`); paths without it stay relative to its primary
  // mount.
  return 'workspace://' + encodeURIComponent(workerId) + '/' + path.split('/').map(encodeURIComponent).join('/')
}

/** Parse and validate a canonical preview URL. Throws on malformed input. */
export function parseFilePreviewSource(url: string): FilePreviewSource {
  const text = url.trim()
  const workspace = /^workspace:\/\/([^/]+)\/(.*)$/i.exec(text)
  if (workspace) {
    const workerId = safeDecode(workspace[1])
    const path = workspace[2].split('/').map(safeDecode).join('/')
    if (!workerId || !path) throw new Error('invalid workspace address')
    const canonical = workspaceUrl(workerId, path)
    return { url: canonical, protocol: 'workspace', path, workerId, title: filePreviewTitleFromPath(path) }
  }
  if (/^file:\/\//i.test(text)) {
    let parsed: URL
    try { parsed = new URL(text) } catch { throw new Error('invalid file address') }
    if (parsed.protocol !== 'file:') throw new Error('invalid file address')
    let path = safeDecode(parsed.pathname)
    if (parsed.host && parsed.host !== 'localhost') path = '//' + parsed.host + path
    if (/^\/[A-Za-z]:\//.test(path)) path = path.slice(1)
    if (!path) throw new Error('invalid file address')
    const canonical = pathToFileUrl(path)
    return { url: canonical, protocol: 'file', path, title: filePreviewTitleFromPath(path) }
  }
  throw new Error('unsupported file preview address')
}

/**
 * Normalize user/chat input into a canonical preview URL. Accepts file://,
 * workspace:// and plain absolute paths (as file://). Returns null when the
 * input is not a file preview address.
 */
export function normalizeFilePreviewUrl(raw: string): string | null {
  const text = raw.trim()
  if (!text) return null
  if (/^(file|workspace):\/\//i.test(text)) {
    try { return parseFilePreviewSource(text).url } catch { return null }
  }
  if (text.startsWith('/') && !text.startsWith('//') && text.length > 1) {
    try { return parseFilePreviewSource(pathToFileUrl(text)).url } catch { return null }
  }
  return null
}

/**
 * Extract a previewable address from text such as a markdown link target or
 * inline code span. Only explicit protocols and absolute paths qualify, so
 * ordinary prose and relative path fragments are not turned into links.
 */
export function filePreviewUrlFromText(raw: string): string | null {
  const text = raw.trim()
  if (!text || /[\r\n]/.test(text)) return null
  return normalizeFilePreviewUrl(text)
}

export function inferFilePreviewRenderType(url: string): FilePreviewRenderType {
  let path = url
  try { path = parseFilePreviewSource(url).path } catch { /* fall back to the raw string */ }
  const clean = path.split(/[?#]/)[0].toLowerCase()
  const name = clean.slice(clean.lastIndexOf('/') + 1)
  const ext = name.includes('.') ? name.slice(name.lastIndexOf('.') + 1) : ''
  if (ext === 'md' || ext === 'markdown' || ext === 'mdown' || ext === 'mkd') return 'markdown'
  if (ext === 'html' || ext === 'htm') return 'html'
  return 'text'
}

/** Strip the workspace read tool's line-number wrapper to recover file text. */
export function stripWorkspaceReadFormat(result: string, requestedPath: string): string {
  const firstBreak = result.indexOf('\n')
  const first = firstBreak >= 0 ? result.slice(0, firstBreak) : result
  const looksLikeHeader = first === requestedPath + ' (empty)'
    || (first.startsWith(requestedPath + ' (') && /\(\d+ lines, \d+ bytes\)/.test(first))
  if (!looksLikeHeader) return result
  if (first === requestedPath + ' (empty)') return ''
  const body = firstBreak >= 0 ? result.slice(firstBreak + 1) : ''
  return body.split('\n').map((line) => line.replace(/^\s*\d+\t/, '')).join('\n')
}

function parseWorkspaceReadReply(reply: EventPayload, source: FilePreviewSource): string {
  if (reply.type !== 'request.completed') {
    const body = reply.payload ?? {}
    throw new Error(String(body.error ?? body.reason ?? 'read failed'))
  }
  const body = reply.payload ?? {}
  const result = 'result' in body ? body.result : body
  if (typeof result === 'string') return stripWorkspaceReadFormat(result, source.path)
  if (result == null) return ''
  return typeof result === 'object' ? JSON.stringify(result, null, 2) : String(result)
}

/** Read one preview source's text content. */
export async function readFilePreview(url: string): Promise<string> {
  const source = parseFilePreviewSource(url)
  if (source.protocol === 'file') {
    if (isDesktopShell()) {
      const local = await readDesktopLocalFile(source.path)
      if (local && 'content' in local) return local.content
      // An older shell without the native command (or a native error) falls
      // through to the local gateway endpoint below, which reads the same file.
    }
    // A browser cannot fetch file:// directly. The local project server serves
    // /api/local-file for it (the control-plane/project origin is local too).
    const res = await fetch(`${getApiBase()}/api/local-file?path=${encodeURIComponent(source.path)}`)
    if (!res.ok) {
      const msg = (await res.text()).trim()
      throw new Error(msg || `HTTP ${res.status}`)
    }
    return res.text()
  }
  if (!source.workerId) throw new Error('workspace worker is required')
  const reqId = await sendWorkerEvent(source.workerId, 'read', { path: source.path })
  if (!reqId) throw new Error('no request id for read')
  const reply = await awaitReply(reqId, { tries: 80, intervalMs: 150 })
  if (!reply) throw new Error('no reply from ' + source.workerId)
  return parseWorkspaceReadReply(reply, source)
}
