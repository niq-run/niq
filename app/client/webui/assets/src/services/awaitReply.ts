// awaitReply polls the persisted by-request index for a sent event's answer.
// Durable requests (attach/detach and the like) store their reply, so the
// caller can wait for request.completed / request.failed / request.rejected
// without holding a bus subscription.
import { fetchEventsByRequest } from './api'
import type { EventPayload } from '../types'

export async function awaitReply(reqId: string, opts: { tries?: number; intervalMs?: number } = {}): Promise<EventPayload | null> {
  const tries = opts.tries ?? 40
  const intervalMs = opts.intervalMs ?? 250
  for (let i = 0; i < tries; i++) {
    if (i > 0) await new Promise((r) => setTimeout(r, intervalMs))
    const evts = await fetchEventsByRequest(reqId).catch(() => [] as EventPayload[])
    const reply = evts.find((e) => e.type === 'request.completed' || e.type === 'request.failed' || e.type === 'request.rejected')
    if (reply) return reply
  }
  return null
}
