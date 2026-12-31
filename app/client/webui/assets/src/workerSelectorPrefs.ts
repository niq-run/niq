import { currentProjectScope, getProjectStorage, projectStorageKey, setProjectStorage } from './services/projectStorage'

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
/** What a row's auxiliary info shows: nothing, the worker id, or the
 *  last-active time rendered as a relative age. */
export type WorkerRowAux = 'none' | 'id' | 'active'
/** Sidebar worker row layout: one compact line, or two lines with the
 *  configured auxiliary info on the second line (left and right). */
export type WorkerRowLayout = 'single' | 'double'
/** How the two second-line auxiliary items are aligned: split to the two ends
 *  of the row, or both packed left in order. */
export type WorkerRowAuxAlign = 'ends' | 'left'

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
  /** Show the workspace worker's current git branch in its group header
   *  (default true). A display option, so it stays out of workerFilterActive. */
  showWorkspaceBranch?: boolean
  /** Trailing auxiliary info beside the worker name in single-line layout
   *  (default none): nothing, id, or relative last-active time. A display
   *  option, so it stays out of workerFilterActive. `showId` is the legacy
   *  boolean this replaced. */
  rowAux?: WorkerRowAux
  /** Row layout (default double): two lines puts the auxiliary info under
   *  the name instead of beside it. A display option. */
  rowLayout?: WorkerRowLayout
  /** Auxiliary info on the left / right of the second line in double layout. */
  rowAuxLeft?: WorkerRowAux
  rowAuxRight?: WorkerRowAux
  /** Second-line auxiliary alignment (default ends): split between the two
   *  ends, or both left-aligned in order. */
  rowAuxAlign?: WorkerRowAuxAlign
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
  showWorkspaceBranch: true,
  rowAux: 'none',
  rowLayout: 'double',
  rowAuxLeft: 'id',
  rowAuxRight: 'active',
  rowAuxAlign: 'ends',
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

function isRowAux(v: unknown): v is WorkerRowAux {
  return v === 'none' || v === 'id' || v === 'active'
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
    showWorkspaceBranch: typeof parsed.showWorkspaceBranch === 'boolean' ? parsed.showWorkspaceBranch : true,
    rowAux: parsed.rowAux === 'id' || parsed.rowAux === 'active'
      ? parsed.rowAux
      : parsed.showId === true ? 'id' : 'none',
    rowLayout: parsed.rowLayout === 'single' ? 'single' : 'double',
    rowAuxLeft: isRowAux(parsed.rowAuxLeft) ? parsed.rowAuxLeft : 'id',
    rowAuxRight: isRowAux(parsed.rowAuxRight) ? parsed.rowAuxRight : 'active',
    rowAuxAlign: parsed.rowAuxAlign === 'left' ? 'left' : 'ends',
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
    x.showWorkspaceBranch === y.showWorkspaceBranch &&
    x.rowAux === y.rowAux &&
    x.rowLayout === y.rowLayout &&
    x.rowAuxLeft === y.rowAuxLeft &&
    x.rowAuxRight === y.rowAuxRight &&
    x.rowAuxAlign === y.rowAuxAlign &&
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
export function workerFilterStorageKey(project?: string): string {
  return projectStorageKey(FILTER_KEY, project)
}

export function loadWorkerFilter(project?: string): WorkerFilter {
  try {
    const raw = getProjectStorage(FILTER_KEY, project)
    if (!raw) return emptyFilter()
    return normalizeWorkerFilter(JSON.parse(raw) as Partial<WorkerFilter>)
  } catch {
    return emptyFilter()
  }
}

export function saveWorkerFilter(filter: WorkerFilter, project?: string): void {
  setProjectStorage(FILTER_KEY, JSON.stringify(filter), project)
}

/** A named snapshot of the sidebar selector's whole view configuration. */
export interface SavedWorkerView {
  id: string
  name: string
  description: string
  filter: WorkerFilter
  mode: WorkerSelectMode
}

/** IDs of the two views every project starts with. They are ordinary saved
 *  views once seeded: the user can adjust or delete them like any other. */
export const BUILTIN_WORKSPACE_VIEW_ID = 'builtin-workspace'
export const BUILTIN_RESIDENT_VIEW_ID = 'builtin-resident'

export interface DefaultWorkerViews {
  workspaceName: string
  workspaceDescription: string
  residentName: string
  residentDescription: string
}

/** Build the pre-created task / resident views in the caller's language. */
export function defaultSavedWorkerViews(text: DefaultWorkerViews): SavedWorkerView[] {
  return [
    {
      id: BUILTIN_WORKSPACE_VIEW_ID,
      name: text.workspaceName,
      description: text.workspaceDescription,
      filter: { ...normalizeWorkerFilter(DEFAULT_WORKER_FILTER), groupBy: 'workspace' },
      mode: 'single',
    },
    {
      id: BUILTIN_RESIDENT_VIEW_ID,
      name: text.residentName,
      description: text.residentDescription,
      filter: { ...normalizeWorkerFilter(DEFAULT_WORKER_FILTER), groupBy: 'none' },
      mode: 'single',
    },
  ]
}

// Saved views live in the gateway's common WebUI storage, so the path carries
// the project id too: filters and tag names are project-specific.
export function workerViewsStoragePath(project?: string): string {
  const scope = project !== undefined ? project : currentProjectScope()
  return scope ? `views/${scope}/worker-selector.json` : 'views/worker-selector.json'
}

// Version 2 stores the two pre-created views as part of the saved list. Older
// files were a bare array without them, so loading prepends any missing
// default. Once versioned, an empty list stays empty: deleting every view is a
// user choice and must not resurrect the defaults.
const SAVED_VIEWS_VERSION = 2

function parseWorkerViewArray(parsed: unknown[]): SavedWorkerView[] {
  const out: SavedWorkerView[] = []
  const seen = new Set<string>()
  for (const item of parsed) {
    if (!item || typeof item !== 'object') continue
    const raw = item as Record<string, unknown>
    const name = typeof raw.name === 'string' ? raw.name.trim() : ''
    if (!name) continue
    let id = typeof raw.id === 'string' && raw.id ? raw.id : ''
    if (!id || seen.has(id)) id = 'view-' + Date.now().toString(36) + '-' + out.length
    seen.add(id)
    out.push({
      id,
      name,
      description: typeof raw.description === 'string' ? raw.description.trim() : '',
      filter: normalizeWorkerFilter(raw.filter as Partial<WorkerFilter> | null | undefined),
      mode: raw.mode === 'single' ? 'single' : 'multi',
    })
  }
  return out
}

interface ParsedSavedWorkerViews {
  views: SavedWorkerView[]
  legacy: boolean
}

function parseSavedWorkerViewsState(raw: string | null | undefined): ParsedSavedWorkerViews | null {
  if (!raw) return null
  try {
    const parsed = JSON.parse(raw)
    if (Array.isArray(parsed)) return { views: parseWorkerViewArray(parsed), legacy: true }
    if (parsed && typeof parsed === 'object' && Array.isArray((parsed as { views?: unknown }).views)) {
      return { views: parseWorkerViewArray((parsed as { views: unknown[] }).views), legacy: false }
    }
    return null
  } catch {
    return null
  }
}

export function parseSavedWorkerViews(raw: string | null | undefined): SavedWorkerView[] {
  return parseSavedWorkerViewsState(raw)?.views ?? []
}

/** Resolve a stored payload into the list to render, seeding the pre-created
 *  views only when the payload is absent or predates the versioned format. */
export function resolveSavedWorkerViews(
  raw: string | null | undefined,
  defaults: SavedWorkerView[] = [],
): SavedWorkerView[] {
  const state = parseSavedWorkerViewsState(raw)
  const copies = (views: SavedWorkerView[]) =>
    views.map((v) => ({ ...v, filter: cloneWorkerFilter(v.filter) }))
  if (!state) return copies(defaults)
  if (!state.legacy) return state.views
  const present = new Set(state.views.map((v) => v.id))
  return [...copies(defaults.filter((v) => !present.has(v.id))), ...state.views]
}

export function encodeSavedWorkerViews(views: SavedWorkerView[]): string {
  return JSON.stringify({ version: SAVED_VIEWS_VERSION, views })
}

export function loadSavedWorkerViews(project?: string, defaults?: SavedWorkerView[]): SavedWorkerView[] {
  return resolveSavedWorkerViews(getProjectStorage(SAVED_VIEWS_KEY, project), defaults)
}

export function saveSavedWorkerViews(views: SavedWorkerView[], project?: string): void {
  setProjectStorage(SAVED_VIEWS_KEY, encodeSavedWorkerViews(views), project)
}

/** Whether any rule differs from the default (online-only, no query/tags). */
export function workerFilterActive(filter: WorkerFilter): boolean {
  return (
    filter.query.trim() !== '' ||
    filter.tags.length > 0 ||
    filter.online !== DEFAULT_WORKER_FILTER.online
  )
}

export function loadWorkerSelectMode(project?: string): WorkerSelectMode {
  return getProjectStorage(MODE_KEY, project) === 'multi' ? 'multi' : 'single'
}

export function saveWorkerSelectMode(mode: WorkerSelectMode, project?: string): void {
  setProjectStorage(MODE_KEY, mode, project)
}

/** The folded groups in the selector's grouped view (workspace id, `tag:<name>`
 *  or the untagged/unbound sentinel). A display preference like the section
 *  folds, so it survives a reload. */
export function loadCollapsedWorkspaceGroups(project?: string): Set<string> {
  try {
    const raw = getProjectStorage(COLLAPSED_WS_KEY, project)
    if (!raw) return new Set()
    const parsed = JSON.parse(raw)
    return new Set(Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : [])
  } catch {
    return new Set()
  }
}

export function saveCollapsedWorkspaceGroups(ids: Set<string>, project?: string): void {
  setProjectStorage(COLLAPSED_WS_KEY, JSON.stringify([...ids]), project)
}

/** The user's drag order for the selector's groups. Same ids as the fold set:
 *  workspace id, `tag:<name>`, or a sentinel for the trailing catch-all group. */
export function loadGroupOrder(project?: string): string[] {
  try {
    const raw = getProjectStorage(GROUP_ORDER_KEY, project)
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
export function saveGroupOrder(order: string[], project?: string): void {
  setProjectStorage(GROUP_ORDER_KEY, JSON.stringify(order), project)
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
