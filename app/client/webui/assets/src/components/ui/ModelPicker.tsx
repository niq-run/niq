import type { CSSProperties } from 'react'
import { useTheme, fontSizes, type Palette } from '../../theme'
import { useI18n } from '../../i18n'
import { REASONING_EFFORTS, type ModelCapability, type ProviderOption, type ProviderSelection } from '../../types'
import SelectDropdown from './SelectDropdown'
import Dropdown from './Dropdown'

export interface ModelSelection {
  provider: string
  model: string
  effort: string
}

export type ModelChangeReason = 'provider' | 'model' | 'effort'

// providerOptionsFromConfig turns the raw provider.json payload (the control
// plane's GET /api/providers) into the ProviderOption[] shape the model picker
// and the reason worker's provider.list share. The models list accepts both
// legacy string entries and { name, ...capabilities } objects.
export function providerOptionsFromConfig(cfg: any): ProviderOption[] {
  const raw = Array.isArray(cfg?.providers) ? cfg.providers : []
  const out: ProviderOption[] = []
  for (const p of raw) {
    if (!p || typeof p.name !== 'string' || !p.name) continue
    const rawModels = Array.isArray(p.models) ? p.models : (typeof p.model === 'string' && p.model ? [p.model] : [])
    const models: string[] = []
    const details: ModelCapability[] = []
    for (const m of rawModels) {
      const name = typeof m === 'string' ? m : m?.name
      if (typeof name !== 'string' || !name) continue
      models.push(name)
      const reasoning = typeof m?.reasoning === 'boolean' ? m.reasoning : (typeof p.reasoning === 'boolean' ? p.reasoning : undefined)
      const efforts = Array.isArray(m?.reasoning_efforts) && m.reasoning_efforts.length > 0
        ? m.reasoning_efforts
        : (Array.isArray(p.reasoning_efforts) && p.reasoning_efforts.length > 0 ? p.reasoning_efforts : undefined)
      details.push({
        id: name,
        context_window: typeof m?.context_window === 'number' ? m.context_window : undefined,
        max_output: typeof m?.max_output === 'number' ? m.max_output : undefined,
        input_types: Array.isArray(m?.input_types) ? m.input_types : undefined,
        reasoning,
        reasoning_efforts: efforts,
      })
    }
    const defaultModel = (typeof p.model === 'string' && p.model) || models[0] || ''
    out.push({ name: p.name, default: defaultModel, models, model_details: details })
  }
  return out
}

function modelInfoFor(providers: ProviderOption[], provider: string, model: string): { models: string[]; detail?: ModelCapability } {
  const active = providers.find((x) => x.name === provider)
  if (!active) return { models: [] }
  const detail = active.model_details?.find((d) => d.id === model)
  return { models: active.models || [], detail }
}

function supportedEfforts(detail?: ModelCapability): string[] {
  if (detail && detail.reasoning === false) return []
  return REASONING_EFFORTS.filter((e) => !detail?.reasoning_efforts?.length || detail.reasoning_efforts.includes(e))
}

function clampEffort(effort: string, detail?: ModelCapability): string {
  const options = supportedEfforts(detail)
  const current = effort || 'medium'
  if (options.length === 0) return current
  if (options.includes(current)) return current
  return options.includes('medium') ? 'medium' : options[0]
}

// ModelPickerFields is the three-level provider / model / thinking-effort
// editor shared by the composer model popover and the create-worker form.
export function ModelPickerFields({ providers, provider, model, effort, onChange, loading = false, error = '', busy = false, fieldLabelColor }: {
  providers: ProviderOption[]
  provider: string
  model: string
  effort: string
  onChange: (next: ModelSelection, reason: ModelChangeReason) => void
  loading?: boolean
  error?: string
  busy?: boolean
  fieldLabelColor?: Palette['textDimmed']
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const fieldLabel: CSSProperties = { display: 'flex', flexDirection: 'column', gap: 4, fontSize: fontSizes.xs, color: fieldLabelColor ?? colors.textDimmed }
  const active = providers.find((x) => x.name === provider) ?? providers[0]
  const { models, detail } = modelInfoFor(providers, provider, model)
  const reasoningSupported = !detail || detail.reasoning !== false
  const effortOptions = supportedEfforts(detail)

  if (providers.length === 0) {
    return (
      <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>
        {loading ? t('talk.target.loading') : t('talk.target.noProviders')}
      </span>
    )
  }

  const pickProvider = (name: string) => {
    const opt = providers.find((x) => x.name === name)
    const nextModel = opt?.default || opt?.models?.[0] || ''
    const nextDetail = opt?.model_details?.find((d) => d.id === nextModel)
    onChange({ provider: name, model: nextModel, effort: clampEffort(effort, nextDetail) }, 'provider')
  }
  const pickModel = (nextModel: string) => {
    const nextDetail = active?.model_details?.find((d) => d.id === nextModel)
    onChange({ provider: active?.name ?? provider, model: nextModel, effort: clampEffort(effort, nextDetail) }, 'model')
  }

  return (
    <>
      <label style={fieldLabel}>
        <span>{t('wd.provider')}</span>
        <SelectDropdown
          size="field"
          value={provider}
          options={providers.map((x) => x.name)}
          allowClear={false}
          placeholder={t('wd.provider')}
          searchable
          maxHeight={320}
          onChange={pickProvider}
        />
      </label>
      <label style={fieldLabel}>
        <span>{t('wd.model')}</span>
        <SelectDropdown
          size="field"
          value={model}
          options={models}
          allowClear={false}
          placeholder={t('wd.model')}
          searchable
          maxHeight={320}
          onChange={pickModel}
        />
      </label>
      {reasoningSupported ? (
        <label style={fieldLabel}>
          <span>{t('wd.effort')}</span>
          <SelectDropdown
            size="field"
            value={effort}
            options={effortOptions}
            allowClear={false}
            placeholder={t('wd.effort')}
            onChange={(v) => onChange({ provider: active?.name ?? provider, model, effort: v }, 'effort')}
          />
        </label>
      ) : (
        <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('wd.effortUnsupported')}</span>
      )}
      {error && <span style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{error}</span>}
      {busy && (
        <div style={{ height: 14, display: 'flex', alignItems: 'center', justifyContent: 'center', flexShrink: 0 }}>
          <span className="niq-spinner" style={{ width: 12, height: 12, borderWidth: 1.5, borderColor: colors.accent, borderTopColor: 'transparent' }} />
        </div>
      )}
    </>
  )
}

// ModelPicker is the compact form field that opens the same three-level editor
// in a popover (one trigger instead of three separate fields).
export function ModelPicker({ providers, provider, model, effort, onChange, loading = false, error = '' }: {
  providers: ProviderOption[]
  provider: string
  model: string
  effort: string
  onChange: (next: ModelSelection, reason: ModelChangeReason) => void
  loading?: boolean
  error?: string
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  return (
    <Dropdown
      options={[]}
      value={provider && model ? `${provider}::${model}` : ''}
      size="field"
      maxHeight={360}
      panelContent={() => (
        <div style={{ padding: 12, display: 'flex', flexDirection: 'column', gap: 10 }}>
          <ModelPickerFields
            providers={providers}
            provider={provider}
            model={model}
            effort={effort}
            onChange={onChange}
            loading={loading}
            error={error}
          />
        </div>
      )}
      renderTrigger={() => (
        <span style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0, flex: 1, overflow: 'hidden', textAlign: 'left' }}>
          {loading && providers.length === 0 ? (
            <span style={{ color: colors.textDimmed }}>{t('talk.target.loading')}</span>
          ) : providers.length === 0 ? (
            <span style={{ color: colors.textDimmed }}>{t('talk.target.noProviders')}</span>
          ) : (
            <>
              <span style={{ color: provider ? colors.text : colors.textDimmed, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                {provider || t('wd.provider')}
              </span>
              <span style={{ color: colors.textDimmed, flexShrink: 0 }}>/</span>
              <span style={{ color: model ? colors.text : colors.textDimmed, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                {model || t('wd.model')}
              </span>
              {effort && (
                <span style={{ color: colors.textDim, fontSize: fontSizes.sm, flexShrink: 0, marginLeft: 'auto' }}>
                  {effort}
                </span>
              )}
            </>
          )}
        </span>
      )}
    />
  )
}
