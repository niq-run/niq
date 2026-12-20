import { useEffect, useMemo, useRef, useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import type { EventPayload, WatchEntry } from '../../types'
import { fetchEventsByRequest, sendWorkerEvent } from '../../services/api'
import CollapsibleCode from '../ui/CollapsibleCode'
import SegmentedControl from '../ui/SegmentedControl'
import { Field, TextArea, TextInput, buttonStyles } from '../ui/Form'

interface SendEventFormProps {
  workerId: string
  watch: WatchEntry[]
  // False while the worker has not answered worker.discover yet: an empty list
  // then means "still asking", not "this worker accepts nothing".
  resolved?: boolean
}

// Render one form control from a JSON Schema. Supported types: string, number,
// integer, boolean. Arrays render as a comma-separated input kept as an array.
function controlForParam(
  key: string,
  schema: any,
  value: any,
  onChange: (v: any) => void,
  colors: any,
) {
  const type = schema?.type
  const desc = schema?.description
  if (type === 'boolean') {
    return (
      <label key={key} style={{ display: 'flex', alignItems: 'center', gap: 8, color: colors.textDim, fontSize: fontSizes.sm, minHeight: 30 }}>
        <input type="checkbox" checked={!!value} onChange={(e) => onChange(e.target.checked)} />
        <span>{key}</span>
        {desc && <span style={{ color: colors.textDimmed, fontStyle: 'italic' }}>{desc}</span>}
      </label>
    )
  }
  if (type === 'array') {
    const items = schema?.items
    const arrType = items?.type
    const text = Array.isArray(value) ? value.join(', ') : (value ?? '')
    return (
      <Field
        key={key}
        label={<>{key} <span style={{ color: colors.textDimmed, fontWeight: 400 }}>({arrType}[])</span></>}
        hint={desc}
        style={{ marginBottom: 0 }}
      >
        <TextInput
          value={text}
          placeholder={arrType === 'string' ? 'a, b, c' : '1, 2, 3'}
          onChange={(e) => {
            const parts = e.target.value.split(',').map((s) => s.trim()).filter((s) => s !== '')
            onChange(arrType === 'number' || arrType === 'integer' ? parts.map(Number) : parts)
          }}
        />
      </Field>
    )
  }
  // string / number / integer
  return (
    <Field key={key} label={key} hint={desc} style={{ marginBottom: 0 }}>
      <TextInput
        type={type === 'number' || type === 'integer' ? 'number' : 'text'}
        value={value ?? ''}
        onChange={(e) => {
          const v = e.target.value
          onChange(type === 'number' || type === 'integer' ? (v === '' ? '' : Number(v)) : v)
        }}
      />
    </Field>
  )
}

// SendEventForm renders a form for one watch entry: the event type plus inputs
// generated from its parameter schema. Sending publishes the event to the
// worker as HIW, with the collected values as the top-level payload.
export default function SendEventForm({ workerId, watch, resolved = true }: SendEventFormProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [selected, setSelected] = useState<string>(watch[0]?.event ?? '')
  // The contract usually arrives after this form mounts (the discover round
  // trip): adopt its first event instead of staying on the empty initial pick.
  useEffect(() => {
    if (watch.length === 0 || watch.some((w) => w.event === selected)) return
    setSelected(watch[0].event)
  }, [watch, selected])
  const [form, setForm] = useState<Record<string, any>>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [done, setDone] = useState('')
  // The last sent exchange, shown below the form: the sent event + the
  // worker's reply correlated by request id.
  const [sent, setSent] = useState<{ type: string; reqId: string; payload: Record<string, any>; reply?: EventPayload } | null>(null)
  // Invalidates an in-flight reply poll when the form unmounts or another event
  // is sent: the loop is a background tail, not part of the send.
  const pollToken = useRef(0)
  useEffect(() => () => { pollToken.current++ }, [])

  const entry = watch.find((w) => w.event === selected)
  // Schema: entries declare parameters as an object schema
  // {"type":"object","properties":{...}} or, in places, a bare properties map.
  const properties = useMemo(() => {
    const p = entry?.parameters
    if (!p) return {}
    if (p.type === 'object' && p.properties && typeof p.properties === 'object') return p.properties as Record<string, any>
    // Fall back to treating the parameters object itself as a direct schema.
    return p
  }, [entry])

  // An open schema (additionalProperties: true) carries fields the worker does
  // not enumerate — approval.request is the canonical case: only `action` is
  // fixed, the rest is whatever context the sender wants the human to see. The
  // form then takes a free-form JSON object instead of inventing per-kind
  // controls.
  const open = entry?.parameters?.additionalProperties === true
  const [extra, setExtra] = useState('')

  // watchReply follows the request id in the background and fills the reply in
  // when it lands. It is decoupled from the send: the send is done once the
  // event is delivered, so the form shows what was sent and a waiting hint
  // instead of holding the button hostage. Any event carrying this request id
  // other than the request itself is the answer.
  const watchReply = async (reqId: string, token: number) => {
    for (let i = 0; i < 61; i++) {
      if (i > 0) await new Promise((r) => setTimeout(r, 1000))
      if (token !== pollToken.current) return
      const evts = await fetchEventsByRequest(reqId).catch(() => [] as EventPayload[])
      if (token !== pollToken.current) return
      const reply = evts.find((e) => e.id !== reqId && (e.type === 'request.completed' || e.type === 'request.failed'))
        ?? evts.find((e) => e.id !== reqId)
      if (reply) {
        setSent((s) => (s && s.reqId === reqId ? { ...s, reply } : s))
        return
      }
    }
  }

  const submit = async () => {
    setBusy(true)
    setError('')
    setDone('')
    setSent(null)
    const token = ++pollToken.current
    try {
      let payload: Record<string, any> = { ...form }
      if (open && extra.trim() !== '') {
        let parsed: any
        try {
          parsed = JSON.parse(extra)
        } catch {
          throw new Error(t('wd.eventExtraObject'))
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error(t('wd.eventExtraObject'))
        }
        payload = { ...payload, ...parsed }
      }
      const reqId = await sendWorkerEvent(workerId, selected, payload)
      setDone(t('wd.eventSent'))
      if (reqId) {
        setSent({ type: selected, reqId, payload })
        void watchReply(reqId, token)
      }
    } catch (e) {
      setError((e as Error)?.message || 'send failed')
    } finally {
      setBusy(false)
    }
  }

  if (watch.length === 0) {
    return <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 8, lineHeight: 1.5 }}>{t(resolved ? 'wd.noWatch' : 'wd.watchAsking')}</div>
  }

  return (
    <div style={{ marginTop: 6 }}>
      <div style={{ marginBottom: 10 }}>
        <SegmentedControl
          ariaLabel={t('wd.eventPick')}
          wrap
          value={selected}
          options={watch.map((w) => ({ value: w.event, label: w.event, title: w.desc }))}
          onChange={(v) => { setSelected(v); setForm({}); setExtra(''); setError(''); setDone(''); setSent(null) }}
        />
      </div>
      {entry && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {entry.desc && <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 4 }}>{entry.desc}</div>}
          {Object.keys(properties).length === 0 && !open ? (
            <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed }}>{t('wd.eventNoParams')}</div>
          ) : (
            Object.entries(properties).map(([k, schema]) =>
              controlForParam(k, schema, form[k], (v) => setForm((f) => ({ ...f, [k]: v })), colors),
            )
          )}
          {open && (
            <Field label={t('wd.eventExtra')} hint={t('wd.eventExtraHint')} style={{ marginBottom: 0 }}>
              <TextArea
                value={extra}
                onChange={(e) => setExtra(e.target.value)}
                placeholder={'{\n  "path": "/tmp/demo"\n}'}
                rows={4}
              />
            </Field>
          )}
          <div style={{ display: 'flex', gap: 10, alignItems: 'center', flexWrap: 'wrap' }}>
            <span
              onClick={submit}
              className={busy ? undefined : 'btn-hover'}
              style={{ ...buttonStyles(colors).accent, cursor: busy ? 'default' : 'pointer', opacity: busy ? 0.6 : 1 }}
            >
              {busy ? t('wd.sending') : t('wd.send')}
            </span>
            {done && <span style={{ color: colors.toolCompleted, fontSize: fontSizes.sm }}>{done}</span>}
            {error && <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</span>}
          </div>
          {/* Sent event + its reply, shown right under the form after sending. */}
          {sent && (
            <div style={{ borderTop: '1px solid ' + colors.border, paddingTop: 10, display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div style={{ fontSize: fontSizes.sm, color: colors.textDim }}>
                {t('wd.eventSentPreview')} <strong style={{ color: colors.text }}>{sent.type}</strong>
              </div>
              {Object.keys(sent.payload).length > 0 && (
                <div style={{ minWidth: 0 }}>
                  <CollapsibleCode code={JSON.stringify(sent.payload, null, 2)} language="json" />
                </div>
              )}
              <div style={{ fontSize: fontSizes.sm, color: colors.textDim }}>
                {t('wd.eventResponse')}
                {sent.reply ? <span style={{ color: colors.textDimmed }}> · {sent.reply.type}</span> : null}:
              </div>
              {sent.reply ? (
                <div style={{ minWidth: 0 }}>
                  <CollapsibleCode
                    code={JSON.stringify(sent.reply.payload ?? {}, null, 2)}
                    language="json"
                  />
                </div>
              ) : (
                <span style={{ fontSize: fontSizes.sm, color: colors.textDimmed }}>{t('wd.eventWaiting')}</span>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  )
}