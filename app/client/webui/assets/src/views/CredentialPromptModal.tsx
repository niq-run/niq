import { useEffect, useState, type CSSProperties } from 'react'
import Modal from '../components/ui/Modal'
import { useTheme } from '../theme'
import { useI18n } from '../i18n'
import type { CredentialPrompt } from '../services/api'

interface Props {
  prompt: CredentialPrompt | null
  onSubmitToken: (id: string, value: string) => Promise<void>
  onCancel: (id: string) => Promise<void>
}

// CredentialPromptModal renders the active pending credential prompt.
//
// token: asks the user to enter the fixed token. The submit handler calls the
// project API, which writes the secret directly to the secret store; the token
// value never enters a bus event.
// oauth: shows the device authorization URL + user code while the credential
// worker polls the token endpoint in the background.
export default function CredentialPromptModal({ prompt, onSubmitToken, onCancel }: Props) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    setValue('')
    setError('')
    setBusy(false)
  }, [prompt?.flow_id])

  if (!prompt) return null
  const title = prompt.label || prompt.provider || prompt.name || t('credentialPrompt.title')
  const url = prompt.verification_uri_complete || prompt.verification_uri
  const inputStyle: CSSProperties = {
    width: '100%', boxSizing: 'border-box', height: 34, padding: '0 10px',
    fontSize: 13, background: colors.bg, border: '1px solid ' + colors.border,
    color: colors.text, outline: 'none',
  }
  const button = (accent: boolean): CSSProperties => ({
    cursor: busy ? 'default' : 'pointer', height: 32, padding: '0 14px',
    borderRadius: 4, fontSize: 13, whiteSpace: 'nowrap',
    background: accent ? colors.accent : 'transparent',
    color: accent ? colors.bg : colors.textDim,
    border: '1px solid ' + (accent ? colors.accent : colors.border),
    opacity: busy ? 0.6 : 1,
  })

  const submit = async () => {
    if (prompt.kind !== 'token') return
    const token = value.trim()
    if (!token) {
      setError(t('credentialPrompt.valueRequired'))
      return
    }
    setBusy(true)
    setError('')
    try {
      await onSubmitToken(prompt.flow_id, token)
      setValue('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  const cancel = async () => {
    setBusy(true)
    setError('')
    try {
      await onCancel(prompt.flow_id)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal onClose={() => { void cancel() }} title={t('credentialPrompt.heading', { name: title })} width={460} zIndex={320} padded={false}>
      <div style={{ padding: 16, display: 'flex', flexDirection: 'column', gap: 10 }}>
        {prompt.reason && <div style={{ color: colors.textDim, fontSize: 13 }}>{prompt.reason}</div>}
        {prompt.kind === 'token' && (
          <>
            <div style={{ color: colors.textDim, fontSize: 13 }}>
              {t('credentialPrompt.tokenHint', { name: prompt.name })}
            </div>
            <input
              type="password"
              autoFocus
              value={value}
              onChange={e => setValue(e.target.value)}
              onKeyDown={e => { if (e.key === 'Enter') void submit() }}
              placeholder={t('credentialPrompt.tokenPlaceholder')}
              style={inputStyle}
            />
          </>
        )}
        {prompt.kind === 'oauth' && (
          <>
            <div style={{ color: colors.textDim, fontSize: 13 }}>
              {prompt.message || t('credentialPrompt.oauthHint')}
            </div>
            {url && (
              <a href={url} target="_blank" rel="noreferrer" style={{ color: colors.accent, wordBreak: 'break-all', fontSize: 13 }}>
                {url}
              </a>
            )}
            {prompt.user_code && (
              <div style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 20, letterSpacing: 2, color: colors.text }}>
                {prompt.user_code}
              </div>
            )}
            <div style={{ color: colors.textDim, fontSize: 12 }}>{t('credentialPrompt.oauthWaiting')}</div>
          </>
        )}
        {error && <div style={{ color: colors.toolFailed, fontSize: 12 }}>{error}</div>}
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 4 }}>
          <button type="button" onClick={() => { void cancel() }} disabled={busy} style={button(false)}>
            {t('credentialPrompt.cancel')}
          </button>
          {prompt.kind === 'token' && (
            <button type="button" onClick={() => { void submit() }} disabled={busy} style={button(true)}>
              {busy ? t('credentialPrompt.saving') : t('credentialPrompt.save')}
            </button>
          )}
        </div>
      </div>
    </Modal>
  )
}
