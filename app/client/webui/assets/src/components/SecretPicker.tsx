import Modal from './Modal'
import SecretChooser from './SecretChooser'
import TextButton from './TextButton'
import { useI18n } from '../i18n'

// SecretPicker is the standalone credential chooser: a modal around
// SecretChooser with a cancel action. A caller that needs extra fields around
// the chooser (the MCP header dialog) uses SecretChooser directly instead.
export default function SecretPicker({ onClose, onPick }: {
  onClose: () => void
  onPick: (ref: string) => void
}) {
  const { t } = useI18n()
  return (
    <Modal
      onClose={onClose}
      title={t('secret.picker.title')}
      width={460}
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
          <TextButton onClick={onClose}>{t('secret.picker.cancel')}</TextButton>
        </div>
      }
    >
      <SecretChooser
        onPick={(ref) => {
          onPick(ref)
          onClose()
        }}
      />
    </Modal>
  )
}
