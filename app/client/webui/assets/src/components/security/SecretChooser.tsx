import { useEffect, useState } from 'react'
import SegmentedControl from '../ui/SegmentedControl'
import TextButton from '../ui/TextButton'
import { TextInput } from '../ui/Form'
import { searchFieldStyle } from '../ui/MenuSearchInput'
import { fetchVault, type VaultEntry } from '../../services/api'
import { useI18n } from '../../i18n'
import { fontSizes, useTheme } from '../../theme'

type Mode = 'vault' | 'env' | 'file'

// SecretChooser produces a credential REFERENCE — `vault://name`, `env://NAME`
// or `file:///path`. It is the body of the credential picker: callers wrap it in
// their own dialog when they need extra fields around it (the MCP header dialog
// does). It never shows or accepts a raw secret value; creating an entry is the
// Credentials page's job.
export default function SecretChooser({ onPick, autoFocus = true }: {
  onPick: (ref: string) => void
  autoFocus?: boolean
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [mode, setMode] = useState<Mode>('vault')
  const [entries, setEntries] = useState<VaultEntry[]>([])
  const [loadError, setLoadError] = useState('')
  const [name, setName] = useState('') // env var name or file path
  const [query, setQuery] = useState('')

  useEffect(() => {
    fetchVault()
      .then((res) => {
        setEntries(res.entries || [])
        setLoadError('')
      })
      .catch((err) => setLoadError(String(err.message || err)))
  }, [])

  const filtered = query.trim()
    ? entries.filter((e) => e.name.toLowerCase().includes(query.trim().toLowerCase()))
    : entries

  const ref = mode === 'vault' ? '' : mode === 'env'
    ? (name.trim() ? 'env://' + name.trim() : '')
    : (name.trim() ? 'file://' + name.trim() : '')

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
      <SegmentedControl<Mode>
        value={mode}
        size="sm"
        fill
        options={[
          { value: 'vault', label: t('secret.picker.vault') },
          { value: 'env', label: t('secret.picker.env') },
          { value: 'file', label: t('secret.picker.file') },
        ]}
        onChange={(m) => { setMode(m); setName(''); setQuery('') }}
        ariaLabel={t('secret.picker.title')}
      />

      {mode === 'vault' && (
        <>
          <TextInput
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t('secret.picker.search')}
            autoFocus={autoFocus}
            className="niq-search-input"
            style={searchFieldStyle(colors, { padding: '8px 11px', fontSize: fontSizes.md })}
          />
          {loadError && <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{loadError}</span>}
          {!loadError && entries.length === 0 && (
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('secret.picker.vaultEmpty')}</span>
          )}
          {!loadError && entries.length > 0 && filtered.length === 0 && (
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('secret.picker.noMatch')}</span>
          )}
          {filtered.map((entry) => (
            <span
              key={entry.name}
              onClick={() => onPick('vault://' + entry.name)}
              className="btn-hover"
              style={{
                display: 'flex', alignItems: 'center', gap: 8,
                padding: '7px 10px', borderRadius: 4, cursor: 'pointer',
                border: '1px solid ' + colors.border,
              }}
            >
              <span style={{ color: colors.text, fontSize: fontSizes.sm, fontFamily: 'monospace' }}>{entry.name}</span>
              <span style={{ flex: 1 }} />
              <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>
                {t('secret.picker.vaultUse')}
              </span>
            </span>
          ))}
          <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs, lineHeight: 1.6 }}>
            {t('secret.picker.vaultHint')}
          </span>
        </>
      )}

      {mode !== 'vault' && (
        <>
          <TextInput
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={mode === 'env' ? 'OPENAI_API_KEY' : '/Users/me/.secrets/openai'}
            autoFocus={autoFocus}
          />
          <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, lineHeight: 1.6 }}>
            {mode === 'env' ? t('secret.picker.envHint') : t('secret.picker.fileHint')}
          </div>
          {ref && (
            <span style={{ color: colors.textDim, fontSize: fontSizes.sm, fontFamily: 'monospace' }}>{ref}</span>
          )}
          <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <TextButton tone="accent" disabled={!ref} onClick={() => ref && onPick(ref)}>
              {t('secret.picker.use')}
            </TextButton>
          </div>
        </>
      )}
    </div>
  )
}
