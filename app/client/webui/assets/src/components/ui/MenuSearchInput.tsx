// The one search field shared by dropdowns, picker lists and cascade levels.
// Callers own the query/filter; this owns the visual input contract and key
// dispatch hookup (navigation keys are handled by their useMenuNavigation).
import type { CSSProperties, InputHTMLAttributes, KeyboardEvent, Ref } from 'react'
import { useTheme, fontSizes, type Palette } from '../../theme'
import { useIsMobile } from '../../hooks/useIsMobile'

// Shared look for every search box: a borderless, full-bleed band on the
// current input background, with horizontal padding matching the text inset of
// whatever list/content sits below it. Callers override padding/fontSize where
// their rows use a different inset.
export function searchFieldStyle(colors: Palette, opts: { padding?: CSSProperties['padding']; fontSize?: number } = {}): CSSProperties {
  return {
    width: '100%',
    boxSizing: 'border-box',
    margin: 0,
    padding: opts.padding ?? '8px 12px',
    background: colors.inputBg,
    border: 'none',
    borderRadius: 0,
    outline: 'none',
    color: colors.text,
    fontSize: opts.fontSize ?? fontSizes.sm,
    lineHeight: 1.4,
  }
}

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
      className={className ? `niq-input niq-search-input ${className}` : 'niq-input niq-search-input'}
      data-search-input=""
      style={{
        ...searchFieldStyle(colors, {
          padding: isMobile ? '10px 12px' : '8px 12px',
          fontSize: isMobile ? fontSizes.base : fontSizes.sm,
        }),
        ...style,
      }}
      {...rest}
    />
  )
}
