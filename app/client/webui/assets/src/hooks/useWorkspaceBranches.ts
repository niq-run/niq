import { useEffect, useRef, useState } from 'react'
import type { WorkerInfo } from '../types'
import { queryWorkspaceBranch } from '../services/workspaceBranch'

const BRANCH_REFRESH_MS = 10_000

// useWorkspaceBranches keeps the current git branch for each online workspace
// worker. The WebUI itself asks the workspace through its bash tool as the
// user worker (see services/workspaceBranch), so the server keeps no branch
// cache and adds no branch-specific event or endpoint.
export function useWorkspaceBranches(workers: WorkerInfo[], enabled: boolean, scopeKey = ''): Record<string, string> {
  const [branches, setBranches] = useState<Record<string, string>>({})
  const scopeRef = useRef(scopeKey)
  const idsKey = workers
    .filter((w) => w.type === 'workspace' && w.online)
    .map((w) => w.id)
    .sort()
    .join(',')

  useEffect(() => {
    if (scopeRef.current !== scopeKey) {
      scopeRef.current = scopeKey
      setBranches({})
    }
    if (!enabled) return
    const ids = idsKey ? idsKey.split(',') : []
    // Drop branches for workspaces that went offline or left the roster.
    setBranches((prev) => {
      const next: Record<string, string> = {}
      for (const id of ids) {
        if (prev[id]) next[id] = prev[id]
      }
      return Object.keys(next).length === Object.keys(prev).length ? prev : next
    })
    if (ids.length === 0) return

    let active = true
    const inFlight = new Set<string>()
    const refresh = () => {
      if (!active) return
      for (const id of ids) {
        if (inFlight.has(id)) continue
        inFlight.add(id)
        void queryWorkspaceBranch(id)
          .then((branch) => {
            if (!active || branch === null) return
            setBranches((prev) => {
              const current = prev[id] ?? ''
              if (current === branch) return prev
              const next = { ...prev }
              if (branch) next[id] = branch
              else delete next[id]
              return next
            })
          })
          .catch(() => {})
          .finally(() => { inFlight.delete(id) })
      }
    }

    refresh()
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'hidden') refresh()
    }, BRANCH_REFRESH_MS)
    const onVisibility = () => {
      if (document.visibilityState === 'visible') refresh()
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      active = false
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [enabled, idsKey, scopeKey])

  return branches
}
