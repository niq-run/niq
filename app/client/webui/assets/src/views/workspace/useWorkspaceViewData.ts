// Data loading for the dedicated workspace view: mounts first (so directories
// render immediately), then one independent workspace bash query fills in repo
// branches and diff line counts without blocking the list. Refreshes silently
// while visible; manual refresh bumps the same sequence.
import { useCallback, useEffect, useRef, useState } from 'react'
import type { WorkerInfo } from '../../types'
import { mutateWorkerMount } from '../../services/api'
import { queryWorkspaceGit, resolveWorkspaceMounts, type WorkspaceRepoGit } from './workspaceGit'

const REFRESH_MS = 10_000

export interface WorkspaceViewData {
  workerId: string
  mounts: string[]
  primary: string
  repos: WorkspaceRepoGit[]
  loading: boolean
  gitLoading: boolean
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
  gitLoading: false,
  refreshing: false,
  error: '',
  gitError: '',
  loadedAt: 0,
}

function errorText(e: unknown): string {
  return (e as Error)?.message || String(e)
}

export interface MountMutationResult {
  done: boolean
  error?: string
}

export function useWorkspaceViewData(worker: WorkerInfo): WorkspaceViewData & {
  refresh: () => void
  addMount: (path: string) => Promise<MountMutationResult>
  removeMount: (path: string) => Promise<MountMutationResult>
} {
  const [data, setData] = useState<WorkspaceViewData>(INITIAL)
  const [refreshSeq, setRefreshSeq] = useState(0)
  const workerRef = useRef(worker)
  workerRef.current = worker
  const mountsParamKey = JSON.stringify(worker.params?.mounts ?? null)

  const refresh = useCallback(() => setRefreshSeq((n) => n + 1), [])

  const mutateMount = useCallback(async (action: 'add' | 'remove', path: string): Promise<MountMutationResult> => {
    try {
      const res = await mutateWorkerMount(workerRef.current.id, action, path)
      if (!res.done) return { done: false, error: res.error || 'mount update failed' }
      if (res.mounts) {
        setData((prev) => ({
          ...prev,
          mounts: res.mounts || prev.mounts,
          primary: res.primary || res.mounts?.[0] || prev.primary,
        }))
      }
      setRefreshSeq((n) => n + 1)
      return { done: true }
    } catch (e) {
      return { done: false, error: errorText(e) }
    }
  }, [])
  const addMount = useCallback((path: string) => mutateMount('add', path), [mutateMount])
  const removeMount = useCallback((path: string) => mutateMount('remove', path), [mutateMount])

  useEffect(() => {
    let alive = true
    const current = workerRef.current
    const isNewWorker = data.workerId !== current.id
    setData((prev) => (prev.workerId === current.id
      ? { ...prev, loading: prev.loadedAt === 0, gitLoading: false, refreshing: true, error: '', gitError: '' }
      : { ...INITIAL, workerId: current.id, loading: true, gitLoading: false, refreshing: true }))

    void (async () => {
      let mountInfo: { mounts: string[]; primary: string }
      try {
        mountInfo = await resolveWorkspaceMounts(current)
      } catch (e) {
        if (!alive) return
        setData((prev) => ({
          ...prev,
          loading: false,
          gitLoading: false,
          refreshing: false,
          error: errorText(e),
          mounts: isNewWorker ? [] : prev.mounts,
          primary: isNewWorker ? '' : prev.primary,
          repos: isNewWorker ? [] : prev.repos,
        }))
        return
      }
      if (!alive) return
      // Directories are ready now: publish them and leave the full-screen
      // loading state before waiting on git, so the list appears immediately.
      setData((prev) => ({
        ...prev,
        mounts: mountInfo.mounts,
        primary: mountInfo.primary,
        loading: false,
        loadedAt: Date.now(),
      }))
      if (mountInfo.mounts.length === 0) {
        setData((prev) => ({
          ...prev, repos: [], gitLoading: false, refreshing: false,
        }))
        return
      }
      setData((prev) => ({ ...prev, gitLoading: true, gitError: '' }))
      try {
        const repos = await queryWorkspaceGit(current.id, mountInfo.mounts)
        if (!alive) return
        setData((prev) => ({
          ...prev,
          repos,
          gitError: '',
          gitLoading: false,
          refreshing: false,
          loadedAt: Date.now(),
        }))
      } catch (e) {
        if (!alive) return
        setData((prev) => ({
          ...prev,
          repos: [],
          gitError: errorText(e),
          gitLoading: false,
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

  return { ...data, refresh, addMount, removeMount }
}
