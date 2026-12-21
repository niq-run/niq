// The one search field shared by dropdowns, picker lists and cascade levels.
// Callers own the query/filter; this owns the visual input contract and key
// dispatch hookup (navigation keys are handled by their useMenuNavigation).
import type { CSSProperties, InputHTMLAttributes, KeyboardEvent, Ref } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useIsMobile } from '../../hooks/useIsMobile'

export interface MenuSearchInputProps
  extends Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange' | 'style' | 'className'> {
  value: string
  onChange: (value: string) => void
  inputRef?: Ref<HTMLInputElement>
  style?: CSSProperties
  className?: string
  onKeyDown?: (e: KeyboardEvent<HTMLInputElement>) => void
}

export default function MenuSearchInput({
  value, onChange, inputRef, style, className, onKeyDown, placeholder, ...rest
}: MenuSearchInputProps) {
  const { colors } = useTheme()
  const isMobile = useIsMobile()
  return (
    <input
      ref={inputRef}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      onKeyDown={onKeyDown}
      placeholder={placeholder ?? ''}
      spellCheck={false}
      className={className ?? 'niq-input'}
      style={{
        width: '100%', boxSizing: 'border-box',
        background: colors.bg, border: '1px solid ' + colors.border,
        borderRadius: 4,
        padding: isMobile ? '9px 10px' : '5px 8px',
        color: colors.text,
        fontSize: isMobile ? fontSizes.base : fontSizes.sm,
        outline: 'none',
        ...style,
      }}
      {...rest}
    />
  )
}
