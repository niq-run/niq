// Persisted preferences for the sidebar's worker selector.
//
// The filter rules are shared by the inline list and the expanded picker: the
// picker is the rule configurator, the sidebar renders the same rules. Both
// write localStorage because they are UI preferences, not project data.

export type WorkerOnlineFilter = '' | 'online' | 'offline'
export type WorkerSelectMode = 'single' | 'multi'

export interface WorkerFilter {
  /** Free-text filter over id / label / type / description / tags. */
  query: string
  /** Tag filter (OR: a worker matches when it carries any selected tag). */
  tags: string[]
  /** Bus connection filter; '' means all. */
  online: WorkerOnlineFilter
  /** Group the picker rows by tag (default on). A display option, not a filter:
   *  it never hides a worker, so it is excluded from workerFilterActive. */
  groupByTag?: boolean
}

export const DEFAULT_WORKER_FILTER: WorkerFilter = {
  query: '',
  tags: [],
  online: 'online',
  groupByTag: true,
}

const FILTER_KEY = 'niq-sidebar-worker-filter'
const MODE_KEY = 'niq-sidebar-worker-select-mode'

function isOnlineFilter(v: unknown): v is WorkerOnlineFilter {
  return v === '' || v === 'online' || v === 'offline'
}

function emptyFilter(): WorkerFilter {
  return { ...DEFAULT_WORKER_FILTER, tags: [] }
}

export function loadWorkerFilter(): WorkerFilter {
  try {
    const raw = globalThis.localStorage?.getItem(FILTER_KEY)
    if (!raw) return emptyFilter()
    const parsed = JSON.parse(raw) as Partial<WorkerFilter>
    return {
      query: typeof parsed.query === 'string' ? parsed.query : '',
      tags: Array.isArray(parsed.tags)
        ? parsed.tags.filter((tag): tag is string => typeof tag === 'string')
        : [],
      online: isOnlineFilter(parsed.online) ? parsed.online : DEFAULT_WORKER_FILTER.online,
      groupByTag: typeof parsed.groupByTag === 'boolean' ? parsed.groupByTag : true,
    }
  } catch {
    return emptyFilter()
  }
}

export function saveWorkerFilter(filter: WorkerFilter): void {
  try {
    globalThis.localStorage?.setItem(FILTER_KEY, JSON.stringify(filter))
  } catch {
    // Storage can be unavailable (private mode); the in-memory state still works.
  }
}

/** Whether any rule differs from the default (online-only, no query/tags). */
export function workerFilterActive(filter: WorkerFilter): boolean {
  return (
    filter.query.trim() !== '' ||
    filter.tags.length > 0 ||
    filter.online !== DEFAULT_WORKER_FILTER.online
  )
}

export function loadWorkerSelectMode(): WorkerSelectMode {
  try {
    return globalThis.localStorage?.getItem(MODE_KEY) === 'single' ? 'single' : 'multi'
  } catch {
    return 'multi'
  }
}

export function saveWorkerSelectMode(mode: WorkerSelectMode): void {
  try {
    globalThis.localStorage?.setItem(MODE_KEY, mode)
  } catch {
    // See saveWorkerFilter.
  }
}
