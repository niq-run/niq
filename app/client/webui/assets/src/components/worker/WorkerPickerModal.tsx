import { useState, useMemo, useRef, useEffect } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { isTalkPartnerType, isReasonFamilyType, isWorkerAsleep, canToggleWorkerSleep, type WorkerInfo, type WorkerDetailTab } from '../../types'
import TagFilterDropdown from '../ui/TagFilterDropdown'
import { COMPACT_CONTROL_H } from '../ui/Form'
import WorkerRowMenu from './WorkerRowMenu'
import ContextMenuSurface from '../ui/ContextMenuSurface'
import CheckBox from '../CheckBox'
import Modal from '../ui/Modal'
import { getPinnedWorkers, setPinnedWorker } from '../../pinnedWorkers'
import { suspendWorker, resumeWorker } from '../../services/api'
import { groupingTags, type WorkerFilter, type WorkerSelectMode } from '../../workerSelectorPrefs'
import { useMenuNavigation } from '../../keyboard/useMenuNavigation'
import MenuSearchInput from '../ui/MenuSearchInput'

interface WorkerPickerModalProps {
  title: string
  // Selectable workers, already filtered for the calling view (e.g. reason
  // workers only for the talk view), excluding archived ones.
  workers: WorkerInfo[]
  selected: Set<string>
  onToggle: (id: string) => void
  onClose: () => void
  // Clear the whole selection (→ "all"). Omit it (the talk input's recipient
  // picker) and no clear control is shown.
  onClear?: () => void
  isMobile: boolean
  // Optional right-click "mention" action: prefixes the talk input with an
  // @mention for the worker (let App's handleMention do it).
  onMention?: (id: string) => void
  // Optional right-click view entries (details / readme), matching the sidebar
  // row menu and the talk badge menu.
  onOpenDetail?: (id: string, tab?: WorkerDetailTab) => void

  // Optional controlled filter rules. The sidebar passes its persistent filter
  // here: this dialog becomes the rule configurator and the inline list applies
  // the same rules. Omit both for the old self-contained behaviour (the talk
  // input's recipient picker does that).
  filter?: WorkerFilter
  onFilterChange?: (filter: WorkerFilter) => void
  // Selection mode. When the sidebar supplies both, the dialog shows the same
  // single/multi toggle as the sidebar header, and single mode drops the
  // checkboxes in favour of a selected-row background. Omit for a multi-select
  // picker (the talk input's recipient picker).
  selectMode?: WorkerSelectMode
  onSelectModeChange?: (mode: WorkerSelectMode) => void
  // Refresh the caller's worker list after a sleep/wake lifecycle call, so the
  // rows re-derive from the new state instead of waiting for the next poll.
  onRefreshWorkers?: () => void
}

// A row in the modal's grouped list.
interface Row { kind: 'group' | 'worker'; key: string; group: string; w?: WorkerInfo }

// WorkerPickerModal is the expanded worker selector: a centered dialog with a
// search box, tag-grouped rows and per-row toggle. It is where you pick when
// the sidebar's inline checklist gets crowded — and the talk input's recipient
// chip reuses it for the same job, so the two pickers behave alike, except that
// the recipient picker mirrors its chips in a strip (see selectionStrip).
export default function WorkerPickerModal({ title, workers, selected, onToggle, onClose, onClear, isMobile, onMention, onOpenDetail, filter, onFilterChange, selectMode = 'multi', onSelectModeChange, onRefreshWorkers }: WorkerPickerModalProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  // Filter state. The sidebar supplies a persistent controlled filter (its
  // rules survive closing this dialog); other callers keep the local defaults.
  const controlled = filter && onFilterChange ? { filter, onChange: onFilterChange } : null
  const [localQuery, setLocalQuery] = useState('')
  const [localTags, setLocalTags] = useState<string[]>([])
  const [localOnline, setLocalOnline] = useState<'' | 'online' | 'offline'>('online')
  const query = controlled ? controlled.filter.query : localQuery
  const selectedTags = controlled ? controlled.filter.tags : localTags
  const onlineFilter = controlled ? controlled.filter.online : localOnline
  const setQuery = (next: string) =>
    controlled ? controlled.onChange({ ...controlled.filter, query: next }) : setLocalQuery(next)
  const setSelectedTags = (next: string[] | ((prev: string[]) => string[])) =>
    controlled
      ? controlled.onChange({
          ...controlled.filter,
          tags: typeof next === 'function' ? next(controlled.filter.tags) : next,
        })
      : setLocalTags(next)
  const setOnlineFilter = (next: '' | 'online' | 'offline') =>
    controlled ? controlled.onChange({ ...controlled.filter, online: next }) : setLocalOnline(next)
  // Group-by-tag is a display option (persisted with the sidebar's filter bag);
  // other callers (the talk input's recipient picker) keep a local default.
  const [localGroupByTag, setLocalGroupByTag] = useState(true)
  const groupByTag = controlled ? controlled.filter.groupByTag !== false : localGroupByTag
  const setGroupByTag = (next: boolean) =>
    controlled ? controlled.onChange({ ...controlled.filter, groupByTag: next }) : setLocalGroupByTag(next)
  // Hovered row key — the rows have no other hover feedback (they are a plain
  // click-to-toggle list), so track it to paint a row background like the
  // sidebar's view rows do.
  const [hoverKey, setHoverKey] = useState<string | null>(null)
  // Keyboard cursor over the worker rows (Ctrl+N/P or the arrows from the
  // search box, Enter to toggle): the list is long, and reaching for the mouse
  // to pick one is the wrong tax.
  const [activeId, setActiveId] = useState<string | null>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  // The search box takes focus as soon as the dialog opens (mobile too), so
  // typing filters the list immediately without an extra click.
  useEffect(() => {
    const id = window.setTimeout(() => inputRef.current?.focus({ preventScroll: true }), 0)
    return () => window.clearTimeout(id)
  }, [])
  // Bump-to-redraw for the persisted pin set (read fresh from storage).
  const [prefTick, setPrefTick] = useState(0)
  const pinnedIds = getPinnedWorkers()
  // Right-click menu position for the worker under the cursor, or null.
  const [menu, setMenu] = useState<{ id: string; x: number; y: number } | null>(null)
  const togglePinned = (id: string) => {
    setPinnedWorker(id, !pinnedIds.includes(id))
    setPrefTick(x => x + 1)
  }
  // 休眠 / 唤醒 suspends or resumes the worker through the host (the bus's
  // suspend / resume events), then refreshes the list: whether a row is
  // asleep comes from the worker's lifecycle state, not a local preference.
  const toggleSleep = async (id: string) => {
    const w = workers.find(x => x.id === id)
    if (!w || !canToggleWorkerSleep(w)) return
    try {
      if (isWorkerAsleep(w)) await resumeWorker(id)
      else await suspendWorker(id)
    } catch (e) {
      console.error(`[worker picker] worker ${id}: sleep toggle failed`, e)
    } finally {
      onRefreshWorkers?.()
    }
  }
  const openContext = (pos: { x: number; y: number }, id: string) => {
    setMenu({ id, x: pos.x, y: pos.y })
  }
  // Whether the worker under the right-click menu is a mentionable talk
  // partner (the menu then offers an @mention action).
  const menuMentionable = (() => {
    if (!menu) return false
    // Same rule as the sidebar's row menu: mention is a way to add an
    // addressee, so a fixed single target leaves no room for one.
    if (selectMode === 'single' && selected.size > 0) return false
    const w = workers.find(x => x.id === menu.id)
    return !!w && isTalkPartnerType(w.type)
  })()
  // Only reason-family workers have the detail panel's Context tab.
  const menuHasContext = (() => {
    if (!menu) return false
    const w = workers.find(x => x.id === menu.id)
    return !!w && isReasonFamilyType(w.type)
  })()
  const menuWorker = menu ? workers.find(x => x.id === menu.id) : undefined
  const menuAsleep = !!menuWorker && isWorkerAsleep(menuWorker)
  const menuCanSleep = !!menuWorker && canToggleWorkerSleep(menuWorker)

  // All distinct tags present across the selectable set (stable options for
  // the multi-select tag filter, independent of the current search query).
  const availableTags = useMemo(() => {
    const set = new Set<string>()
    for (const w of workers) for (const tag of w.tags || []) set.add(tag)
    return [...set].sort()
  }, [workers])

  const toggleTag = (tag: string) => {
    setSelectedTags(prev => prev.includes(tag) ? prev.filter(t => t !== tag) : [...prev, tag])
  }

  // Multi-select tag filter (OR: a worker is kept when it carries any selected
  // tag), then the free-text search on top of it.
  const tagMatched = selectedTags.length === 0
    ? workers
    : workers.filter(w => (w.tags || []).some(tag => selectedTags.includes(tag)))
  // Online-status filter ('' = all). A worker is offline only when online===false.
  // Asleep workers bypass it: they are offline because the host suspended them,
  // and the modal is where they surface in the final "已休眠" group to be woken.
  const onlineMatched = onlineFilter === ''
    ? tagMatched
    : tagMatched.filter(w => isWorkerAsleep(w) || (onlineFilter === 'online' ? w.online !== false : w.online === false))
  const q = query.trim().toLowerCase()
  const filtered = q
    ? onlineMatched.filter(w =>
        w.id.toLowerCase().includes(q) ||
        (w.label || '').toLowerCase().includes(q) ||
        (w.type || '').toLowerCase().includes(q) ||
        (w.description || '').toLowerCase().includes(q) ||
        (w.tags || []).some(tag => tag.toLowerCase().includes(q)))
    : onlineMatched

  // Build the grouped list: pinned, then per-tag groups of the awake workers,
  // then the asleep (suspended) workers in a final group — the parked ones stay
  // reachable so the row menu can wake them. Selected workers stay where they
  // belong — the tag strip above the list shows the picked set, so there is no
  // separate "selected" group of rows.
  const rows = useMemo((): Row[] => {
    const out: Row[] = []
    const isPinned = (w: WorkerInfo) => pinnedIds.includes(w.id)
    const isAsleep = (w: WorkerInfo) => isWorkerAsleep(w)
    // Flat mode: one run, no tag headers. Asleep workers still sink to the
    // bottom so parked ones stay out of the way; otherwise sorted by name.
    if (!groupByTag) {
      const flat = filtered.slice().sort((a, b) => {
        const sa = isAsleep(a) ? 1 : 0, sb = isAsleep(b) ? 1 : 0
        if (sa !== sb) return sa - sb
        return (a.label || a.id).localeCompare(b.label || b.id)
      })
      for (const w of flat) out.push({ kind: 'worker', key: w.id, group: '', w })
      return out
    }
    let lastGroup: string | null = null
    const emit = (g: string) => {
      if (g !== lastGroup) {
        out.push({ kind: 'group', key: '__grp_' + g, group: g })
        lastGroup = g
      }
    }
    const addTagged = (list: WorkerInfo[]) => {
      // The WebUI's own bookkeeping tags (the resident/temporary filing) are
      // skipped: they do not belong to the worker's taxonomy.
      const tagged = list.filter(w => groupingTags(w).length > 0)
        .slice().sort((a, b) => groupingTags(a)[0].localeCompare(groupingTags(b)[0]))
      const untagged = list.filter(w => groupingTags(w).length === 0)
      for (const w of tagged) {
        emit(groupingTags(w)[0].split('/')[0])
        out.push({ kind: 'worker', key: w.id, group: groupingTags(w)[0], w })
      }
      if (untagged.length) {
        emit(t('picker.group.untagged'))
        for (const w of untagged) {
          out.push({ kind: 'worker', key: w.id, group: t('picker.group.untagged'), w })
        }
      }
    }
    if (pinnedIds.length) {
      const pinned = filtered.filter(isPinned).slice()
        .sort((a, b) => pinnedIds.indexOf(a.id) - pinnedIds.indexOf(b.id))
      if (pinned.length) {
        out.push({ kind: 'group', key: '__grp_pinned', group: t('pinned.header') })
        lastGroup = t('pinned.header')
        for (const w of pinned) {
          out.push({ kind: 'worker', key: w.id, group: t('pinned.header'), w })
        }
      }
    }
    addTagged(filtered.filter(w => !isPinned(w) && !isAsleep(w)))
    const asleep = filtered.filter(isAsleep).slice()
      .sort((a, b) => (a.label || a.id).localeCompare(b.label || b.id))
    if (asleep.length) {
      emit(t('pinned.sleep.header'))
      for (const w of asleep) {
        out.push({ kind: 'worker', key: w.id, group: t('pinned.sleep.header'), w })
      }
    }
    return out
  }, [filtered, t, pinnedIds, prefTick, groupByTag])

  const checkedCount = workers.filter(w => selected.has(w.id)).length

  // Tag strip entries: the picked set shown as chips above the list, in the
  // caller's order, named with the display name (falling back to the raw id for
  // a worker this picker does not list — a typed @mention can name one that
  // isn't pickable here).
  const stripEntries = [...selected].map(id => {
    const w = workers.find(x => x.id === id)
    return { id, label: w ? (w.label || w.id) : id }
  })

  // A field on the dialog surface: the page-canvas tone (like the form inputs)
  // The modal rows share the menu navigation contract with dropdowns.
  const workerRows = rows.filter((r) => r.kind === 'worker' && r.w).map((r) => r.w!)
  const activeIndex = workerRows.findIndex((w) => w.id === activeId)
  const handleMenuKey = useMenuNavigation({
    count: workerRows.length,
    current: activeIndex,
    onCurrentChange: (i) => { const w = workerRows[i]; if (w) setActiveId(w.id) },
    getScroller: () => document.querySelector('[role="dialog"] [data-modal-body]') as HTMLElement | null,
    getRow: (i) => {
      const w = workerRows[i]
      return w ? document.querySelector<HTMLElement>(`[data-picker-worker="${CSS.escape(w.id)}"]`) : null
    },
  })

  return createPortal(
    <>
      <Modal
        onClose={onClose}
        title={title}
        headerExtra={(
          <>
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, flexShrink: 0 }}>
              {checkedCount}/{workers.length}
            </span>
            {onClear && checkedCount > 0 && (
              <span
                onClick={onClear}
                title={t('picker.clearSelection')}
                className="btn-hover"
                style={{ cursor: 'pointer', userSelect: 'none', color: colors.accent, fontSize: fontSizes.sm, flexShrink: 0, whiteSpace: 'nowrap' }}
              >
                {t('picker.clearSelection')}
              </span>
            )}
            {onSelectModeChange && (
              <span
                onClick={() => onSelectModeChange(selectMode === 'single' ? 'multi' : 'single')}
                title={selectMode === 'single'
                  ? t('sidebar.workerSelector.mode.toMulti')
                  : t('sidebar.workerSelector.mode.toSingle')}
                className="btn-hover"
                style={{ cursor: 'pointer', userSelect: 'none', display: 'inline-flex', alignItems: 'center', whiteSpace: 'nowrap', color: colors.textMuted, border: '1px solid ' + colors.border, borderRadius: 4, fontSize: fontSizes.sm, lineHeight: '18px', padding: '1px 7px' }}
              >
                {selectMode === 'single'
                  ? t('sidebar.workerSelector.mode.multi')
                  : t('sidebar.workerSelector.mode.single')}
              </span>
            )}
          </>
        )}
        subHeader={(
          <>
          {/* Full-bleed search band, then the filter controls below it. The
              search's horizontal padding lines its text up with the title and
              group headings (16px). */}
          <div style={{ background: colors.inputBg }}>
            <MenuSearchInput
              inputRef={inputRef}
              autoFocus
              value={query}
              onChange={setQuery}
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing || e.keyCode === 229) return
                if (handleMenuKey(e)) {
                  e.preventDefault()
                  return
                }
                if (e.key === 'Enter' && activeId) {
                  e.preventDefault()
                  // An asleep row is not a selectable target; its row menu wakes it.
                  const w = workers.find(x => x.id === activeId)
                  if (w && !isWorkerAsleep(w)) onToggle(activeId)
                }
              }}
              placeholder={t('workerPicker.search')}
              style={{ padding: '9px 16px', fontSize: fontSizes.base }}
            />
          </div>
          <div style={{ padding: '8px 16px 0' }}>
          {/* Tag filter and the group-by-tag toggle share one row. The tag
              dropdown sits before the toggle and shrinks to leave room. The
              toggle reads as a peer chip — an accent border + chip fill when
              on, muted when off. */}
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <div style={{ flex: '1 1 0', minWidth: 100, maxWidth: '46%' }}>
              <TagFilterDropdown
                tags={availableTags}
                selected={selectedTags}
                onToggle={toggleTag}
                onClear={() => setSelectedTags([])}
              />
            </div>
            <span
              onClick={() => setGroupByTag(!groupByTag)}
              className="btn-hover"
              title={t('workerPicker.groupByTag')}
              style={{
                flexShrink: 0,
                display: 'inline-flex', alignItems: 'center', gap: 5,
                height: COMPACT_CONTROL_H, boxSizing: 'border-box', padding: '0 8px',
                cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
                fontSize: fontSizes.sm,
                borderRadius: 4,
                border: '1px solid ' + (groupByTag ? colors.accent : colors.border),
                background: groupByTag ? colors.bg : undefined,
                color: groupByTag ? colors.accent : colors.textDim,
              }}
            >
              <CheckBox active={groupByTag} size={12} />
              {t('workerPicker.groupByTag')}
            </span>
          </div>
          {/* Third row: online-status filter, full width, each option 1/3. */}
          <div style={{ display: 'flex', gap: 6, marginTop: 8 }}>
            {([['', t('workerPicker.online.all')], ['online', t('worker.online')], ['offline', t('worker.offline')]] as ['' | 'online' | 'offline', string][]).map(([val, label]) => {
              const on = onlineFilter === val
              return (
                <span
                  key={val || 'all'}
                  onClick={() => setOnlineFilter(val)}
                  className="btn-hover"
                  style={{
                    flex: '1 1 0',
                    cursor: 'pointer', userSelect: 'none', textAlign: 'center',
                    fontSize: fontSizes.sm, lineHeight: '28px', whiteSpace: 'nowrap',
                    color: on ? colors.accent : colors.textDim,
                    border: '1px solid ' + (on ? colors.accent : colors.border),
                    borderRadius: 4,
                    background: on ? colors.bg : undefined,
                  }}
                >
                  {label}
                </span>
              )
            })}
          </div>
          {/* Selection strip: the picked workers as tokens, the same shape the
              talk input's collapsed chip uses. Clicking a token un-picks it;
              the rows below keep their own checkboxes for the same toggle. */}
          {stripEntries.length > 0 && (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, marginTop: 10 }}>
              {stripEntries.map(({ id, label }) => (
                <span
                  key={id}
                  onClick={() => onToggle(id)}
                  className="btn-hover"
                  title={t('picker.selected.remove')}
                  style={{
                    display: 'inline-flex', alignItems: 'center', gap: 2,
                    background: colors.bgChip, borderRadius: 4, padding: '2px 8px',
                    color: colors.text, fontSize: fontSizes.sm, lineHeight: '18px',
                    cursor: 'pointer', userSelect: 'none',
                  }}
                >
                  <span style={{ color: colors.textDimmed }}>@</span>{label}
                </span>
              ))}
            </div>
          )}
          </div>
          </>
        )}
        subHeaderStyle={{ padding: 0 }}
        width={560}
        maxHeight="82vh"
        zIndex={200}
        headerBorder
        bodyStyle={{ padding: '6px 0 8px' }}
        footer={(
          <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <span
              onClick={onClose}
              className="btn-hover"
              style={{ cursor: 'pointer', border: '1px solid ' + colors.accent, borderRadius: 4, padding: '4px 16px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
            >
              {t('wd.close')}
            </span>
          </div>
        )}
      >
          {rows.length === 0 && (
            <div style={{ padding: '24px 16px', textAlign: 'center', color: colors.textDimmed, fontSize: fontSizes.sm }}>
              {t('workerPicker.empty')}
            </div>
          )}
          {rows.map((row, i) => {
            if (row.kind === 'group') {
              return (
                <div
                  key={row.key}
                  style={{
                    padding: i === 0 ? '6px 16px 3px 16px' : '12px 16px 3px 16px',
                    marginTop: i === 0 ? 0 : 4,
                    // A hairline between groups: the headers are small caps in
                    // dim type, and without a rule the next group reads as more
                    // rows of the previous one.
                    borderTop: i === 0 ? undefined : '1px solid ' + colors.border,
                    fontSize: fontSizes.xs,
                    color: colors.textDimmed,
                    fontWeight: 600,
                    letterSpacing: '0.03em',
                    textTransform: 'uppercase',
                    userSelect: 'none',
                  }}
                >
                  {row.group}
                </div>
              )
            }
            const w = row.w!
            const isActive = selected.has(w.id)
            const isAsleep = isWorkerAsleep(w)
            const isCursor = activeId === w.id
            return (
              <ContextMenuSurface
                key={row.key}
                data-picker-worker={w.id}
                // An asleep row is parked, not selectable: wake it from its row menu.
                onClick={() => { if (!isAsleep) onToggle(w.id) }}
                onMouseEnter={() => setHoverKey(row.key)}
                onMouseLeave={() => setHoverKey(null)}
                onOpenMenu={(pos) => openContext(pos, w.id)}
                style={{
                  cursor: isAsleep ? 'default' : 'pointer',
                  display: 'flex',
                  // Centre the one line: the description now rides inline after
                  // the name, so each row is a single tall entry, not two lines.
                  alignItems: 'center',
                  gap: 10,
                  padding: '14px 14px',
                  // The dialog sits on bgLight, so the hover band steps one
                  // shade further out (bgLighter) to stay visible under it; a
                  // selected row keeps its chip colour.
                  background: isActive ? colors.bg : (hoverKey === row.key || isCursor) ? colors.bgLighter : undefined,
                  opacity: isAsleep ? 0.5 : 1,
                }}
              >
                {/* One selection style for both modes: the checkbox + chip
                    background is used whether single or multi, so a selected
                    row reads the same either way (no mode-specific accent bar). */}
                <CheckBox active={isActive} size={13} />
                <span style={{ display: 'flex', alignItems: 'baseline', gap: 8, flex: 1, minWidth: 0 }}>
                  {/* One line: the name, the id (when they differ — the name is
                      how you recognise a worker, the id is what the bus/logs
                      use), then the description inline after it. */}
                  <span title={w.id} style={{ color: isActive ? colors.accent : colors.text, fontSize: fontSizes.base, fontWeight: isActive ? 600 : 400, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', flexShrink: 0, maxWidth: '55%' }}>
                    {w.label || w.id}
                  </span>
                  {w.label && (
                    <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', flexShrink: 0, maxWidth: '30%' }}>
                      {w.id}
                    </span>
                  )}
                  {w.description && (
                    <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', flex: '1 1 auto', minWidth: 0 }}>
                      {w.description}
                    </span>
                  )}
                </span>
                <span style={{ flexShrink: 0, color: isAsleep || w.online === false ? colors.textDimmed : colors.toolCompleted, fontSize: fontSizes.sm }}>
                  {isAsleep ? t('pinned.sleep.header') : w.online === false ? t('worker.offline') : t('worker.online')}
                </span>
              </ContextMenuSurface>
            )
          })}
      </Modal>
      {menu && (
        <WorkerRowMenu
          x={menu.x}
          y={menu.y}
          pinned={pinnedIds.includes(menu.id)}
          asleep={menuAsleep}
          mentionable={menuMentionable}
          onMention={() => onMention?.(menu.id)}
          onDetail={onOpenDetail ? () => onOpenDetail(menu.id) : undefined}
          onReadme={onOpenDetail ? () => onOpenDetail(menu.id, 'readme') : undefined}
          onContext={onOpenDetail && menuHasContext ? () => onOpenDetail(menu.id, 'context') : undefined}
          onTogglePin={() => togglePinned(menu.id)}
          {...(menuCanSleep ? { onToggleSleep: () => { void toggleSleep(menu.id) } } : {})}
          onClose={() => setMenu(null)}
        />
      )}
    </>,
    document.body,
  )
}