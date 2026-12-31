import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import { cloneWorkerFilter, workerFiltersEqual, type WorkerFilter, type WorkerSelectMode, type SavedWorkerView } from '../../workerSelectorPrefs'
import TagFilterDropdown from '../ui/TagFilterDropdown'
import SegmentedControl from '../ui/SegmentedControl'
import type { WorkerGrouping, WorkerRowAux, WorkerRowAuxAlign, WorkerRowLayout, WorkerSortMode } from '../../workerSelectorPrefs'

interface WorkerViewMenuProps {
  anchor: DOMRect
  filter: WorkerFilter
  onFilterChange: (filter: WorkerFilter) => void
  mode: WorkerSelectMode
  onModeChange: (mode: WorkerSelectMode) => void
  tags: string[]
  savedViews: SavedWorkerView[]
  selectedSavedViewId: string | null
  onCreateSavedView: (name: string, description: string, filter: WorkerFilter, mode: WorkerSelectMode) => string
  onEditSavedView: (id: string, name: string, description: string, filter: WorkerFilter, mode: WorkerSelectMode) => void
  onApplyView: (view: SavedWorkerView) => void
  onDeleteView: (id: string) => void
  onClose: () => void
}


export default function WorkerViewMenu({
  anchor, filter, onFilterChange, mode, onModeChange, tags, savedViews,
  selectedSavedViewId, onCreateSavedView, onEditSavedView, onApplyView, onDeleteView, onClose,
}: WorkerViewMenuProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const panelRef = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number; width: number }>({ left: 0, top: 0, width: 260 })

  // The inline editor below the list; every edit writes straight to the saved
  // view and the live sidebar configuration, so there is no save/cancel step.
  const [editingId, setEditingId] = useState<string | null>(null)
  const [draftName, setDraftName] = useState('')
  const [draftDescription, setDraftDescription] = useState('')
  const [draftFilter, setDraftFilter] = useState<WorkerFilter>(() => cloneWorkerFilter(filter))
  const [draftMode, setDraftMode] = useState<WorkerSelectMode>(mode)

  const matchingSavedView = savedViews.find((v) => v.mode === mode && workerFiltersEqual(v.filter, filter))
  const selectedSavedView = savedViews.find((v) => v.id === selectedSavedViewId)
  const activeSavedView = selectedSavedView ?? matchingSavedView
  const editingView = editingId ? savedViews.find((v) => v.id === editingId) : undefined

  useLayoutEffect(() => {
    const margin = 8
    const width = Math.min(470, Math.max(320, anchor.width + 240), window.innerWidth - margin * 2)
    const h = 340
    const spaceBelow = window.innerHeight - anchor.bottom - margin
    const spaceAbove = anchor.top - margin
    let top = anchor.bottom + 6
    if (spaceBelow < h && spaceAbove > spaceBelow) top = Math.max(margin, anchor.top - h - 6)
    let left = anchor.left + anchor.width / 2 - width / 2
    left = Math.max(margin, Math.min(left, window.innerWidth - width - margin))
    setPos({ left, top, width })
  }, [anchor])

  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      const target = e.target as Element | null
      if (target?.closest?.('[data-worker-view-trigger]')) return
      if (panelRef.current && panelRef.current.contains(target as Node)) return
      const dropdownPanel = target?.closest?.('[data-dropdown-panel]') as HTMLElement | null
      const dropdownId = dropdownPanel?.getAttribute('data-dropdown-panel')
      if (dropdownId && panelRef.current?.querySelector(`[data-dropdown-id="${CSS.escape(dropdownId)}"]`)) return
      onClose()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      if (editingId) { setEditingId(null); return }
      onClose()
    }
    window.addEventListener('click', onClick, true)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('click', onClick, true)
      window.removeEventListener('keydown', onKey)
    }
  }, [onClose, editingId])

  const clearFocus = () => {
    const active = document.activeElement as HTMLElement | null
    active?.blur?.()
  }
  const startNewView = () => {
    clearFocus()
    const base = t('sidebar.workerSelector.savedViews.defaultName')
    const used = new Set(savedViews.map((v) => v.name.trim().toLowerCase()))
    let name = base
    let suffix = 2
    while (used.has(name.toLowerCase())) name = `${base} ${suffix++}`
    const nextFilter = cloneWorkerFilter(filter)
    const id = onCreateSavedView(name, '', nextFilter, mode)
    if (!id) return
    setEditingId(id)
    setDraftName(name)
    setDraftDescription('')
    setDraftFilter(nextFilter)
    setDraftMode(mode)
  }
  const startEditView = (v: SavedWorkerView) => {
    clearFocus()
    setEditingId(v.id)
    setDraftName(v.name)
    setDraftDescription(v.description)
    setDraftFilter(cloneWorkerFilter(v.filter))
    setDraftMode(v.mode)
  }
  // Write every change through immediately. A temporarily blank name keeps the
  // saved name until the field is filled again.
  const liveUpdate = (patch: {
    name?: string
    description?: string
    filter?: WorkerFilter
    mode?: WorkerSelectMode
  } = {}) => {
    if (!editingId) return
    const name = (patch.name ?? draftName).trim() || editingView?.name.trim() || ''
    if (!name) return
    onEditSavedView(
      editingId,
      name,
      (patch.description ?? draftDescription).trim(),
      patch.filter ?? draftFilter,
      patch.mode ?? draftMode,
    )
  }
  const updateDraftFilter = (next: WorkerFilter) => {
    setDraftFilter(next)
    liveUpdate({ filter: next })
  }
  const updateDraftMode = (next: WorkerSelectMode) => {
    setDraftMode(next)
    liveUpdate({ mode: next })
  }

  const toggleTagFor = (f: WorkerFilter, setF: (next: WorkerFilter) => void, tag: string) => {
    const next = f.tags.includes(tag) ? f.tags.filter((x) => x !== tag) : [...f.tags, tag]
    setF({ ...f, tags: next })
  }

  const renderFilterOptions = (
    f: WorkerFilter,
    m: WorkerSelectMode,
    setF: (next: WorkerFilter) => void,
    setM: (next: WorkerSelectMode) => void,
  ) => {
    const grp: WorkerGrouping = f.groupBy ?? 'none'
    const showWorkspaceBranch = f.showWorkspaceBranch !== false
    const sortBy: WorkerSortMode = f.sortBy === 'active' ? 'active' : 'manual'
    const rowAux: WorkerRowAux = f.rowAux === 'id' || f.rowAux === 'active' ? f.rowAux : 'none'
    const rowLayout: WorkerRowLayout = f.rowLayout === 'single' ? 'single' : 'double'
    const rowAuxLeft: WorkerRowAux = f.rowAuxLeft === 'none' || f.rowAuxLeft === 'active' ? f.rowAuxLeft : 'id'
    const rowAuxRight: WorkerRowAux = f.rowAuxRight === 'none' || f.rowAuxRight === 'id' ? f.rowAuxRight : 'active'
    const rowAuxAlign: WorkerRowAuxAlign = f.rowAuxAlign === 'left' ? 'left' : 'ends'
    const auxOptions: { value: WorkerRowAux; label: string }[] = [
      { value: 'none', label: t('sidebar.workerSelector.aux.none') },
      { value: 'id', label: t('sidebar.workerSelector.aux.id') },
      { value: 'active', label: t('sidebar.workerSelector.aux.active') },
    ]
    const sectionLabel: CSSProperties = {
      display: 'block', fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 5,
    }
    return (
      <>
        <div style={{ marginBottom: 12 }}>
          <label style={sectionLabel}>{t('sidebar.workerSelector.mode.label')}</label>
          <SegmentedControl
            ariaLabel={t('sidebar.workerSelector.mode.label')}
            fill
            value={m}
            onChange={setM}
            options={[
              { value: 'single', label: t('sidebar.workerSelector.mode.single') },
              { value: 'multi', label: t('sidebar.workerSelector.mode.multi') },
            ]}
          />
        </div>
        <div style={{ marginBottom: 12 }}>
          <label style={sectionLabel}>{t('sidebar.workerSelector.groupBy.label')}</label>
          <SegmentedControl
            ariaLabel={t('sidebar.workerSelector.groupBy.label')}
            fill
            value={grp}
            onChange={(value) => setF({ ...f, groupBy: value })}
            options={[
              { value: 'none', label: t('sidebar.workerSelector.groupBy.flat') },
              { value: 'workspace', label: t('sidebar.workerSelector.groupBy.workspace') },
              { value: 'tag', label: t('sidebar.workerSelector.groupBy.tag') },
            ]}
          />
          {grp === 'tag' && (
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginTop: 5 }}>
              {t('sidebar.workerSelector.groupBy.tagHint')}
            </div>
          )}
          {grp === 'workspace' && (
            <div style={{ marginTop: 8 }}>
              <label style={sectionLabel}>{t('sidebar.workerSelector.workspaceBranch.label')}</label>
              <SegmentedControl<'show' | 'hide'>
                ariaLabel={t('sidebar.workerSelector.workspaceBranch.label')}
                fill
                value={showWorkspaceBranch ? 'show' : 'hide'}
                onChange={(value) => setF({ ...f, showWorkspaceBranch: value === 'show' })}
                options={[
                  { value: 'show', label: t('sidebar.workerSelector.workspaceBranch.show') },
                  { value: 'hide', label: t('sidebar.workerSelector.workspaceBranch.hide') },
                ]}
              />
            </div>
          )}
        </div>
        <div style={{ marginBottom: 12 }}>
          <label style={sectionLabel}>{t('sidebar.workerSelector.sort.label')}</label>
          <SegmentedControl
            ariaLabel={t('sidebar.workerSelector.sort.label')}
            fill
            value={sortBy}
            onChange={(value) => setF({ ...f, sortBy: value })}
            options={[
              { value: 'manual', label: t('sidebar.workerSelector.sort.manual') },
              { value: 'active', label: t('sidebar.workerSelector.sort.active') },
            ]}
          />
          {sortBy === 'active' && (
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginTop: 5 }}>
              {t('sidebar.workerSelector.sort.activeHint')}
            </div>
          )}
        </div>
        <div style={{ marginBottom: 12 }}>
          <label style={sectionLabel}>{t('sidebar.workerSelector.rowLayout.label')}</label>
          <SegmentedControl<WorkerRowLayout>
            ariaLabel={t('sidebar.workerSelector.rowLayout.label')}
            fill
            value={rowLayout}
            onChange={(value) => setF({ ...f, rowLayout: value })}
            options={[
              { value: 'single', label: t('sidebar.workerSelector.rowLayout.single') },
              { value: 'double', label: t('sidebar.workerSelector.rowLayout.double') },
            ]}
          />
        </div>
        {rowLayout === 'double' ? (
          <>
            <div style={{ marginBottom: 12 }}>
              <label style={sectionLabel}>{t('sidebar.workerSelector.auxLeft.label')}</label>
              <SegmentedControl<WorkerRowAux>
                ariaLabel={t('sidebar.workerSelector.auxLeft.label')}
                fill
                value={rowAuxLeft}
                onChange={(value) => setF({ ...f, rowAuxLeft: value })}
                options={auxOptions}
              />
            </div>
            <div style={{ marginBottom: 12 }}>
              <label style={sectionLabel}>{t('sidebar.workerSelector.auxRight.label')}</label>
              <SegmentedControl<WorkerRowAux>
                ariaLabel={t('sidebar.workerSelector.auxRight.label')}
                fill
                value={rowAuxRight}
                onChange={(value) => setF({ ...f, rowAuxRight: value })}
                options={auxOptions}
              />
            </div>
            <div style={{ marginBottom: 12 }}>
              <label style={sectionLabel}>{t('sidebar.workerSelector.auxAlign.label')}</label>
              <SegmentedControl<WorkerRowAuxAlign>
                ariaLabel={t('sidebar.workerSelector.auxAlign.label')}
                fill
                value={rowAuxAlign}
                onChange={(value) => setF({ ...f, rowAuxAlign: value })}
                options={[
                  { value: 'ends', label: t('sidebar.workerSelector.auxAlign.ends') },
                  { value: 'left', label: t('sidebar.workerSelector.auxAlign.left') },
                ]}
              />
            </div>
          </>
        ) : (
          <div style={{ marginBottom: 12 }}>
            <label style={sectionLabel}>{t('sidebar.workerSelector.aux.label')}</label>
            <SegmentedControl<WorkerRowAux>
              ariaLabel={t('sidebar.workerSelector.aux.label')}
              fill
              value={rowAux}
              onChange={(value) => setF({ ...f, rowAux: value })}
              options={auxOptions}
            />
          </div>
        )}
        <div style={{ marginBottom: 12 }}>
          <label style={sectionLabel}>{t('sidebar.workerSelector.online.label')}</label>
          <SegmentedControl
            ariaLabel={t('sidebar.workerSelector.online.label')}
            fill
            value={f.online}
            onChange={(value) => setF({ ...f, online: value })}
            options={[
              { value: '', label: t('workerPicker.online.all') },
              { value: 'online', label: t('worker.online') },
              { value: 'offline', label: t('worker.offline') },
            ]}
          />
        </div>
        <div style={{ marginBottom: 4 }}>
          <label style={sectionLabel}>{t('sidebar.tagFilter.label')}</label>
          <TagFilterDropdown
            tags={tags}
            selected={f.tags}
            onToggle={(tag) => toggleTagFor(f, setF, tag)}
            onClear={() => setF({ ...f, tags: [] })}
          />
        </div>
      </>
    )
  }

  const formInputStyle: CSSProperties = {
    width: '100%', boxSizing: 'border-box', padding: '6px 8px',
    background: colors.inputBg, border: '1px solid ' + colors.border,
    borderRadius: 4, color: colors.text, fontSize: fontSizes.sm, outline: 'none',
  }

  return createPortal(
    <div
      ref={panelRef}
      data-popover=""
      onClick={(e) => e.stopPropagation()}
      style={{
        position: 'fixed', left: pos.left, top: pos.top, width: pos.width, zIndex: 400,
        maxHeight: 'calc(100vh - 16px)', overflowY: 'auto',
        background: colors.overlayBg, border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS, boxShadow: 'var(--niq-popup-shadow)',
        padding: '12px 12px 10px',
        // Sidebar-owned menu: its actions hover and selections take the rail highlight.
        ['--niq-accent' as string]: colors.sidebarAccent,
      }}
    >
      {/* Every view, including the two pre-created defaults, is one row. The
          hover actions sit above the row text with an opaque backdrop, so the
          right-hand buttons always win over a long description. Visibility is
          CSS-driven so a click that leaves the pointer on the row keeps the
          actions shown; their backdrop and labels fade like worker rows. */}
      <div>
        {savedViews.map((v) => {
          const selected = activeSavedView?.id === v.id
          return (
            <div
              key={v.id}
              data-saved-view={v.id}
              data-selected={selected ? '' : undefined}
              className="saved-view-row"
              onClick={() => {
                onApplyView(v)
                setEditingId(null)
              }}
              title={v.description || v.name}
              style={{
                position: 'relative',
                width: '100%', boxSizing: 'border-box',
                padding: '7px 10px', marginBottom: 6,
                borderRadius: 4,
                cursor: 'pointer', userSelect: 'none',
                '--saved-view-bg': selected ? colors.selectedBg : colors.trackBg,
                '--saved-view-hover-bg': selected ? colors.selectedBg : colors.bgLight,
                '--saved-view-border': selected ? colors.sidebarAccent : colors.border,
              } as CSSProperties}
            >
              {/* A fixed 36px body (18px title + 2px gap + 16px description):
                  views without a description keep the same row height and the
                  title is vertically centred in that space. */}
              <div style={{ minWidth: 0, minHeight: 36, display: 'flex', flexDirection: 'column', justifyContent: 'center' }}>
                <div style={{
                  fontSize: fontSizes.sm, fontWeight: 600, lineHeight: '18px',
                  color: selected ? colors.sidebarAccent : colors.text,
                  overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                }}>
                  {v.name}
                </div>
                {v.description && (
                  <div style={{
                    fontSize: fontSizes.xs, lineHeight: '16px', color: colors.textDimmed, marginTop: 2,
                    overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                  }}>
                    {v.description}
                  </div>
                )}
              </div>
              <div
                data-saved-view-actions=""
                className="saved-view-row-actions"
                style={{ color: colors.textDim }}
              >
                <span
                  role="button"
                  title={t('sidebar.workerSelector.savedViews.editText')}
                  className="text-action"
                  onMouseDown={(e) => e.stopPropagation()}
                  onClick={(e) => { e.stopPropagation(); startEditView(v) }}
                  style={{ fontSize: fontSizes.sm, lineHeight: '18px', whiteSpace: 'nowrap' }}
                >
                  {t('sidebar.workerSelector.savedViews.editText')}
                </span>
                <span
                  role="button"
                  title={t('sidebar.workerSelector.savedViews.deleteText')}
                  className="text-action"
                  onMouseDown={(e) => e.stopPropagation()}
                  onClick={(e) => {
                    e.stopPropagation()
                    if (editingId === v.id) setEditingId(null)
                    onDeleteView(v.id)
                  }}
                  style={{ fontSize: fontSizes.sm, lineHeight: '18px', whiteSpace: 'nowrap' }}
                >
                  {t('sidebar.workerSelector.savedViews.deleteText')}
                </span>
              </div>
            </div>
          )
        })}
      </div>

      {/* New view sits at the bottom of the list. */}
      <div
        role="button"
        data-add-custom-view=""
        onClick={startNewView}
        className="btn-hover"
        style={{
          width: '100%', boxSizing: 'border-box', height: 30, marginTop: savedViews.length ? 6 : 0,
          display: 'flex', alignItems: 'center', justifyContent: 'center',
          border: '1px dashed ' + colors.border, borderRadius: 4,
          color: colors.textDim, fontSize: fontSizes.sm, cursor: 'pointer', userSelect: 'none',
        }}
      >
        {t('sidebar.workerSelector.savedViews.add')}
      </div>

      {/* Inline editor for the selected view: name and description on top,
          options below. Changes apply immediately. */}
      {editingId && editingView && (
        <div style={{ borderTop: '1px solid ' + colors.border, marginTop: 10, paddingTop: 12 }}>
          <input
            value={draftName}
            onChange={(e) => {
              const next = e.target.value
              setDraftName(next)
              liveUpdate({ name: next })
            }}
            onKeyDown={(e) => {
              e.stopPropagation()
              if (e.key === 'Enter' || e.key === 'Escape') { e.preventDefault(); setEditingId(null) }
            }}
            placeholder={t('sidebar.workerSelector.savedViews.namePlaceholder')}
            maxLength={40}
            className="niq-input"
            style={{ ...formInputStyle, marginBottom: 8 }}
          />
          <input
            value={draftDescription}
            onChange={(e) => {
              const next = e.target.value
              setDraftDescription(next)
              liveUpdate({ description: next })
            }}
            onKeyDown={(e) => {
              e.stopPropagation()
              if (e.key === 'Enter' || e.key === 'Escape') { e.preventDefault(); setEditingId(null) }
            }}
            placeholder={t('sidebar.workerSelector.savedViews.descriptionPlaceholder')}
            maxLength={160}
            className="niq-input"
            style={{ ...formInputStyle, marginBottom: 12 }}
          />
          {renderFilterOptions(draftFilter, draftMode, updateDraftFilter, updateDraftMode)}
        </div>
      )}
    </div>,
    document.body,
  )
}
