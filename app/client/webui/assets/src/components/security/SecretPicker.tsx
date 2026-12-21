import { useState } from 'react'
import Modal from '../ui/Modal'
import SecretChooser from './SecretChooser'
import TextButton from '../ui/TextButton'
import { useTheme, fontSizes } from '../../theme'
import { useI18n } from '../../i18n'

// SecretPicker is the standalone credential chooser: a modal around
// SecretChooser with a cancel action. Callers may ask for the "Bearer"
// template option (MCP header values); the choice is reported alongside the
// picked reference so the caller can compose the field's value.
export default function SecretPicker({ onClose, onPick, withTemplate = false, defaultTemplate = false }: {
  onClose: () => void
  onPick: (ref: string, templated: boolean) => void
  withTemplate?: boolean
  defaultTemplate?: boolean
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [templated, setTemplated] = useState(defaultTemplate)

  return (
    <Modal
      onClose={onClose}
      title={t('secret.picker.title')}
      width={460}
      footer={
        <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
          {withTemplate && (
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, cursor: 'pointer', fontSize: fontSizes.sm, color: colors.textDim }}>
              <input
                type="checkbox"
                checked={templated}
                onChange={(e) => setTemplated(e.target.checked)}
                style={{ accentColor: colors.accent, cursor: 'pointer' }}
              />
              {t('secret.picker.template')}
            </label>
          )}
          <span style={{ flex: 1 }} />
          <TextButton onClick={onClose}>{t('secret.picker.cancel')}</TextButton>
        </div>
      }
    >
      <SecretChooser
        onPick={(ref) => {
          onPick(ref, withTemplate && templated)
          onClose()
        }}
      />
    </Modal>
  )
}
