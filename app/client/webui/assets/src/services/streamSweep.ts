// Per-project streaming reveal preference for StreamingText: mask sweep
// animation duration and gradient angle, plus the height-growth ease speed
// for newly appended live text.
import { useCallback, useEffect, useRef, useState } from 'react'
import { getProjectStorage, setProjectStorage, useProjectScope } from './projectStorage'

export interface StreamSweepConfig {
  durationMs: number
  angleDeg: number
  // Height-growth easing speed for newly appended live text: 1 slow /
  // 2 medium / 3 quick (default 2). Mapped by growthEaseFor to the per-frame
  // easing factor and pixel cap. The scroll container itself stays strictly
  // pinned to the bottom; the smooth movement comes from animating the new
  // content's height, not from delaying scrollTop.
  followSpeed: number
}

export const DEFAULT_STREAM_SWEEP: StreamSweepConfig = {
  durationMs: 600,
  angleDeg: 170,
  followSpeed: 2,
}

// growthEaseFor turns the three-level speed option into the preferred per-frame
// height growth parameters: 1 = gentle, 2 = balanced, 3 = quicker. The speed
// level shapes slow streams; the deadline below still guarantees completion.
// Out-of-range values normalize to a level.
export function growthEaseFor(speed: number): { factor: number; maxPx: number } {
  const raw = Number.isFinite(speed) ? speed : DEFAULT_STREAM_SWEEP.followSpeed
  const v = Math.round(Math.min(3, Math.max(1, raw)))
  if (v === 1) return { factor: 0.12, maxPx: 8 }
  if (v === 3) return { factor: 0.38, maxPx: 28 }
  return { factor: 0.22, maxPx: 16 }
}

export function streamNow(): number {
  return typeof performance !== 'undefined' ? performance.now() : Date.now()
}

// nextRevealHeight computes one frame of height reveal. The speed level gives
// the preferred easing, while `deadline` is a hard cap: if the preferred step
// would miss it, the remaining height is covered in the remaining time. Every
// reveal therefore finishes at its deadline even when content arrives faster
// than the preferred speed can reveal, while slow streams keep their calm ease.
export function nextRevealHeight(
  current: number,
  target: number,
  dtMs: number,
  speed: number,
  deadline: number,
  now: number = streamNow(),
): number {
  const diff = target - current
  if (diff <= 0) return target
  const frames = Math.min(4, Math.max(0.25, dtMs / 16.6667))
  const { factor, maxPx } = growthEaseFor(speed)
  const eased = 1 - Math.pow(1 - factor, frames)
  const preferred = Math.min(maxPx * frames, Math.max(0.5 * frames, diff * eased))
  const left = deadline - now
  const required = left > 0 ? diff * Math.min(1, dtMs / left) : diff
  const step = Math.min(diff, Math.max(preferred, required))
  return current + step
}

// Live height changes bubble this event so the nearest pinned scroller
// (conversation pane, preview box, demo) can pin to the new bottom in the same
// frame as the DOM height write, before paint.
export const STREAM_LAYOUT_EVENT = 'niq:stream-layout'
// `growth` is the height (px) the emitting element just gained, when known.
// A pinned scroller can advance scrollTop by that exact delta without reading
// scrollHeight (which would force a synchronous layout after every height
// write); callers that omit it fall back to the full scrollHeight pin.
export function notifyStreamLayout(target: Element | null, growth?: number): void {
  target?.dispatchEvent(new CustomEvent(STREAM_LAYOUT_EVENT, {
    bubbles: true,
    detail: typeof growth === 'number' && growth > 0 ? growth : undefined,
  }))
}

const STREAM_SWEEP_KEY = 'niq-stream-sweep'
const STREAM_SWEEP_EVENT = 'niq:stream-sweep'

export function normalizeStreamSweep(raw: unknown): StreamSweepConfig {
  const src = raw && typeof raw === 'object' ? raw as Partial<StreamSweepConfig> : {}
  const duration = typeof src.durationMs === 'number' && Number.isFinite(src.durationMs)
    ? Math.round(Math.min(2000, Math.max(100, src.durationMs)))
    : DEFAULT_STREAM_SWEEP.durationMs
  const angle = typeof src.angleDeg === 'number' && Number.isFinite(src.angleDeg)
    ? Math.round(Math.min(190, Math.max(135, src.angleDeg)))
    : DEFAULT_STREAM_SWEEP.angleDeg
  // Migrate the earlier 1..10 followSpeed scale onto the three levels: 1..2
  // stay gentle, 3..5 become medium (the old default 5), 6+ become quick.
  let followSpeed = DEFAULT_STREAM_SWEEP.followSpeed
  if (typeof src.followSpeed === 'number' && Number.isFinite(src.followSpeed)) {
    const raw = src.followSpeed
    followSpeed = raw > 3 ? (raw <= 5 ? 2 : 3) : Math.round(Math.min(3, Math.max(1, raw)))
  }
  return { durationMs: duration, angleDeg: angle, followSpeed }
}

function sameConfig(a: StreamSweepConfig, b: StreamSweepConfig): boolean {
  return a.durationMs === b.durationMs && a.angleDeg === b.angleDeg && a.followSpeed === b.followSpeed
}

export function readStreamSweep(project?: string): StreamSweepConfig {
  const rawText = getProjectStorage(STREAM_SWEEP_KEY, project)
  if (!rawText) return DEFAULT_STREAM_SWEEP
  try {
    return normalizeStreamSweep(JSON.parse(rawText))
  } catch {
    return DEFAULT_STREAM_SWEEP
  }
}

export function writeStreamSweep(config: StreamSweepConfig, project?: string): void {
  setProjectStorage(STREAM_SWEEP_KEY, JSON.stringify(config), project)
  window.dispatchEvent(new Event(STREAM_SWEEP_EVENT))
}

export function useStreamSweep(): [StreamSweepConfig, (patch: Partial<StreamSweepConfig>) => void] {
  const projectScope = useProjectScope()
  const [config, setConfig] = useState<StreamSweepConfig>(() => readStreamSweep(projectScope))
  const configRef = useRef(config)
  configRef.current = config

  useEffect(() => {
    const load = () => {
      const next = readStreamSweep(projectScope)
      setConfig(prev => (sameConfig(prev, next) ? prev : next))
    }
    load()
    window.addEventListener(STREAM_SWEEP_EVENT, load)
    return () => window.removeEventListener(STREAM_SWEEP_EVENT, load)
  }, [projectScope])

  const update = useCallback((patch: Partial<StreamSweepConfig>) => {
    const next = normalizeStreamSweep({ ...configRef.current, ...patch })
    if (sameConfig(configRef.current, next)) return
    configRef.current = next
    setConfig(next)
    writeStreamSweep(next, projectScope)
  }, [projectScope])

  return [config, update]
}
