// Ellipsis variant of the shared clipped-text hover component. Use this where
// the design wants a hard "…" rather than a gradient fade; both modes show the
// full string in the same compact hover card only while actually clipped.
import type { CSSProperties, ReactNode } from 'react'
import FadeText from './FadeText'

export default function ClippedText({ text, children, className, style, title, tooltip }: {
  text: string
  children?: ReactNode
  className?: string
  style?: CSSProperties
  title?: string
  tooltip?: string
}) {
  return (
    <FadeText
      mode="ellipsis"
      className={className}
      style={style}
      title={title}
      tooltip={tooltip ?? text}
    >
      {children ?? text}
    </FadeText>
  )
}
