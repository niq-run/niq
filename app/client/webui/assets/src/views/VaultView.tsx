import { useEffect, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { deleteVault, fetchVault, putVault, type VaultEntry } from '../services/api'
import { Field, TextInput, buttonStyles } from '../components/ui/Form'
import Modal from '../components/ui/Modal'
import ViewHeader from '../components/shell/ViewHeader'

// VaultView manages the shared credential store (standalone level: one store for
// every project on this machine).
//
// The list endpoint never returns a value, so a saved credential shows as "set"
// and can only be replaced — the browser never holds a token it did not just
// type. Names may contain slashes (`openai/main`) to group entries; that is a
// view, not a hierarchy, and there are no per-scope permissions.
export default function VaultView() {
  const { colors } = useTheme()
  const { t } = useI18n()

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

  const reload = () => {
    fetchVault()
      .then((res) => {
        setEntries(res.entries || [])
        setLoadError('')
      })
      .catch((err) => setLoadError(String(err.message || err)))
  }
  useEffect(reload, [])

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

  // One header action: the accent primary entry, shaped like the project page's.
  const newPill = (
    <span
      onClick={openNew}
      className="btn-hover"
      style={{
        cursor: 'pointer',
        fontSize: fontSizes.sm,
        color: colors.accent,
        border: '1px solid ' + colors.accent,
        borderRadius: 4,
        padding: '3px 10px',
        userSelect: 'none',
        whiteSpace: 'nowrap',
      }}
    >
      {t('vault.new')}
    </span>
  )

  return (
    <div style={{ height: '100%', display: 'flex', flexDirection: 'column' }}>
      <ViewHeader title={t('vault.title')} count={entries.length} right={newPill} />
      <div style={{ padding: '16px 24px', overflow: 'auto' }}>
        <p style={{ margin: '0 0 14px', fontSize: fontSizes.sm, color: colors.textMuted, lineHeight: 1.6 }}>
          {t('vault.description')}
        </p>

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
                style={{ ...buttonStyles(colors).ghost, height: 28, padding: '0 10px', fontSize: fontSizes.sm, cursor: busy ? 'default' : 'pointer' }}
              >
                {t('vault.replace')}
              </span>
              <span
                onClick={() => { if (!busy) void remove(e.name) }}
                className={busy ? undefined : 'btn-hover'}
                style={{ ...buttonStyles(colors).danger, height: 28, padding: '0 10px', fontSize: fontSizes.sm, cursor: busy ? 'default' : 'pointer' }}
              >
                {t('vault.delete')}
              </span>
            </div>
          ))}
        </div>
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
