// Project-scoped browser storage and scope subscription.
//
// A project WebUI is reached at /p/<id>/ on the same origin as the control
// plane and every other project, so localStorage/sessionStorage are shared by
// all of them. Every persisted WebUI configuration therefore carries the
// current project id as a suffix; the control surface (no /p/<id>/ prefix) uses
// the bare key. Switching projects in the SPA notifies subscribers so state
// that is cached in React can be reloaded from the target project's keys.
import { useEffect, useState } from 'react'

export function currentProjectScope(): string {
  if (typeof window === 'undefined') return ''
  const m = window.location.pathname.match(/^\/p\/([^/]+)(?:\/|$)/)
  return m ? decodeURIComponent(m[1]) : ''
}

export function projectStorageKey(base: string, project?: string): string {
  const scope = project !== undefined ? project : currentProjectScope()
  return scope ? `${base}:${scope}` : base
}

export function getProjectStorage(base: string, project?: string): string | null {
  try {
    return globalThis.localStorage?.getItem(projectStorageKey(base, project)) ?? null
  } catch {
    return null
  }
}

export function setProjectStorage(base: string, value: string, project?: string): void {
  try {
    globalThis.localStorage?.setItem(projectStorageKey(base, project), value)
  } catch {
    // Storage can be unavailable (private mode); the in-memory state still works.
  }
}

export function removeProjectStorage(base: string, project?: string): void {
  try {
    globalThis.localStorage?.removeItem(projectStorageKey(base, project))
  } catch {
    // See setProjectStorage.
  }
}

// ── Scope change notifications ──
// The project id lives in the pathname, and SPA navigation uses
// history.pushState (which does not fire popstate). App calls
// notifyProjectScopeChanged after a project-route navigation; components that
// cache project-scoped values use useProjectScope to reload them.
const scopeListeners = new Set<() => void>()

export function notifyProjectScopeChanged(): void {
  for (const listener of scopeListeners) listener()
}

export function useProjectScope(): string {
  const [scope, setScope] = useState(currentProjectScope)
  useEffect(() => {
    const update = () => setScope(currentProjectScope())
    scopeListeners.add(update)
    window.addEventListener('popstate', update)
    return () => {
      scopeListeners.delete(update)
      window.removeEventListener('popstate', update)
    }
  }, [])
  return scope
}
