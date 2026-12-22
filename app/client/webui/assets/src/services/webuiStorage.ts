// Generic gateway-backed storage for WebUI-owned state.
//
// The gateway only knows paths and raw content: it stores each path as a file
// under the user's niq common directory and exposes it over HTTP. Schemas and
// file layouts belong to the frontend (theme config, saved views, future
// features), so adding persistent UI state never needs a dedicated gateway
// endpoint.

function encodeStoragePath(path: string): string {
  return path
    .replace(/^\/+|\/+$/g, '')
    .split('/')
    .filter(Boolean)
    .map((segment) => encodeURIComponent(segment))
    .join('/')
}

/** Public URL for a stored file (e.g. an uploaded theme background). */
export function webUIStorageURL(path: string): string {
  return '/api/storage/' + encodeStoragePath(path)
}

export async function readWebUIStorage(path: string): Promise<string | null> {
  const res = await fetch(webUIStorageURL(path), { cache: 'no-store' })
  if (res.status === 404) return null
  if (!res.ok) throw new Error((await res.text()).trim() || `storage read failed: ${res.status}`)
  return res.text()
}

export async function writeWebUIStorage(path: string, content: string): Promise<void> {
  const res = await fetch(webUIStorageURL(path), {
    method: 'PUT',
    headers: { 'Content-Type': 'text/plain; charset=utf-8' },
    body: content,
  })
  if (!res.ok) throw new Error((await res.text()).trim() || `storage write failed: ${res.status}`)
}

export async function readWebUIStorageBlob(path: string): Promise<Blob | null> {
  const res = await fetch(webUIStorageURL(path), { cache: 'no-store' })
  if (res.status === 404) return null
  if (!res.ok) throw new Error((await res.text()).trim() || `storage read failed: ${res.status}`)
  return res.blob()
}

export async function writeWebUIStorageBlob(path: string, content: Blob | ArrayBuffer | Uint8Array): Promise<void> {
  const res = await fetch(webUIStorageURL(path), {
    method: 'PUT',
    body: content as BodyInit,
  })
  if (!res.ok) throw new Error((await res.text()).trim() || `storage write failed: ${res.status}`)
}

export async function deleteWebUIStorage(path: string): Promise<void> {
  const res = await fetch(webUIStorageURL(path), { method: 'DELETE' })
  if (!res.ok && res.status !== 404) {
    throw new Error((await res.text()).trim() || `storage delete failed: ${res.status}`)
  }
}

export async function listWebUIStorage(prefix = ''): Promise<string[]> {
  const q = prefix ? '?prefix=' + encodeURIComponent(prefix) : ''
  const res = await fetch('/api/storage' + q, { cache: 'no-store' })
  if (!res.ok) throw new Error((await res.text()).trim() || `storage list failed: ${res.status}`)
  const data = await res.json().catch(() => null)
  return Array.isArray(data?.paths) ? data.paths.filter((x: unknown): x is string => typeof x === 'string') : []
}
