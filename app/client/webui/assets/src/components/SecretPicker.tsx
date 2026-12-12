import { useEffect, useState } from 'react'
import Modal from './Modal'
import SegmentedControl from './SegmentedControl'
import TextButton from './TextButton'
import { TextInput } from './Form'
import { fetchVault, type VaultEntry } from '../services/api'
import { useI18n } from '../i18n'
import { fontSizes, useTheme } from '../theme'

type Mode = 'vault' | 'env' | 'file'

// SecretPicker produces a credential REFERENCE — `vault://name`, `env://NAME`
// or `file:///path` — for a field that holds one. It never shows or accepts a
// raw secret value: creating an entry is the Credentials page's job, and this
// overlay only points a field at one.
export default function SecretPicker({ onClose, onPick }: {
  onClose: () => void
  onPick: (ref: string) => void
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
    <Modal
      onClose={onClose}
      title={t('secret.picker.title')}
      width={460}
      subHeader={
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
      }
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 10 }}>
          <TextButton onClick={onClose}>{t('secret.picker.cancel')}</TextButton>
          {mode !== 'vault' && (
            <TextButton tone="accent" disabled={!ref} onClick={() => ref && onPick(ref)}>
              {t('secret.picker.use')}
            </TextButton>
          )}
        </div>
      }
    >
      {mode === 'vault' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <TextInput
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t('secret.picker.search')}
            autoFocus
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
        </div>
      )}

      {mode !== 'vault' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <TextInput
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={mode === 'env' ? 'OPENAI_API_KEY' : '/Users/me/.secrets/openai'}
            autoFocus
          />
          <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, lineHeight: 1.6 }}>
            {mode === 'env' ? t('secret.picker.envHint') : t('secret.picker.fileHint')}
          </div>
          {ref && (
            <span style={{ color: colors.textDim, fontSize: fontSizes.sm, fontFamily: 'monospace' }}>{ref}</span>
          )}
        </div>
      )}
    </Modal>
  )
}
