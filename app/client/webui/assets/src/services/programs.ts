// Project-program cache + prefetch.
//
// The composer lists the project's programs as slash-command references. The
// list comes from the program worker over the bus and is too slow to read on
// every menu open, so the composer prefetches it and this module keeps the
// snapshot across composer remounts, dedupes in-flight requests, and refreshes
// stale data in the background. Components subscribe through
// useProgramsVersion() and read programEntry().
import { useSyncExternalStore } from 'react'
import { fetchPrograms, getApiBase } from './api'
import type { ProgramInfo } from '../types'

export interface ProgramEntry {
  status: 'idle' | 'loading' | 'ready' | 'error'
  programs: ProgramInfo[]
  error?: string
  // Timestamp of the last successful load. 0 marks a stale keep-good copy.
  fetchedAt?: number
}

const STALE_MS = 30_000

let base = ''
let entry: ProgramEntry = { status: 'idle', programs: [] }
let inflight: Promise<void> | null = null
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

// syncBase drops the cached list when the SPA moves to another project: the
// same program names there may describe different programs.
function syncBase() {
  const next = getApiBase()
  if (next === base) return
  base = next
  entry = { status: 'idle', programs: [] }
  inflight = null
}

export function programEntry(): ProgramEntry {
  syncBase()
  return entry
}

// prefetchPrograms loads the project's programs. A ready snapshot younger than
// STALE_MS is reused unless force is set; concurrent callers share the same
// request. A failed refresh keeps the last good list on screen.
export function prefetchPrograms(opts: { force?: boolean } = {}): Promise<void> {
  syncBase()
  const fresh = entry.status === 'ready' && Date.now() - (entry.fetchedAt ?? 0) < STALE_MS
  if (!opts.force && fresh) return Promise.resolve()
  if (inflight) return inflight

  if (entry.status !== 'ready') {
    entry = { status: 'loading', programs: entry.programs }
    emit()
  }
  inflight = fetchPrograms()
    .then((list) => {
      entry = { status: 'ready', programs: Array.isArray(list) ? list : [], fetchedAt: Date.now() }
    })
    .catch((e) => {
      if (entry.status === 'ready' && entry.programs.length > 0) {
        entry = { ...entry, fetchedAt: 0 }
      } else {
        entry = { status: 'error', programs: [], error: String((e as Error)?.message || e) }
      }
    })
    .finally(() => {
      inflight = null
      emit()
    })
  return inflight
}

export function useProgramsVersion(): number {
  return useSyncExternalStore(subscribe, () => version, () => version)
}
