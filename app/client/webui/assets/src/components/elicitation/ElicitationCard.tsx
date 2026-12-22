import { useEffect, useMemo, useState, type CSSProperties } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import type { ElicitationAction, ElicitationEntry } from '../../types'
import CollapsibleCode from '../ui/CollapsibleCode'
import { formatTime } from '../talk/talk-utils'
import SchemaFields, { buildFormContent, fieldsFromSchema, initialFormValues } from './SchemaForm'
import { elicitationOrigin } from './utils'

export interface ElicitationAnswer {
  action: ElicitationAction
  content?: Record<string, any>
  note?: string
  // Raw secret field values (field name → value). The parent writes these to
  // the credential store and sends only references over the bus.
  secretValues?: Record<string, string>
}

interface ElicitationCardProps {
  entry: ElicitationEntry
  onAnswer: (entry: ElicitationEntry, answer: ElicitationAnswer) => Promise<void> | void
  // When used inside the auto-prompt modal, omit the outer card chrome.
  embedded?: boolean
  // Anchor id / highlight used when navigating here from the top approval pill.
  anchorId?: string
  highlight?: boolean
}

function parseExpiry(raw: string | undefined): string {
  if (!raw) return ''
  const ms = Date.parse(raw)
  return Number.isFinite(ms) ? formatTime(ms) : raw
}

// ElicitationCard renders one pending or decided human request (decision,
// schema-driven form, or URL/OAuth flow) from the unified elicitation inbox.
export default function ElicitationCard({ entry, onAnswer, embedded = false, anchorId, highlight = false }: ElicitationCardProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const schemaKey = useMemo(() => JSON.stringify(entry.requested_schema ?? {}), [entry.requested_schema])
  const fields = useMemo(() => fieldsFromSchema(entry.requested_schema), [schemaKey])
  const [values, setValues] = useState<Record<string, any>>(() => initialFormValues(fields))
  const [secrets, setSecrets] = useState<Record<string, string>>({})
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState<ElicitationAction | null>(null)
  const [error, setError] = useState('')
  const [collapsed, setCollapsed] = useState<boolean>(() => !!entry.response)
  const decided = entry.response
  const collapsible = !embedded
  const isCollapsed = collapsible && collapsed

  useEffect(() => {
    setValues(initialFormValues(fieldsFromSchema(entry.requested_schema)))
    setSecrets({})
    setNote('')
    setError('')
    setBusy(null)
  }, [entry.id, schemaKey])

  // A decided item starts folded so history stays compact; a fresh answer folds
  // itself too. Navigating here from the top pill expands the focused card.
  useEffect(() => {
    if (decided) setCollapsed(true)
  }, [entry.id, !!decided])
  useEffect(() => {
    if (highlight) setCollapsed(false)
  }, [highlight])

  const origin = elicitationOrigin(entry)
  const ctx = entry.context ?? {}
  const pres = entry.presentation ?? {}
  const isWorkspaceApproval = entry.purpose === 'workspace.mount_approval' || ctx.action === 'mount.add'
  const isCredentialToken = entry.purpose === 'credential.token'
  const isOAuthDevice = entry.purpose === 'credential.oauth_device' || pres.kind === 'oauth_device'
  const isDecision = entry.mode === 'decision'
  const isForm = entry.mode === 'form'
  const isURL = entry.mode === 'url'

  const put = async (action: ElicitationAction) => {
    if (busy) return
    setBusy(action)
    setError('')
    try {
      let content: Record<string, any> | undefined
      let secretValues: Record<string, string> | undefined
      if (action === 'accept' && isForm) {
        const built = buildFormContent(fields, values, secrets, t)
        if (Object.keys(built.content).length > 0) content = built.content
        if (Object.keys(built.secretValues).length > 0) secretValues = built.secretValues
      }
      await onAnswer(entry, {
        action,
        content,
        note: note.trim() || undefined,
        secretValues,
      })
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(null)
    }
  }

  const acceptLabel = isWorkspaceApproval ? t('approvals.approve') : isCredentialToken ? t('credentialPrompt.save') : t('elicitations.accept')
  const declineLabel = isWorkspaceApproval ? t('approvals.reject') : t('elicitations.decline')
  const url = entry.url || (typeof pres.verification_uri_complete === 'string' ? pres.verification_uri_complete : '') || (typeof pres.verification_uri === 'string' ? pres.verification_uri : '')
  const userCode = typeof pres.user_code === 'string' ? pres.user_code : ''
  const expires = parseExpiry(entry.expires_at)

  const btn = (variant: 'accent' | 'ghost' | 'danger'): CSSProperties => ({
    cursor: busy ? 'default' : 'pointer',
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    height: 32,
    boxSizing: 'border-box',
    padding: '0 14px',
    borderRadius: 4,
    fontSize: fontSizes.sm,
    lineHeight: 1.2,
    whiteSpace: 'nowrap',
    userSelect: 'none',
    background: 'transparent',
    color: variant === 'accent' ? colors.accent : variant === 'danger' ? colors.toolFailed : colors.textDim,
    border: '1px solid ' + (variant === 'accent' ? colors.accent : variant === 'danger' ? colors.border : colors.border),
    opacity: busy ? 0.6 : 1,
  })

  const responseLabel = decided
    ? decided.action === 'accept'
      ? t('elicitations.accepted')
      : decided.action === 'decline'
        ? t('elicitations.declined')
        : t('elicitations.cancelled')
    : ''
  const responseColor = decided?.action === 'accept'
    ? colors.toolCompleted
    : decided?.action === 'decline'
      ? colors.toolFailed
      : colors.textDim

  const body = (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8, minWidth: 0 }}>
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, flexWrap: 'wrap' }}>
        <strong style={{ color: colors.text, fontSize: fontSizes.md, wordBreak: 'break-all' }}>{origin}</strong>
        <span style={{
          fontSize: fontSizes.xs, color: colors.accent, border: '1px solid ' + colors.accent + '66',
          borderRadius: 4, padding: '0 5px', lineHeight: '17px', whiteSpace: 'nowrap',
        }}>
          {t(`elicitations.mode.${entry.mode}`)}
        </span>
        {entry.purpose && entry.purpose !== 'workspace.mount_approval' && (
          <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', wordBreak: 'break-all' }}>
            {entry.purpose}
          </span>
        )}
        <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginLeft: 'auto', whiteSpace: 'nowrap' }}>
          {formatTime(entry.timestamp)}
        </span>
        {collapsible && (
          <span
            role="button"
            aria-expanded={!isCollapsed}
            title={isCollapsed ? t('sidebar.section.expand') : t('sidebar.section.collapse')}
            onClick={() => setCollapsed(v => !v)}
            className="btn-hover"
            style={{
              flexShrink: 0, cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
              display: 'inline-flex', alignItems: 'center',
              fontSize: fontSizes.sm, lineHeight: '20px',
              padding: '2px 8px', margin: '-2px -4px',
              borderRadius: 4, color: colors.textDim,
            }}
          >
            {isCollapsed ? t('elicitations.expand') : t('elicitations.collapse')}
          </span>
        )}
      </div>
      {entry.message && (
        <div style={{
          color: colors.text, fontSize: fontSizes.sm, lineHeight: 1.55, wordBreak: 'break-word', minWidth: 0,
          ...(isCollapsed ? { whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' } : {}),
        }}>
          {entry.message}
        </div>
      )}
      {decided && (
        <div style={{
          fontSize: fontSizes.sm, color: responseColor,
          ...(isCollapsed ? { whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' } : {}),
        }}>
          {responseLabel}
          {decided.note ? ` · ${decided.note}` : ''}
          {decided.timestamp ? ` · ${formatTime(decided.timestamp)}` : ''}
        </div>
      )}
      {!isCollapsed && (
        <>
      {expires && !decided && (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('elicitations.expires', { time: expires })}</div>
      )}

      {isDecision && typeof ctx.path === 'string' && ctx.path && (
        <div style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: fontSizes.sm, color: colors.text, wordBreak: 'break-all' }}>
          {ctx.path}
        </div>
      )}

      {!decided && isDecision && (
        <>
          {Object.keys(ctx).length > 0 && (
            <div style={{ background: colors.bg, border: '1px solid ' + colors.borderLight, borderRadius: 4, padding: '6px 8px' }}>
              <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginBottom: 2 }}>{t('elicitations.context')}</div>
              <CollapsibleCode code={JSON.stringify(ctx, null, 2)} language="json" foldHeight={100} />
            </div>
          )}
          <input
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder={t('approvals.notePlaceholder')}
            disabled={!!busy}
            style={{
              width: '100%', boxSizing: 'border-box', height: 32, padding: '0 10px',
              fontSize: fontSizes.sm, background: colors.bg, border: '1px solid ' + colors.border,
              color: colors.text, outline: 'none',
            }}
          />
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
            <button type="button" onClick={() => { void put('accept') }} disabled={!!busy} style={btn('accent')}>{acceptLabel}</button>
            <button type="button" onClick={() => { void put('decline') }} disabled={!!busy} style={btn('danger')}>{declineLabel}</button>
            <button type="button" onClick={() => { void put('cancel') }} disabled={!!busy} style={btn('ghost')}>{t('elicitations.cancel')}</button>
          </div>
        </>
      )}

      {!decided && isForm && (
        <>
          <SchemaFields
            fields={fields}
            values={values}
            secrets={secrets}
            onChange={(name, value) => setValues((v) => ({ ...v, [name]: value }))}
            onSecretChange={(name, value) => setSecrets((s) => ({ ...s, [name]: value }))}
            disabled={!!busy}
          />
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
            <button type="button" onClick={() => { void put('accept') }} disabled={!!busy} style={btn('accent')}>
              {busy === 'accept' ? (isCredentialToken ? t('credentialPrompt.saving') : t('elicitations.saving')) : (isCredentialToken ? t('credentialPrompt.save') : t('elicitations.submit'))}
            </button>
            <button type="button" onClick={() => { void put('cancel') }} disabled={!!busy} style={btn('ghost')}>{t('elicitations.cancel')}</button>
          </div>
        </>
      )}

      {!decided && isURL && (
        <>
          {url && (
            <a href={url} target="_blank" rel="noreferrer" style={{ color: colors.accent, wordBreak: 'break-all', fontSize: fontSizes.sm }}>
              {url}
            </a>
          )}
          {userCode && (
            <div style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 20, letterSpacing: 2, color: colors.text }}>
              {userCode}
            </div>
          )}
          {isOAuthDevice && (
            <div style={{ color: colors.textDim, fontSize: fontSizes.xs }}>
              {t('elicitations.oauthWaiting')}
            </div>
          )}
          {!isOAuthDevice && entry.message === undefined && (
            <div style={{ color: colors.textDim, fontSize: fontSizes.xs }}>{t('elicitations.urlWaiting')}</div>
          )}
          {Object.keys(pres).length > 0 && !isOAuthDevice && (
            <div style={{ background: colors.bg, border: '1px solid ' + colors.borderLight, borderRadius: 4, padding: '6px 8px' }}>
              <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginBottom: 2 }}>{t('elicitations.context')}</div>
              <CollapsibleCode code={JSON.stringify(pres, null, 2)} language="json" foldHeight={100} />
            </div>
          )}
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
            {!isOAuthDevice && (
              <>
                <button type="button" onClick={() => { void put('accept') }} disabled={!!busy} style={btn('accent')}>{t('elicitations.accept')}</button>
                <button type="button" onClick={() => { void put('decline') }} disabled={!!busy} style={btn('danger')}>{t('elicitations.decline')}</button>
              </>
            )}
            <button type="button" onClick={() => { void put('cancel') }} disabled={!!busy} style={btn('ghost')}>{t('elicitations.cancel')}</button>
          </div>
        </>
      )}

      {decided?.content && Object.keys(decided.content).length > 0 && (
        <div style={{ background: colors.bg, border: '1px solid ' + colors.borderLight, borderRadius: 4, padding: '6px 8px' }}>
          <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginBottom: 2 }}>{t('elicitations.response')}</div>
          <CollapsibleCode code={JSON.stringify(decided.content, null, 2)} language="json" foldHeight={100} />
        </div>
      )}

      {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</div>}
        </>
      )}
    </div>
  )

  if (embedded) return body
  return (
    <div
      id={anchorId}
      data-elicitation-id={entry.id}
      data-focused={highlight ? 'true' : undefined}
      style={{
        border: '1px solid ' + (decided ? colors.border : colors.accent),
        borderRadius: 4,
        padding: '12px 16px',
        marginBottom: 10,
        background: decided ? colors.bg : colors.bgLight,
        opacity: decided ? 0.78 : 1,
        boxShadow: highlight ? '0 0 0 2px ' + colors.accent + '66' : undefined,
        scrollMarginTop: 16,
      }}
    >
      {body}
    </div>
  )
}
