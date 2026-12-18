// ProgramPicker: the project's program registry as a filtered, checkable
// list. Shared by the create-unit dialog (seeding a new reason worker) and the
// worker detail's Programs tab (attaching to a live one), so both read the
// same catalogue the same way.
//
// The list box sizes itself to its content between a floor and a ceiling (the
// same rule as the workspace picker): one line at the minimum when empty,
// growing row by row up to the cap, scrolling past it, and still resizable by
// its bottom edge for a taller look.
import { useLayoutEffect, useRef, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import ChoicePills from './ChoicePills'
import type { ProgramInfo } from '../types'

export type ProgramFilter = 'all' | 'instruction' | 'playbook'

interface ProgramPickerProps {
  programs: ProgramInfo[]
  loading?: boolean
  // Checked names.
  selected: Set<string>
  onToggle: (name: string) => void
  filter: ProgramFilter
  onFilterChange: (f: ProgramFilter) => void
  // Rows already in place: shown checked and inert (the detail tab's mounted
  // set). `mountedTitle` is their hover hint.
  mounted?: Set<string>
  mountedTitle?: (p: ProgramInfo) => string
  // Preferred (maximum) height of the list box. The box hugs its content up
  // to this cap and scrolls beyond it; the user can still drag it taller.
  height?: number
  // Minimum height kept even when empty or holding a single row.
  minHeight?: number
  // Hard ceiling for the manual resize, above the preferred height.
  maxHeight?: number
}

export default function ProgramPicker({
  programs, loading = false, selected, onToggle, filter, onFilterChange,
  mounted, mountedTitle, height = 260, minHeight = 48, maxHeight = 520,
}: ProgramPickerProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const hint = { color: colors.textDimmed, fontSize: fontSizes.sm, lineHeight: 1.5 }
  // The rows' natural height, measured from the rendered list, so the box
  // grows row by row instead of jumping straight to the cap.
  const listRef = useRef<HTMLDivElement>(null)
  const boxRef = useRef<HTMLDivElement>(null)
  const [contentHeight, setContentHeight] = useState(0)
  // A manual drag of the bottom edge outranks the fitted height until the
  // next content change.
  const [manualHeight, setManualHeight] = useState<number | null>(null)
  const list = programs.filter((p) => filter === 'all' || p.content_type === filter)
  const empty = !loading && list.length === 0
  useLayoutEffect(() => {
    if (empty) { setContentHeight(0); return }
    const el = listRef.current
    if (!el) return
    const measure = () => setContentHeight(el.scrollHeight)
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    for (const child of Array.from(el.children)) ro.observe(child)
    ro.observe(el)
    return () => ro.disconnect()
    // list.length: a filter change or a load swaps the rows.
  }, [empty, list.length, loading])
  const cap = Math.max(height, minHeight)
  const fittedHeight = Math.min(cap, Math.max(minHeight, empty || loading ? minHeight : contentHeight + 2))
  const boxHeight = manualHeight ?? fittedHeight
  const onResizeEnd = () => {
    const h = boxRef.current?.offsetHeight
    if (h && Math.abs(h - fittedHeight) > 2) setManualHeight(h)
    else setManualHeight(null)
  }
  const check = (active: boolean) => (
    <span
      aria-hidden="true"
      style={{
        flexShrink: 0,
        width: 14,
        height: 14,
        marginTop: 2,
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        borderRadius: 4,
        border: '1px solid ' + (active ? colors.accent : colors.border),
        background: active ? colors.accent : 'transparent',
      }}
    >
      {active && (
        <span
          style={{
            display: 'inline-block',
            width: 4,
            height: 8,
            borderStyle: 'solid',
            borderColor: colors.onAccent,
            borderWidth: '0 2px 2px 0',
            transform: 'rotate(45deg)',
            marginTop: -1,
          }}
        />
      )}
    </span>
  )
  return (
    <>
      {/* Filter by kind: instructions are prompt bodies, playbooks are
          reference material. */}
      <ChoicePills
        value={filter}
        onChange={onFilterChange}
        options={[
          { value: 'all', label: t('unit.create.programs.filter.all') },
          { value: 'instruction', label: t('unit.create.programs.filter.instruction') },
          { value: 'playbook', label: t('unit.create.programs.filter.playbook') },
        ]}
        style={{ marginBottom: 8 }}
      />
      <div
        ref={boxRef}
        role="group"
        aria-label={t('unit.create.programs')}
        data-program-picker=""
        onMouseUp={onResizeEnd}
        style={{
          border: '1px solid ' + colors.border,
          borderRadius: 4,
          height: boxHeight,
          minHeight,
          maxHeight: Math.max(cap, maxHeight),
          overflowY: 'auto',
          resize: 'vertical',
          boxSizing: 'border-box',
        }}
      >
        {(loading || empty) && (
          <div style={{ ...hint, padding: '12px 10px' }}>
            {loading ? t('unit.create.programs.loading') : t('unit.create.programs.empty')}
          </div>
        )}
        <div ref={listRef}>
        {list.map((p) => {
          const isMounted = mounted?.has(p.name) ?? false
          const on = isMounted || selected.has(p.name)
          return (
            <div
              key={p.name}
              onClick={() => { if (!isMounted) onToggle(p.name) }}
              title={isMounted ? mountedTitle?.(p) : undefined}
              style={{
                display: 'flex', alignItems: 'flex-start', gap: 8, padding: '7px 10px',
                cursor: isMounted ? 'default' : 'pointer',
                opacity: isMounted ? 0.55 : 1,
                background: on && !isMounted ? colors.bg : undefined,
              }}
            >
              {check(on)}
              <span style={{ minWidth: 0 }}>
                <span style={{ color: colors.text, fontSize: fontSizes.base }}>{p.name}</span>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginLeft: 6 }}>
                  {p.content_type === 'instruction' ? t('programs.contentType.instruction') : p.content_type === 'playbook' ? t('programs.contentType.playbook') : p.content_type}
                </span>
                {p.description && (
                  <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, lineHeight: 1.5 }}>{p.description}</div>
                )}
              </span>
            </div>
          )
        })}
        </div>
      </div>
    </>
  )
}
