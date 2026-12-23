// ACL graph model for the workers view's graph mode.
//
// Nodes are the project's workers. An edge connects a publisher A to a
// subscriber B when A holds a publish grant whose event type can overlap B's
// subscribe grant, and both target/source restrictions allow this pair. The
// rules mirror core/itfs/event (PatternMatches / SendAllowed / Matches) and
// fail closed on empty patterns/targets.
//
// Grants whose event type is the bare "*" (any event) are skipped so broad
// "publish/subscribe everything" defaults don't turn the graph into a clique;
// prefix patterns such as "request.*" still take part.

import type { WorkerInfo } from '../types'

export interface WorkerGraphLink {
  // Endpoints are stored in sorted order (a < b) so the pair is undirected
  // visually; directions and matched event types stay on the link.
  a: string
  b: string
  aToB: string[]
  bToA: string[]
  types: string[]
  weight: number
}

export interface WorkerGraphStats {
  out: number
  in: number
  outTypes: string[]
  inTypes: string[]
}

export interface WorkerGraphModel {
  workers: WorkerInfo[]
  byId: Map<string, WorkerInfo>
  links: WorkerGraphLink[]
  // Unique-neighbour counts and matched event types per worker, for tooltip info.
  stats: Map<string, WorkerGraphStats>
  neighbors: Map<string, Set<string>>
}

/** Same rules as event.PatternMatches: "*", exact, or "Prefix.*". */
export function patternMatches(pattern: string, eventType: string): boolean {
  if (!pattern || !eventType) return false
  if (pattern === '*') return true
  if (pattern === eventType) return true
  if (pattern.endsWith('.*')) {
    const prefix = pattern.slice(0, -2)
    return eventType === prefix || eventType.startsWith(prefix + '.')
  }
  return false
}

/** Whether two event-type patterns can match at least one common event type. */
export function patternsOverlap(a: string, b: string): boolean {
  if (!a || !b) return false
  if (a === '*' || b === '*') return true
  if (a === b) return true
  const aPrefix = a.endsWith('.*')
  const bPrefix = b.endsWith('.*')
  if (aPrefix && !bPrefix) return patternMatches(a, b)
  if (bPrefix && !aPrefix) return patternMatches(b, a)
  if (aPrefix && bPrefix) {
    const pa = a.slice(0, -2)
    const pb = b.slice(0, -2)
    return pa === pb || pa.startsWith(pb + '.') || pb.startsWith(pa + '.')
  }
  return false
}

// A readable event-type label for the overlap. "*" means the grant covers any
// event type; concrete/prefix patterns are kept as written.
function overlapLabel(a: string, b: string): string {
  if (a === '*') return b
  if (b === '*') return a
  if (a === b) return a
  const aPrefix = a.endsWith('.*')
  const bPrefix = b.endsWith('.*')
  if (aPrefix && bPrefix) return a.length >= b.length ? a : b
  return aPrefix ? b : a
}

// Matched event labels when `publisher` publishes and `subscriber` receives.
export function matchesBetween(publisher: WorkerInfo, subscriber: WorkerInfo): string[] {
  if (publisher.id === subscriber.id) return []
  const labels = new Set<string>()
  for (const pub of publisher.publish_allow ?? []) {
    const pType = pub.type || ''
    if (!pType || pType === '*') continue
    const target = pub.target
    // Empty target denies everything; "*" is the unrestricted target; a
    // specific target permits only that subscriber.
    if (target !== '*' && target !== subscriber.id) continue
    for (const sub of subscriber.subscribe_allow ?? []) {
      const sType = sub.type || ''
      if (!sType || sType === '*') continue
      const source = sub.source || '*'
      if (source !== '*' && source !== publisher.id) continue
      if (!patternsOverlap(pType, sType)) continue
      labels.add(overlapLabel(pType, sType))
    }
  }
  return [...labels].sort()
}

export function buildWorkerGraph(workers: WorkerInfo[]): WorkerGraphModel {
  const byId = new Map<string, WorkerInfo>()
  for (const w of workers) byId.set(w.id, w)
  // Sort ids so the graph (and its deterministic initial layout) does not
  // depend on the API's last-active ordering.
  const sorted = [...workers].sort((a, b) => a.id.localeCompare(b.id))
  const links: WorkerGraphLink[] = []
  const stats = new Map<string, WorkerGraphStats>()
  const neighbors = new Map<string, Set<string>>()
  for (const w of sorted) {
    stats.set(w.id, { out: 0, in: 0, outTypes: [], inTypes: [] })
    neighbors.set(w.id, new Set())
  }
  const outTypes = new Map<string, Set<string>>()
  const inTypes = new Map<string, Set<string>>()
  for (const w of sorted) {
    outTypes.set(w.id, new Set())
    inTypes.set(w.id, new Set())
  }
  for (let i = 0; i < sorted.length; i++) {
    for (let j = i + 1; j < sorted.length; j++) {
      const a = sorted[i]
      const b = sorted[j]
      const aToB = matchesBetween(a, b)
      const bToA = matchesBetween(b, a)
      if (aToB.length === 0 && bToA.length === 0) continue
      const types = [...new Set([...aToB, ...bToA])].sort()
      links.push({ a: a.id, b: b.id, aToB, bToA, types, weight: types.length })
      neighbors.get(a.id)?.add(b.id)
      neighbors.get(b.id)?.add(a.id)
      if (aToB.length > 0) {
        const sa = stats.get(a.id)!
        sa.out += 1
        for (const typ of aToB) outTypes.get(a.id)!.add(typ)
        const sb = stats.get(b.id)!
        sb.in += 1
        for (const typ of aToB) inTypes.get(b.id)!.add(typ)
      }
      if (bToA.length > 0) {
        const sb = stats.get(b.id)!
        sb.out += 1
        for (const typ of bToA) outTypes.get(b.id)!.add(typ)
        const sa = stats.get(a.id)!
        sa.in += 1
        for (const typ of bToA) inTypes.get(a.id)!.add(typ)
      }
    }
  }
  for (const w of sorted) {
    const s = stats.get(w.id)!
    s.outTypes = [...(outTypes.get(w.id) ?? [])].sort()
    s.inTypes = [...(inTypes.get(w.id) ?? [])].sort()
  }
  return { workers: sorted, byId, links, stats, neighbors }
}
