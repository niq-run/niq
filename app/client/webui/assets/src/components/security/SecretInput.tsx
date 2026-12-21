import { useRef, useState } from 'react'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'
import { TextInput } from '../ui/Form'
import SecretPicker from './SecretPicker'

// SecretInput is a text field with a credential picker built into it: the
// little "credential" chip sits inside the input's right edge. A picked
// reference is inserted at the cursor — as the bare reference, or, when the
// Bearer option is on, as a `Bearer ${...}` template. `composePlain` /
// `composeTemplate` let the caller choose the two shapes; the defaults are
// the bare reference and `Bearer ${ref}`.
export default function SecretInput({ value, onChange, placeholder, composePlain, composeTemplate, withTemplate, defaultTemplate, disabled, autoFocus }: {
  value: string
  onChange: (value: string) => void
  placeholder?: string
  composePlain?: (ref: string) => string
  composeTemplate?: (ref: string) => string
  withTemplate?: boolean
  defaultTemplate?: boolean
  disabled?: boolean
  autoFocus?: boolean
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const [selection, setSelection] = useState<[number, number] | null>(null)
  const inputRef = useRef<HTMLInputElement>(null)

  const insert = (text: string) => {
    const start = selection?.[0] ?? value.length
    const end = selection?.[1] ?? value.length
    onChange(value.slice(0, start) + text + value.slice(end))
  }

  const openPicker = () => {
    const el = inputRef.current
    setSelection(el ? [el.selectionStart ?? value.length, el.selectionEnd ?? value.length] : null)
    setOpen(true)
  }

  return (
    <div style={{ position: 'relative', display: 'flex', alignItems: 'center', minWidth: 0 }}>
      <TextInput
        ref={inputRef}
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
          onClick={openPicker}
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
          withTemplate={withTemplate}
          defaultTemplate={defaultTemplate}
          onClose={() => setOpen(false)}
          onPick={(ref, templated) => {
            insert(templated
              ? (composeTemplate ? composeTemplate(ref) : 'Bearer ${' + ref + '}')
              : (composePlain ? composePlain(ref) : ref))
            setOpen(false)
          }}
        />
      )}
    </div>
  )
}
