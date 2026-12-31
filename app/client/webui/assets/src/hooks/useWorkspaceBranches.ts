import { useEffect, useRef, useState } from 'react'
import type { WorkerInfo } from '../types'
import { queryWorkspaceBranches, type WorkspaceBranchRepo } from '../services/workspaceBranch'

const BRANCH_REFRESH_MS = 10_000

function sameRepos(a: WorkspaceBranchRepo[] | undefined, b: WorkspaceBranchRepo[]): boolean {
  return !!a && a.length === b.length && a.every((repo, i) => repo.dir === b[i].dir && repo.branch === b[i].branch)
}

// useWorkspaceBranches keeps the current git branches for each online
// workspace worker. The WebUI itself asks the workspace through its bash tool
// as the user worker (see services/workspaceBranch), so the server keeps no
// branch cache and adds no branch-specific event or endpoint.
export function useWorkspaceBranches(workers: WorkerInfo[], enabled: boolean, scopeKey = ''): Record<string, WorkspaceBranchRepo[]> {
  const [branches, setBranches] = useState<Record<string, WorkspaceBranchRepo[]>>({})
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
      const next: Record<string, WorkspaceBranchRepo[]> = {}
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
        void queryWorkspaceBranches(id)
          .then((repos) => {
            if (!active || repos === null) return
            setBranches((prev) => {
              if (sameRepos(prev[id], repos)) return prev
              const next = { ...prev }
              if (repos.length) next[id] = repos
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
