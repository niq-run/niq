import type { CSSProperties } from 'react'
import PickerDropdown, { type PickerOption } from '../ui/PickerDropdown'
import { useIsMobile } from '../../hooks/useIsMobile'
import { menuListKeyAction } from '../../keyboard/menuKeys'

// Generic multi-level menu used by the slash ("/") command popup and by the
// composer's feature buttons. A page is one level of the menu: the caller
// resolves the current node of its command tree into a header, a filtered
// option list and a select handler, and SlashMenu renders it — anchored either
// to the caret (slash) or to whatever wrapper the caller positions (button).
// Adding a future slash feature means adding a root command and its pages, not
// another dropdown implementation.
export interface SlashMenuPage {
  header: string
  options: PickerOption[]
  onSelect: (id: string) => void
  searchPlaceholder?: string
  emptyMessage?: string
}

// Viewport-space anchor for a menu that floats next to the typed slash.
export interface SlashMenuAnchor {
  left: number
  top: number
  bottom: number
}

interface SlashMenuKeyState {
  page: SlashMenuPage
  activeIndex: number
  onActiveIndexChange: (index: number) => void
  onBack?: () => void
  onClose: () => void
  // Backspace on an empty query steps back to the previous page. When the
  // query lives in the composer draft, the caller only enables this for an
  // empty query so Backspace otherwise edits the draft.
  backOnEmptyBackspace?: boolean
  query?: string
}

interface MenuKeyEvent {
  key: string
  ctrlKey: boolean
  preventDefault: () => void
  isComposing?: boolean
  keyCode?: number
}

// handleSlashMenuKey implements the shared keyboard contract of the menu:
// arrows / Ctrl+n / Ctrl+p / Ctrl+e / Ctrl+y move through the options, Enter / Tab commits the
// highlighted row, Escape closes the menu, and Backspace on an empty query
// walks back one level. Returns true when the key was consumed.
export function handleSlashMenuKey(e: MenuKeyEvent, s: SlashMenuKeyState): boolean {
  if (e.isComposing || e.keyCode === 229) return false
  const n = s.page.options.length
  const key = e.key
  const scroller = document.querySelector('.picker-dropdown [data-picker-scroll]') as HTMLElement | null
  if (menuListKeyAction(e, {
    count: n,
    current: s.activeIndex,
    setCurrent: s.onActiveIndexChange,
    scroller,
    getRow: (i) => document.querySelector<HTMLElement>(`[data-picker-idx="${i}"]`),
  })) {
    e.preventDefault()
    return true
  }
  if (key === 'Enter' || key === 'Tab') {
    // While the menu is open, Enter/Tab belong to the menu even when the
    // current filter has no match: it must not fall through to "send" or
    // insert a newline behind an open command popup. A pointer-opened menu
    // starts with no active row, so Enter only commits after a row has been
    // chosen by hover or keyboard navigation.
    e.preventDefault()
    if (n > 0 && s.activeIndex >= 0) {
      const idx = Math.min(Math.max(s.activeIndex, 0), n - 1)
      s.page.onSelect(s.page.options[idx].id)
    }
    return true
  }
  if (key === 'Escape') {
    e.preventDefault()
    s.onClose()
    return true
  }
  if (key === 'Backspace' && s.backOnEmptyBackspace && (s.query ?? '') === '' && s.onBack) {
    e.preventDefault()
    s.onBack()
    return true
  }
  return false
}

interface SlashMenuProps {
  page: SlashMenuPage
  query: string
  onQueryChange: (q: string) => void
  activeIndex: number
  onActiveIndexChange: (i: number) => void
  onBack?: () => void
  backLabel?: string
  onClose: () => void
  // Click on blank space outside the menu. Defaults to onClose; the composer
  // passes a plain close that does not pull focus back to the editor.
  onDismiss?: () => void
  // Backspace on an empty query at a root page (no onBack) dismisses the menu
  // and cleans up the composer token that opened it.
  onEmptyBackspace?: () => void
  width?: number
  // Caret anchor for the slash-triggered popup. Omitted for button menus,
  // where the caller's relative wrapper positions the panel.
  anchor?: SlashMenuAnchor | null
}

export default function SlashMenu({
  page,
  query,
  onQueryChange,
  activeIndex,
  onActiveIndexChange,
  onBack,
  backLabel,
  onClose,
  onDismiss,
  onEmptyBackspace,
  width = 320,
  anchor,
}: SlashMenuProps) {
  const isMobile = useIsMobile()

  const dropdown = (
    <PickerDropdown
      header={page.header}
      options={page.options}
      activeIndex={activeIndex}
      onSelect={page.onSelect}
      width={isMobile ? 480 : width}
      onActivate={onActiveIndexChange}
      onActiveIndexChange={onActiveIndexChange}
      onExpand={onBack}
      expandLabel={backLabel}
      searchValue={query}
      onSearchValueChange={onQueryChange}
      searchPlaceholder={page.searchPlaceholder}
      onSearchKeyDown={(e) => {
        const handled = handleSlashMenuKey(e, {
          page,
          activeIndex,
          onActiveIndexChange,
          onBack,
          onClose,
          backOnEmptyBackspace: query === '',
          query,
        })
        if (!handled && !onBack && onEmptyBackspace && e.key === 'Backspace' && query === '') {
          e.preventDefault()
          onEmptyBackspace()
        }
      }}
      emptyMessage={page.emptyMessage}
      onDismiss={onDismiss ?? onClose}
    />
  )

  // Mobile renders the picker as a centered dialog; it needs no anchor.
  if (isMobile || !anchor) return dropdown

  // Float beside the slash token. The composer sits at the bottom of the
  // viewport, so prefer below the caret line when there is room and otherwise
  // flip above it; clamp horizontally so the panel stays on screen.
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  const vh = typeof window !== 'undefined' ? window.innerHeight : 768
  const margin = 8
  const left = Math.max(margin, Math.min(anchor.left, vw - width - margin))
  const spaceBelow = vh - anchor.bottom
  const style: CSSProperties = spaceBelow >= 260
    ? { position: 'fixed', left, top: anchor.bottom + 6, zIndex: 100 }
    : { position: 'fixed', left, bottom: Math.max(margin, vh - anchor.top + 6), zIndex: 100 }

  return (
    <div style={style} onClick={(e) => e.stopPropagation()}>
      {dropdown}
    </div>
  )
}
