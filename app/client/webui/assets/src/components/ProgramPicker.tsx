// ProgramPicker: the project's program registry as a filtered, checkable
// list. Shared by the create-unit dialog (seeding a new reason worker) and the
// worker detail's Programs tab (attaching to a live one), so both read the
// same catalogue the same way.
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
  // Height of the scrolling list box (resizable by its bottom edge).
  height?: number
}

export default function ProgramPicker({
  programs, loading = false, selected, onToggle, filter, onFilterChange,
  mounted, mountedTitle, height = 260,
}: ProgramPickerProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const hint = { color: colors.textDimmed, fontSize: fontSizes.sm, lineHeight: 1.5 }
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
            borderColor: '#fff',
            borderWidth: '0 2px 2px 0',
            transform: 'rotate(45deg)',
            marginTop: -1,
          }}
        />
      )}
    </span>
  )
  if (loading) return <div style={hint}>{t('unit.create.programs.loading')}</div>
  if (programs.length === 0) return <div style={hint}>{t('unit.create.programs.empty')}</div>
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
        style={{
          border: '1px solid ' + colors.border,
          borderRadius: 4,
          height,
          minHeight: 160,
          maxHeight: 520,
          overflowY: 'auto',
          resize: 'vertical',
        }}
      >
        {programs.filter((p) => filter === 'all' || p.content_type === filter).map((p) => {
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
    </>
  )
}
