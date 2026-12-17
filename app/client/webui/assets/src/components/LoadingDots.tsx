import type { CSSProperties } from 'react'

// Three dots animated in sequence, the shared "working on it" mark. The box
// has a fixed height and never changes width while the dots pulse, so placing
// it in a slot (or swapping it with a label of the same height) does not move
// the surrounding layout.
export default function LoadingDots({ label, style }: { label?: string; style?: CSSProperties }) {
  return (
    <span
      role="status"
      aria-label={label}
      title={label}
      style={{ display: 'inline-flex', alignItems: 'center', justifyContent: 'center', gap: 4, height: 12, lineHeight: 1, flexShrink: 0, ...style }}
    >
      <span className="niq-loading-dot" />
      <span className="niq-loading-dot" />
      <span className="niq-loading-dot" />
    </span>
  )
}
