import { useRef, type CSSProperties, type ReactNode } from 'react'
import { useTheme, fontSizes, type Palette } from '../../theme'
import { useI18n } from '../../i18n'
import { REASONING_EFFORTS, type ModelCapability, type ProviderOption, type ProviderSelection } from '../../types'
import { useFavoriteModels } from '../../favoriteModels'
import SelectDropdown from './SelectDropdown'
import Dropdown, { type DropdownOptionInput } from './Dropdown'
import { CONTROL_H } from './Form'
import { formatCompact } from '../talk/talk-utils'

export const MIN_CONTEXT_WINDOW = 32768
export const CONTEXT_WINDOW_STEP = 1024

export interface ModelSelection {
  provider: string
  model: string
  effort: string
  // contextWindow is the worker's selected cap in tokens; 0 means the model
  // maximum (the default).
  contextWindow: number
}

export type ModelChangeReason = 'provider' | 'model' | 'effort' | 'context'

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

function formatContextWindow(n: number): string {
  return n >= 1024 && n % 1024 === 0 ? n / 1024 + 'K' : formatCompact(n)
}

function clampEffort(effort: string, detail?: ModelCapability): string {
  const options = supportedEfforts(detail)
  const current = effort || 'medium'
  if (options.length === 0) return current
  if (options.includes(current)) return current
  return options.includes('medium') ? 'medium' : options[0]
}

// ContextWindowField is the shared context-window slider: range = [32K, model
// max] in 1K steps, with the top of the range meaning "use the model maximum"
// (the backend cap is cleared to 0). A model with no known maximum, or one below
// the floor, has no adjustable window and hides the control.
export function ContextWindowField({ modelMax, value, onChange, onCommit, fieldLabelColor }: {
  modelMax: number
  value: number
  onChange: (contextWindow: number) => void
  // onCommit fires once a drag or keyboard adjustment settles (pointerup,
  // keyup, blur) with the final chosen cap, so live callers do not send a
  // request for every intermediate step.
  onCommit?: (contextWindow: number) => void
  fieldLabelColor?: Palette['textDimmed']
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const pending = useRef<number | null>(null)
  const trackRef = useRef<HTMLDivElement>(null)
  const dragId = useRef<number | null>(null)
  if (!modelMax || modelMax < MIN_CONTEXT_WINDOW) return null
  const effective = value > 0 ? Math.min(modelMax, value) : modelMax
  // The top step may fall below an unaligned model maximum (e.g. 200000): the
  // top stop still represents the model maximum and clears the cap (0).
  const sliderMax = MIN_CONTEXT_WINDOW + Math.floor((modelMax - MIN_CONTEXT_WINDOW) / CONTEXT_WINDOW_STEP) * CONTEXT_WINDOW_STEP
  const aligned = effective >= modelMax
    ? sliderMax
    : MIN_CONTEXT_WINDOW + Math.round((effective - MIN_CONTEXT_WINDOW) / CONTEXT_WINDOW_STEP) * CONTEXT_WINDOW_STEP
  const sliderValue = Math.max(MIN_CONTEXT_WINDOW, Math.min(sliderMax, aligned))
  const percent = Math.round((effective / modelMax) * 100)
  const fillPercent = sliderMax > MIN_CONTEXT_WINDOW
    ? ((sliderValue - MIN_CONTEXT_WINDOW) / (sliderMax - MIN_CONTEXT_WINDOW)) * 100
    : 100
  const readout = t('wd.contextWindow.value', {
    window: formatContextWindow(effective),
    max: formatContextWindow(modelMax),
    percent,
  })
  const commit = () => {
    if (pending.current === null) return
    const next = pending.current
    pending.current = null
    onCommit?.(next)
  }
  const pickAt = (clientX: number) => {
    const el = trackRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    if (rect.width <= 0) return
    const ratio = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width))
    const steps = Math.round(((sliderMax - MIN_CONTEXT_WINDOW) * ratio) / CONTEXT_WINDOW_STEP)
    const snapped = Math.min(sliderMax, MIN_CONTEXT_WINDOW + steps * CONTEXT_WINDOW_STEP)
    const next = snapped >= sliderMax ? 0 : snapped
    pending.current = next
    onChange(next)
  }
  const stepBy = (steps: number) => {
    const raw = Math.min(sliderMax, Math.max(MIN_CONTEXT_WINDOW, sliderValue + steps * CONTEXT_WINDOW_STEP))
    const next = raw >= sliderMax ? 0 : raw
    pending.current = next
    onChange(next)
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: fontSizes.xs, color: fieldLabelColor ?? colors.textDimmed }}>
      <span style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
        <span>{t('wd.contextWindow')}</span>
        <span style={{ color: colors.textDim, fontVariantNumeric: 'tabular-nums' }}>{readout}</span>
      </span>
      {/* Shaped like a form input: the filled background marks the selected
          part of the range. A pointer-driven slider rather than a native
          <input type="range">: the native control's thumb is hidden to keep
          only the fill edge, and with no visible thumb mobile browsers would
          not start a drag from the track. Here pressing anywhere on the bar
          grabs it, dragging tracks the finger (touch-action: none keeps the
          modal from scrolling), and pointer capture keeps the drag alive off
          the bar. Keyboard arrows/Home/End still work through role=slider. */}
      <div
        ref={trackRef}
        role="slider"
        tabIndex={0}
        aria-label={t('wd.contextWindow')}
        aria-valuemin={MIN_CONTEXT_WINDOW}
        aria-valuemax={Math.max(modelMax, MIN_CONTEXT_WINDOW)}
        aria-valuenow={effective}
        aria-valuetext={readout}
        title={t('wd.contextWindow.hint')}
        data-context-window-slider=""
        className="context-window-slider"
        onPointerDown={(e) => {
          if (e.pointerType === 'mouse' && e.button !== 0) return
          e.preventDefault()
          e.currentTarget.focus({ preventScroll: true })
          dragId.current = e.pointerId
          try { e.currentTarget.setPointerCapture(e.pointerId) } catch { /* unsupported */ }
          pickAt(e.clientX)
        }}
        onPointerMove={(e) => {
          if (dragId.current !== e.pointerId) return
          e.preventDefault()
          pickAt(e.clientX)
        }}
        onPointerUp={(e) => {
          if (dragId.current !== e.pointerId) return
          dragId.current = null
          pickAt(e.clientX)
          commit()
        }}
        onPointerCancel={(e) => {
          if (dragId.current !== e.pointerId) return
          dragId.current = null
          commit()
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowRight' || e.key === 'ArrowUp') { e.preventDefault(); stepBy(1) }
          else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') { e.preventDefault(); stepBy(-1) }
          else if (e.key === 'PageUp') { e.preventDefault(); stepBy(10) }
          else if (e.key === 'PageDown') { e.preventDefault(); stepBy(-10) }
          else if (e.key === 'Home') { e.preventDefault(); pending.current = MIN_CONTEXT_WINDOW; onChange(MIN_CONTEXT_WINDOW) }
          else if (e.key === 'End') { e.preventDefault(); pending.current = 0; onChange(0) }
        }}
        onKeyUp={commit}
        onBlur={commit}
        style={{
          position: 'relative',
          width: '100%',
          height: CONTROL_H,
          boxSizing: 'border-box',
          border: '1px solid ' + colors.border,
          borderRadius: 4,
          cursor: 'pointer',
          touchAction: 'none',
          userSelect: 'none',
          WebkitUserSelect: 'none',
          WebkitTouchCallout: 'none',
          background: `linear-gradient(to right, ${colors.bgLight} 0%, ${colors.bgLight} ${fillPercent}%, ${colors.bg} ${fillPercent}%, ${colors.bg} 100%)`,
        }}
      >
        <span
          style={{
            position: 'absolute',
            inset: 0,
            display: 'flex',
            alignItems: 'center',
            padding: '0 12px',
            fontSize: fontSizes.sm,
            color: colors.textDimmed,
            pointerEvents: 'none',
            userSelect: 'none',
            whiteSpace: 'nowrap',
            overflow: 'hidden',
          }}
        >
          {t('wd.contextWindow.placeholder')}
        </span>
      </div>
    </div>
  )
}

const MODEL_MORE = '__favorite_models_more__'

// ModelSelect is the model dropdown with cross-project favorites. Each row has
// a star toggle; once the active provider has favorites, the main list shows
// only those plus a "more models" row whose side flyout holds the full list
// (with a star toggle on every row there too). With no favorites yet the full
// list is shown directly so the first stars can be picked.
export function ModelSelect({ provider, models, value, onChange, placeholder, searchable = true, maxHeight = 320, size = 'field', title, disabled, style }: {
  provider: string
  models: string[]
  value: string
  onChange: (v: string) => void
  placeholder: string
  searchable?: boolean
  maxHeight?: number
  size?: 'field' | 'compact'
  title?: string
  disabled?: boolean
  style?: CSSProperties
}) {
  const { colors, dark } = useTheme()
  const { t } = useI18n()
  const { isFavorite, toggle } = useFavoriteModels()

  const all = models.includes(value) || !value ? models : [value, ...models]
  const favoriteModels = all.filter((m) => isFavorite(provider, m))
  const hasFavorites = favoriteModels.length > 0
  const starButton = (model: string): ReactNode => {
    const on = isFavorite(provider, model)
    const label = t(on ? 'model.favorite.remove' : 'model.favorite.add')
    return (
      <span
        data-favorite-model={model}
        data-favorite-on={on ? 'true' : undefined}
        role="button"
        tabIndex={0}
        aria-label={label}
        aria-pressed={on}
        title={label}
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => { e.stopPropagation(); toggle(provider, model) }}
        onKeyDown={(e) => {
          if (e.key !== 'Enter' && e.key !== ' ') return
          e.preventDefault()
          e.stopPropagation()
          toggle(provider, model)
        }}
        className="btn-hover"
        style={{
          display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
          width: 22, height: 22, borderRadius: 4, cursor: 'pointer', userSelect: 'none',
          color: on ? colors.accent : (dark ? colors.textDimmed : colors.textMuted),
        }}
      >
        <svg width="13" height="13" viewBox="0 0 16 16" aria-hidden="true" style={{ display: 'block' }}>
          <path
            d="M8 1.6l1.92 3.9 4.3.62-3.11 3.03.73 4.28L8 11.4l-3.84 2.03.73-4.28L1.78 6.12l4.3-.62L8 1.6z"
            fill={on ? 'currentColor' : 'none'}
            stroke="currentColor"
            strokeWidth="1.25"
            strokeLinejoin="round"
          />
        </svg>
      </span>
    )
  }

  const allOptions: DropdownOptionInput<string>[] = all.map((m) => ({
    value: m,
    label: m,
    action: starButton(m),
  }))
  const options: DropdownOptionInput<string>[] = hasFavorites
    ? [
        ...favoriteModels.map((m) => ({ value: m, label: m, action: starButton(m) })),
        { value: MODEL_MORE, label: t('model.favorite.more') + ' \u203A', submenu: allOptions },
      ]
    : allOptions

  return (
    <Dropdown
      size={size}
      options={options}
      value={value}
      onChange={(v) => {
        if (v === MODEL_MORE) return
        onChange(v)
      }}
      placeholder={placeholder}
      searchable={searchable}
      maxHeight={maxHeight}
      title={title}
      disabled={disabled}
      style={style}
    />
  )
}

// ModelPickerFields is the provider / model / thinking-effort / context-window
// editor shared by the composer model popover and the create-worker form.
export function ModelPickerFields({ providers, provider, model, effort, contextWindow, onChange, onContextWindowCommit, loading = false, error = '', busy = false, fieldLabelColor }: {
  providers: ProviderOption[]
  provider: string
  model: string
  effort: string
  contextWindow: number
  onChange: (next: ModelSelection, reason: ModelChangeReason) => void
  onContextWindowCommit?: (contextWindow: number) => void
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
    onChange({ provider: name, model: nextModel, effort: clampEffort(effort, nextDetail), contextWindow }, 'provider')
  }
  const pickModel = (nextModel: string) => {
    const nextDetail = active?.model_details?.find((d) => d.id === nextModel)
    onChange({ provider: active?.name ?? provider, model: nextModel, effort: clampEffort(effort, nextDetail), contextWindow }, 'model')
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
        <ModelSelect
          provider={active?.name ?? provider}
          models={models}
          value={model}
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
            onChange={(v) => onChange({ provider: active?.name ?? provider, model, effort: v, contextWindow }, 'effort')}
          />
        </label>
      ) : (
        <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('wd.effortUnsupported')}</span>
      )}
      <ContextWindowField
        modelMax={detail?.context_window ?? 0}
        value={contextWindow}
        onChange={(v) => onChange({ provider: active?.name ?? provider, model, effort, contextWindow: v }, 'context')}
        onCommit={onContextWindowCommit}
        fieldLabelColor={fieldLabelColor}
      />
      {error && <span style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{error}</span>}
      {busy && (
        <div style={{ height: 14, display: 'flex', alignItems: 'center', justifyContent: 'center', flexShrink: 0 }}>
          <span className="niq-spinner" style={{ width: 12, height: 12, borderWidth: 1.5, borderColor: colors.accent, borderTopColor: 'transparent' }} />
        </div>
      )}
    </>
  )
}

// ModelPicker is the compact form field that opens the same editor in a
// popover (one trigger instead of separate fields).
export function ModelPicker({ providers, provider, model, effort, contextWindow, onChange, loading = false, error = '' }: {
  providers: ProviderOption[]
  provider: string
  model: string
  effort: string
  contextWindow: number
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
            contextWindow={contextWindow}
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
