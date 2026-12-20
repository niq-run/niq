// The transcript's placeholder chip. Shares its visual style with the
// CodeMirror widgets in MarkdownComposer (placeholderChipStyle.ts) and shows the
// same hover card when given a content builder.
import { useEffect, useRef } from 'react'
import type { Palette } from '../../theme'
import {
  chipStyle, chipKindStyle, chipNameStyle, chipNameLiftStyle, chipMetaStyle,
  showChipHover, hideChipHover, type HoverCardContent,
} from './placeholderChipStyle'

export default function PlaceholderChip({ kindLabel, name, meta, dataKind, sentence, hover, colors }: {
  kindLabel: string
  name: string
  meta?: string
  dataKind: string
  sentence: string
  hover?: () => HoverCardContent | null | undefined
  colors: Palette
}) {
  const ref = useRef<HTMLSpanElement>(null)
  const show = () => {
    if (!hover || !ref.current) return
    const content = hover()
    if (content) showChipHover(ref.current, content, colors)
  }
  const hide = () => { if (ref.current) hideChipHover(ref.current) }
  useEffect(() => {
    const el = ref.current
    return () => { if (el) hideChipHover(el, true) }
  }, [])
  return (
    <span
      ref={ref}
      className="md-ref-chip"
      data-ref-kind={dataKind}
      aria-label={sentence}
      onMouseEnter={hover ? show : undefined}
      onMouseLeave={hover ? hide : undefined}
      style={chipStyle(colors)}
    >
      <span style={chipKindStyle}>{kindLabel}</span>
      <span style={dataKind === 'skill' || dataKind === 'program' ? chipNameLiftStyle : chipNameStyle}>{name}</span>
      {meta && <span style={chipMetaStyle(colors)}>{meta}</span>}
    </span>
  )
}
