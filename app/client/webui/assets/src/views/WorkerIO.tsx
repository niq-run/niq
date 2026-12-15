import { useEffect, useMemo, useState } from 'react'
import { fontSizes, useTheme } from '../theme'
import { useI18n } from '../i18n'
import { fetchWorkerEvents } from '../services/api'
import { isAgentBridgeType, type EventPayload } from '../types'

// Worker types this panel is for: coding agents bridged onto the bus. Their
// traffic is not a talk conversation (they are not talk partners), so the
// generic talk view never shows it; the detail panel is where a person looks.


export { isAgentBridgeType }

/** How long the panel waits between refreshes while it is open. */
const REFRESH_MS = 3000
/** How many events one refresh asks for. */
const PAGE = 200

type Kind = 'in' | 'out' | 'process'

interface Row {
  id: string
  kind: Kind
  title: string
  body: string
  who: string
}

/**
 * Classify one bus event into the agent's input, its final output, or its
 * process. Returns null for events that carry no I/O meaning (accepted-reply
 * envelopes, presence, unrelated traffic).
 */
function classify(evt: EventPayload): Row | null {
  const p = (evt.payload ?? {}) as Record<string, any>
  const agent = evt.worker_id

  // The prompt is the input: sent TO the agent.
  if (evt.type.endsWith('.prompt')) {
    return {
      id: evt.id,
      kind: 'in',
      title: evt.type,
      body: String(p.text ?? ''),
      who: `${evt.worker_id} → ${evt.target_worker_id || agent}`,
    }
  }

  // The final result is the output: sent BY the agent.
  if (evt.type.endsWith('.result')) {
    const ok = p.ok !== false
    return {
      id: evt.id,
      kind: 'out',
      title: ok ? evt.type : `${evt.type} (failed)`,
      body: ok
        ? String(p.response ?? p.final_response ?? '')
        : String(p.error ?? 'failed'),
      who: `${agent} → ${evt.target_worker_id || p.request_id || ''}`,
    }
  }

  // Everything the agent streamed while working.
  if (evt.type.endsWith('.event')) {
    const typ = String(p.type ?? 'event')
    const parts: string[] = []
    if (p.tool) parts.push(`tool: ${p.tool}`)
    if (p.args) parts.push(`args: ${asText(p.args)}`)
    if (p.partial) parts.push(`partial: ${asText(p.partial)}`)
    if (p.result) parts.push(`result: ${asText(p.result)}`)
    if (p.text) parts.push(asText(p.text))
    if (p.delta) parts.push(asText(p.delta))
    if (p.message) parts.push(asText(p.message))
    if (p.error) parts.push(`error: ${asText(p.error)}`)
    if (p.usage) parts.push(`usage: ${asText(p.usage)}`)
    if (p.is_error !== undefined) parts.push(`is_error: ${String(p.is_error)}`)
    return {
      id: evt.id,
      kind: 'process',
      title: typ,
      body: parts.join('\n'),
      who: agent,
    }
  }

  return null
}

function asText(v: unknown): string {
  if (typeof v === 'string') return v
  try {
    return JSON.stringify(v) ?? String(v)
  } catch {
    return String(v)
  }
}

function stamp(ms: number): string {
  if (!ms) return ''
  const d = new Date(ms)
  return d.toLocaleTimeString(undefined, { hour12: false })
}

/**
 * WorkerIOSection shows one agent-bridge worker's input, streamed process and
 * final output. It reads the worker's own event history from the project API and
 * refreshes while the tab is open, so a running turn is visible without
 * subscribing to the global stream.
 */
export default function WorkerIOSection({ workerId }: { workerId: string }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [events, setEvents] = useState<EventPayload[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [nonce, setNonce] = useState(0)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError('')
    const load = async () => {
      try {
        const list = await fetchWorkerEvents(workerId, PAGE)
        if (cancelled) return
        setEvents(list)
        setError('')
      } catch (e) {
        if (!cancelled) setError((e as Error)?.message || t('wd.io.error'))
      } finally {
        if (!cancelled) setLoading(false)
      }
    }
    void load()
    const timer = setInterval(() => void load(), REFRESH_MS)
    return () => {
      cancelled = true
      clearInterval(timer)
    }
  }, [workerId, nonce, t])

  // Oldest first reads like a transcript; the API returns newest first.
  const rows = useMemo(
    () =>
      [...events]
        .reverse()
        .map(classify)
        .filter((r): r is Row => r !== null),
    [events],
  )

  const kindColor = (kind: Kind): string =>
    kind === 'in' ? colors.accent : kind === 'out' ? colors.toolCompleted : colors.detailLabel
  const kindLabel = (kind: Kind): string =>
    kind === 'in' ? t('wd.io.in') : kind === 'out' ? t('wd.io.out') : t('wd.io.process')

  return (
    <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4 }}>
      <div style={{ display: 'flex', alignItems: 'center', marginBottom: 8 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.sm, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
          {t('wd.io.title')}
        </span>
        <span style={{ marginLeft: 8, color: colors.textDimmed, fontSize: fontSizes.sm }}>{rows.length}</span>
        <button
          onClick={() => setNonce((n) => n + 1)}
          style={{
            marginLeft: 'auto',
            background: 'transparent',
            border: 'none',
            color: colors.accent,
            cursor: 'pointer',
            fontSize: fontSizes.sm,
            padding: 0,
          }}
        >
          {t('wd.io.refresh')}
        </button>
      </div>

      <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginBottom: 10 }}>
        {t('wd.io.hint')}
      </div>

      {error ? (
        <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</div>
      ) : loading && rows.length === 0 ? (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('app.loading')}</div>
      ) : rows.length === 0 ? (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.io.empty')}</div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
          {rows.map((row) => (
            <div
              key={row.id}
              style={{
                border: `1px solid ${colors.border}`,
                borderRadius: 4,
                background: colors.panelBg,
                padding: '6px 8px',
              }}
            >
              <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, fontSize: fontSizes.sm }}>
                <span style={{ color: kindColor(row.kind), fontWeight: 600, flex: 'none' }}>
                  {kindLabel(row.kind)}
                </span>
                <span style={{ color: colors.text, fontWeight: 500, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {row.title}
                </span>
                <span style={{ color: colors.textDimmed, marginLeft: 'auto', flex: 'none' }}>
                  {stamp(events.find((e) => e.id === row.id)?.timestamp ?? 0)}
                </span>
              </div>
              <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginTop: 2 }}>
                {row.who}
              </div>
              {row.body ? (
                <pre
                  style={{
                    margin: '6px 0 0',
                    padding: 0,
                    whiteSpace: 'pre-wrap',
                    wordBreak: 'break-word',
                    color: colors.text,
                    fontSize: fontSizes.sm,
                    fontFamily: 'inherit',
                    maxHeight: 240,
                    overflow: 'auto',
                  }}
                >
                  {row.body}
                </pre>
              ) : null}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
