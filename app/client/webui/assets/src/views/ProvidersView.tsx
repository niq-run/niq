import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { fetchProviders, updateProviders } from '../services/api'
import JsonEditor from '../components/JsonEditor'
import { formStyles, TextInput, CONTROL_H } from '../components/Form'
import ViewHeader from '../components/ViewHeader'
import SegmentedControl from '../components/SegmentedControl'
import Dropdown from '../components/Dropdown'
import SelectDropdown from '../components/SelectDropdown'
import TextButton from '../components/TextButton'
import Modal from '../components/Modal'
import SecretInput from '../components/SecretInput'
import KeyValueList from '../components/KeyValueList'
import { discoverModels } from '../services/api'

// The provider types offered in the UI: three WIRE PROTOCOLS, not vendors.
// DeepSeek's API is OpenAI-compatible, so it is a preset (endpoint + key), not a
// type of its own. Older configs may still carry `deepseek` (the Go layer keeps
// it for its defaults); the card shows whatever the config holds, this list only
// decides what can be picked.
export const PROVIDER_TYPES = ['openai-compatible', 'openai-responses', 'claude'] as const

// Canonical model capabilities offered by the provider editor. The backend's
// llm.ReasoningEffort list is the source of truth for the effort vocabulary.
const EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'] as const
const MODALITIES = ['image', 'audio', 'video'] as const
const MODALITY_LABELS = {
  image: 'providers.modality.image',
  audio: 'providers.modality.audio',
  video: 'providers.modality.video',
} as const

// ProvidersView manages the provider config (provider.json from the common
// config layer) with the same dual view as the template editor: worker-style
// cards over the common fields, plus the raw JSON. Providers are referenced by
// name (the config's active field and runtime provider switches), so names
// must be unique. All calls go to the control plane, same-origin (CONTROL).
//
// The page is read top-down in three bands: the view header (tabs + save), the
// default-provider pick, then one card per provider. A card names the provider
// in a header band, groups its connection fields under one label, then keeps
// each model on one compact row with its capabilities as inline multi-select
// dropdowns.
//
// Every field is the shared TextInput (page surface: a dark well on the card,
// the reverse in light mode), and the only outlines on the page are the card
// itself and the panel around the model list — no border around each model row.
// AdvancedToggle mirrors the sidebar's "More options" fold: a plain line of
// text that goes from dim to accent on hover, with no frame or background band,
// so the advanced section reads as a quiet footnote of the card.
function AdvancedToggle({ open, onToggle, label, colors }: {
  open: boolean
  onToggle: () => void
  label: string
  colors: any
}) {
  const [hover, setHover] = useState(false)
  return (
    <span
      role="button"
      aria-expanded={open}
      onClick={onToggle}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      style={{
        cursor: 'pointer', userSelect: 'none',
        display: 'inline-flex', alignItems: 'center', gap: 6,
        padding: '2px 0', fontSize: fontSizes.sm,
        color: hover ? colors.accent : colors.textDim,
        transition: 'color 0.12s',
      }}
    >
      {label}
    </span>
  )
}

export default function ProvidersView() {
  const { dark, colors } = useTheme()
  const { t } = useI18n()
  const [cfg, setCfg] = useState<any>(null)
  const [jsonText, setJsonText] = useState('')
  const [jsonError, setJsonError] = useState('')
  const [saved, setSaved] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [editorTab, setEditorTab] = useState<'visual' | 'json'>('visual')
  // Collapsed provider cards, by index. A long provider list is unwieldy when
  // every card shows its full field set, so each card folds down to its header
  // row. Indices shift when a card above is removed, so removal renumbers.
  const [collapsedCards, setCollapsedCards] = useState<Set<number>>(new Set())
  const toggleCard = (i: number) => {
    setCollapsedCards((prev) => {
      const next = new Set(prev)
      if (next.has(i)) next.delete(i)
      else next.add(i)
      return next
    })
  }
  // The advanced section (extra headers) is folded behind a plain text toggle:
  // it is the one part of a card most users never open.
  const [openAdvanced, setOpenAdvanced] = useState<Set<number>>(new Set())
  const toggleAdvanced = (i: number) => setOpenAdvanced((prev) => {
    const next = new Set(prev)
    if (next.has(i)) next.delete(i)
    else next.add(i)
    return next
  })
  // Destructive actions ask first: dropping a provider loses its key, models and
  // per-model metadata in one click, and a model row can carry hand-tuned
  // capabilities. One dialog serves both.
  const [confirm, setConfirm] = useState<{ index: number } | null>(null)
  // Which cards are waiting on a live model-list request.
  const [modelsBusy, setModelsBusy] = useState<Record<number, boolean>>({})
  const [modelsError, setModelsError] = useState<Record<number, string>>({})

  // A provider.json that cannot be read or parsed fails the GET. Rather than a
  // dead-end panel, fall back to a blank config the user can rebuild — with the
  // warning on screen, because saving replaces the unreadable file.
  const [loadFailed, setLoadFailed] = useState(false)
  useEffect(() => {
    fetchProviders()
      .then((c) => openConfig(c))
      .catch(() => {
        setLoadFailed(true)
        openConfig({ providers: [] })
      })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const openConfig = (c: any) => {
    const body = { active: c.active || '', providers: c.providers || [] }
    setCfg(body)
    setJsonText(JSON.stringify(body, null, 2))
    setJsonError('')
    setSaveError('')
    setSaved(false)
  }

  // applyConfig is the visual-edit exit: update the canonical object and
  // regenerate the JSON text.
  const applyConfig = (next: any) => {
    setCfg(next)
    setJsonText(JSON.stringify(next, null, 2))
    setJsonError('')
    setSaved(false)
  }

  const onJsonChange = (text: string) => {
    setJsonText(text)
    setSaved(false)
    try {
      setCfg(JSON.parse(text))
      setJsonError('')
    } catch {
      setJsonError(t('templates.error.json'))
    }
  }

  const updateProvider = (i: number, patch: any) => {
    if (!cfg || jsonError) return
    const providers = cfg.providers.map((p: any, j: number) => (j === i ? { ...p, ...patch } : p))
    applyConfig({ ...cfg, providers })
  }

  const removeProvider = (i: number) => {
    if (!cfg || jsonError) return
    const providers = cfg.providers.filter((_: any, j: number) => j !== i)
    const next = { ...cfg, providers }
    // Dropping the active provider must not leave a stale reference.
    if (next.active && !providers.some((p: any) => p.name === next.active)) next.active = ''
    // Collapsed / expanded state is index-keyed: drop the removed card and slide
    // the rest up, or a neighbour would inherit its state.
    setCollapsedCards((prev) => new Set([...prev].filter((j) => j !== i).map((j) => (j > i ? j - 1 : j))))
    applyConfig(next)
  }

  // Model rows keep per-model metadata (context window, max output, input
  // modalities) as objects; the backend re-marshals the list back to plain
  // names when no entry carries metadata, so the stored file stays compact.
  type ModelFields = { name: string; context_window?: number; max_output?: number; input_types?: string[]; reasoning?: boolean; reasoning_efforts?: string[] }
  const modelFields = (m: any): ModelFields => (typeof m === 'string'
    ? { name: m }
    : { name: m.name || '', context_window: m.context_window, max_output: m.max_output, input_types: m.input_types, reasoning: m.reasoning, reasoning_efforts: m.reasoning_efforts })
  const setModel = (pi: number, mi: number, patch: Partial<ModelFields>) => {
    if (!cfg || jsonError) return
    const models = [...(cfg.providers[pi].models || [])]
    const next: ModelFields = { ...modelFields(models[mi]), ...patch }
    const row: any = { name: next.name }
    if (next.context_window) row.context_window = next.context_window
    if (next.max_output) row.max_output = next.max_output
    if (next.input_types && next.input_types.length > 0) row.input_types = next.input_types
    if (next.reasoning === true) row.reasoning = true
    else if (next.reasoning === false) row.reasoning = false
    if (next.reasoning_efforts && next.reasoning_efforts.length > 0) row.reasoning_efforts = next.reasoning_efforts
    models[mi] = row
    applyConfig({ ...cfg, providers: cfg.providers.map((p: any, j: number) => (j === pi ? { ...p, models } : p)) })
  }
  // Modalities are a token list; "text" is always implied when a modality is
  // selected, and clearing every modality writes text-only. Clearing the
  // dropdown itself resets input_types to unknown (the reader then assumes the
  // model accepts anything).
  const modelModalities = (m: any): string[] => {
    const types = modelFields(m).input_types ?? []
    if (types.includes('multimodal')) return [...MODALITIES]
    return MODALITIES.filter((mod) => types.includes(mod))
  }
  const toggleModality = (pi: number, mi: number, m: any, modality: string) => {
    const cur = modelModalities(m)
    const next = MODALITIES.filter((mod) => (mod === modality ? !cur.includes(mod) : cur.includes(mod)))
    setModel(pi, mi, { input_types: next.length > 0 ? ['text', ...next] : ['text'] })
  }

  // The canonical effort levels, in order. An empty allowed list means "no
  // restriction", which is the same thing as allowing all of them — so the
  // dropdown shows every level checked by default, and unticking one writes an
  // explicit list.
  const allowedEfforts = (m: any): readonly string[] => {
    const cur = modelFields(m).reasoning_efforts ?? []
    return cur.length === 0 ? EFFORTS : cur
  }
  const toggleEffort = (pi: number, mi: number, m: any, effort: string) => {
    const cur = allowedEfforts(m)
    const next = cur.includes(effort) ? cur.filter((e) => e !== effort) : [...cur, effort].sort((a, b) => EFFORTS.indexOf(a as any) - EFFORTS.indexOf(b as any))
    // An empty allowed list means unrestricted, which would immediately check
    // every level again. Keep at least the last chosen level instead.
    if (next.length === 0) return
    setModel(pi, mi, { reasoning_efforts: next })
  }
  const removeModel = (pi: number, mi: number) => {
    if (!cfg || jsonError) return
    const models = (cfg.providers[pi].models || []).filter((_: any, j: number) => j !== mi)
    applyConfig({ ...cfg, providers: cfg.providers.map((p: any, j: number) => (j === pi ? { ...p, models } : p)) })
  }
  const addModel = (pi: number) => {
    if (!cfg || jsonError) return
    const models = [...(cfg.providers[pi].models || []), { name: '' }]
    applyConfig({ ...cfg, providers: cfg.providers.map((p: any, j: number) => (j === pi ? { ...p, models } : p)) })
  }

  // fetchModels asks the provider for its live model list and merges it into
  // the card. Existing rows keep their metadata (window, capabilities) so a
  // refresh never quietly drops a deliberate choice; new names are appended.
  const fetchModels = async (pi: number) => {
    if (!cfg || jsonError) return
    const p = cfg.providers[pi]
    if (!p?.base_url) return
    setModelsBusy((prev) => ({ ...prev, [pi]: true }))
    setModelsError((prev) => ({ ...prev, [pi]: '' }))
    try {
      const res = await discoverModels({
        name: p.name, type: p.type, base_url: p.base_url, api_key: p.api_key, headers: p.headers,
      })
      const found = Array.isArray(res.models) ? res.models : []
      const existing: any[] = Array.isArray(p.models) ? p.models : []
      const byName = new Map<string, any>()
      for (const row of existing) {
        const name = typeof row === 'string' ? row : row?.name
        if (name) byName.set(name, typeof row === 'string' ? { name } : row)
      }
      const merged = found.map((m) => {
        const prev = byName.get(m.name)
        if (prev) {
          byName.delete(m.name)
          // Backfill metadata the row does not carry yet; never overwrite a
          // value someone set on purpose.
          return {
            ...prev,
            name: m.name,
            ...(m.context_window && !prev.context_window ? { context_window: m.context_window } : null),
            ...(m.max_output && !prev.max_output ? { max_output: m.max_output } : null),
          }
        }
        const row: any = { name: m.name }
        if (m.context_window) row.context_window = m.context_window
        if (m.max_output) row.max_output = m.max_output
        return row
      })
      // Anything the provider no longer lists stays, so a transient API hiccup
      // cannot delete rows from the config.
      const models = [...merged, ...byName.values()]
      const patch: any = { models }
      if (!p.model && models.length > 0) patch.model = models[0].name
      applyConfig({ ...cfg, providers: cfg.providers.map((x: any, j: number) => (j === pi ? { ...x, ...patch } : x)) })
      if (found.length === 0) setModelsError((prev) => ({ ...prev, [pi]: t('providers.models.emptyFromApi') }))
    } catch (e) {
      setModelsError((prev) => ({ ...prev, [pi]: String((e as Error)?.message || e) }))
    }
    setModelsBusy((prev) => ({ ...prev, [pi]: false }))
  }

  const addProvider = () => {
    if (!cfg || jsonError) return
    const providers = [...(cfg.providers || []), { name: '', type: 'openai-compatible' }]
    applyConfig({ ...cfg, providers })
  }

  const save = async () => {
    if (!cfg || jsonError) return
    setSaveError('')
    try {
      await updateProviders(cfg)
      setSaved(true)
    } catch (e) {
      setSaved(false)
      setSaveError((e as Error)?.message || t('providers.error.save'))
    }
  }

  const { label: cardLabel } = formStyles(colors)
  // One labelled field in a card's grid: the label sits above, tight to its
  // control, so a two-column row reads as two fields rather than four lines.
  const field = (label: string, node: ReactNode, key?: string, style?: CSSProperties) => (
    <div key={key} style={{ minWidth: 0, ...style }}>
      <label style={{ ...cardLabel, fontSize: fontSizes.sm, marginBottom: 4, fontWeight: 500 }}>{label}</label>
      {node}
    </div>
  )
  // A group caption inside a card ("连接" / "模型" / "高级"): a step above the
  // field labels, so the card reads as sections instead of one long form.
  const sectionLabel = (text: string, right?: ReactNode) => (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 8 }}>
      <span style={{ color: colors.text, fontSize: fontSizes.sm, fontWeight: 600 }}>{text}</span>
      <span style={{ flex: 1 }} />
      {right}
    </div>
  )
  // A quiet text action inside a card: no border, so a row of them does not
  // become a row of boxes.
  const textAction = (label: string, onClick: () => void, accent = false, title?: string, width?: number) => (
    <span
      onClick={onClick}
      className="btn-hover"
      title={title}
      style={{
        cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
        display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
        height: CONTROL_H, padding: '0 8px', borderRadius: 4,
        color: accent ? colors.accent : colors.textDim,
        fontSize: fontSizes.sm,
        // A fixed width for labels that change ("Configure" / "Collapse") keeps
        // the row's other controls from shifting when the label does.
        ...(width ? { width, boxSizing: 'border-box' as const } : null),
      }}
    >
      {label}
    </span>
  )
  const grid2: CSSProperties = { display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 10 }

  return (
    <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      <ViewHeader
        title={t('providers.title')}
        count={cfg?.providers?.length ?? 0}
        right={<>
          {/* The two editors are a view switch, so they sit with the page title
              rather than in a second toolbar row — and as one segmented control,
              which cannot be read as two actions beside Save. */}
          <SegmentedControl
            ariaLabel={t('providers.title')}
            value={editorTab}
            onChange={setEditorTab}
            options={[
              { value: 'visual', label: t('providers.tab.visual') },
              { value: 'json', label: t('providers.tab.json') },
            ]}
          />
          {saved && <span style={{ color: colors.textDim, fontSize: fontSizes.sm }}>✓ {t('providers.saved')}</span>}
          {!saved && saveError && (
            <span title={saveError} style={{ color: colors.toolFailed, fontSize: fontSizes.sm, maxWidth: 220, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{saveError}</span>
          )}
          <span
            onClick={save}
            className="btn-hover"
            style={{
              cursor: jsonError ? 'not-allowed' : 'pointer',
              border: '1px solid ' + (jsonError ? colors.border : colors.accent),
              borderRadius: 4,
              padding: '3px 12px',
              color: jsonError ? colors.textDimmed : colors.accent,
              fontSize: fontSizes.sm,
              userSelect: 'none',
            }}
          >
            {t('templates.save')}
          </span>
        </>}
      />

      <div style={{ flex: 1, minWidth: 0, overflowY: 'auto', padding: '20px 24px 32px' }}>
        {loadFailed && (
          <div style={{ border: '1px solid ' + colors.toolFailed, borderRadius: 4, padding: '10px 14px', color: colors.toolFailed, fontSize: fontSizes.sm, marginBottom: 16 }}>
            {t('providers.loadFailed')}
          </div>
        )}
        {editorTab === 'visual' && cfg && (
          <>
            {/* Actions, right-aligned above the cards: which provider workers
                start on (a dialog, since it is a single choice over a list that
                can grow long), then adding one. */}
            <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 16, justifyContent: 'flex-end', flexWrap: 'wrap' }}>
              <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, whiteSpace: 'nowrap' }}>{t('providers.field.active')}</span>
              <div style={{ width: 240 }}>
                <Dropdown
                  size="field"
                  value={cfg.active || ''}
                  onChange={(v) => applyConfig({ ...cfg, active: v })}
                  allowClear
                  clearLabel={t('providers.field.activeNone')}
                  options={(cfg.providers || []).map((p: any, i: number) => ({
                    value: p.name,
                    label: p.name || `#${i + 1}`,
                  }))}
                />
              </div>
              <span
                onClick={addProvider}
                className="btn-hover"
                style={{
                  cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap',
                  display: 'inline-flex', alignItems: 'center',
                  height: CONTROL_H, boxSizing: 'border-box', padding: '0 14px',
                  border: '1px solid ' + colors.accent, borderRadius: 4,
                  color: colors.accent, fontSize: fontSizes.sm,
                }}
              >
                + {t('providers.add')}
              </span>
            </div>

            {(cfg.providers || []).length === 0 && (
              <div style={{ color: colors.textDimmed, fontSize: fontSizes.md }}>{t('providers.noProviders')}</div>
            )}

            {(cfg.providers || []).map((p: any, i: number) => {
              const collapsed = collapsedCards.has(i)
              const isActive = cfg.active === p.name && !!p.name
              const models: any[] = Array.isArray(p.models) ? p.models : []
              return (
                // Keyed by index, not by name: renaming is a keystroke-by-keystroke
                // edit of this card, and a name in the key would remount it (and
                // drop the input's focus) after every character.
                <div
                  key={i}
                  style={{
                    border: '1px solid ' + (isActive ? colors.accentBorder : colors.border),
                    borderRadius: 4,
                    marginBottom: 12,
                    // The panel material, not the detail-block tone: a provider
                    // card is a panel like any other, and matches the sidebar.
                    background: colors.panelBg,
                    overflow: 'hidden',
                  }}
                >
                  {/* Header band: identity on the left, actions on the right.
                      Clicking it toggles the card, so the whole band is a hit
                      area rather than a separate "收起" button. */}
                  <div
                    onClick={() => toggleCard(i)}
                    style={{
                      display: 'flex', alignItems: 'center', gap: 10,
                      padding: '0 14px', height: 44, cursor: 'pointer', userSelect: 'none',
                      borderBottom: collapsed ? undefined : '1px solid ' + colors.border,
                    }}
                  >
                    <span
                      onClick={(e) => { e.stopPropagation(); applyConfig({ ...cfg, active: p.name }) }}
                      title={t('providers.field.active')}
                      style={{ cursor: 'pointer', color: isActive ? colors.accent : colors.textDimmed, fontSize: fontSizes.md, lineHeight: 1 }}
                    >
                      {isActive ? '◉' : '○'}
                    </span>
                    <span style={{ color: colors.text, fontSize: fontSizes.lg, fontWeight: 600, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {p.name || t('providers.unnamed')}
                    </span>
                    {p.type && (
                      <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>
                        {p.type}
                      </span>
                    )}
                    <span style={{ flex: 1 }} />
                    <span
                      onClick={(e) => { e.stopPropagation(); setConfirm({ index: i }) }}
                      className="btn-hover"
                      style={{ cursor: 'pointer', color: colors.toolFailed, fontSize: fontSizes.sm, padding: '2px 8px', borderRadius: 4, userSelect: 'none' }}
                    >
                      {t('templates.delete')}
                    </span>
                    {/* A boxed chevron: the rotated square keeps its own centre,
                        so the mark sits on the header's line without a nudge. */}
                    <span
                      aria-hidden
                      style={{
                        width: 16, height: 16, flexShrink: 0,
                        display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                      }}
                    >
                      <span
                        style={{
                          width: 6, height: 6,
                          borderRight: '1.5px solid ' + colors.textDimmed,
                          borderBottom: '1.5px solid ' + colors.textDimmed,
                          transform: collapsed ? 'rotate(45deg)' : 'rotate(-135deg)',
                          transition: 'transform 0.12s',
                        }}
                      />
                    </span>
                  </div>

                  {!collapsed && (
                    <div style={{ padding: '14px 14px 16px', display: 'flex', flexDirection: 'column', gap: 16 }}>
                      {/* Connection: the fields that must be right for the
                          provider to answer at all. */}
                      <div>
                        {sectionLabel(t('providers.section.connection'))}
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                          <div style={grid2}>
                            {field(t('providers.field.name'), (
                              <TextInput value={p.name || ''} onChange={(e) => updateProvider(i, { name: e.target.value })} />
                            ), 'n')}
                            {field(t('providers.field.type'), (
                              <SelectDropdown
                                size="field"
                                value={p.type || 'openai-compatible'}
                                options={p.type && !(PROVIDER_TYPES as readonly string[]).includes(p.type)
                                  ? [p.type, ...PROVIDER_TYPES]
                                  : [...PROVIDER_TYPES]}
                                placeholder="openai-compatible"
                                onChange={(v) => updateProvider(i, { type: v })}
                                allowClear={false}
                              />
                            ), 't')}
                          </div>
                          {field(t('providers.field.baseUrl'), (
                            <TextInput value={p.base_url || ''} onChange={(e) => updateProvider(i, { base_url: e.target.value })} placeholder="https://api.example.com/v1" />
                          ))}
                          {field(t('providers.field.apiKey'), (
                            <SecretInput
                              value={p.api_key || ''}
                              onChange={(v) => updateProvider(i, { api_key: v })}
                              placeholder="vault://acme/key · env://ACME_KEY"
                            />
                          ), 'k')}
                        </div>
                      </div>

                      {/* Models: one line per model, separated by hairlines rather
                          than boxed individually (the card is already a box). The
                          capability controls sit inline on the row as multi-select
                          dropdowns, and the default model is picked from the list
                          in the section header. */}
                      <div>
                        {sectionLabel(t('providers.section.models', { count: models.length }), (
                          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm, whiteSpace: 'nowrap' }}>
                              {t('providers.field.model')}
                            </span>
                            <Dropdown
                              size="field"
                              value={p.model || ''}
                              options={Array.from(new Set(models.map((m: any) => modelFields(m).name).filter(Boolean)))}
                              placeholder={t('providers.field.model')}
                              onChange={(v) => updateProvider(i, { model: v })}
                              allowClear
                              clearLabel={t('providers.field.modelNone')}
                              panelFitContent
                              containerStyle={{ width: 'max-content', flexShrink: 0 }}
                              style={{ width: 'max-content' }}
                              renderTrigger={() => (
                                <span style={{ whiteSpace: 'nowrap' }}>
                                  {p.model || t('providers.field.model')}
                                </span>
                              )}
                            />
                            <span style={{ width: 1, height: 16, background: colors.border, margin: '0 2px', flexShrink: 0 }} />
                            <span
                              onClick={modelsBusy[i] ? undefined : () => void fetchModels(i)}
                              className={modelsBusy[i] ? undefined : 'btn-hover'}
                              title={t('providers.models.fetchHint')}
                              style={{
                                cursor: modelsBusy[i] ? 'default' : 'pointer', userSelect: 'none',
                                display: 'inline-flex', alignItems: 'center', gap: 6,
                                height: CONTROL_H, padding: '0 8px', borderRadius: 4,
                                color: modelsBusy[i] ? colors.textDimmed : colors.accent,
                                fontSize: fontSizes.sm, whiteSpace: 'nowrap',
                              }}
                            >
                              {modelsBusy[i] && (
                                <span className="niq-spinner" style={{ width: 11, height: 11, borderWidth: 1.5, borderColor: colors.accent, borderTopColor: 'transparent' }} />
                              )}
                              {modelsBusy[i]
                                ? t('providers.models.fetching')
                                : models.length > 0 ? t('providers.models.update') : t('providers.models.fetch')}
                            </span>
                            {textAction('+ ' + t('providers.addModel'), () => addModel(i), true)}
                          </span>
                        ))}
                        {modelsError[i] && (
                          <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs, marginBottom: 6 }}>{modelsError[i]}</div>
                        )}
                        {models.length === 0 ? (
                          <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('providers.models.empty')}</div>
                        ) : (
                          <div style={{ borderTop: '1px solid ' + colors.border }}>
                            {models.map((m: any, j: number) => {
                              const f = modelFields(m)
                              const modalities = modelModalities(m)
                              const inputTypes = f.input_types ?? []
                              const modalityText = modalities.length > 0
                                ? modalities.map((mod) => t(MODALITY_LABELS[mod as keyof typeof MODALITY_LABELS])).join(', ')
                                : inputTypes.length > 0
                                  ? t('providers.modality.text')
                                  : t('providers.field.inputsShort')
                              const reasoningOff = f.reasoning === false
                              const effortList = allowedEfforts(m)
                              const explicitEfforts = (f.reasoning_efforts ?? []).length > 0
                              const effortText = reasoningOff
                                ? t('providers.field.reasoningOff')
                                : explicitEfforts ? effortList.join(', ') : t('providers.field.effortsAll')
                              const effortTitle = reasoningOff
                                ? t('providers.field.reasoningOffHint')
                                : explicitEfforts ? effortList.join(', ') : t('providers.field.effortsAllHint')
                              return (
                                <div key={j} style={{ borderBottom: '1px solid ' + colors.border }}>
                                  <div style={{ display: 'flex', gap: 8, alignItems: 'center', padding: '9px 0' }}>
                                    <TextInput
                                      value={f.name}
                                      onChange={(e) => setModel(i, j, { name: e.target.value })}
                                      placeholder="model-name"
                                      style={{ flex: 1, minWidth: 0 }}
                                    />
                                    <TextInput
                                      value={f.context_window || ''}
                                      onChange={(e) => {
                                        const n = parseInt(e.target.value, 10)
                                        setModel(i, j, { context_window: Number.isFinite(n) && n > 0 ? n : undefined })
                                      }}
                                      placeholder={t('providers.field.contextShort')}
                                      title={t('providers.field.contextWindow')}
                                      style={{ width: 104, flexShrink: 0 }}
                                    />
                                    <TextInput
                                      value={f.max_output || ''}
                                      onChange={(e) => {
                                        const n = parseInt(e.target.value, 10)
                                        setModel(i, j, { max_output: Number.isFinite(n) && n > 0 ? n : undefined })
                                      }}
                                      placeholder={t('providers.field.maxOutputShort')}
                                      title={t('providers.field.maxOutput')}
                                      style={{ width: 96, flexShrink: 0 }}
                                    />
                                    <Dropdown
                                      multiple
                                      size="field"
                                      options={MODALITIES.map((mod) => ({ value: mod, label: t(MODALITY_LABELS[mod]) }))}
                                      values={modalities}
                                      onToggle={(mod) => toggleModality(i, j, m, mod)}
                                      allowClear
                                      clearLabel={t('providers.field.inputsUnknown')}
                                      onClear={() => setModel(i, j, { input_types: undefined })}
                                      containerStyle={{ width: 132, flexShrink: 0 }}
                                      maxHeight={170}
                                      title={t('providers.field.inputsHint')}
                                      renderTrigger={() => (
                                        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, minWidth: 0, textAlign: 'left' }}>
                                          {modalityText}
                                        </span>
                                      )}
                                    />
                                    <Dropdown
                                      size="field"
                                      options={EFFORTS.map((eff) => ({ value: eff, label: eff }))}
                                      values={reasoningOff ? [] : [...effortList]}
                                      containerStyle={{ width: 164, flexShrink: 0 }}
                                      maxHeight={292}
                                      title={effortTitle}
                                      renderTrigger={() => (
                                        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, minWidth: 0, textAlign: 'left' }}>
                                          {effortText}
                                        </span>
                                      )}
                                      panelContent={() => (
                                        <div>
                                          <div
                                            className="dd-row"
                                            onMouseDown={(e) => e.preventDefault()}
                                            onClick={() => setModel(i, j, { reasoning: f.reasoning === false ? true : false })}
                                            style={{
                                              display: 'flex', alignItems: 'center', gap: 8,
                                              cursor: 'pointer', userSelect: 'none',
                                              padding: '7px 12px', fontSize: fontSizes.md,
                                              color: reasoningOff ? colors.textDimmed : colors.text,
                                              borderBottom: '1px solid ' + colors.border,
                                            }}
                                          >
                                            <span
                                              style={{
                                                width: 13, height: 13, flexShrink: 0, display: 'inline-flex',
                                                alignItems: 'center', justifyContent: 'center', borderRadius: 4,
                                                border: '1px solid ' + (reasoningOff ? colors.border : colors.accent),
                                                background: reasoningOff ? 'transparent' : colors.accent,
                                                color: '#fff', fontSize: 10, lineHeight: 1,
                                              }}
                                            >
                                              {reasoningOff ? '' : '✓'}
                                            </span>
                                            <span>{t('providers.field.reasoning')}</span>
                                          </div>
                                          {reasoningOff ? (
                                            <div style={{ padding: '8px 12px', fontSize: fontSizes.sm, color: colors.textDimmed }}>
                                              {t('providers.field.reasoningOffHint')}
                                            </div>
                                          ) : (
                                            <>
                                              <div
                                                className="dd-row"
                                                onMouseDown={(e) => e.preventDefault()}
                                                onClick={() => setModel(i, j, { reasoning_efforts: undefined })}
                                                style={{
                                                  display: 'flex', alignItems: 'center', gap: 8,
                                                  cursor: 'pointer', userSelect: 'none',
                                                  padding: '7px 12px', fontSize: fontSizes.md,
                                                  color: explicitEfforts ? colors.textDimmed : colors.accent,
                                                  borderBottom: '1px solid ' + colors.border,
                                                }}
                                              >
                                                <span style={{ flex: 1, minWidth: 0 }}>{t('providers.field.effortsAll')}</span>
                                                {!explicitEfforts && <span style={{ color: colors.accent }}>✓</span>}
                                              </div>
                                              {EFFORTS.map((eff) => {
                                                const on = effortList.includes(eff)
                                                return (
                                                  <div
                                                    key={eff}
                                                    role="option"
                                                    aria-selected={on}
                                                    className="dd-row"
                                                    onMouseDown={(e) => e.preventDefault()}
                                                    onClick={() => toggleEffort(i, j, m, eff)}
                                                    style={{
                                                      display: 'flex', alignItems: 'center', gap: 8,
                                                      cursor: 'pointer', userSelect: 'none',
                                                      padding: '7px 12px', fontSize: fontSizes.md,
                                                      color: on ? colors.accent : colors.text,
                                                    }}
                                                  >
                                                    <span
                                                      style={{
                                                        width: 13, height: 13, flexShrink: 0, display: 'inline-flex',
                                                        alignItems: 'center', justifyContent: 'center', borderRadius: 4,
                                                        border: '1px solid ' + (on ? colors.accent : colors.border),
                                                        background: on ? colors.accent : 'transparent',
                                                        color: '#fff', fontSize: 10, lineHeight: 1,
                                                      }}
                                                    >
                                                      {on ? '✓' : ''}
                                                    </span>
                                                    <span style={{ flex: 1, minWidth: 0 }}>{eff}</span>
                                                  </div>
                                                )
                                              })}
                                            </>
                                          )}
                                        </div>
                                      )}
                                    />
                                    <span
                                      onClick={() => removeModel(i, j)}
                                      className="btn-hover"
                                      title={t('templates.delete')}
                                      style={{ cursor: 'pointer', color: colors.textDim, height: CONTROL_H, display: 'inline-flex', alignItems: 'center', padding: '0 8px', borderRadius: 4, userSelect: 'none', flexShrink: 0 }}
                                    >
                                      ✕
                                    </span>
                                  </div>
                                </div>
                              )
                            })}
                          </div>
                        )}
                      </div>

                      {/* Advanced: only the extra request headers. Folded behind
                          a text toggle — nothing here is needed to get a provider
                          answering. The context window is a property of each
                          model (and of what the provider reports), never a
                          provider-wide number. */}
                      <div>
                        <AdvancedToggle
                          open={openAdvanced.has(i)}
                          onToggle={() => toggleAdvanced(i)}
                          label={openAdvanced.has(i) ? t('providers.advanced.hide') : t('providers.advanced.show')}
                          colors={colors}
                        />
                        {openAdvanced.has(i) && (
                          <div style={{ marginTop: 8 }}>
                            {field(t('providers.field.headers'), (
                              <KeyValueList
                                value={(p.headers && typeof p.headers === 'object') ? p.headers : {}}
                                onChange={(headers) => updateProvider(i, { headers: Object.keys(headers).length > 0 ? headers : undefined })}
                                keyPlaceholder={t('providers.field.headerKey')}
                                valuePlaceholder={t('providers.field.headerValue')}
                                addLabel={t('providers.field.headerAdd')}
                              />
                            ))}
                          </div>
                        )}
                      </div>
                    </div>
                  )}
                </div>
              )
            })}
            {confirm && (
              <Modal
                onClose={() => setConfirm(null)}
                title={t('providers.delete.title.provider')}
                width={400}
                footer={(
                  <span style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                    <span
                      onClick={() => setConfirm(null)}
                      className="btn-hover"
                      style={{ cursor: 'pointer', userSelect: 'none', padding: '5px 14px', borderRadius: 4, border: '1px solid ' + colors.border, color: colors.text, fontSize: fontSizes.sm }}
                    >
                      {t('providers.delete.cancel')}
                    </span>
                    <span
                      onClick={() => {
                        removeProvider(confirm.index)
                        setConfirm(null)
                      }}
                      className="btn-hover"
                      style={{ cursor: 'pointer', userSelect: 'none', padding: '5px 14px', borderRadius: 4, border: '1px solid ' + colors.toolFailed, color: colors.toolFailed, fontSize: fontSizes.sm }}
                    >
                      {t('providers.delete.confirm')}
                    </span>
                  </span>
                )}
              >
                <span style={{ color: colors.text, fontSize: fontSizes.sm, lineHeight: 1.7 }}>
                  {t('providers.delete.provider', {
                    name: (cfg.providers?.[confirm.index]?.name as string) || t('providers.unnamed'),
                  })}
                </span>
              </Modal>
            )}
          </>
        )}

        {editorTab === 'json' && cfg && (
          <>
            <JsonEditor value={jsonText} onChange={onJsonChange} dark={dark} colors={colors} />
            {jsonError && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{jsonError}</div>}
          </>
        )}
      </div>
    </div>
  )
}
