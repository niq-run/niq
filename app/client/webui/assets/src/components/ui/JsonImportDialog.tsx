import { useState, type CSSProperties } from 'react'
import Modal from './Modal'
import { Field, TextArea } from './Form'
import TextButton from './TextButton'
import { useTheme, fontSizes } from '../../theme'

export type JsonImportParseResult<T> = { value: T } | { error: string }

interface JsonImportDialogProps<T> {
  title: string
  label: string
  hint: string
  placeholder: string
  cancelLabel: string
  submitLabel: string
  textAreaStyle?: CSSProperties
  parse: (text: string) => JsonImportParseResult<T>
  onImport: (value: T) => void
  // Some importers hand the parsed value to a follow-up dialog that closes this
  // one on its own; others (e.g. server rows appended in place) close here.
  closeAfterImport?: boolean
  onClose: () => void
}

// JsonImportDialog is the shared "paste JSON" modal: a monospace textarea, a
// parser that returns either a value or an error message, and Cancel / submit
// actions. The parser owns the domain-specific shape and wording.
export default function JsonImportDialog<T>({
  title,
  label,
  hint,
  placeholder,
  cancelLabel,
  submitLabel,
  textAreaStyle,
  parse,
  onImport,
  closeAfterImport = false,
  onClose,
}: JsonImportDialogProps<T>) {
  const { colors } = useTheme()
  const [text, setText] = useState('')
  const [error, setError] = useState('')

  const run = () => {
    const parsed = parse(text)
    if ('error' in parsed) {
      setError(parsed.error)
      return
    }
    onImport(parsed.value)
    if (closeAfterImport) onClose()
  }

  return (
    <Modal
      onClose={onClose}
      title={title}
      width={560}
      footer={(
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 10 }}>
          <TextButton onClick={onClose}>{cancelLabel}</TextButton>
          <TextButton tone="accent" disabled={!text.trim()} onClick={run}>{submitLabel}</TextButton>
        </div>
      )}
    >
      <Field label={label} hint={hint}>
        <TextArea
          value={text}
          onChange={(e) => { setText(e.target.value); setError('') }}
          placeholder={placeholder}
          style={textAreaStyle}
          autoFocus
        />
      </Field>
      {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm, marginTop: 8 }}>{error}</div>}
    </Modal>
  )
}
