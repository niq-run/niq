import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import {useTheme, fontSizes, POPUP_RADIUS } from '../theme'
import { useI18n } from '../i18n'
import type { WorkerFilter, WorkerSelectMode } from '../workerSelectorPrefs'
import TagFilterDropdown from './TagFilterDropdown'
import SegmentedControl from './SegmentedControl'
import type { WorkerGrouping, WorkerRowAux, WorkerSortMode } from '../workerSelectorPrefs'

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
  // Opens the expanded picker. It still owns the full list (including slept
  // workers), so the compact view menu keeps a door to it.
  onOpenPicker?: () => void
  onClose: () => void
}

// WorkerViewMenu is the sidebar's "view" popover: the single place that holds
// the selection mode and the filter rules. The inline worker list applies the
// same rules live, so this is a configurator, not a second picker.
export default function WorkerViewMenu({ anchor, filter, onFilterChange, mode, onModeChange, tags, onOpenPicker, onClose }: WorkerViewMenuProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const panelRef = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number; width: number } | null>(null)

  // The expanded "more options" fold (mode, tag grouping, connection, tags).
  // The two big cards above are the shortcuts; everything else lives in here.
  const [more, setMore] = useState(false)
  // The fold's text button brightens on hover, like the create dialogs'
  // advanced-options line — no background band.
  const [moreHover, setMoreHover] = useState(false)
  // The grouping currently in force, and the two shortcuts onto it.
  const grouping: WorkerGrouping = filter.groupBy ?? 'none'
  const sortBy: WorkerSortMode = filter.sortBy === 'active' ? 'active' : 'manual'
  const rowAux: WorkerRowAux = filter.rowAux === 'id' || filter.rowAux === 'active' ? filter.rowAux : 'none'
  const bigCards: { value: WorkerGrouping; label: string; hint: string }[] = [
    { value: 'workspace', label: t('sidebar.workerSelector.big.workspace'), hint: t('sidebar.workerSelector.big.workspaceHint') },
    { value: 'none', label: t('sidebar.workerSelector.big.resident'), hint: t('sidebar.workerSelector.big.residentHint') },
  ]

  // The panel's width follows its content instead of a fixed English-sized
  // number: the widest segmented row (whose labels are the long ones, and whose
  // length differs by language) sets it, with a floor for the two mode cards and
  // a cap so the long hint lines still wrap rather than run off screen.
  //
  // The segmented rows are `fill`, so their children are stretched to whatever
  // width the panel has and report that, not their natural size. Measuring
  // therefore flips the list to max-content for one synchronous read (before
  // paint) and puts the inline styles back exactly as React set them.
  const contentWidth = (el: HTMLElement): number => {
    let widest = 0
    el.querySelectorAll<HTMLElement>('[role="tablist"]').forEach((list) => {
      const prevWidth = list.style.width
      const kids = Array.from(list.children) as HTMLElement[]
      const prevFlex = kids.map((k) => k.style.flex)
      list.style.width = 'max-content'
      kids.forEach((k) => { k.style.flex = 'none' })
      // Segments share the row equally (flex 1 1 0), so the row needs room for
      // the LONGEST label in every slot, not just their sum: the total can fit
      // while one long label is still clipped.
      let longest = 0
      kids.forEach((k) => { longest = Math.max(longest, k.getBoundingClientRect().width) })
      const needed = kids.length > 0 ? Math.ceil(longest) * kids.length - (kids.length - 1) : 0
      list.style.width = prevWidth
      kids.forEach((k, i) => { k.style.flex = prevFlex[i] })
      if (needed > widest) widest = needed
    })
    return widest
  }

  // Position after mount: centre the panel on the trigger, then clamp it into
  // the viewport. The panel is rendered through a portal because the sidebar's
  // options area clips overflow; it stays hidden until the first measurement so
  // it never flashes at the raw point or at a wrong width.
  useLayoutEffect(() => {
    const el = panelRef.current
    if (!el) return
    const margin = 8
    const maxWidth = Math.max(220, window.innerWidth - margin * 2)
    // 30 = the panel's horizontal padding (12 + 12), its border, and a few
    // pixels of slack so subpixel rounding never clips the widest segment.
    const width = Math.min(470, maxWidth, Math.max(260, Math.ceil(contentWidth(el)) + 30))
    el.style.width = width + 'px'
    const rect = el.getBoundingClientRect()
    const h = rect.height
    const spaceBelow = window.innerHeight - anchor.bottom - margin
    const spaceAbove = anchor.top - margin
    let top = anchor.bottom + 6
    if (spaceBelow < h && spaceAbove > spaceBelow) {
      top = Math.max(margin, Math.min(anchor.top - h - 6, window.innerHeight - h - margin))
    }
    let left = anchor.left + anchor.width / 2 - width / 2
    left = Math.max(margin, Math.min(left, window.innerWidth - width - margin))
    setPos({ left, top, width })
    // `more` changes the content and `t` the labels: re-measure after either.
  }, [anchor, more, t])

  // Close on outside click (capture phase, matching the picker dropdowns) and
  // on Escape. A click on the trigger itself is ignored so the trigger's own
  // toggle can close the menu instead of reopening it.
  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      const target = e.target as Element | null
      if (target?.closest?.('[data-worker-view-trigger]')) return
      if (panelRef.current && !panelRef.current.contains(target as Node)) onClose()
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('click', onClick, true)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('click', onClick, true)
      window.removeEventListener('keydown', onKey)
    }
  }, [onClose])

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
        left: pos?.left ?? 0,
        top: pos?.top ?? 0,
        width: pos?.width ?? 260,
        boxSizing: 'border-box',
        visibility: pos ? 'visible' : 'hidden',
        zIndex: 400,
        background: colors.overlayBg,
        border: '1px solid ' + colors.border,
        borderRadius: POPUP_RADIUS,
        boxShadow: '0 8px 28px rgba(0,0,0,0.42)',
        padding: '12px 12px 10px',
      }}
    >
      <div style={{ color: colors.text, fontSize: fontSizes.md, fontWeight: 600, marginBottom: 10 }}>
        {t('sidebar.workerSelector.view')}
      </div>

      {/* The two ways to read the project, as big shortcut cards. Each one
          states what it is for while it is hovered or current, so picking a
          mode never needs a leap of imagination. */}
      <div style={{ display: 'flex', gap: 8, marginBottom: 12 }}>
        {bigCards.map((card) => {
          const on = grouping === card.value
          return (
            <div
              key={card.value}
              onClick={() => onFilterChange({ ...filter, groupBy: card.value })}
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

      {/* Everything else, folded away: the big cards are the everyday choice,
          the rest is configuration. */}
      <div
        onClick={() => setMore((v) => !v)}
        onMouseEnter={() => setMoreHover(true)}
        onMouseLeave={() => setMoreHover(false)}
        style={{
          cursor: 'pointer', userSelect: 'none',
          display: 'flex', alignItems: 'center', gap: 6,
          padding: '2px 0', fontSize: fontSizes.sm,
          color: moreHover ? colors.accent : colors.textDim,
          transition: 'color 0.12s',
        }}
      >
        {more ? t('sidebar.workerSelector.more.collapse') : t('sidebar.workerSelector.more')}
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

          <div style={{ borderTop: '1px solid ' + colors.border, margin: '8px -12px 0', padding: '8px 12px 0', display: 'flex', alignItems: 'center', gap: 10 }}>
            {onOpenPicker && (
              <span
                onClick={onOpenPicker}
                className="btn-hover"
                style={{ cursor: 'pointer', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
              >
                {t('sidebar.workerSelector.view.openPicker')}
              </span>
            )}
            <span style={{ flex: 1 }} />
            <span
              onClick={() => onFilterChange({ ...filter, query: '', tags: [], online: 'online' })}
              className="btn-hover"
              style={{ cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none' }}
            >
              {t('sidebar.workerSelector.view.reset')}
            </span>
          </div>
        </div>
      )}
    </div>,
    document.body,
  )
}
