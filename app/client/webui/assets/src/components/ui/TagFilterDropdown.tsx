import type { CSSProperties } from 'react'
import { useI18n } from '../../i18n'
import Dropdown from './Dropdown'

interface TagFilterDropdownProps {
  // Available tags to offer (checked against workers' tags in the caller).
  tags: string[]
  selected: string[]
  onToggle: (tag: string) => void
  onClear: () => void
  // Trigger metrics override, for a row whose other controls are shorter (the
  // worker picker's search box). The box still comes from Dropdown.
  triggerStyle?: CSSProperties
}

// TagFilterDropdown is the expanded worker picker's multi-select tag filter. It
// is the shared Dropdown in multi mode: the trigger reports the selection
// count, the panel keeps itself open while tags are toggled, and each row
// carries a checkbox. The panel is height-capped and scrolls, so a long tag
// list never makes the containing dialog grow unboundedly tall.
export default function TagFilterDropdown({ tags, selected, onToggle, onClear, triggerStyle }: TagFilterDropdownProps) {
  const { t } = useI18n()
  const active = selected.length > 0

  return (
    <Dropdown
      multiple
      options={tags.map((tag) => ({ value: tag, label: '#' + tag }))}
      values={selected}
      onToggle={onToggle}
      allowClear
      clearLabel={t('sidebar.tagFilter.clear')}
      onClear={onClear}
      title={active ? t('sidebar.tagFilter.tooltip.active') : t('sidebar.tagFilter.tooltip.idle')}
      size="compact"
      maxHeight={220}
      style={triggerStyle}
      renderTrigger={() => (
        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          {active
            ? `${t('sidebar.tagFilter.label')}: ${selected.length}`
            : t('sidebar.tagFilter.placeholder')}
        </span>
      )}
    />
  )
}
