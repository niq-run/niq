import { useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { TextInput } from './Form'
import SecretPicker from './SecretPicker'

// SecretInput is a text field with a credential picker built into it: the
// little "credential" chip sits inside the input's right edge, and choosing an
// entry fills the field with its reference. `compose` turns that reference into
// the field's actual shape — the default is the bare reference, while a header
// like Authorization needs `Bearer ${...}`.
export default function SecretInput({ value, onChange, placeholder, compose, disabled, autoFocus }: {
  value: string
  onChange: (value: string) => void
  placeholder?: string
  compose?: (ref: string) => string
  disabled?: boolean
  autoFocus?: boolean
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)

  return (
    <div style={{ position: 'relative', display: 'flex', alignItems: 'center', minWidth: 0 }}>
      <TextInput
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        disabled={disabled}
        autoFocus={autoFocus}
        style={{ paddingRight: disabled ? undefined : 52 }}
      />
      {!disabled && (
        <span
          role="button"
          onClick={() => setOpen(true)}
          className="btn-hover"
          title={t('secret.insertTitle')}
          style={{
            position: 'absolute', right: 5, top: '50%', transform: 'translateY(-50%)',
            display: 'inline-flex', alignItems: 'center', height: 22, padding: '0 6px',
            borderRadius: 4, background: colors.bgChip, border: '1px solid ' + colors.border,
            color: colors.textDim, fontSize: fontSizes.xs, cursor: 'pointer', userSelect: 'none',
          }}
        >
          {t('secret.insertShort')}
        </span>
      )}
      {open && (
        <SecretPicker
          onClose={() => setOpen(false)}
          onPick={(ref) => {
            onChange(compose ? compose(ref) : ref)
            setOpen(false)
          }}
        />
      )}
    </div>
  )
}
