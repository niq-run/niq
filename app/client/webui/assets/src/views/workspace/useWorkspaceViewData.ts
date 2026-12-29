// Data loading for the dedicated workspace view: mounts first, then one
// workspace bash query for repo branches and diff line counts. Refreshes
// silently while visible; manual refresh bumps the same sequence.
import { useCallback, useEffect, useRef, useState } from 'react'
import type { WorkerInfo } from '../../types'
import { queryWorkspaceGit, resolveWorkspaceMounts, type WorkspaceRepoGit } from './workspaceGit'

const REFRESH_MS = 10_000

export interface WorkspaceViewData {
  workerId: string
  mounts: string[]
  primary: string
  repos: WorkspaceRepoGit[]
  loading: boolean
  refreshing: boolean
  error: string
  gitError: string
  loadedAt: number
}

const INITIAL: WorkspaceViewData = {
  workerId: '',
  mounts: [],
  primary: '',
  repos: [],
  loading: true,
  refreshing: false,
  error: '',
  gitError: '',
  loadedAt: 0,
}

function errorText(e: unknown): string {
  return (e as Error)?.message || String(e)
}

export function useWorkspaceViewData(worker: WorkerInfo): WorkspaceViewData & { refresh: () => void } {
  const [data, setData] = useState<WorkspaceViewData>(INITIAL)
  const [refreshSeq, setRefreshSeq] = useState(0)
  const workerRef = useRef(worker)
  workerRef.current = worker
  const mountsParamKey = JSON.stringify(worker.params?.mounts ?? null)

  const refresh = useCallback(() => setRefreshSeq((n) => n + 1), [])

  useEffect(() => {
    let alive = true
    const current = workerRef.current
    const isNewWorker = data.workerId !== current.id
    setData((prev) => (prev.workerId === current.id
      ? { ...prev, loading: prev.loadedAt === 0, refreshing: true, error: '', gitError: '' }
      : { ...INITIAL, workerId: current.id, loading: true, refreshing: true }))

    void (async () => {
      let mountInfo: { mounts: string[]; primary: string }
      try {
        mountInfo = await resolveWorkspaceMounts(current)
      } catch (e) {
        if (!alive) return
        setData((prev) => ({
          ...prev,
          loading: false,
          refreshing: false,
          error: errorText(e),
          mounts: isNewWorker ? [] : prev.mounts,
          primary: isNewWorker ? '' : prev.primary,
          repos: isNewWorker ? [] : prev.repos,
        }))
        return
      }
      if (!alive) return
      setData((prev) => ({
        ...prev,
        mounts: mountInfo.mounts,
        primary: mountInfo.primary,
      }))
      if (mountInfo.mounts.length === 0) {
        setData((prev) => ({
          ...prev, repos: [], loading: false, refreshing: false, loadedAt: Date.now(),
        }))
        return
      }
      try {
        const repos = await queryWorkspaceGit(current.id, mountInfo.mounts)
        if (!alive) return
        setData((prev) => ({
          ...prev,
          repos,
          gitError: '',
          loading: false,
          refreshing: false,
          loadedAt: Date.now(),
        }))
      } catch (e) {
        if (!alive) return
        setData((prev) => ({
          ...prev,
          repos: [],
          gitError: errorText(e),
          loading: false,
          refreshing: false,
          loadedAt: Date.now(),
        }))
      }
    })()

    return () => { alive = false }
    // mountsParamKey keeps param-only changes (declared mount fallback) reactive
    // without refetching on every worker-list poll object identity change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [worker.id, worker.online, mountsParamKey, refreshSeq])

  useEffect(() => {
    if (worker.online === false) return
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'hidden') setRefreshSeq((n) => n + 1)
    }, REFRESH_MS)
    return () => window.clearInterval(timer)
  }, [worker.online])

  return { ...data, refresh }
}
