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

// growthEaseFor turns the three-level speed option into the per-frame height
// growth parameters: 1 = gentle, 2 = balanced, 3 = quicker. Each frame the
// displayed height moves toward the new natural height by
// min(maxPx, remaining * factor). Out-of-range values normalize to a level.
export function growthEaseFor(speed: number): { factor: number; maxPx: number } {
  const raw = Number.isFinite(speed) ? speed : DEFAULT_STREAM_SWEEP.followSpeed
  const v = Math.round(Math.min(3, Math.max(1, raw)))
  if (v === 1) return { factor: 0.12, maxPx: 8 }
  if (v === 3) return { factor: 0.38, maxPx: 28 }
  return { factor: 0.22, maxPx: 16 }
}

// Live height changes bubble this event so the nearest pinned scroller
// (conversation pane, preview box, demo) can pin to the new bottom in the same
// frame as the DOM height write, before paint.
export const STREAM_LAYOUT_EVENT = 'niq:stream-layout'
export function notifyStreamLayout(target: Element | null): void {
  target?.dispatchEvent(new CustomEvent(STREAM_LAYOUT_EVENT, { bubbles: true }))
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
