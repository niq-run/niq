import type { CSSProperties } from 'react'
import Dropdown, { type DropdownSize } from './Dropdown'

interface SelectDropdownProps {
  value: string
  options: string[]
  placeholder: string
  onChange: (v: string) => void
  /** Optional custom rendering of each option (e.g. `#tag`). */
  render?: (o: string) => React.ReactNode
  /** Show a "clear" (placeholder) option at the top of the panel. Default true. */
  allowClear?: boolean
  /** A quiet label inside the trigger, before the value ("模板  default"). Use
   *  it when the chosen value alone does not say what is being chosen. */
  prefix?: string
  /** Panel width when it should differ from the trigger's. */
  panelWidth?: number
  /** Size the expanded panel to its widest option instead of the trigger. */
  panelFitContent?: boolean
  /** 'compact' (the default) is the small filter box; 'field' is a form field:
   *  full input height, page background. */
  size?: DropdownSize
  /** A filter box at the top of the panel (long lists: models, providers). */
  searchable?: boolean
  searchPlaceholder?: string
  /** Preferred panel height; it still shrinks to the room on its side. */
  maxHeight?: number
  /** Trigger metrics, for a row that sizes its controls together. */
  style?: CSSProperties
}

// SelectDropdown is the compact single-select used by the worker filters and
// the detail drawer's provider/model switcher. It is a thin spelling of the
// shared Dropdown so those call sites keep their string-array options; the
// trigger, the panel, the positioning and the row hover all come from there.
export default function SelectDropdown({
  value,
  options,
  placeholder,
  onChange,
  render,
  allowClear = true,
  prefix,
  panelWidth,
  panelFitContent,
  size = 'compact',
  searchable,
  searchPlaceholder,
  maxHeight,
  style,
}: SelectDropdownProps) {
  return (
    <Dropdown
      options={options}
      value={value}
      onChange={onChange}
      placeholder={placeholder}
      render={render}
      allowClear={allowClear}
      prefix={prefix}
      panelWidth={panelWidth}
      panelFitContent={panelFitContent}
      size={size}
      searchable={searchable}
      searchPlaceholder={searchPlaceholder}
      maxHeight={maxHeight}
      style={style}
    />
  )
}
