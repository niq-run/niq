import { useState } from 'react'
import Modal from './Modal'
import SegmentedControl from './SegmentedControl'
import TextButton from './TextButton'
import SecretChooser from './SecretChooser'
import { TextInput } from './Form'
import { useI18n } from '../i18n'
import { fontSizes, useTheme } from '../theme'

type Template = 'bearer' | 'inline' | 'raw'

// McpHeaderDialog composes one header line for an MCP server from a credential
// reference. MCP auth headers are usually templates (`Authorization: Bearer
// <token>`), so the chooser's plain `vault://name` is not enough on its own:
// this dialog asks for the header name and the value shape, and inserts e.g.
// `Authorization=Bearer ${vault://tinyfish}`.
export default function McpHeaderDialog({ onClose, onInsert }: {
  onClose: () => void
  onInsert: (header: string, value: string) => void
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [header, setHeader] = useState('Authorization')
  const [template, setTemplate] = useState<Template>('bearer')
  const [ref, setRef] = useState('')

  const value = !ref
    ? ''
    : template === 'bearer'
      ? 'Bearer ${' + ref + '}'
      : template === 'inline'
        ? '${' + ref + '}'
        : ref
  const name = header.trim()
  const canInsert = name !== '' && value !== ''

  const preset = (name: string, tpl: Template) => {
    setHeader(name)
    setTemplate(tpl)
  }

  return (
    <Modal
      onClose={onClose}
      title={t('mcp.header.title')}
      width={520}
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 10 }}>
          <TextButton onClick={onClose}>{t('mcp.header.cancel')}</TextButton>
          <TextButton tone="accent" disabled={!canInsert} onClick={() => canInsert && onInsert(name, value)}>
            {t('mcp.header.insert')}
          </TextButton>
        </div>
      }
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
        <div>
          <label style={{ display: 'block', fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 4 }}>
            {t('mcp.header.name')}
          </label>
          <TextInput value={header} onChange={(e) => setHeader(e.target.value)} placeholder="Authorization" />
          <div style={{ display: 'flex', gap: 8, marginTop: 6, flexWrap: 'wrap' }}>
            <TextButton size="xs" onClick={() => preset('Authorization', 'bearer')}>Authorization</TextButton>
            <TextButton size="xs" onClick={() => preset('X-API-Key', 'raw')}>X-API-Key</TextButton>
            <TextButton size="xs" onClick={() => preset('Api-Key', 'raw')}>Api-Key</TextButton>
          </div>
        </div>

        <div>
          <label style={{ display: 'block', fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 4 }}>
            {t('mcp.header.template')}
          </label>
          <SegmentedControl<Template>
            value={template}
            size="sm"
            fill
            options={[
              { value: 'bearer', label: t('mcp.header.template.bearer') },
              { value: 'inline', label: t('mcp.header.template.inline') },
              { value: 'raw', label: t('mcp.header.template.raw') },
            ]}
            onChange={setTemplate}
            ariaLabel={t('mcp.header.template')}
          />
          <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, marginTop: 4, lineHeight: 1.5 }}>
            {t('mcp.header.templateHint')}
          </div>
        </div>

        <SecretChooser onPick={setRef} />

        <div
          style={{
            borderTop: '1px solid ' + colors.border,
            paddingTop: 10,
            fontFamily: 'monospace',
            fontSize: fontSizes.sm,
            color: value ? colors.text : colors.textDimmed,
            overflowWrap: 'anywhere',
          }}
        >
          {value ? `${name}=${value}` : t('mcp.header.pickFirst')}
        </div>
      </div>
    </Modal>
  )
}
