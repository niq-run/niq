import type { EventPayload } from '../../types'

// Agent-bridge event adaptation: coding agents (pi / codex) speak their own
// event vocabulary (`pi.event` with a nested payload type, item.completed for
// codex items, …). The talk view already knows how to render tool calls,
// thinking and answers, so this pass reshapes only those workers' events into
// the vocabulary the existing rows understand. Reason events are returned
// untouched: the namespace gate below is the whole switch.

const AGENT_NAMESPACES = ['pi', 'codex'] as const
type AgentNamespace = (typeof AGENT_NAMESPACES)[number]

/** The agent namespace of an event type (`pi.prompt` → `pi`), or "". */
export function agentNamespace(type: string): AgentNamespace | '' {
  const dot = type.indexOf('.')
  if (dot <= 0) return ''
  const ns = type.slice(0, dot)
  return (AGENT_NAMESPACES as readonly string[]).includes(ns) ? (ns as AgentNamespace) : ''
}

/** The synthetic request id that pairs a tool's start event with its end. */
function toolRequestId(callId: unknown): string {
  return `agent-tool:${String(callId ?? '')}`
}

function asText(v: unknown): string {
  if (v === undefined || v === null) return ''
  if (typeof v === 'string') return v
  try {
    return JSON.stringify(v) ?? String(v)
  } catch {
    return String(v)
  }
}

/** Tool arguments as the argument object a tool card expects. */
function asArgs(v: unknown): Record<string, any> {
  if (v && typeof v === 'object' && !Array.isArray(v)) return v as Record<string, any>
  if (typeof v === 'string' && v.trim()) {
    try {
      const parsed = JSON.parse(v)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed as Record<string, any>
      }
    } catch {
      // not JSON: keep the text under one key
    }
    return { args: v }
  }
  return {}
}

/**
 * Reshape agent-bridge events for the talk rows:
 *
 *  - tool start/end become one tool card (paired by a synthetic request id),
 *    so the existing arguments/result block is reused;
 *  - assistant thinking becomes a thinking row and assistant text an answer
 *    row (`<ns>.thinking` / `<ns>.response`);
 *  - the final result becomes an answer row, unless it repeats the message
 *    already shown; a failed result becomes an error card;
 *  - token/partial deltas are dropped (the assembled message_end carries the
 *    same text; streaming mode still has the worker's own event stream).
 *
 * Every other event is preserved as-is, including reason.*, which this
 * function never touches.
 */
export function normalizeAgentEvents(events: EventPayload[]): EventPayload[] {
  const out: EventPayload[] = []
  const lastAnswer = new Map<string, string>()

  for (const evt of events) {
    const ns = agentNamespace(evt.type)
    if (!ns) {
      out.push(evt)
      continue
    }
    const p = (evt.payload ?? {}) as Record<string, any>

    // The prompt is the human's message to the agent: render it with the input
    // bubble (right side), not as a generic tool card.
    if (evt.type === `${ns}.prompt`) {
      const text = String(p.text ?? '')
      out.push({
        ...evt,
        type: 'worker.input',
        payload: { ...p, content: [{ type: 'text', text }] },
      })
      continue
    }

    if (evt.type === `${ns}.event`) {
      const kind = String(p.type ?? '')
      switch (kind) {
        case 'tool_execution_start':
          out.push({
            ...evt,
            type: `${ns}.tool.${String(p.tool ?? 'tool')}`,
            request_id: toolRequestId(p.tool_call_id),
            payload: asArgs(p.args),
          })
          continue
        case 'tool_execution_update':
          continue // the end event carries the final result
        case 'tool_execution_end':
          out.push({
            ...evt,
            type: p.is_error ? 'request.failed' : 'request.completed',
            request_id: toolRequestId(p.tool_call_id),
            payload: p.is_error
              ? { error: asText(p.result) || 'tool failed' }
              : { result: asText(p.result) },
          })
          continue
        case 'message_start':
        case 'message_update':
          continue // deltas are folded into the message_end row
        case 'message_end': {
          const msg = p.message as { role?: string } | undefined
          if (msg?.role !== 'assistant') {
            continue // the prompt / tool results are already rows of their own
          }
          const thinking = String(p.thinking ?? '')
          if (thinking) {
            out.push({
              ...evt,
              id: `${evt.id}:thinking`,
              type: `${ns}.thinking`,
              payload: { content: [thinking] },
            })
          }
          const answer = String(p.text ?? '')
          if (answer) {
            out.push({ ...evt, type: `${ns}.response`, payload: { content: [answer] } })
            lastAnswer.set(ns, answer)
          }
          continue
        }
        case 'item.started':
        case 'item.updated':
          continue // item.completed is the same item, once, with the outcome
        case 'item.completed': {
          const item = p.item as Record<string, any> | undefined
          if (item?.type === 'agent_message' && item.text) {
            out.push({ ...evt, type: `${ns}.response`, payload: { content: [String(item.text)] } })
            lastAnswer.set(ns, String(item.text))
            continue
          }
          if (item?.type === 'reasoning' && item.text) {
            out.push({ ...evt, type: `${ns}.thinking`, payload: { content: [String(item.text)] } })
            continue
          }
          out.push(evt)
          continue
        }
        default:
          out.push(evt)
          continue
      }
    }

    if (evt.type === `${ns}.result`) {
      const ok = p.ok !== false
      if (!ok) {
        out.push({
          ...evt,
          type: `${ns}.error`,
          payload: { error: String(p.error ?? 'turn failed') },
        })
        continue
      }
      const answer = String(p.response ?? p.final_response ?? '')
      if (answer && lastAnswer.get(ns) !== answer) {
        out.push({ ...evt, type: `${ns}.response`, payload: { content: [answer] } })
      }
      continue // a successful result is shown above, or already shown
    }

    out.push(evt)
  }

  return out
}
