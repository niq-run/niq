// Persisted preferences for the sidebar's worker selector.
//
// The filter rules are shared by the inline list and the expanded picker: the
// picker is the rule configurator, the sidebar renders the same rules. Both
// write localStorage because they are UI preferences, not project data.

export type WorkerOnlineFilter = '' | 'online' | 'offline'
export type WorkerSelectMode = 'single' | 'multi'
/** How the sidebar rows are grouped: nothing, one group per linked workspace,
 *  or one group per (top-level) tag. */
export type WorkerGrouping = 'none' | 'workspace' | 'tag'
/** How the sidebar orders its worker rows: the user's drag order, or the
 *  server's last_active_at stamp (most recently active first). */
export type WorkerSortMode = 'manual' | 'active'
/** What the row's trailing auxiliary slot shows: nothing, the worker id, or
 *  the last-active time rendered as a relative age. */
export type WorkerRowAux = 'none' | 'id' | 'active'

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
  /** The sidebar's grouping (default none). A display option, so it stays out
   *  of workerFilterActive. */
  groupBy?: WorkerGrouping
  /** Trailing auxiliary info beside the worker name (default none): nothing,
   *  id, or relative last-active time. A display option, so it stays out of
   *  workerFilterActive. `showId` is the legacy boolean this replaced. */
  rowAux?: WorkerRowAux
  /** @deprecated use rowAux; kept only to migrate old saved filters. */
  showId?: boolean
  /** Row ordering (default manual): the persisted drag order, or last_active_at
   *  descending. A display option, so it stays out of workerFilterActive. */
  sortBy?: WorkerSortMode
}

export const DEFAULT_WORKER_FILTER: WorkerFilter = {
  query: '',
  tags: [],
  online: 'online',
  groupByTag: true,
  groupBy: 'none',
  rowAux: 'none',
  sortBy: 'manual',
}

const FILTER_KEY = 'niq-sidebar-worker-filter'
const MODE_KEY = 'niq-sidebar-worker-select-mode'
const SAVED_VIEWS_KEY = 'niq-sidebar-saved-views'
const COLLAPSED_WS_KEY = 'niq-sidebar-collapsed-workspaces'
const GROUP_ORDER_KEY = 'niq-sidebar-group-order'

function isOnlineFilter(v: unknown): v is WorkerOnlineFilter {
  return v === '' || v === 'online' || v === 'offline'
}

function emptyFilter(): WorkerFilter {
  return { ...DEFAULT_WORKER_FILTER, tags: [] }
}

/** Normalize any parsed/persisted filter object into a complete WorkerFilter. */
export function normalizeWorkerFilter(parsed: Partial<WorkerFilter> | null | undefined): WorkerFilter {
  if (!parsed || typeof parsed !== 'object') return emptyFilter()
  return {
    query: typeof parsed.query === 'string' ? parsed.query : '',
    tags: Array.isArray(parsed.tags)
      ? parsed.tags.filter((tag): tag is string => typeof tag === 'string')
      : [],
    online: isOnlineFilter(parsed.online) ? parsed.online : DEFAULT_WORKER_FILTER.online,
    groupByTag: typeof parsed.groupByTag === 'boolean' ? parsed.groupByTag : true,
    // `groupBy` replaced the old boolean flag; a saved boolean still migrates.
    groupBy: parsed.groupBy === 'workspace' || parsed.groupBy === 'tag' || parsed.groupBy === 'none'
      ? parsed.groupBy
      : (parsed as { groupByWorkspace?: unknown }).groupByWorkspace === true ? 'workspace' : 'none',
    rowAux: parsed.rowAux === 'id' || parsed.rowAux === 'active'
      ? parsed.rowAux
      : parsed.showId === true ? 'id' : 'none',
    sortBy: parsed.sortBy === 'active' ? 'active' : 'manual',
  }
}

export function cloneWorkerFilter(filter: WorkerFilter): WorkerFilter {
  return normalizeWorkerFilter(filter)
}

export function workerFiltersEqual(a: WorkerFilter, b: WorkerFilter): boolean {
  const x = normalizeWorkerFilter(a)
  const y = normalizeWorkerFilter(b)
  const ax = [...x.tags].sort()
  const ay = [...y.tags].sort()
  return (
    x.query === y.query &&
    x.online === y.online &&
    x.groupByTag === y.groupByTag &&
    x.groupBy === y.groupBy &&
    x.rowAux === y.rowAux &&
    x.sortBy === y.sortBy &&
    ax.length === ay.length &&
    ax.every((tag, i) => tag === ay[i])
  )
}

// The live filter is scoped to one project: tags are project-local, so a tag
// filter that matched workers in one project would hide everything after a
// switch to another (localStorage is shared by every /p/<id>/ page). The
// unkeyed legacy key is deliberately left behind rather than migrated, since it
// carries no project identity.
function filterStorageKey(project?: string): string {
  return project ? `${FILTER_KEY}:${project}` : FILTER_KEY
}

export function loadWorkerFilter(project?: string): WorkerFilter {
  try {
    const raw = globalThis.localStorage?.getItem(filterStorageKey(project))
    if (!raw) return emptyFilter()
    return normalizeWorkerFilter(JSON.parse(raw) as Partial<WorkerFilter>)
  } catch {
    return emptyFilter()
  }
}

export function saveWorkerFilter(filter: WorkerFilter, project?: string): void {
  try {
    globalThis.localStorage?.setItem(filterStorageKey(project), JSON.stringify(filter))
  } catch {
    // Storage can be unavailable (private mode); the in-memory state still works.
  }
}

/** A named snapshot of the sidebar selector's whole view configuration. */
export interface SavedWorkerView {
  id: string
  name: string
  filter: WorkerFilter
  mode: WorkerSelectMode
}

export const WORKER_VIEWS_STORAGE_PATH = 'views/worker-selector.json'

export function parseSavedWorkerViews(raw: string | null | undefined): SavedWorkerView[] {
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    const out: SavedWorkerView[] = []
    const seen = new Set<string>()
    for (const item of parsed) {
      if (!item || typeof item !== 'object') continue
      const name = typeof item.name === 'string' ? item.name.trim() : ''
      if (!name) continue
      let id = typeof item.id === 'string' && item.id ? item.id : ''
      if (!id || seen.has(id)) id = 'view-' + Date.now().toString(36) + '-' + out.length
      seen.add(id)
      out.push({
        id,
        name,
        filter: normalizeWorkerFilter(item.filter),
        mode: item.mode === 'single' ? 'single' : 'multi',
      })
    }
    return out
  } catch {
    return []
  }
}

export function loadSavedWorkerViews(): SavedWorkerView[] {
  try {
    return parseSavedWorkerViews(globalThis.localStorage?.getItem(SAVED_VIEWS_KEY))
  } catch {
    return []
  }
}

export function saveSavedWorkerViews(views: SavedWorkerView[]): void {
  try {
    globalThis.localStorage?.setItem(SAVED_VIEWS_KEY, JSON.stringify(views))
  } catch {
    // See saveWorkerFilter.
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

/** The folded groups in the selector's grouped view (workspace id, `tag:<name>`
 *  or the untagged/unbound sentinel). A display preference like the section
 *  folds, so it survives a reload. */
export function loadCollapsedWorkspaceGroups(): Set<string> {
  try {
    const raw = globalThis.localStorage?.getItem(COLLAPSED_WS_KEY)
    if (!raw) return new Set()
    const parsed = JSON.parse(raw)
    return new Set(Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : [])
  } catch {
    return new Set()
  }
}

export function saveCollapsedWorkspaceGroups(ids: Set<string>): void {
  try {
    globalThis.localStorage?.setItem(COLLAPSED_WS_KEY, JSON.stringify([...ids]))
  } catch {
    // See saveWorkerFilter.
  }
}

/** The user's drag order for the selector's groups. Same ids as the fold set:
 *  workspace id, `tag:<name>`, or a sentinel for the trailing catch-all group. */
export function loadGroupOrder(): string[] {
  try {
    const raw = globalThis.localStorage?.getItem(GROUP_ORDER_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}

/** Record that `dragId` now sits immediately before (or after) `targetId` and
 *  persist the result. `visible` is the on-screen group order: it seeds the
 *  stored list so the first drag cannot shuffle groups the user never touched. */
export function saveGroupOrder(order: string[]): void {
  try {
    globalThis.localStorage?.setItem(GROUP_ORDER_KEY, JSON.stringify(order))
  } catch {
    // See saveWorkerFilter.
  }
}

export function moveGroupOrder(
  dragId: string,
  targetId: string,
  before: boolean,
  visible: string[] = [],
): string[] {
  const saved = loadGroupOrder()
  if (dragId === targetId) return saved
  const base: string[] = []
  const seen = new Set<string>()
  for (const id of [...visible, ...saved]) {
    if (seen.has(id)) continue
    seen.add(id)
    base.push(id)
  }
  const next = base.filter((id) => id !== dragId)
  const targetIdx = next.indexOf(targetId)
  if (targetIdx < 0) next.push(dragId)
  else next.splice(before ? targetIdx : targetIdx + 1, 0, dragId)
  saveGroupOrder(next)
  return next
}

// Tags under this prefix are WebUI bookkeeping (currently the resident /
// temporary filing), not the worker's own taxonomy: tag views skip them.
// Workspace associations a worker carries in its declaration params. A
// workspace worker is its own workspace; any other worker names its workspaces
// in the ordered `params.workspaces` list. The sidebar's workspace grouping
// lists the worker under every one it is bound to.
export function workspaceIdsFromParams(params?: Record<string, unknown>): string[] {
  const raw = params?.workspaces
  if (raw === undefined) return []
  const out: string[] = []
  const add = (v: unknown) => {
    if (typeof v === 'string') {
      const id = v.trim()
      if (id) out.push(id)
    } else if (Array.isArray(v)) {
      for (const item of v) add(item)
    }
  }
  add(raw)
  return [...new Set(out)]
}

export function workerWorkspaceIds(w: {
  id: string
  type?: string
  params?: Record<string, unknown>
}): string[] {
  if (w.type === 'workspace') return [w.id]
  return workspaceIdsFromParams(w.params)
}

export const WEBUI_TAG_PREFIX = 'webui/'

export function groupingTags(w: { tags?: string[] }): string[] {
  return (w.tags ?? []).filter((tag) => !tag.startsWith(WEBUI_TAG_PREFIX))
}
