import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS } from '../../theme'
import { useI18n } from '../../i18n'
import { workerFiltersEqual, type WorkerFilter, type WorkerSelectMode, type SavedWorkerView } from '../../workerSelectorPrefs'
import TagFilterDropdown from '../ui/TagFilterDropdown'
import SegmentedControl from '../ui/SegmentedControl'
import type { WorkerGrouping, WorkerRowAux, WorkerSortMode } from '../../workerSelectorPrefs'

interface WorkerViewMenuProps {
  // The trigger's viewport rect; the panel is anchored to it and flips above
  // when there is not enough room below.
  anchor: DOMRect
  filter: WorkerFilter
  onFilterChange: (filter: WorkerFilter) => void
  mode: WorkerSelectMode
  onModeChange: (mode: WorkerSelectMode) => void
  // All distinct tags in the current selectable set.
  tags: string[]
  // Named snapshots of the filter + mode, persisted by the sidebar.
  savedViews: SavedWorkerView[]
  selectedSavedViewId: string | null
  selectedPreset: WorkerGrouping | null
  onSelectPreset: (grouping: WorkerGrouping) => void
  onSaveView: (name: string) => void
  // Overwrite the chosen saved view with the current filter/mode.
  onUpdateView: (id: string) => void
  onApplyView: (view: SavedWorkerView) => void
  onDeleteView: (id: string) => void
  onClose: () => void
}

// WorkerViewMenu is the sidebar's "view" popover: the single place that holds
// the selection mode and the filter rules. The inline worker list applies the
// same rules live, so this is a configurator, not a second picker.
export default function WorkerViewMenu({ anchor, filter, onFilterChange, mode, onModeChange, tags, savedViews, selectedSavedViewId, selectedPreset, onSelectPreset, onSaveView, onUpdateView, onApplyView, onDeleteView, onClose }: WorkerViewMenuProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const panelRef = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number; width: number }>({ left: 0, top: 0, width: 260 })

  // The expanded "more options" fold (mode, tag grouping, connection, tags).
  // The two big cards above are the shortcuts; everything else lives in here.
  const [more, setMore] = useState(false)
  // The fold's text button brightens on hover, like the create dialogs'
  // advanced-options line — no background band.
  const [moreHover, setMoreHover] = useState(false)
  // Saving the current filter/mode as a named view lives at the bottom of the
  // folded options.
  const [savingView, setSavingView] = useState(false)
  const [updatingView, setUpdatingView] = useState(false)
  const [viewName, setViewName] = useState('')
  // Brief inline confirmation after a view is saved or updated.
  const [saveNotice, setSaveNotice] = useState<'saved' | 'updated' | null>(null)
  const saveNoticeTimer = useRef(0)
  const showSaveNotice = (kind: 'saved' | 'updated') => {
    setSaveNotice(kind)
    window.clearTimeout(saveNoticeTimer.current)
    saveNoticeTimer.current = window.setTimeout(() => setSaveNotice(null), 2000)
  }
  useEffect(() => () => window.clearTimeout(saveNoticeTimer.current), [])
  const viewNameRef = useRef<HTMLInputElement>(null)
  // Every view in the popover (the two presets and the saved views) is one
  // mutually exclusive choice. An explicit selection survives later option
  // tweaks as a dirty copy; with no explicit selection, fall back to whatever
  // matches the current filter/mode.
  const matchingSavedView = savedViews.find((v) => v.mode === mode && workerFiltersEqual(v.filter, filter))
  const selectedSavedView = savedViews.find((v) => v.id === selectedSavedViewId)
  const activeSavedView = selectedSavedView ?? (selectedPreset ? undefined : matchingSavedView)
  const grouping: WorkerGrouping = filter.groupBy ?? 'none'
  const fallbackPreset: WorkerGrouping | null = grouping === 'workspace' || grouping === 'none' ? grouping : null
  const activePreset: WorkerGrouping | null = activeSavedView ? null : (selectedPreset ?? fallbackPreset)
  useEffect(() => {
    if (!savingView) return
    const id = window.setTimeout(() => {
      viewNameRef.current?.focus()
      viewNameRef.current?.select()
    }, 0)
    return () => window.clearTimeout(id)
  }, [savingView])
  const submitViewSave = () => {
    const name = viewName.trim()
    if (!name) return
    onSaveView(name)
    showSaveNotice('saved')
    setSavingView(false)
    setViewName('')
  }
  // The grouping currently in force, and the two shortcuts onto it.
  const sortBy: WorkerSortMode = filter.sortBy === 'active' ? 'active' : 'manual'
  const rowAux: WorkerRowAux = filter.rowAux === 'id' || filter.rowAux === 'active' ? filter.rowAux : 'none'
  const bigCards: { value: WorkerGrouping; label: string; hint: string }[] = [
    { value: 'workspace', label: t('sidebar.workerSelector.big.workspace'), hint: t('sidebar.workerSelector.big.workspaceHint') },
    { value: 'none', label: t('sidebar.workerSelector.big.resident'), hint: t('sidebar.workerSelector.big.residentHint') },
  ]

  // Position after mount: right-align the panel with the trigger, then clamp it
  // into the viewport. The panel is rendered through a portal because the
  // sidebar's options area clips overflow.
  useLayoutEffect(() => {
    const margin = 8
    // Wide enough for the three grouping pills on one line, and for the two
    // mode cards' hints to wrap to a couple of lines rather than a tall column
    // (English needs noticeably more room than Chinese here).
    const width = Math.min(470, Math.max(320, anchor.width + 240), window.innerWidth - margin * 2)
    const h = 340
    const spaceBelow = window.innerHeight - anchor.bottom - margin
    const spaceAbove = anchor.top - margin
    let top = anchor.bottom + 6
    if (spaceBelow < h && spaceAbove > spaceBelow) top = Math.max(margin, anchor.top - h - 6)
    // Centre the panel on the trigger, then clamp it into the viewport.
    let left = anchor.left + anchor.width / 2 - width / 2
    left = Math.max(margin, Math.min(left, window.innerWidth - width - margin))
    setPos({ left, top, width })
  }, [anchor])

  // Close on outside click (capture phase, matching the picker dropdowns) and
  // on Escape. A click on the trigger itself is ignored so the trigger's own
  // toggle can close the menu instead of reopening it.
  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      const target = e.target as Element | null
      if (target?.closest?.('[data-worker-view-trigger]')) return
      if (panelRef.current && panelRef.current.contains(target as Node)) return
      // A Dropdown opened from inside this popover portals its panel to the
      // body, so the click target is DOM-outside the view popover even though
      // it belongs to a control inside it (the tag filter). Match the portaled
      // panel back to its trigger by id instead of dismissing the popover.
      const dropdownPanel = target?.closest?.('[data-dropdown-panel]') as HTMLElement | null
      const dropdownId = dropdownPanel?.getAttribute('data-dropdown-panel')
      if (dropdownId && panelRef.current?.querySelector(`[data-dropdown-id="${CSS.escape(dropdownId)}"]`)) return
      onClose()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      if (savingView) { setSavingView(false); setViewName(''); return }
      if (updatingView) { setUpdatingView(false); return }
      onClose()
    }
    window.addEventListener('click', onClick, true)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('click', onClick, true)
      window.removeEventListener('keydown', onKey)
    }
  }, [onClose, savingView, updatingView])

  const sectionLabel: CSSProperties = {
    display: 'block',
    fontSize: fontSizes.xs,
    color: colors.textDimmed,
    marginBottom: 5,
  }

  const toggleTag = (tag: string) => {
    const next = filter.tags.includes(tag) ? filter.tags.filter(x => x !== tag) : [...filter.tags, tag]
    onFilterChange({ ...filter, tags: next })
  }

  return createPortal(
    <div
      ref={panelRef}
      // Marks this panel as a floating layer, so a dropdown opened inside it
      // (the tag filter) anchors to the panel instead of the whole window.
      data-popover=""
      onClick={(e) => e.stopPropagation()}
      style={{
        position: 'fixed',
        left: pos.left,
        top: pos.top,
        width: pos.width,
        zIndex: 400,
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS,
        boxShadow: 'var(--niq-popup-shadow)',
        padding: '12px 12px 10px',
      }}
    >
      <div style={{ color: colors.text, fontSize: fontSizes.md, fontWeight: 600, marginBottom: 10 }}>
        {t('sidebar.workerSelector.presets')}
      </div>

      {/* The two ways to read the project, as big shortcut cards. Each one
          states what it is for while it is hovered or current, so picking a
          mode never needs a leap of imagination. Custom saved views are the
          same kind of option bundle, so they sit right below the built-in
          presets with no extra section heading. */}
      <div style={{ display: 'flex', gap: 8, marginBottom: savedViews.length > 0 ? 8 : 12 }}>
        {bigCards.map((card) => {
          const on = activePreset === card.value
          return (
            <div
              key={card.value}
              data-preset-view={card.value}
              onClick={() => onSelectPreset(card.value)}
              style={{
                flex: '1 1 0', minWidth: 0, boxSizing: 'border-box',
                minHeight: 78, padding: '10px 10px',
                display: 'flex', flexDirection: 'column', gap: 4,
                cursor: 'pointer', userSelect: 'none',
                border: '1px solid ' + (on ? colors.accent : colors.border),
                borderRadius: 4,
                // The same two surfaces as the segmented rows below: an
                // unselected card is the chip track, the chosen one is the
                // deeper "pressed in" tone.
                background: on ? colors.selectedBg : colors.trackBg,
                transition: 'border-color 0.12s, background 0.12s',
              }}
            >
              <span style={{ fontSize: fontSizes.md, fontWeight: 600, color: on ? colors.accent : colors.text }}>
                {card.label}
              </span>
              {/* The scenario is always spelled out: choosing a mode should not
                  require hovering each card to compare them. */}
              <span style={{ fontSize: fontSizes.xs, lineHeight: 1.4, color: colors.textDimmed, flex: 1 }}>
                {card.hint}
              </span>
            </div>
          )
        })}
      </div>

      {savedViews.length > 0 && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, marginBottom: 12, maxHeight: 190, overflowY: 'auto' }}>
          {savedViews.map((v) => {
            const selected = activeSavedView?.id === v.id
            return (
              <div
                key={v.id}
                data-saved-view={v.id}
                className={selected ? 'btn-hover is-active' : 'btn-hover'}
                onClick={() => onApplyView(v)}
                title={v.name}
                style={{
                  display: 'flex', alignItems: 'center', gap: 8,
                  padding: '6px 8px', cursor: 'pointer', userSelect: 'none',
                  border: '1px solid ' + (selected ? colors.accent : colors.border),
                  borderRadius: 4,
                  background: selected ? colors.selectedBg : colors.trackBg,
                  fontSize: fontSizes.sm, color: selected ? colors.accent : colors.text,
                }}
              >
                <span style={{ flex: '1 1 auto', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {v.name}
                </span>
                <span
                  role="button"
                  aria-label={t('sidebar.workerSelector.savedViews.delete')}
                  title={t('sidebar.workerSelector.savedViews.delete')}
                  className="btn-hover"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={(e) => { e.stopPropagation(); onDeleteView(v.id) }}
                  style={{
                    flexShrink: 0, width: 18, height: 18, borderRadius: 4,
                    display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                    color: colors.textDimmed, cursor: 'pointer', fontSize: fontSizes.sm,
                  }}
                >
                  {'\u2715'}
                </span>
              </div>
            )
          })}
        </div>
      )}

      {/* Same-level section heading as the view list above; folded by default
          with an arrow, and the reset action only shows once it is expanded. */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
        <div
          role="button"
          aria-expanded={more}
          onClick={() => setMore((v) => !v)}
          onMouseEnter={() => setMoreHover(true)}
          onMouseLeave={() => setMoreHover(false)}
          style={{
            cursor: 'pointer', userSelect: 'none',
            display: 'flex', alignItems: 'center', gap: 6,
            padding: '2px 0', fontSize: fontSizes.md, fontWeight: 600,
            color: moreHover ? colors.accent : colors.text,
            transition: 'color 0.12s',
            flex: 1, minWidth: 0,
          }}
        >
          <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {t('sidebar.workerSelector.more')}
          </span>
          {/* Light polyline chevron, matching the other fold affordances. */}
          <svg
            aria-hidden
            width="12" height="12" viewBox="0 0 12 12" fill="none"
            style={{
              flexShrink: 0, color: colors.textDimmed,
              transform: more ? 'rotate(90deg)' : 'none',
              transition: 'transform 0.12s',
            }}
          >
            <path
              d="M4.5 2.5 8 6l-3.5 3.5"
              stroke="currentColor"
              strokeWidth="1.4"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        </div>
        {more && (
          <span
            onClick={(e) => {
              e.stopPropagation()
              onFilterChange({ ...filter, query: '', tags: [], online: 'online' })
            }}
            className="text-action"
            style={{ color: colors.textDim, fontSize: fontSizes.sm, flexShrink: 0 }}
          >
            {t('sidebar.workerSelector.view.reset')}
          </span>
        )}
      </div>

      {more && (
        <div style={{ marginTop: 8 }}>
          {/* Selection mode. */}
          <div style={{ marginBottom: 12 }}>
            <label style={sectionLabel}>{t('sidebar.workerSelector.mode.label')}</label>
            <SegmentedControl
              ariaLabel={t('sidebar.workerSelector.mode.label')}
              fill
              value={mode}
              onChange={onModeChange}
              options={[
                { value: 'single', label: t('sidebar.workerSelector.mode.single') },
                { value: 'multi', label: t('sidebar.workerSelector.mode.multi') },
              ]}
            />
          </div>

          {/* Row grouping, including the tag mode the cards do not cover. */}
          <div style={{ marginBottom: 12 }}>
            <label style={sectionLabel}>{t('sidebar.workerSelector.groupBy.label')}</label>
            <SegmentedControl
              ariaLabel={t('sidebar.workerSelector.groupBy.label')}
              fill
              value={grouping}
              onChange={(value) => onFilterChange({ ...filter, groupBy: value })}
              options={[
                { value: 'none', label: t('sidebar.workerSelector.groupBy.flat') },
                { value: 'workspace', label: t('sidebar.workerSelector.groupBy.workspace') },
                { value: 'tag', label: t('sidebar.workerSelector.groupBy.tag') },
              ]}
            />
            {grouping === 'tag' && (
              <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginTop: 5 }}>
                {t('sidebar.workerSelector.groupBy.tagHint')}
              </div>
            )}
          </div>

          {/* Row ordering: the persisted drag order, or last_active_at from the
              server (most recent first). A display option, not a filter. */}
          <div style={{ marginBottom: 12 }}>
            <label style={sectionLabel}>{t('sidebar.workerSelector.sort.label')}</label>
            <SegmentedControl
              ariaLabel={t('sidebar.workerSelector.sort.label')}
              fill
              value={sortBy}
              onChange={(value) => onFilterChange({ ...filter, sortBy: value })}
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

          {/* The trailing auxiliary slot: nothing, the worker id, or the
              relative last-active age. A display option, not a filter. */}
          <div style={{ marginBottom: 12 }}>
            <label style={sectionLabel}>{t('sidebar.workerSelector.aux.label')}</label>
            <SegmentedControl<WorkerRowAux>
              ariaLabel={t('sidebar.workerSelector.aux.label')}
              fill
              value={rowAux}
              onChange={(value) => onFilterChange({ ...filter, rowAux: value })}
              options={[
                { value: 'none', label: t('sidebar.workerSelector.aux.none') },
                { value: 'id', label: t('sidebar.workerSelector.aux.id') },
                { value: 'active', label: t('sidebar.workerSelector.aux.active') },
              ]}
            />
          </div>

          {/* Connection filter. */}
          <div style={{ marginBottom: 12 }}>
            <label style={sectionLabel}>{t('sidebar.workerSelector.online.label')}</label>
            <SegmentedControl
              ariaLabel={t('sidebar.workerSelector.online.label')}
              fill
              value={filter.online}
              onChange={(value) => onFilterChange({ ...filter, online: value })}
              options={[
                { value: '', label: t('workerPicker.online.all') },
                { value: 'online', label: t('worker.online') },
                { value: 'offline', label: t('worker.offline') },
              ]}
            />
          </div>

          {/* Tag filter (OR: a worker matches when it carries any selected tag). */}
          <div style={{ marginBottom: 10 }}>
            <label style={sectionLabel}>{t('sidebar.tagFilter.label')}</label>
            <TagFilterDropdown
              tags={tags}
              selected={filter.tags}
              onToggle={toggleTag}
              onClear={() => onFilterChange({ ...filter, tags: [] })}
            />
          </div>

          {updatingView ? (
            <div style={{
              borderTop: '1px solid ' + colors.border, margin: '8px -12px 0', padding: '8px 12px 0',
              display: 'flex', flexDirection: 'column', gap: 6,
            }}>
              <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>
                {t('sidebar.workerSelector.savedViews.updatePick')}
              </div>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 4, maxHeight: 150, overflowY: 'auto' }}>
                {savedViews.map((v) => (
                  <div
                    key={v.id}
                    data-update-view={v.id}
                    className="btn-hover"
                    onClick={() => { onUpdateView(v.id); setUpdatingView(false); showSaveNotice('updated') }}
                    title={v.name}
                    style={{
                      padding: '4px 8px', cursor: 'pointer', userSelect: 'none',
                      border: '1px solid ' + (activeSavedView?.id === v.id ? colors.accent : colors.border),
                      borderRadius: 4,
                      background: colors.trackBg,
                      fontSize: fontSizes.sm,
                      color: activeSavedView?.id === v.id ? colors.accent : colors.text,
                      overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                    }}
                  >
                    {v.name}
                  </div>
                ))}
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                <span style={{ flex: 1 }} />
                <span
                  onClick={() => setUpdatingView(false)}
                  className="text-action"
                  style={{ color: colors.textDim, fontSize: fontSizes.sm }}
                >
                  {t('sidebar.workerSelector.savedViews.cancel')}
                </span>
              </div>
            </div>
          ) : savingView ? (
            <div style={{
              borderTop: '1px solid ' + colors.border, margin: '8px -12px 0', padding: '8px 12px 0',
              display: 'flex', flexDirection: 'column', gap: 6,
            }}>
              <input
                ref={viewNameRef}
                value={viewName}
                onChange={(e) => setViewName(e.target.value)}
                onKeyDown={(e) => {
                  e.stopPropagation()
                  if (e.key === 'Enter') { e.preventDefault(); submitViewSave() }
                  else if (e.key === 'Escape') { e.preventDefault(); setSavingView(false); setViewName('') }
                }}
                placeholder={t('sidebar.workerSelector.savedViews.namePlaceholder')}
                maxLength={40}
                className="niq-input"
                style={{
                  width: '100%', boxSizing: 'border-box', padding: '5px 8px',
                  background: colors.inputBg, border: '1px solid ' + colors.border,
                  borderRadius: 4, color: colors.text, fontSize: fontSizes.sm, outline: 'none',
                }}
              />
              <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                <span
                  onClick={submitViewSave}
                  className="text-action"
                  style={{ color: viewName.trim() ? colors.accent : colors.textDimmed, fontSize: fontSizes.sm }}
                >
                  {t('sidebar.workerSelector.savedViews.saveConfirm')}
                </span>
                <span style={{ flex: 1 }} />
                <span
                  onClick={() => { setSavingView(false); setViewName('') }}
                  className="text-action"
                  style={{ color: colors.textDim, fontSize: fontSizes.sm }}
                >
                  {t('sidebar.workerSelector.savedViews.cancel')}
                </span>
              </div>
            </div>
          ) : (
            <div style={{ borderTop: '1px solid ' + colors.border, margin: '8px -12px 0', padding: '8px 12px 0', display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
              {savedViews.length > 0 && (
                <span
                  onClick={() => { setUpdatingView(true); setSavingView(false); setViewName(''); setSaveNotice(null) }}
                  className="text-action"
                  style={{ color: colors.accent, fontSize: fontSizes.sm }}
                >
                  {t('sidebar.workerSelector.savedViews.update')}
                </span>
              )}
              <span
                onClick={() => { setViewName(''); setSavingView(true); setUpdatingView(false); setSaveNotice(null) }}
                className="text-action"
                style={{ color: colors.accent, fontSize: fontSizes.sm }}
              >
                {activeSavedView
                  ? t('sidebar.workerSelector.savedViews.saveNew')
                  : t('sidebar.workerSelector.savedViews.save')}
              </span>
              {saveNotice && (
                <span
                  data-save-notice={saveNotice}
                  style={{ color: colors.accent, fontSize: fontSizes.sm }}
                >
                  {'✓'} {t(saveNotice === 'updated'
                    ? 'sidebar.workerSelector.savedViews.updated'
                    : 'sidebar.workerSelector.savedViews.saved')}
                </span>
              )}
            </div>
          )}
        </div>
      )}
    </div>,
    document.body,
  )
}
