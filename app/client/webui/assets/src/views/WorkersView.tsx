import { useEffect, useMemo, useState } from 'react'
import { useTheme, fontSizes, type Palette } from '../theme'
import { useI18n } from '../i18n'
import { isReasonFamilyType, type WorkerInfo } from '../types'
import { getWorkerTypeColor } from '../components/talk/talk-utils'
import SelectDropdown from '../components/ui/SelectDropdown'
import SegmentedControl from '../components/ui/SegmentedControl'
import Dropdown from '../components/ui/Dropdown'
import { searchFieldStyle } from '../components/ui/MenuSearchInput'
import { groupingTags } from '../workerSelectorPrefs'
import CreateWorkerDialog from './CreateWorkerDialog'
import WorkerJsonImportDialog from '../components/worker/WorkerJsonImportDialog'
import PopupMenu from '../components/ui/PopupMenu'
import ViewHeader from '../components/shell/ViewHeader'
import { getProjectStorage, setProjectStorage, useProjectScope } from '../services/projectStorage'
import WorkerGraphView from './WorkerGraphView'
import { buildWorkerGraph } from './workerGraph'

// Type-filter values beyond a concrete worker type. NUL-prefixed so they can
// never collide with a real type name.
const TYPE_FAMILY_REASON = '\u0000family:reason'
const TYPE_FAMILY_OTHER = '\u0000family:other'
const TYPE_NONE = '\u0000none'

type GroupBy = 'none' | 'type' | 'tag' | 'status' | 'lifecycle' | 'hosting'
const GROUP_BY_KEY = 'niq.workers.group-by'

type WorkersViewMode = 'cards' | 'graph'
const VIEW_MODE_KEY = 'niq.workers.view-mode'

function readViewMode(project?: string): WorkersViewMode {
  return getProjectStorage(VIEW_MODE_KEY, project) === 'graph' ? 'graph' : 'cards'
}

function readGroupBy(project?: string): GroupBy {
  const saved = getProjectStorage(GROUP_BY_KEY, project)
  if (saved === 'type' || saved === 'tag' || saved === 'status' || saved === 'lifecycle' || saved === 'hosting' || saved === 'none') return saved
  return 'none'
}

interface WorkerGroup {
  key: string
  label: string
  workers: WorkerInfo[]
}

interface WorkersViewProps {
  workers: WorkerInfo[]
  selectedId: string | null
  onSelect: (id: string) => void
  archived: Set<string>
  isMobile: boolean
  onRefresh?: () => void
  busPort?: number
  // A JSON config detected from the clipboard (or another view) asking this
  // page to open the prefilled create dialog once.
  pendingCreateJson?: { raw: Record<string, unknown>; seq: number } | null
  onPendingCreateConsumed?: () => void
}

// Canonical placement of a worker; the legacy managed/unmanaged/remote booleans
// are kept as a fallback for older payloads.
function placementOf(w: WorkerInfo): 'in-process' | 'managed-process' | 'unmanaged-process' {
  if (w.placement === 'in-process' || w.placement === 'managed-process' || w.placement === 'unmanaged-process') return w.placement
  if (w.managed) return 'in-process'
  if (w.unmanaged && !w.remote) return 'managed-process'
  return 'unmanaged-process'
}

// One worker as a compact panel card. The card carries the same identity,
// connection, lifecycle, hosting and tag facts the old table columns did,
// arranged so several cards can sit in a responsive grid.
function WorkerCard({ w, colors, selected, isArchived, onSelect }: {
  w: WorkerInfo
  colors: Palette
  selected: boolean
  isArchived: boolean
  onSelect: (id: string) => void
}) {
  const { t } = useI18n()
  const [hover, setHover] = useState(false)
  const suspended = w.managed && w.state === 'suspended'
  const isOffline = w.online === false
  const connection = isOffline ? t('worker.offline') : t('worker.online')
  const connectionColor = isOffline ? colors.textDimmed : colors.toolCompleted
  const typeColor = w.type ? getWorkerTypeColor(w.type, colors) : colors.textDimmed
  const lifecycle = w.managed && isArchived
    ? { key: 'archived', text: t('worker.archived'), color: colors.textDimmed }
    : w.managed && w.state === 'stopped'
      ? { key: 'stopped', text: t('worker.stopped'), color: colors.textDimmed }
      : w.managed
        ? { key: suspended ? 'suspended' : 'running', text: suspended ? t('worker.suspended') : t('worker.running'), color: suspended ? colors.textDimmed : colors.toolCompleted }
        : null

  const placement = placementOf(w)
  const hosting = placement === 'managed-process'
    ? { text: t('worker.placement.managedProcess'), title: t('worker.placement.managedProcess.tooltip') }
    : placement === 'unmanaged-process'
      ? { text: t('worker.placement.unmanagedProcess'), title: t('worker.placement.unmanagedProcess.tooltip') }
      : { text: t('worker.placement.inProcess'), title: t('worker.placement.inProcess.tooltip') }

  return (
    <div
      data-worker-card={w.id}
      role="button"
      tabIndex={0}
      onClick={() => onSelect(w.id)}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onSelect(w.id) }
      }}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      title={w.label || w.id}
      style={{
        minWidth: 0,
        height: 106,
        display: 'flex',
        flexDirection: 'column',
        gap: 5,
        boxSizing: 'border-box',
        padding: '9px 11px',
        background: colors.panelBg,
        border: '1px solid ' + (selected ? colors.accent : hover ? colors.accentBorder : colors.border),
        borderRadius: 4,
        cursor: 'pointer',
        userSelect: 'none',
        opacity: isArchived ? 0.55 : 1,
        transition: 'border-color 0.12s, box-shadow 0.12s',
        boxShadow: selected ? '0 0 0 1px ' + colors.accentBorder : undefined,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: 8, minWidth: 0 }}>
        <div style={{ flex: '1 1 auto', minWidth: 0 }}>
          <div
            style={{
              color: colors.text, fontSize: fontSizes.lg, fontWeight: 600, lineHeight: 1.25,
              overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
            }}
          >
            {w.label || w.id}
          </div>
          <div
            title={w.label ? w.id : undefined}
            style={{
              color: colors.textDimmed, fontSize: fontSizes.sm, marginTop: 1,
              height: 16, lineHeight: '16px',
              overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
            }}
          >
            {w.label ? w.id : '\u00a0'}
          </div>
        </div>
        {w.type && (
          <span
            title={w.type}
            style={{
              flexShrink: 0, maxWidth: 110,
              display: 'inline-block', padding: '0 6px', borderRadius: 4,
              fontSize: fontSizes.sm, lineHeight: '20px',
              color: typeColor, background: typeColor + '1f', border: '1px solid ' + typeColor + '55',
              overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
            }}
          >
            {w.type}
          </span>
        )}
      </div>

      <div
        title={w.description || undefined}
        style={{
          color: colors.textDim, fontSize: fontSizes.base, lineHeight: '19px', height: 19,
          display: '-webkit-box', WebkitLineClamp: 1, WebkitBoxOrient: 'vertical',
          overflow: 'hidden',
        }}
      >
        {w.description || '\u00a0'}
      </div>

      <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'nowrap', gap: 7, height: 20 }}>
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5, fontSize: fontSizes.sm, color: connectionColor, whiteSpace: 'nowrap' }}>
          <span style={{ width: 6, height: 6, borderRadius: '50%', background: 'currentColor', flexShrink: 0 }} />
          {connection}
        </span>
        {lifecycle && (
          <span style={{ fontSize: fontSizes.sm, color: lifecycle.color, whiteSpace: 'nowrap' }}>
            {lifecycle.text}
          </span>
        )}
        <span
          title={hosting.title}
          style={{
            display: 'inline-block', padding: '0 6px', borderRadius: 4,
            fontSize: fontSizes.sm, lineHeight: '20px',
            color: colors.textDim, background: colors.bgLight,
            border: '1px solid ' + colors.detailBorder, whiteSpace: 'nowrap',
          }}
        >
          {hosting.text}
        </span>
      </div>
    </div>
  )
}

export default function WorkersView({ workers, selectedId, onSelect, archived, isMobile, onRefresh, busPort, pendingCreateJson, onPendingCreateConsumed }: WorkersViewProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [showCreate, setShowCreate] = useState(false)
  const [createPrefill, setCreatePrefill] = useState<Record<string, unknown> | null>(null)
  const [createKey, setCreateKey] = useState(0)
  const [jsonImportOpen, setJsonImportOpen] = useState(false)
  const [createMenu, setCreateMenu] = useState<{ x: number; y: number } | null>(null)
  const openCreate = (prefill?: Record<string, unknown> | null) => {
    setCreatePrefill(prefill ?? null)
    setCreateKey((k) => k + 1)
    setShowCreate(true)
    setJsonImportOpen(false)
    setCreateMenu(null)
  }
  useEffect(() => {
    if (!pendingCreateJson) return
    openCreate(pendingCreateJson.raw)
    onPendingCreateConsumed?.()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pendingCreateJson])

  // ── Search + filter (mirrors the sidebar's worker picker): free-text search,
  // a type filter, a tag filter and an online/offline status filter. ──
  const [search, setSearch] = useState('')
  const [typeFilter, setTypeFilter] = useState('')
  const [tagFilter, setTagFilter] = useState('')
  // Default to ONLINE: the worker list is an at-a-glance roster of who is
  // live right now; offline declarations are one dropdown step away.
  const [onlineFilter, setOnlineFilter] = useState<'' | 'online' | 'offline'>('online')
  const projectScope = useProjectScope()
  const [groupBy, setGroupBy] = useState<GroupBy>(() => readGroupBy(projectScope))
  useEffect(() => {
    // This UI preference is per project like every other configuration.
    setGroupBy(readGroupBy(projectScope))
  }, [projectScope])
  useEffect(() => {
    setProjectStorage(GROUP_BY_KEY, groupBy, projectScope)
  }, [groupBy])
  const [viewMode, setViewMode] = useState<WorkersViewMode>(() => readViewMode(projectScope))
  useEffect(() => {
    setViewMode(readViewMode(projectScope))
  }, [projectScope])
  useEffect(() => {
    setProjectStorage(VIEW_MODE_KEY, viewMode, projectScope)
  }, [viewMode, projectScope])
  const graphModel = useMemo(() => buildWorkerGraph(workers), [workers])

  const availableTypes = useMemo(() => {
    const set = new Set<string>()
    for (const w of workers) if (w.type) set.add(w.type)
    return [...set].sort()
  }, [workers])

  const availableTags = useMemo(() => {
    const set = new Set<string>()
    for (const w of workers) for (const tag of groupingTags(w)) set.add(tag)
    return [...set].sort()
  }, [workers])

  // Type filter: a concrete type, or one of the two family presets the
  // popover's switch offers.
  const matchesType = (w: WorkerInfo): boolean => {
    const ty = w.type || ''
    switch (typeFilter) {
      case '':
        return true
      case TYPE_FAMILY_REASON:
        return isReasonFamilyType(ty)
      case TYPE_FAMILY_OTHER:
        return !isReasonFamilyType(ty)
      default:
        return ty === typeFilter
    }
  }

  // Type / tag / online-status filters combine with AND; the free-text query
  // matches the id, label, type, description or any tag.
  const query = search.trim().toLowerCase()
  const filtered = workers.filter(w =>
    matchesType(w) &&
    (tagFilter === '' || groupingTags(w).includes(tagFilter)) &&
    (onlineFilter === '' || (onlineFilter === 'online' ? w.online !== false : w.online === false)) &&
    (query === '' || [w.id, w.label, w.type, w.description, ...(w.tags || [])]
      .some(v => (v || '').toLowerCase().includes(query)))
  )
  const sorted = [...filtered].sort((a, b) =>
    (archived.has(a.id) ? 1 : 0) - (archived.has(b.id) ? 1 : 0)
  )

  const lifecycleKey = (w: WorkerInfo): 'running' | 'suspended' | 'stopped' | 'archived' | 'other' => {
    if (w.managed && archived.has(w.id)) return 'archived'
    if (w.managed && w.state === 'stopped') return 'stopped'
    if (w.managed) return w.state === 'suspended' ? 'suspended' : 'running'
    return 'other'
  }
  const lifecycleLabel = (key: string) =>
    key === 'running' ? t('worker.running')
      : key === 'suspended' ? t('worker.suspended')
        : key === 'stopped' ? t('worker.stopped')
          : key === 'archived' ? t('worker.archived')
            : t('workers.group.other')
  const hostingKey = (w: WorkerInfo): 'in-process' | 'managed-process' | 'unmanaged-process' => placementOf(w)
  const hostingLabel = (key: string) =>
    key === 'managed-process' ? t('worker.placement.managedProcess')
      : key === 'unmanaged-process' ? t('worker.placement.unmanagedProcess')
        : t('worker.placement.inProcess')

  const buildGroups = (): WorkerGroup[] => {
    if (groupBy === 'none') return []
    const map = new Map<string, WorkerInfo[]>()
    const push = (key: string, w: WorkerInfo) => {
      const list = map.get(key)
      if (list) list.push(w)
      else map.set(key, [w])
    }
    for (const w of sorted) {
      if (groupBy === 'type') {
        // System-injected workers (host, directory, history, timer, program,
        // user, credential …) are one built-in bucket instead of one group
        // per infrastructure type.
        push(w.builtin ? '__builtin__' : (w.type || '__untyped__'), w)
      } else if (groupBy === 'tag') {
        // Same rule as the sidebar: a worker sits under its first tag's
        // top-level segment, so it appears in exactly one group.
        const tag = groupingTags(w)[0]?.split('/')[0]
        push(tag || '__untagged__', w)
      } else if (groupBy === 'status') push(w.online === false ? 'offline' : 'online', w)
      else if (groupBy === 'lifecycle') push(lifecycleKey(w), w)
      else push(hostingKey(w), w)
    }
    const order = groupBy === 'status' ? ['online', 'offline']
      : groupBy === 'lifecycle' ? ['running', 'suspended', 'stopped', 'archived', 'other']
        : groupBy === 'hosting' ? ['in-process', 'managed-process', 'unmanaged-process']
          : []
    const keys = [...map.keys()]
    if (order.length > 0) {
      keys.sort((a, b) => {
        const ai = order.indexOf(a), bi = order.indexOf(b)
        return (ai < 0 ? 999 : ai) - (bi < 0 ? 999 : bi) || a.localeCompare(b)
      })
    } else {
      const tail = groupBy === 'type' ? '__untyped__' : '__untagged__'
      const specialRank = (k: string) => k === tail ? 2 : (groupBy === 'type' && k === '__builtin__') ? 1 : 0
      keys.sort((a, b) => specialRank(a) - specialRank(b) || a.localeCompare(b))
    }
    const labelOf = (key: string) => {
      if (groupBy === 'type') return key === '__builtin__' ? t('workers.group.builtin') : key === '__untyped__' ? t('workers.group.untyped') : key
      if (groupBy === 'tag') return key === '__untagged__' ? t('workers.group.untagged') : '#' + key
      if (groupBy === 'status') return key === 'online' ? t('worker.online') : t('worker.offline')
      if (groupBy === 'lifecycle') return lifecycleLabel(key)
      return hostingLabel(key)
    }
    return keys.map((key) => ({ key, label: labelOf(key), workers: map.get(key) || [] }))
  }
  const groups = buildGroups()

  const gridStyle: React.CSSProperties = {
    display: 'grid',
    gridTemplateColumns: `repeat(auto-fill, minmax(${isMobile ? 170 : 220}px, 1fr))`,
    gap: 8,
    alignItems: 'stretch',
  }
  const renderGrid = (items: WorkerInfo[]) => (
    <div style={gridStyle}>
      {items.map((w) => (
        <WorkerCard
          key={w.id}
          w={w}
          colors={colors}
          selected={selectedId === w.id}
          isArchived={archived.has(w.id)}
          onSelect={onSelect}
        />
      ))}
    </div>
  )

  const createButton = (mobile: boolean) => (
    <span style={{ display: 'inline-flex', alignItems: 'stretch', flex: mobile ? 1 : undefined, minWidth: 0 }}>
      <span
        onClick={() => openCreate(null)}
        className="btn-hover"
        style={{
          flex: mobile ? 1 : undefined, textAlign: mobile ? 'center' : undefined,
          cursor: 'pointer', fontSize: fontSizes.sm, color: colors.accent,
          borderTop: '1px solid ' + colors.accent,
          borderBottom: '1px solid ' + colors.accent,
          borderLeft: '1px solid ' + colors.accent,
          borderRight: 'none',
          borderRadius: '4px 0 0 4px',
          padding: mobile ? '10px 14px' : '3px 10px',
          userSelect: 'none', whiteSpace: 'nowrap',
        }}
      >
        {t('workers.create')}
      </span>
      <span style={{ width: 1, flexShrink: 0, background: colors.accent, opacity: 0.55 }} />
      <span
        role="button"
        aria-label={t('workers.create.fromJson')}
        title={t('workers.create.fromJson')}
        aria-haspopup="menu"
        aria-expanded={!!createMenu}
        onClick={(e) => {
          e.stopPropagation()
          const r = e.currentTarget.getBoundingClientRect()
          setCreateMenu((prev) => prev ? null : { x: r.left + r.width / 2, y: r.bottom })
        }}
        className="btn-hover"
        style={{
          cursor: 'pointer', display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
          borderTop: '1px solid ' + colors.accent,
          borderBottom: '1px solid ' + colors.accent,
          borderRight: '1px solid ' + colors.accent,
          borderLeft: 'none',
          borderRadius: '0 4px 4px 0',
          padding: mobile ? '0 12px' : '0 7px',
          color: colors.accent, background: createMenu ? colors.bgLight : undefined,
          userSelect: 'none', flexShrink: 0,
        }}
      >
        <svg width="10" height="10" viewBox="0 0 10 10" fill="none" aria-hidden="true">
          <path d="M2 3.75 5 6.75l3-3" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </span>
    </span>
  )

  const viewSwitch = (
    <SegmentedControl
      value={viewMode}
      ariaLabel={t('workers.view.switch')}
      options={[
        { value: 'cards', label: t('workers.view.cards') },
        { value: 'graph', label: t('workers.view.graph') },
      ]}
      onChange={setViewMode}
    />
  )

  return (
    <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      {!isMobile && (
        <ViewHeader
          title={t('workers.title')}
          count={workers.length}
          right={<>
            {viewSwitch}
            {createButton(false)}
            {onRefresh && (
              <span
                onClick={onRefresh}
                className="btn-hover"
                title={t('workers.refresh.tooltip')}
                style={{ cursor: 'pointer', fontSize: fontSizes.sm, color: colors.textDim, border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 10px', userSelect: 'none' }}
              >
                {t('workers.refresh')}
              </span>
            )}
          </>}
        />
      )}
      {/* Mobile: the app-level top bar heads the page; the create action pill
          lives in a fixed bar above the scrollable card grid so it stays
          on-screen. */}
      {isMobile && (
        <div style={{ display: 'flex', padding: '12px 24px 8px', flexShrink: 0, alignItems: 'center', gap: 12 }}>
          {createButton(true)}
          {viewSwitch}
        </div>
      )}
      {/* Filter toolbar: search on the left of the same row, filters and
          grouping on the right. Stays put while the cards scroll. */}
      {viewMode === 'cards' && workers.length > 0 && (
        <div style={{ flexShrink: 0, display: 'flex', gap: 16, padding: isMobile ? '4px 24px 12px' : '10px 24px 12px', flexWrap: 'wrap', alignItems: 'center' }}>
          <input
            data-search-input=""
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t('worker.filter.search')}
            className="niq-input niq-search-input"
            style={{
              ...searchFieldStyle(colors, {
                padding: '7px 12px',
                fontSize: isMobile ? fontSizes.base : fontSizes.md,
              }),
              width: 'auto', flex: '1 1 200px', minWidth: 160, maxWidth: 280,
            }}
          />
          <div style={{ marginLeft: 'auto', display: 'flex', gap: 16, flexWrap: 'wrap', alignItems: 'center' }}>
            <TypeFilter value={typeFilter} types={availableTypes} onChange={setTypeFilter} colors={colors} />
            <FilterField label={t('worker.filter.tag')} colors={colors}>
              <SelectDropdown value={tagFilter} options={availableTags} placeholder={t('worker.filter.all')} onChange={setTagFilter} render={(o) => '#' + o} />
            </FilterField>
            <FilterField label={t('worker.filter.status')} colors={colors}>
              <SegmentedControl
                value={onlineFilter}
                options={[
                  { value: '', label: t('worker.filter.all') },
                  { value: 'online', label: t('worker.online') },
                  { value: 'offline', label: t('worker.offline') },
                ]}
                onChange={setOnlineFilter}
              />
            </FilterField>
            <FilterField label={t('workers.groupBy')} colors={colors}>
              <Dropdown
                value={groupBy}
                onChange={(v) => setGroupBy(v as GroupBy)}
                panelFitContent
                options={[
                  { value: 'none', label: t('workers.group.none') },
                  { value: 'type', label: t('workers.group.type') },
                  { value: 'tag', label: t('workers.group.tag') },
                  { value: 'status', label: t('workers.group.status') },
                  { value: 'lifecycle', label: t('workers.group.lifecycle') },
                  { value: 'hosting', label: t('workers.group.hosting') },
                ]}
              />
            </FilterField>
          </div>
        </div>
      )}
      {viewMode === 'graph' ? (
        <div style={{ flex: 1, minHeight: 0, minWidth: 0, display: 'flex', padding: isMobile ? '4px 12px 12px' : '0 24px 16px' }}>
          <WorkerGraphView
            model={graphModel}
            selectedId={selectedId}
            onSelect={onSelect}
            archived={archived}
            colors={colors}
          />
        </div>
      ) : (
        <div style={{ flex: 1, minWidth: 0, overflowY: 'auto', padding: '0 24px 16px' }}>
          {sorted.length === 0 ? (
            <div style={{ padding: '32px 16px', textAlign: 'center', color: colors.textDimmed, fontSize: fontSizes.sm }}>
              {t('workerPicker.empty')}
            </div>
          ) : groupBy === 'none' ? (
            renderGrid(sorted)
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              {groups.map((g) => (
                <section key={g.key} data-worker-group={g.key}>
                  <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, marginBottom: 8 }}>
                    <span style={{ color: colors.textMuted, fontSize: fontSizes.sm, fontWeight: 600 }}>{g.label}</span>
                    <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{g.workers.length}</span>
                  </div>
                  {renderGrid(g.workers)}
                </section>
              ))}
            </div>
          )}
        </div>
      )}

      {createMenu && (
        <PopupMenu
          x={createMenu.x}
          y={createMenu.y}
          items={[{
            label: t('workers.create.fromJson'),
            accent: true,
            onSelect: () => { setCreateMenu(null); setJsonImportOpen(true) },
          }]}
          onClose={() => setCreateMenu(null)}
        />
      )}
      {jsonImportOpen && (
        <WorkerJsonImportDialog
          onClose={() => setJsonImportOpen(false)}
          onImport={(raw) => openCreate(raw)}
        />
      )}
      <CreateWorkerDialog
        key={createKey}
        open={showCreate}
        initialWorker={createPrefill}
        onClose={() => setShowCreate(false)}
        onCreated={(r) => {
          // A remote worker stays in the dialog so its connect configuration
          // can be copied in place; only close for managed/external workers.
          if (!r.remote) setShowCreate(false)
          onRefresh?.()
        }}
        busPort={busPort}
        workers={workers}
      />
    </div>
  )
}

// TypeFilter is the type filter as a small popover instead of a plain
// dropdown: a three-way family switch on top (all / reason-family / the rest)
// and every concrete type below it, one choice at a time. Both blocks write the
// same value, so picking a type replaces a family preset and vice versa.
function TypeFilter({ value, types, onChange, colors }: {
  value: string
  types: string[]
  onChange: (v: string) => void
  colors: Palette
}) {
  const { t } = useI18n()
  const family = value === TYPE_FAMILY_REASON ? 'reason' : value === TYPE_FAMILY_OTHER ? 'other' : ''
  // A concrete type is no family preset, so no segment is highlighted.
  const segment = family || (value ? TYPE_NONE : '')
  const label =
    value === ''
      ? t('worker.filter.all')
      : value === TYPE_FAMILY_REASON
        ? t('worker.filter.type.reason')
        : value === TYPE_FAMILY_OTHER
          ? t('worker.filter.type.nonReason')
          : value
  return (
    <Dropdown
      options={[]}
      value={value}
      panelWidth={360}
      containerStyle={{ width: 190 }}
      renderTrigger={() => (
        <>
          <span style={{ color: colors.textDimmed, flexShrink: 0 }}>{t('worker.filter.type')}</span>
          <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', textAlign: 'left' }}>
            {label}
          </span>
        </>
      )}
      panelContent={(close) => (
        <div style={{ padding: 10 }}>
          {/* Row 1: clear — the only way back to "all", so the switch below can
              stay a plain two-way choice. */}
          <span
            onClick={() => { onChange(''); close() }}
            className="btn-hover"
            style={{
              display: 'block', cursor: 'pointer', userSelect: 'none',
              padding: '5px 4px', borderRadius: 4, fontSize: fontSizes.md,
              color: value === '' ? colors.textDimmed : colors.accent,
            }}
          >
            {t('worker.filter.type.clear')}
          </span>
          <div style={{ height: 1, background: colors.border, margin: '8px 0' }} />
          {/* Row 2: reason family, inclusive or exclusive. */}
          <SegmentedControl
            value={segment}
            size="sm"
            pad="0 14px"
            style={{ height: 30 }}
            options={[
              { value: 'reason', label: t('worker.filter.type.reason') },
              { value: 'other', label: t('worker.filter.type.nonReason') },
            ]}
            onChange={(v) => {
              onChange(v === 'reason' ? TYPE_FAMILY_REASON : TYPE_FAMILY_OTHER)
              close()
            }}
          />
          <div style={{ height: 1, background: colors.border, margin: '8px 0' }} />
          {/* Row 3: one concrete type. */}
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {types.map((ty) => {
              const on = value === ty
              return (
                <span
                  key={ty}
                  onClick={() => { onChange(ty); close() }}
                  className="btn-hover"
                  style={{
                    cursor: 'pointer', userSelect: 'none',
                    padding: '3px 10px', borderRadius: 4, fontSize: fontSizes.sm,
                    border: '1px solid ' + (on ? colors.accent : colors.border),
                    color: on ? colors.accent : colors.textDim,
                    background: on ? colors.selectedBg : 'transparent',
                  }}
                >
                  {ty}
                </span>
              )
            })}
          </div>
        </div>
      )}
    />
  )
}

// FilterField is a labelled dropdown group (label + the caller's control)
// for the toolbar.
function FilterField({ label, colors, children }: { label: string; colors: Palette; children: React.ReactNode }) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 150 }}>
      <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, whiteSpace: 'nowrap' }}>{label}</span>
      <div style={{ flex: '1 1 auto', minWidth: 110 }}>{children}</div>
    </div>
  )
}
