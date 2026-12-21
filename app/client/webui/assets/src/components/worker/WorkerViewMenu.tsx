import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import { cloneWorkerFilter, workerFiltersEqual, type WorkerFilter, type WorkerSelectMode, type SavedWorkerView } from '../../workerSelectorPrefs'
import TagFilterDropdown from '../ui/TagFilterDropdown'
import SegmentedControl from '../ui/SegmentedControl'
import PopupMenu from '../ui/PopupMenu'
import type { WorkerGrouping, WorkerRowAux, WorkerSortMode } from '../../workerSelectorPrefs'

interface WorkerViewMenuProps {
  anchor: DOMRect
  filter: WorkerFilter
  onFilterChange: (filter: WorkerFilter) => void
  mode: WorkerSelectMode
  onModeChange: (mode: WorkerSelectMode) => void
  tags: string[]
  savedViews: SavedWorkerView[]
  selectedSavedViewId: string | null
  selectedPreset: WorkerGrouping | null
  selectedQuickCustom: boolean
  onSelectPreset: (grouping: WorkerGrouping) => void
  onSelectQuickCustom: () => void
  onCreateSavedView: (name: string, filter: WorkerFilter, mode: WorkerSelectMode) => void
  onEditSavedView: (id: string, name: string, filter: WorkerFilter, mode: WorkerSelectMode) => void
  onApplyView: (view: SavedWorkerView) => void
  onDeleteView: (id: string) => void
  onClose: () => void
}

type FormState = { kind: 'new' } | { kind: 'edit'; id: string }

export default function WorkerViewMenu({
  anchor, filter, onFilterChange, mode, onModeChange, tags, savedViews,
  selectedSavedViewId, selectedPreset, selectedQuickCustom,
  onSelectPreset, onSelectQuickCustom, onCreateSavedView, onEditSavedView, onApplyView, onDeleteView, onClose,
}: WorkerViewMenuProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const panelRef = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number; width: number }>({ left: 0, top: 0, width: 260 })

  // The built-in quick custom view expands its live option controls in place.
  const [quickOpen, setQuickOpen] = useState(false)
  // "New" and "edit" both use the lower inline form (name + options + actions).
  const [form, setForm] = useState<FormState | null>(null)
  const [draftName, setDraftName] = useState('')
  const [draftFilter, setDraftFilter] = useState<WorkerFilter>(() => cloneWorkerFilter(filter))
  const [draftMode, setDraftMode] = useState<WorkerSelectMode>(mode)
  const draftNameRef = useRef<HTMLInputElement>(null)
  const [rowMenu, setRowMenu] = useState<{ x: number; y: number; view: SavedWorkerView } | null>(null)

  const matchingSavedView = savedViews.find((v) => v.mode === mode && workerFiltersEqual(v.filter, filter))
  const selectedSavedView = savedViews.find((v) => v.id === selectedSavedViewId)
  const activeSavedView = selectedSavedView ?? ((!selectedPreset && !selectedQuickCustom) ? matchingSavedView : undefined)
  const grouping: WorkerGrouping = filter.groupBy ?? 'none'
  const fallbackPreset: WorkerGrouping | null = grouping === 'workspace' || grouping === 'none' ? grouping : null
  const activePreset: WorkerGrouping | null = activeSavedView ? null : selectedQuickCustom ? null : (selectedPreset ?? (matchingSavedView ? null : fallbackPreset))
  const activeCustom = !activeSavedView && !activePreset

  useEffect(() => {
    if (!form) return
    const id = window.setTimeout(() => { draftNameRef.current?.focus(); draftNameRef.current?.select() }, 0)
    return () => window.clearTimeout(id)
  }, [form])

  const bigCards: { value: WorkerGrouping; label: string; hint: string }[] = [
    { value: 'workspace', label: t('sidebar.workerSelector.big.workspace'), hint: t('sidebar.workerSelector.big.workspaceHint') },
    { value: 'none', label: t('sidebar.workerSelector.big.resident'), hint: t('sidebar.workerSelector.big.residentHint') },
  ]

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
      if (target?.closest?.('[data-popup-menu]')) return
      const dropdownPanel = target?.closest?.('[data-dropdown-panel]') as HTMLElement | null
      const dropdownId = dropdownPanel?.getAttribute('data-dropdown-panel')
      if (dropdownId && panelRef.current?.querySelector(`[data-dropdown-id="${CSS.escape(dropdownId)}"]`)) return
      onClose()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      if (form) { setForm(null); return }
      if (quickOpen) { setQuickOpen(false); return }
      onClose()
    }
    window.addEventListener('click', onClick, true)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('click', onClick, true)
      window.removeEventListener('keydown', onKey)
    }
  }, [onClose, form, quickOpen])

  const startNewView = () => {
    setQuickOpen(false)
    setForm({ kind: 'new' })
    setDraftName('')
    setDraftFilter(cloneWorkerFilter(filter))
    setDraftMode(mode)
  }
  const startEditView = (v: SavedWorkerView) => {
    setQuickOpen(false)
    setForm({ kind: 'edit', id: v.id })
    setDraftName(v.name)
    setDraftFilter(cloneWorkerFilter(v.filter))
    setDraftMode(v.mode)
  }
  const saveForm = () => {
    if (!form) return
    const name = draftName.trim()
    if (!name) return
    if (form.kind === 'new') onCreateSavedView(name, cloneWorkerFilter(draftFilter), draftMode)
    else onEditSavedView(form.id, name, cloneWorkerFilter(draftFilter), draftMode)
    setForm(null)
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
    const sortBy: WorkerSortMode = f.sortBy === 'active' ? 'active' : 'manual'
    const rowAux: WorkerRowAux = f.rowAux === 'id' || f.rowAux === 'active' ? f.rowAux : 'none'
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
          <label style={sectionLabel}>{t('sidebar.workerSelector.aux.label')}</label>
          <SegmentedControl<WorkerRowAux>
            ariaLabel={t('sidebar.workerSelector.aux.label')}
            fill
            value={rowAux}
            onChange={(value) => setF({ ...f, rowAux: value })}
            options={[
              { value: 'none', label: t('sidebar.workerSelector.aux.none') },
              { value: 'id', label: t('sidebar.workerSelector.aux.id') },
              { value: 'active', label: t('sidebar.workerSelector.aux.active') },
            ]}
          />
        </div>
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

  const fullViewCardStyle = (selected: boolean): CSSProperties => ({
    width: '100%', boxSizing: 'border-box', minHeight: 64,
    padding: '6px 12px', display: 'flex', alignItems: 'center', gap: 10,
    border: '1px solid ' + (selected ? colors.accent : colors.border),
    borderRadius: 4,
    background: selected ? colors.selectedBg : colors.trackBg,
    cursor: 'pointer', userSelect: 'none',
    transition: 'border-color 0.12s, background 0.12s',
  })

  const viewSummary = (v: SavedWorkerView): { tags: string[]; rest: string } => {
    const modeLabel = t(v.mode === 'single' ? 'sidebar.workerSelector.mode.single' : 'sidebar.workerSelector.mode.multi')
    const grp = v.filter.groupBy === 'workspace' ? 'workspace' : v.filter.groupBy === 'tag' ? 'tag' : 'flat'
    const groupLabel = t(`sidebar.workerSelector.groupBy.${grp}`)
    return {
      tags: v.filter.tags ?? [],
      rest: `${modeLabel} · ${groupLabel}`,
    }
  }

  return (<>
    {createPortal(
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
      }}
    >
      {/* Row 1: the two built-in preset views. */}
      <div style={{ display: 'flex', gap: 8, marginBottom: 10 }}>
        {bigCards.map((card) => {
          const on = activePreset === card.value
          return (
            <div
              key={card.value}
              data-preset-view={card.value}
              onClick={() => {
                onSelectPreset(card.value)
                setQuickOpen(false)
                setForm(null)
              }}
              style={{
                flex: '1 1 0', minWidth: 0, boxSizing: 'border-box',
                minHeight: 78, padding: '10px 10px',
                display: 'flex', flexDirection: 'column', gap: 4,
                cursor: 'pointer', userSelect: 'none',
                border: '1px solid ' + (on ? colors.accent : colors.border),
                borderRadius: 4,
                background: on ? colors.selectedBg : colors.trackBg,
                transition: 'border-color 0.12s, background 0.12s',
              }}
            >
              <span style={{ fontSize: fontSizes.md, fontWeight: 600, color: on ? colors.accent : colors.text }}>
                {card.label}
              </span>
              <span style={{ fontSize: fontSizes.xs, lineHeight: 1.4, color: colors.textDimmed, flex: 1 }}>
                {card.hint}
              </span>
            </div>
          )
        })}
      </div>

      {/* Row 2: the built-in quick custom view (full row, taller than presets). */}
      <div
        data-quick-custom-view=""
        onClick={() => {
          onSelectQuickCustom()
          setForm(null)
          setQuickOpen(!(activeCustom && quickOpen))
        }}
        style={{ ...fullViewCardStyle(activeCustom), marginBottom: 8 }}
      >
        <div style={{ flex: '1 1 auto', minWidth: 0 }}>
          <div style={{ fontSize: fontSizes.md, fontWeight: 600, color: activeCustom ? colors.accent : colors.text }}>
            {t('sidebar.workerSelector.custom.title')}
          </div>
          <div style={{ fontSize: fontSizes.xs, lineHeight: 1.4, color: colors.textDimmed, marginTop: 3 }}>
            {t('sidebar.workerSelector.custom.hint')}
          </div>
        </div>
      </div>

      {/* User saved views: same full-row taller cards, stacked below. */}
      {savedViews.map((v) => {
        const selected = activeSavedView?.id === v.id
        const summary = viewSummary(v)
        return (
          <div
            key={v.id}
            data-saved-view={v.id}
            className="btn-hover saved-view-row"
            onClick={() => {
              onApplyView(v)
              setQuickOpen(false)
              setForm(null)
            }}
            title={v.name}
            style={{ ...fullViewCardStyle(selected), marginBottom: 8 }}
          >
            <div style={{ flex: '1 1 auto', minWidth: 0 }}>
              <div style={{ fontSize: fontSizes.md, fontWeight: 600, color: selected ? colors.accent : colors.text, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                {v.name}
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: fontSizes.xs, lineHeight: 1.4, color: colors.textDimmed, marginTop: 3, overflow: 'hidden', whiteSpace: 'nowrap' }}>
                {summary.tags.length > 0 && (
                  <>
                    <span
                      title={summary.tags.map((tag) => '#' + tag).join(' ')}
                      style={{ color: colors.textDim, flexShrink: 0, maxWidth: '72%', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
                    >
                      {summary.tags.map((tag) => '#' + tag).join(' ')}
                    </span>
                    <span style={{ flexShrink: 0 }}>·</span>
                  </>
                )}
                <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {summary.rest}
                </span>
              </div>
            </div>
            <span
              role="button"
              aria-label={t('sidebar.workerSelector.savedViews.more')}
              title={t('sidebar.workerSelector.savedViews.more')}
              className={rowMenu?.view.id === v.id ? 'btn-hover is-active saved-view-menu-btn' : 'btn-hover saved-view-menu-btn'}
              onMouseDown={(e) => { e.preventDefault(); e.stopPropagation() }}
              onClick={(e) => {
                e.stopPropagation()
                const r = e.currentTarget.getBoundingClientRect()
                setRowMenu((prev) => prev?.view.id === v.id ? null : { x: r.left + r.width / 2, y: r.bottom, view: v })
              }}
              style={{
                flexShrink: 0, width: 24, height: 24, borderRadius: 4,
                display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                gap: 1.5, color: colors.textDim,
              }}
            >
              {[0, 1, 2].map((i) => (
                <span key={i} style={{ width: 2.5, height: 2.5, borderRadius: '50%', background: 'currentColor' }} />
              ))}
            </span>
          </div>
        )
      })}

      {/* Add button sits below the user-created views list. */}
      <div
        role="button"
        data-add-custom-view=""
        onClick={startNewView}
        className="btn-hover"
        style={{
          width: '100%', boxSizing: 'border-box', height: 32, marginBottom: 8,
          display: 'flex', alignItems: 'center', justifyContent: 'center',
          border: '1px dashed ' + colors.border, borderRadius: 4,
          color: colors.accent, fontSize: fontSizes.sm, cursor: 'pointer', userSelect: 'none',
        }}
      >
        {t('sidebar.workerSelector.savedViews.add')}
      </div>

      {/* Quick custom settings: live options, no save needed. */}
      {quickOpen && activeCustom && !form && (
        <div style={{ borderTop: '1px solid ' + colors.border, marginTop: 4, paddingTop: 12 }}>
          {renderFilterOptions(filter, mode, onFilterChange, onModeChange)}
          <div style={{ borderTop: '1px solid ' + colors.border, margin: '10px -12px -10px' }}>
            <span
              onClick={() => onFilterChange({ ...filter, query: '', tags: [], online: 'online' })}
              className="btn-hover"
              style={{
                display: 'block', width: '100%', boxSizing: 'border-box',
                textAlign: 'center', padding: '8px 12px',
                color: colors.textDim, fontSize: fontSizes.sm,
                cursor: 'pointer', userSelect: 'none',
              }}
            >
              {t('sidebar.workerSelector.view.reset')}
            </span>
          </div>
        </div>
      )}

      {/* New / edit form: name on top, options in the middle, actions at bottom. */}
      {form && (
        <div style={{ borderTop: '1px solid ' + colors.border, marginTop: 4, paddingTop: 12 }}>
          <input
            ref={draftNameRef}
            value={draftName}
            onChange={(e) => setDraftName(e.target.value)}
            onKeyDown={(e) => {
              e.stopPropagation()
              if (e.key === 'Enter') { e.preventDefault(); saveForm() }
              else if (e.key === 'Escape') { e.preventDefault(); setForm(null) }
            }}
            placeholder={t('sidebar.workerSelector.savedViews.namePlaceholder')}
            maxLength={40}
            className="niq-input"
            style={{
              width: '100%', boxSizing: 'border-box', padding: '6px 8px',
              background: colors.inputBg, border: '1px solid ' + colors.border,
              borderRadius: 4, color: colors.text, fontSize: fontSizes.sm, outline: 'none',
              marginBottom: 12,
            }}
          />
          {renderFilterOptions(draftFilter, draftMode, setDraftFilter, setDraftMode)}
          <div style={{ borderTop: '1px solid ' + colors.border, margin: '10px -12px 0', padding: '10px 12px 0', display: 'flex', alignItems: 'center', justifyContent: 'flex-end', gap: 10 }}>
            <span
              onClick={() => setForm(null)}
              className="btn-hover"
              style={{
                display: 'inline-flex', alignItems: 'center', cursor: 'pointer', userSelect: 'none',
                border: '1px solid transparent', borderRadius: 4, padding: '3px 12px',
                color: colors.textDim, fontSize: fontSizes.sm, lineHeight: '20px',
              }}
            >
              {t('sidebar.workerSelector.savedViews.cancel')}
            </span>
            <span
              onClick={saveForm}
              className={draftName.trim() ? 'btn-hover' : undefined}
              style={{
                display: 'inline-flex', alignItems: 'center',
                cursor: draftName.trim() ? 'pointer' : 'default', userSelect: 'none',
                border: '1px solid ' + (draftName.trim() ? colors.accent : colors.border),
                borderRadius: 4, padding: '3px 14px', lineHeight: '20px',
                color: draftName.trim() ? colors.accent : colors.textDimmed,
                fontSize: fontSizes.sm, opacity: draftName.trim() ? 1 : 0.6,
              }}
            >
              {t('sidebar.workerSelector.savedViews.saveConfirm')}
            </span>
          </div>
        </div>
      )}
    </div>,
    document.body,
    )}
    {rowMenu && (
      <PopupMenu
        x={rowMenu.x}
        y={rowMenu.y}
        zIndex={450}
        items={[
          { label: t('sidebar.workerSelector.savedViews.editText'), accent: true, onSelect: () => { const v = rowMenu.view; setRowMenu(null); startEditView(v) } },
          { label: t('sidebar.workerSelector.savedViews.deleteText'), onSelect: () => { const id = rowMenu.view.id; setRowMenu(null); onDeleteView(id) } },
        ]}
        onClose={() => setRowMenu(null)}
      />
    )}
  </>)
}
