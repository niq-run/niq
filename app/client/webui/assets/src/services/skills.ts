// Worker-skill cache + prefetch.
//
// Listing a workspace worker's skills walks its mounts and asks the worker over
// the bus, so it is too slow to do when the user first opens the skill menu.
// The composer prefetches the visible workspace workers once and this module
// keeps the results across mounts (switching conversations remounts the
// composer), dedupes in-flight requests, and lets the list be refreshed when it
// has gone stale. Components subscribe through useSkillsVersion() and read the
// snapshot with skillEntry(id).
import { useSyncExternalStore } from 'react'
import { fetchWorkerSkills } from './api'
import type { WorkerSkill } from '../types'

export interface SkillEntry {
  status: 'idle' | 'loading' | 'ready' | 'error'
  skills: WorkerSkill[]
  error?: string
  // Timestamp of the last successful load. 0 marks a stale keep-good copy.
  fetchedAt?: number
}

// A ready list stays fresh long enough that reopening the menu does not rescan
// the mounts, while files added during a session still show up soon after.
const STALE_MS = 30_000

const cache = new Map<string, SkillEntry>()
const inflight = new Map<string, Promise<void>>()
const listeners = new Set<() => void>()
let version = 0

function emit() {
  version++
  listeners.forEach((l) => l())
}

function subscribe(cb: () => void) {
  listeners.add(cb)
  return () => { listeners.delete(cb) }
}

// skillEntry returns the current snapshot for one worker. An unknown worker is
// idle (not yet fetched).
export function skillEntry(workerId: string): SkillEntry {
  return cache.get(workerId) ?? { status: 'idle', skills: [] }
}

// prefetchWorkerSkills loads one workspace worker's skills. A ready snapshot
// younger than STALE_MS is reused unless force is set; concurrent callers share
// the same request. A failed refresh keeps the last good list on screen
// (marked stale so the next open retries) rather than blanking the menu.
export function prefetchWorkerSkills(workerId: string, opts: { force?: boolean } = {}): Promise<void> {
  const cur = cache.get(workerId)
  const fresh = cur?.status === 'ready' && Date.now() - (cur.fetchedAt ?? 0) < STALE_MS
  if (!opts.force && fresh) return Promise.resolve()
  const running = inflight.get(workerId)
  if (running) return running

  if (cur?.status !== 'ready') {
    cache.set(workerId, { status: 'loading', skills: cur?.skills ?? [] })
    emit()
  }
  const req = fetchWorkerSkills(workerId)
    .then((res) => {
      cache.set(workerId, { status: 'ready', skills: res.skills ?? [], fetchedAt: Date.now() })
    })
    .catch((e) => {
      const prev = cache.get(workerId)
      if (prev?.status === 'ready' && prev.skills.length > 0) {
        cache.set(workerId, { ...prev, fetchedAt: 0 })
      } else {
        cache.set(workerId, { status: 'error', skills: [], error: String((e as Error)?.message || e) })
      }
    })
    .finally(() => {
      inflight.delete(workerId)
      emit()
    })
  inflight.set(workerId, req)
  return req
}

// useSkillsVersion re-renders the caller whenever the skill cache changes.
export function useSkillsVersion(): number {
  return useSyncExternalStore(subscribe, () => version, () => version)
}
