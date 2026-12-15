// A number that rolls like an odometer: when it changes, each changed digit
// slides up -- the old one leaves through the top, the new one rises from
// below -- while digits the two values share stay put. Only the digits move;
// the text around the number is untouched. While `live` (a run still in
// progress) the digits also breathe.
import { useRef, type ReactNode } from 'react'

// One digit cell. The outgoing and the incoming glyph sit in the same grid
// cell, clipped to one line: one slides out as the other slides in, so the
// line box never grows or jumps.
function Cell({ from, to }: { from: string; to: string }) {
  if (from === to) return <>{to}</>
  return (
    <span style={{ display: 'inline-grid', overflow: 'hidden', height: '1em', lineHeight: '1em' }}>
      {/* The outgoing glyph is decoration once the animation is over: the
          keyframe ends on visibility hidden, so it leaves the text (copying
          the chip must not read the old digit too) and the accessibility
          tree. */}
      {from && <span className="digit-out" aria-hidden="true" style={{ gridArea: '1 / 1' }}>{from}</span>}
      <span className="digit-in" style={{ gridArea: '1 / 1' }}>{to}</span>
    </span>
  )
}

export default function RollingNumber({ value, live }: {
  value: number
  // The owning run is still going: the digits breathe until it ends.
  live?: boolean
}) {
  const text = String(value)
  const prevRef = useRef(text)
  const prev = prevRef.current
  prevRef.current = text
  // Diff from the RIGHT: a counter grows at its left end, so aligning on the
  // last character makes 9 -> 10 roll the units digit and raise a new tens
  // digit, instead of rolling every character one place over.
  const n = Math.max(prev.length, text.length)
  const cells: ReactNode[] = []
  for (let k = 0; k < n; k++) {
    const from = prev[prev.length - 1 - k] ?? ''
    const to = text[text.length - 1 - k] ?? ''
    if (!to) continue
    // Keyed by the transition itself: a new change remounts the cell, which
    // restarts the animation; an unchanged digit keeps its key and sits still.
    cells.push(<Cell key={k + ':' + from + '>' + to} from={from} to={to} />)
  }
  cells.reverse()
  return (
    <span
      className={live ? 'num-live' : undefined}
      style={{ fontVariantNumeric: 'tabular-nums' }}
    >
      {cells}
    </span>
  )
}
