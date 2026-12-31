import { useEffect, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import {
  deleteVault, fetchVault, putVault,
  fetchClientCredentials, issueClientCredential, revokeClientCredential,
  putBasicCredential, deleteBasicCredential,
  type VaultEntry,
} from '../services/api'
import type { ClientCredential, IssuedClientCredential } from '../types'
import { Field, TextInput, buttonStyles } from '../components/ui/Form'
import SegmentedControl from '../components/ui/SegmentedControl'
import Modal from '../components/ui/Modal'
import ViewHeader from '../components/shell/ViewHeader'
import { copyText } from '../services/clipboard'

// VaultView is the credential management surface. It is split into two clearly
// separate halves:
//
// - Client credentials: gateway caller credentials (client.json) that external
//   clients present when calling INTO this niq instance — the operator Basic
//   Auth pair and named API tokens. Plaintext secrets are shown once at issue
//   time and only digests are stored. Worker credentials (worker.json) are
//   bound to a project + worker and are managed from the project's worker UI.
// - Outbound credentials: the shared Vault store (standalone level: one store
//   for every project on this machine) referenced by providers, workers and
//   MCP servers as `vault://name` when calling outward.
//
// The outbound list endpoint never returns a value, so a saved credential shows
// as "set" and can only be replaced — the browser never holds a token it did
// not just type. Names may contain slashes (`openai/main`) to group entries;
// that is a view, not a hierarchy, and there are no per-scope permissions.
type CredentialTab = 'client' | 'outbound'

export default function VaultView() {
  const { colors } = useTheme()
  const { t } = useI18n()

  const [tab, setTab] = useState<CredentialTab>('outbound')

  // ── Outbound (Vault) state ──
  const [entries, setEntries] = useState<VaultEntry[]>([])
  const [loadError, setLoadError] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  // The write dialog: creating a new entry, or replacing an existing one (its
  // name is fixed — a replacement must not silently create a second key).
  const [form, setForm] = useState<{ mode: 'new' | 'replace'; name: string } | null>(null)
  const [name, setName] = useState('')
  const [value, setValue] = useState('')

  // ── Inbound (gateway client credentials) state ──
  const [clientCreds, setClientCreds] = useState<ClientCredential[]>([])
  const basic = clientCreds.find((c) => c.kind === 'basic') ?? null
  const tokens = clientCreds.filter((c) => c.kind !== 'basic')
  const basicName = basic ? (basic.user || basic.name) : ''
  const [clientLoading, setClientLoading] = useState(false)
  const [clientLoadError, setClientLoadError] = useState('')
  const [clientError, setClientError] = useState('')
  const [clientNotice, setClientNotice] = useState('')
  const [clientBusy, setClientBusy] = useState(false)
  const [clientReload, setClientReload] = useState(0)
  const [basicForm, setBasicForm] = useState<null | 'set' | 'change'>(null)
  const [basicUser, setBasicUser] = useState('')
  const [basicPass, setBasicPass] = useState('')
  const [basicBusy, setBasicBusy] = useState(false)
  const [basicError, setBasicError] = useState('')
  const [issueOpen, setIssueOpen] = useState(false)
  const [issueName, setIssueName] = useState('')
  const [issueBusy, setIssueBusy] = useState(false)
  const [issueError, setIssueError] = useState('')
  const [issued, setIssued] = useState<IssuedClientCredential | null>(null)
  const [issuedCopied, setIssuedCopied] = useState(false)
  const [issuedCopyError, setIssuedCopyError] = useState('')

  const reload = () => {
    fetchVault()
      .then((res) => {
        setEntries(res.entries || [])
        setLoadError('')
      })
      .catch((err) => setLoadError(String(err.message || err)))
  }
  useEffect(reload, [])

  useEffect(() => {
    if (tab !== 'client') return
    let alive = true
    setClientLoading(true)
    setClientLoadError('')
    fetchClientCredentials()
      .then((list) => { if (alive) setClientCreds(list) })
      .catch((err) => { if (alive) setClientLoadError(String(err.message || err)) })
      .finally(() => { if (alive) setClientLoading(false) })
    return () => { alive = false }
  }, [tab, clientReload])

  const switchTab = (next: CredentialTab) => {
    setTab(next)
    setError('')
    setNotice('')
    setClientError('')
    setClientNotice('')
  }

  // ── Outbound actions ──
  const openNew = () => {
    setForm({ mode: 'new', name: '' })
    setName('')
    setValue('')
    setError('')
    setNotice('')
  }

  const openReplace = (n: string) => {
    setForm({ mode: 'replace', name: n })
    setName(n)
    setValue('')
    setError('')
    setNotice('')
  }

  const closeForm = () => {
    setForm(null)
    setError('')
    setNotice('')
  }

  const save = async () => {
    const n = name.trim()
    if (!n) {
      setError(t('vault.nameRequired'))
      return
    }
    if (!value) {
      setError(t('vault.valueRequired'))
      return
    }
    setBusy(true)
    setError('')
    try {
      await putVault(n, value)
      setValue('')
      closeForm()
      reload()
    } catch (err: any) {
      setError(String(err.message || err))
    } finally {
      setBusy(false)
    }
  }

  const remove = async (n: string) => {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await deleteVault(n)
      setNotice(t('vault.deleted', { name: n }))
      reload()
    } catch (err: any) {
      setError(String(err.message || err))
    } finally {
      setBusy(false)
    }
  }

  // ── Client credential actions ──
  const openBasic = (mode: 'set' | 'change') => {
    setBasicForm(mode)
    setBasicUser(mode === 'change' ? basicName : '')
    setBasicPass('')
    setBasicError('')
    setClientError('')
    setClientNotice('')
  }

  const closeBasic = () => {
    setBasicForm(null)
    setBasicError('')
  }

  const saveBasic = async () => {
    if (basicBusy) return
    const user = basicUser.trim()
    if (!user) {
      setBasicError(t('inbound.basic.userRequired'))
      return
    }
    if (!basicPass) {
      setBasicError(t('inbound.basic.passRequired'))
      return
    }
    setBasicBusy(true)
    setBasicError('')
    try {
      await putBasicCredential(user, basicPass)
      setBasicPass('')
      setBasicForm(null)
      setClientNotice(t('inbound.basic.saved'))
      setClientReload((v) => v + 1)
    } catch (err: any) {
      setBasicError(String(err.message || err))
    } finally {
      setBasicBusy(false)
    }
  }

  const removeBasic = async () => {
    if (basicBusy) return
    setBasicBusy(true)
    setClientError('')
    setClientNotice('')
    try {
      await deleteBasicCredential()
      setClientNotice(t('inbound.basic.removed'))
      setClientReload((v) => v + 1)
    } catch (err: any) {
      setClientError(String(err.message || err))
    } finally {
      setBasicBusy(false)
    }
  }

  const openIssue = (existingName = '') => {
    setIssueOpen(true)
    setIssueName(existingName)
    setIssueError('')
    setClientError('')
    setClientNotice('')
  }

  const closeIssue = () => {
    setIssueOpen(false)
    setIssueError('')
  }

  const submitIssue = async () => {
    if (issueBusy) return
    const n = issueName.trim()
    if (!n) {
      setIssueError(t('inbound.tokenNameRequired'))
      return
    }
    setIssueBusy(true)
    setIssueError('')
    try {
      const res = await issueClientCredential(n)
      setIssued(res)
      setIssuedCopied(false)
      setIssuedCopyError('')
      setIssueOpen(false)
      setClientReload((v) => v + 1)
    } catch (err: any) {
      setIssueError(String(err.message || err))
    } finally {
      setIssueBusy(false)
    }
  }

  const copyIssued = async () => {
    if (!issued) return
    try {
      await copyText(issued.credential)
      setIssuedCopied(true)
      setIssuedCopyError('')
    } catch {
      setIssuedCopied(false)
      setIssuedCopyError(t('inbound.copyFailed'))
    }
  }

  const revokeToken = async (tok: ClientCredential) => {
    if (clientBusy) return
    setClientBusy(true)
    setClientError('')
    setClientNotice('')
    try {
      const revoked = await revokeClientCredential(tok.name)
      setClientNotice(revoked.includes(tok.name) ? t('inbound.revokedOne', { name: tok.name }) : t('inbound.revokedNone'))
      setClientReload((v) => v + 1)
    } catch (err: any) {
      setClientError(String(err.message || err))
    } finally {
      setClientBusy(false)
    }
  }

  // One header action: the accent primary entry, shaped like the project page's.
  const headerPill = (label: string, onClick: () => void, disabled = false) => (
    <span
      onClick={() => { if (!disabled) onClick() }}
      className={disabled ? undefined : 'btn-hover'}
      style={{
        cursor: disabled ? 'default' : 'pointer',
        fontSize: fontSizes.sm,
        color: colors.accent,
        border: '1px solid ' + colors.accent,
        borderRadius: 4,
        padding: '3px 10px',
        userSelect: 'none',
        whiteSpace: 'nowrap',
        opacity: disabled ? 0.5 : 1,
      }}
    >
      {label}
    </span>
  )

  const newPill = headerPill(t('vault.new'), openNew)
  const issuePill = headerPill(t('inbound.issue'), () => openIssue())
  const rowBtn = (kind: 'ghost' | 'danger' | 'accent', disabled = false) => ({
    ...buttonStyles(colors)[kind],
    height: 28,
    padding: '0 10px',
    fontSize: fontSizes.sm,
    cursor: disabled ? 'default' : 'pointer',
    opacity: disabled ? 0.6 : 1,
  })

  const descStyle = {
    margin: '0 0 14px',
    fontSize: fontSizes.sm,
    color: colors.textMuted,
    lineHeight: 1.6,
  }

  return (
    <div style={{ height: '100%', display: 'flex', flexDirection: 'column' }}>
      <ViewHeader
        title={t('vault.title')}
        right={tab === 'client' ? issuePill : newPill}
      />
      <div style={{ padding: '16px 24px', overflow: 'auto' }}>
        <div style={{ marginBottom: 12 }}>
          <SegmentedControl
            value={tab}
            onChange={switchTab}
            size="md"
            ariaLabel={t('vault.tab.label')}
            options={[
              { value: 'client', label: t('vault.tab.client') },
              { value: 'outbound', label: t('vault.tab.outbound') },
            ]}
          />
        </div>
        <p style={descStyle}>
          {tab === 'client' ? t('inbound.description') : t('vault.description')}
        </p>

        {tab === 'outbound' && (
          <>
            {loadError && <div style={{ color: colors.toolFailed, marginBottom: 10 }}>{loadError}</div>}
            {error && !form && <div style={{ color: colors.toolFailed, marginBottom: 10, fontSize: fontSizes.sm }}>{error}</div>}
            {notice && !form && <div style={{ color: colors.textMuted, marginBottom: 10, fontSize: fontSizes.sm }}>{notice}</div>}

            {/* Existing entries: name + when it was last set + replace/delete. No
                value is shown because the server never sends one. */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {entries.length === 0 && !loadError && (
                <div style={{ color: colors.textDim, fontSize: fontSizes.sm }}>{t('vault.empty')}</div>
              )}
              {entries.map((e) => (
                <div
                  key={e.name}
                  style={{
                    display: 'flex', alignItems: 'center', gap: 10, padding: '10px 14px',
                    border: '1px solid ' + colors.border, borderRadius: 4,
                  }}
                >
                  <code style={{ fontSize: fontSizes.sm, color: colors.text, flex: 1, minWidth: 0, wordBreak: 'break-all' }}>{e.name}</code>
                  <span style={{ fontSize: fontSizes.xs, color: colors.textDimmed, whiteSpace: 'nowrap' }}>
                    {t('vault.set')}
                    {' · '}
                    <span title={e.updated_at}>{vaultTime(e.updated_at)}</span>
                  </span>
                  <span
                    onClick={() => { if (!busy) openReplace(e.name) }}
                    className={busy ? undefined : 'btn-hover'}
                    style={rowBtn('ghost', busy)}
                  >
                    {t('vault.replace')}
                  </span>
                  <span
                    onClick={() => { if (!busy) void remove(e.name) }}
                    className={busy ? undefined : 'btn-hover'}
                    style={rowBtn('danger', busy)}
                  >
                    {t('vault.delete')}
                  </span>
                </div>
              ))}
            </div>
          </>
        )}

        {tab === 'client' && (
          <>
            {clientLoadError && <div style={{ color: colors.toolFailed, marginBottom: 10, fontSize: fontSizes.sm }}>{clientLoadError}</div>}
            {clientError && <div style={{ color: colors.toolFailed, marginBottom: 10, fontSize: fontSizes.sm }}>{clientError}</div>}
            {clientNotice && <div style={{ color: colors.textMuted, marginBottom: 10, fontSize: fontSizes.sm }}>{clientNotice}</div>}
            {clientLoading && clientCreds.length === 0 && (
              <div style={{ color: colors.textDim, fontSize: fontSizes.sm }}>{t('inbound.loading')}</div>
            )}

            {/* Operator Basic Auth card. */}
            <div style={{ border: '1px solid ' + colors.border, borderRadius: 4, padding: '12px 14px', marginBottom: 20 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 6 }}>
                <span style={{ fontSize: fontSizes.md, fontWeight: 600, color: colors.text }}>{t('inbound.basic.title')}</span>
                <span style={{ marginLeft: 'auto', display: 'flex', gap: 6, flexWrap: 'wrap', justifyContent: 'flex-end' }}>
                  {basic ? (
                    <>
                      <span
                        onClick={() => { if (!basicBusy) openBasic('change') }}
                        className={basicBusy ? undefined : 'btn-hover'}
                        style={rowBtn('ghost', basicBusy)}
                      >
                        {t('inbound.basic.change')}
                      </span>
                      <span
                        onClick={() => { if (!basicBusy) void removeBasic() }}
                        className={basicBusy ? undefined : 'btn-hover'}
                        style={rowBtn('danger', basicBusy)}
                      >
                        {t('inbound.basic.remove')}
                      </span>
                    </>
                  ) : (
                    <span
                      onClick={() => { if (!basicBusy) openBasic('set') }}
                      className={basicBusy ? undefined : 'btn-hover'}
                      style={rowBtn('ghost', basicBusy)}
                    >
                      {t('inbound.basic.set')}
                    </span>
                  )}
                </span>
              </div>
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, lineHeight: 1.6, marginBottom: 10 }}>
                {t('inbound.basic.desc')}
              </div>
              {basic ? (
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.6 }}>
                  <span>
                    {t('inbound.basic.user')}: <code style={{ fontSize: fontSizes.sm, color: colors.text }}>{basicName}</code>
                  </span>
                  {basic.created_at && (
                    <span title={basic.created_at}>{t('inbound.created', { time: vaultTime(basic.created_at) })}</span>
                  )}
                </div>
              ) : (
                <div style={{ fontSize: fontSizes.sm, color: colors.textDim }}>{t('inbound.basic.notSet')}</div>
              )}
            </div>

            {/* Named API tokens. */}
            <div style={{ marginBottom: 4 }}>
              <span style={{ fontSize: fontSizes.md, fontWeight: 600, color: colors.text }}>{t('inbound.tokens.title')}</span>
            </div>
            <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, lineHeight: 1.6, marginBottom: 10 }}>
              {t('inbound.tokens.desc')}
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {!clientLoading && tokens.length === 0 && !clientLoadError && (
                <div style={{ color: colors.textDim, fontSize: fontSizes.sm }}>{t('inbound.empty')}</div>
              )}
              {tokens.map((tok) => (
                <div
                  key={tok.name}
                  style={{
                    display: 'flex', alignItems: 'center', gap: 10, padding: '10px 14px',
                    border: '1px solid ' + colors.border, borderRadius: 4,
                  }}
                >
                  <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', gap: 4 }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <code style={{ fontSize: fontSizes.sm, color: colors.text, wordBreak: 'break-all' }}>{tok.name}</code>
                      <span
                        style={{
                          fontSize: fontSizes.xs, padding: '1px 6px', borderRadius: 4,
                          border: '1px solid ' + colors.border, color: colors.textDim,
                        }}
                      >
                        {t('inbound.kind.token')}
                      </span>
                    </div>
                    {tok.created_at && (
                      <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.6 }}>
                        <span title={tok.created_at}>{t('inbound.created', { time: vaultTime(tok.created_at) })}</span>
                      </div>
                    )}
                  </div>
                  <div style={{ display: 'flex', gap: 6, flexShrink: 0, flexWrap: 'wrap', justifyContent: 'flex-end' }}>
                    <span
                      onClick={() => { if (!clientBusy) openIssue(tok.name) }}
                      className={clientBusy ? undefined : 'btn-hover'}
                      style={rowBtn('ghost', clientBusy)}
                    >
                      {t('inbound.rotate')}
                    </span>
                    <span
                      onClick={() => { if (!clientBusy) void revokeToken(tok) }}
                      className={clientBusy ? undefined : 'btn-hover'}
                      style={rowBtn('danger', clientBusy)}
                    >
                      {t('inbound.revoke')}
                    </span>
                  </div>
                </div>
              ))}
            </div>
          </>
        )}
      </div>

      {form && (
        <Modal
          onClose={closeForm}
          title={form.mode === 'replace' ? t('vault.replaceTitle', { name: form.name }) : t('vault.newTitle')}
          width={480}
          footer={(
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <span onClick={closeForm} className="btn-hover" style={buttonStyles(colors).ghost}>{t('vault.cancel')}</span>
              <span
                onClick={() => { if (!busy) void save() }}
                className={busy ? undefined : 'btn-hover'}
                style={{ ...buttonStyles(colors).accent, cursor: busy ? 'default' : 'pointer', opacity: busy ? 0.6 : 1 }}
              >
                {busy ? t('vault.saving') : t('vault.save')}
              </span>
            </div>
          )}
        >
          <Field label={t('vault.name')} hint={form.mode === 'new' ? t('vault.nameHint') : undefined}>
            <TextInput
              value={name}
              placeholder="openai/main"
              spellCheck={false}
              autoFocus={form.mode === 'new'}
              disabled={form.mode === 'replace'}
              onChange={(ev) => setName(ev.target.value)}
              onKeyDown={(ev) => { if (ev.key === 'Enter') void save() }}
            />
          </Field>
          <Field label={t('vault.value')} hint={t('vault.hint')}>
            <TextInput
              value={value}
              type="password"
              autoComplete="off"
              autoFocus={form.mode === 'replace'}
              placeholder={t('vault.valuePlaceholder')}
              onChange={(ev) => setValue(ev.target.value)}
              onKeyDown={(ev) => { if (ev.key === 'Enter') void save() }}
            />
          </Field>
          {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</div>}
        </Modal>
      )}

      {basicForm && (
        <Modal
          onClose={closeBasic}
          title={basicForm === 'change' ? t('inbound.basic.changeTitle') : t('inbound.basic.setTitle')}
          width={460}
          footer={(
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <span onClick={closeBasic} className="btn-hover" style={buttonStyles(colors).ghost}>{t('inbound.cancel')}</span>
              <span
                onClick={() => { if (!basicBusy) void saveBasic() }}
                className={basicBusy ? undefined : 'btn-hover'}
                style={{ ...buttonStyles(colors).accent, cursor: basicBusy ? 'default' : 'pointer', opacity: basicBusy ? 0.6 : 1 }}
              >
                {basicBusy ? t('inbound.basic.saving') : t('inbound.basic.save')}
              </span>
            </div>
          )}
        >
          <Field label={t('inbound.basic.user')}>
            <TextInput
              value={basicUser}
              spellCheck={false}
              autoComplete="username"
              autoFocus={basicForm === 'set'}
              disabled={basicBusy}
              onChange={(ev) => setBasicUser(ev.target.value)}
            />
          </Field>
          <Field label={t('inbound.basic.pass')} hint={t('inbound.basic.sessionHint')}>
            <TextInput
              value={basicPass}
              type="password"
              autoComplete="new-password"
              autoFocus={basicForm === 'change'}
              disabled={basicBusy}
              onChange={(ev) => setBasicPass(ev.target.value)}
              onKeyDown={(ev) => { if (ev.key === 'Enter') void saveBasic() }}
            />
          </Field>
          {basicError && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{basicError}</div>}
        </Modal>
      )}

      {issueOpen && (
        <Modal
          onClose={closeIssue}
          title={t('inbound.issueTitle')}
          width={480}
          footer={(
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <span onClick={closeIssue} className="btn-hover" style={buttonStyles(colors).ghost}>{t('inbound.cancel')}</span>
              <span
                onClick={() => { if (!issueBusy) void submitIssue() }}
                className={issueBusy ? undefined : 'btn-hover'}
                style={{ ...buttonStyles(colors).accent, cursor: issueBusy ? 'default' : 'pointer', opacity: issueBusy ? 0.6 : 1 }}
              >
                {issueBusy ? t('inbound.issuing') : t('inbound.issueSubmit')}
              </span>
            </div>
          )}
        >
          <Field label={t('inbound.tokenName')} hint={t('inbound.tokenNameHint')}>
            <TextInput
              value={issueName}
              placeholder={t('inbound.tokenNamePlaceholder')}
              spellCheck={false}
              autoFocus
              disabled={issueBusy}
              onChange={(ev) => setIssueName(ev.target.value)}
              onKeyDown={(ev) => { if (ev.key === 'Enter') void submitIssue() }}
            />
          </Field>
          {issueError && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{issueError}</div>}
        </Modal>
      )}

      {issued && (
        <Modal
          onClose={() => setIssued(null)}
          title={t('inbound.issuedTitle')}
          width={520}
          footer={(
            <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
              <span
                onClick={() => setIssued(null)}
                className="btn-hover"
                style={buttonStyles(colors).accent}
              >
                {t('inbound.done')}
              </span>
            </div>
          )}
        >
          <div style={{ color: colors.warn, fontSize: fontSizes.sm, lineHeight: 1.6, marginBottom: 8 }}>
            {t('inbound.oneTimeHint')}
          </div>
          <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 8, lineHeight: 1.6 }}>
            {t('inbound.tokenUsageHint')}
          </div>
          <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 8, lineHeight: 1.6 }}>
            {t('inbound.tokenName')}: <code>{issued.name}</code>
          </div>
          <div style={{ fontSize: fontSizes.sm, color: colors.textMuted, marginBottom: 6 }}>{t('inbound.credential')}</div>
          <pre style={{ margin: 0, padding: 10, background: colors.bg, border: '1px solid ' + colors.border, borderRadius: 4, fontSize: fontSizes.sm, color: colors.text, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>{issued.credential}</pre>
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', marginTop: 10, flexWrap: 'wrap' }}>
            <span
              onClick={() => { void copyIssued() }}
              className="btn-hover"
              style={{ ...buttonStyles(colors).accent, height: 28, padding: '0 12px', fontSize: fontSizes.sm }}
            >
              {issuedCopied ? t('inbound.copied') : t('inbound.copy')}
            </span>
            {issuedCopyError && (
              <span style={{ fontSize: fontSizes.xs, color: colors.toolFailed }}>{issuedCopyError}</span>
            )}
          </div>
        </Modal>
      )}
    </div>
  )
}

// vaultTime renders the store's RFC3339 timestamp as a reading-friendly local
// time: the clock for today, a month-day for this year, a full date before
// that. A value that cannot be parsed is shown as-is rather than as
// "Invalid Date".
function vaultTime(raw: string): string {
  const ts = Date.parse(raw)
  if (Number.isNaN(ts)) return raw
  const d = new Date(ts)
  const now = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  if (d.toDateString() === now.toDateString()) return hm
  const md = `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  return d.getFullYear() === now.getFullYear() ? `${md} ${hm}` : `${d.getFullYear()}-${md}`
}
