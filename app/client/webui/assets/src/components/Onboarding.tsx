import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes, POPUP_RADIUS } from '../theme'
import { useI18n, type StringKey } from '../i18n'
import SidebarRevealButton, { useSidebarReveal } from './SidebarReveal'
import { TextInput } from './Form'
import SelectDropdown from './SelectDropdown'
import SegmentedControl from './SegmentedControl'
import TextButton from './TextButton'
import { createProject, discoverModels, fetchProviders, fetchTemplates, updateProviders } from '../services/api'

// Where the agent-to-agent migration note lives. The text the user copies
// points here; the document itself (where each agent keeps its config, where
// niq keeps its own, and the data shape) is maintained outside this bundle.
const AGENT_GUIDE_URL = 'https://github.com/niq-run/niq/blob/main/doc/model-providers.md'

// The quick presets fill the two fields a user actually has at hand (an
// endpoint and a key) — the type is a separate choice of three below. Naming one
// is also what the saved provider entry is called.
const PROVIDER_PRESETS = [
  // DeepSeek speaks the OpenAI protocol. Its thinking mode needs
  // reasoning_content echoed back; the gateway decides that from the endpoint,
  // so nothing extra is written here.
  { name: 'deepseek', label: 'DeepSeek', type: 'openai-compatible', baseUrl: 'https://api.deepseek.com/v1' },
  { name: 'openai', label: 'OpenAI', type: 'openai-compatible', baseUrl: 'https://api.openai.com/v1' },
  { name: 'opencode', label: 'OpenCode', type: 'openai-compatible', baseUrl: 'https://opencode.ai/inference/go/openai/v1/' },
  { name: 'volcan-ark', label: 'Volcengine Ark', type: 'openai-compatible', baseUrl: 'https://ark.cn-beijing.volces.com/api/v3' },
  { name: 'anthropic', label: 'Anthropic', type: 'claude', baseUrl: 'https://api.anthropic.com' },
] as { name: string; label: string; type: string; baseUrl: string }[]

// The three wire protocols a provider can speak.
const PROVIDER_TYPES = [
  { value: 'openai-compatible', label: 'OpenAI-compatible' },
  { value: 'openai-responses', label: 'OpenAI Responses' },
  { value: 'claude', label: 'Anthropic' },
] as const

export type OnboardingViewMode = 'resident' | 'task'

// Onboarding is the first-run guide: a full-screen three-step dialog over the
// control plane. It is shown only while the gateway reports neither "done" nor
// "skipped"; finishing applies the chosen default view and records the state,
// skipping records the dismissal.
export default function Onboarding({ onFinish, embedded = false }: {
  onFinish: (mode: OnboardingViewMode) => void
  // Embedded: render as a page inside the main area (opened from the resource
  // list) instead of a full-window overlay. The dismiss then just closes it:
  // browsing the guide again must not rewrite the gateway's flags.
  embedded?: boolean
}) {
  const { colors, dark } = useTheme()
  const { t } = useI18n()
  const sidebarReveal = useSidebarReveal()
  const [step, setStep] = useState<0 | 1 | 2>(0)
  const [mode, setMode] = useState<OnboardingViewMode>('resident')

  // ── Step 1: provider ──
  const [preset, setPreset] = useState(PROVIDER_PRESETS[0])
  const [providerType, setProviderType] = useState<string>(PROVIDER_PRESETS[0].type)
  const [endpoint, setEndpoint] = useState(PROVIDER_PRESETS[0].baseUrl)
  const [apiKey, setApiKey] = useState('')
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const [providerErr, setProviderErr] = useState('')
  const [modelCount, setModelCount] = useState<number | null>(null)
  const [copied, setCopied] = useState(false)
  const pickPreset = (p: typeof PROVIDER_PRESETS[number]) => {
    setPreset(p)
    setProviderType(p.type)
    setEndpoint(p.baseUrl)
    setSaved(false)
    setProviderErr('')
  }
  // Saving is one action from the user's side: verify the endpoint by asking it
  // for its model list, then store the provider together with that list. The
  // same "update models" action stays available later in the providers panel.
  const saveProvider = async () => {
    if (!endpoint.trim() || !apiKey.trim()) { setProviderErr(t('onboarding.provider.missing')); return }
    setSaving(true)
    setModelCount(null)
    setProviderErr('')
    try {
      const cfg: any = await fetchProviders()
      const providers: any[] = Array.isArray(cfg.providers) ? cfg.providers : []
      const existing = providers.find((p) => p.name === preset.name)
      let models: any[] = Array.isArray(existing?.models) ? existing.models : []
      try {
        const found = await discoverModels({ name: preset.name, type: providerType, base_url: endpoint.trim(), api_key: apiKey.trim() })
        if (found.models?.length) {
          const prevByName = new Map<string, any>()
          for (const row of models) {
            const name = typeof row === 'string' ? row : row?.name
            if (name) prevByName.set(name, row)
          }
          models = found.models.map((m) => {
            const prev = prevByName.get(m.name)
            if (prev) return prev
            const row: any = { name: m.name }
            if (m.context_window) row.context_window = m.context_window
            return row
          })
          setModelCount(found.models.length)
        } else {
          setModelCount(0)
        }
      } catch (e) {
        // The key may be valid for chat but not for listing; keep the provider
        // and report it rather than blocking the whole step.
        setProviderErr(t('onboarding.provider.listFailed', { err: String((e as Error)?.message || e) }))
      }
      const entry = {
        ...(existing || {}),
        name: preset.name,
        type: providerType,
        base_url: endpoint.trim(),
        api_key: apiKey.trim(),
        ...(models.length ? { models } : null),
      }
      cfg.providers = [...providers.filter((p) => p.name !== preset.name), entry]
      cfg.active = preset.name
      await updateProviders(cfg)
      setSaved(true)
      setApiKey('')
    } catch (e) {
      setProviderErr(String((e as Error)?.message || e))
    }
    setSaving(false)
  }
  const guideText = t('onboarding.agentGuide.text', { url: AGENT_GUIDE_URL })
  const copyGuide = async () => {
    try {
      await navigator.clipboard.writeText(guideText)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch { /* clipboard unavailable: the text stays selectable */ }
  }

  // ── Step 2: project ──
  const [templates, setTemplates] = useState<string[]>([])
  const [template, setTemplate] = useState('default')
  const [projectName, setProjectName] = useState('my-project')
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<string | null>(null)
  const [projectErr, setProjectErr] = useState('')
  useEffect(() => {
    fetchTemplates().then((list) => {
      setTemplates(list)
      if (list.length && !list.includes('default')) setTemplate(list[0])
    }).catch(() => {})
  }, [])
  const create = async () => {
    const name = projectName.trim()
    if (!name) return
    setCreating(true)
    setProjectErr('')
    try {
      await createProject(name, template)
      setCreated(name)
    } catch (e) {
      setProjectErr(String((e as Error)?.message || e))
    }
    setCreating(false)
  }

  // ── Chrome ──
  const surface = dark ? '#1f1f1f' : '#f7f7f7'
  const card: React.CSSProperties = {
    background: surface, border: '1px solid ' + colors.border,
    borderRadius: POPUP_RADIUS, padding: 20,
  }
  const stepLabel = (i: number, key: StringKey) => (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, color: i === step ? colors.text : colors.textDimmed, fontSize: fontSizes.lg }}>
      <span style={{
        width: 26, height: 26, borderRadius: '50%', display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
        border: '1px solid ' + (i === step ? colors.accent : colors.border),
        color: i === step ? colors.accent : colors.textDimmed, fontSize: fontSizes.sm, fontWeight: 600,
      }}>{i + 1}</span>
      {t(key)}
    </span>
  )
  const primary = (label: string, onClick: () => void, disabled = false) => (
    <span
      onClick={disabled ? undefined : onClick}
      className={disabled ? undefined : 'btn-hover'}
      style={{
        cursor: disabled ? 'default' : 'pointer', userSelect: 'none',
        padding: '8px 20px', borderRadius: 6, fontSize: fontSizes.base,
        background: disabled ? colors.bgChip : colors.accent, color: disabled ? colors.textDimmed : colors.onAccent,
      }}
    >
      {label}
    </span>
  )

  const chrome = (
    <div style={embedded
      ? { flex: 1, minHeight: 0, background: colors.bg, display: 'flex', flexDirection: 'column', color: colors.text }
      : { position: 'fixed', inset: 0, zIndex: 700, background: colors.bg, display: 'flex', flexDirection: 'column', color: colors.text }}>
      {/* Title band: the wordmark and the greeting, centred. The steps live in
          the footer beside the action, so the top stays a single quiet line. */}
      <div style={{
        flexShrink: 0, position: 'relative',
        display: 'flex', alignItems: 'center', justifyContent: 'center',
        padding: embedded ? '24px 32px 18px' : '30px 40px 22px',
        borderBottom: '1px solid ' + colors.border,
      }}>
        {/* Embedded in the shell, this band is the page header: when the
            desktop sidebar is hidden it carries the shared reveal button. */}
        {embedded && sidebarReveal.hidden && (
          <div style={{ position: 'absolute', left: 10, top: 0, bottom: 0, display: 'flex', alignItems: 'center', zIndex: 1 }}>
            <SidebarRevealButton onClick={sidebarReveal.show} />
          </div>
        )}
        <strong style={{ display: 'inline-flex', alignItems: 'baseline', gap: 10, whiteSpace: 'nowrap' }}>
          <span style={{ fontSize: 34, fontWeight: 600, letterSpacing: -0.4 }}>{t('onboarding.title')}</span>
          {/* The wordmark: "nip" with each letter mirrored, drawn pre-flipped —
              exactly the glyphs the sidebar logo uses (see LogoWordmark), so the
              brand reads the same here. */}
          <span style={{
            fontFamily: "'SomeType Mono', 'Fira Mono', 'PT Mono', monospace",
            fontWeight: 'bold', fontSize: 44, lineHeight: 1, color: colors.accent,
            display: 'inline-flex',
          }}>
            {['n', 'i', 'p'].map((ch, idx) => (
              <span key={idx} style={{ display: 'inline-block', transform: 'scaleX(-1)' }}>{ch}</span>
            ))}
          </span>
        </strong>
      </div>

      {/* Body: the content sits in the middle of the free space (and simply
          scrolls when it is taller than the pane). */}
      <div style={{ flex: 1, minHeight: 0, overflowY: 'auto', display: 'flex', flexDirection: 'column', padding: embedded ? '28px 32px 36px' : '36px 40px 48px' }}>
        <div style={{ width: '100%', maxWidth: 900, margin: 'auto', display: 'flex', flexDirection: 'column', gap: 18 }}>

          {step === 0 && (<>
            <div>
              <div style={{ fontSize: fontSizes.xxl, fontWeight: 600 }}>{t('onboarding.provider.title')}</div>
              <div style={{ color: colors.textDim, fontSize: fontSizes.base, marginTop: 6, lineHeight: 1.7 }}>{t('onboarding.provider.desc')}</div>
            </div>
            <div style={{ ...card, display: 'flex', flexDirection: 'column', gap: 12 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('onboarding.provider.preset')}</span>
                {PROVIDER_PRESETS.map((p) => (
                  <span
                    key={p.name}
                    onClick={() => pickPreset(p)}
                    className="btn-hover"
                    style={{
                      cursor: 'pointer', userSelect: 'none', fontSize: fontSizes.sm,
                      padding: '3px 10px', borderRadius: 999,
                      border: '1px solid ' + (preset.name === p.name ? colors.accent : colors.border),
                      color: preset.name === p.name ? colors.accent : colors.textMuted,
                    }}
                  >{p.label}</span>
                ))}
              </div>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('onboarding.provider.type')}</span>
                <SegmentedControl
                  ariaLabel={t('onboarding.provider.type')}
                  value={providerType}
                  onChange={(v) => { setProviderType(v); setSaved(false); setProviderErr('') }}
                  size="md"
                  options={PROVIDER_TYPES.map((o) => ({ value: o.value, label: o.label }))}
                />
              </div>
              <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('onboarding.provider.endpoint')}</span>
                <TextInput value={endpoint} onChange={(e) => { setEndpoint(e.target.value); setSaved(false) }} placeholder="https://api.deepseek.com/v1" />
              </label>
              <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('onboarding.provider.key')}</span>
                <TextInput type="password" value={apiKey} onChange={(e) => { setApiKey(e.target.value); setSaved(false) }} placeholder="sk-…" />
              </label>
              <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
                <span
                  onClick={saving ? undefined : saveProvider}
                  className={saving || (!endpoint.trim() || !apiKey.trim()) ? undefined : 'btn-hover'}
                  style={{
                    cursor: saving ? 'default' : 'pointer', userSelect: 'none',
                    display: 'inline-flex', alignItems: 'center', gap: 8,
                    padding: '8px 20px', borderRadius: 6, fontSize: fontSizes.base,
                    background: (!endpoint.trim() || !apiKey.trim()) ? colors.bgChip : colors.accent,
                    color: (!endpoint.trim() || !apiKey.trim()) ? colors.textDimmed : colors.onAccent,
                    opacity: saving ? 0.85 : 1,
                  }}
                >
                  {saving && <span className="niq-spinner" style={{ width: 12, height: 12, borderWidth: 2, borderColor: colors.onAccent, borderTopColor: 'transparent' }} />}
                  {saving ? t('onboarding.provider.saving') : saved ? t('onboarding.provider.resave') : t('onboarding.provider.save')}
                </span>
                {!providerErr && saved && (
                  <span style={{ color: colors.toolCompleted, fontSize: fontSizes.sm }}>
                    {t('onboarding.provider.savedWith', { name: preset.name, count: modelCount ?? 0 })}
                  </span>
                )}
                {providerErr && <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{providerErr}</span>}
              </div>
            </div>
            <div style={{ ...card, display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div style={{ fontSize: fontSizes.md, fontWeight: 600 }}>{t('onboarding.agentGuide.title')}</div>
              <div style={{ color: colors.textDim, fontSize: fontSizes.sm, lineHeight: 1.6 }}>{t('onboarding.agentGuide.desc')}</div>
              <div style={{
                background: colors.bg, border: '1px solid ' + colors.borderLight, borderRadius: 6,
                padding: '12px 14px', fontSize: fontSizes.sm, lineHeight: 1.7, color: colors.textMuted,
                whiteSpace: 'pre-wrap', wordBreak: 'break-word', userSelect: 'text',
              }}>{guideText}</div>
              <div>
                <TextButton size="xs" onClick={copyGuide}>{copied ? t('onboarding.agentGuide.copied') : t('onboarding.agentGuide.copy')}</TextButton>
              </div>
            </div>
          </>)}

          {step === 1 && (<>
            <div>
              <div style={{ fontSize: fontSizes.xxl, fontWeight: 600 }}>{t('onboarding.project.title')}</div>
              <div style={{ color: colors.textDim, fontSize: fontSizes.base, marginTop: 6, lineHeight: 1.7 }}>{t('onboarding.project.desc')}</div>
            </div>
            <div style={{ ...card, display: 'flex', flexDirection: 'column', gap: 12 }}>
              <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('onboarding.project.name')}</span>
                <TextInput value={projectName} onChange={(e) => { setProjectName(e.target.value); setCreated(null) }} placeholder="my-project" />
              </label>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <span style={{ color: colors.textDimmed, fontSize: fontSizes.xs }}>{t('onboarding.project.template')}</span>
                <SelectDropdown value={template} options={templates} placeholder="default" onChange={setTemplate} allowClear={false} size="field" />
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 12 }}>
                {primary(creating ? t('onboarding.project.creating') : t('onboarding.project.create'), create, creating || !projectName.trim())}
                {created && <span style={{ color: colors.toolCompleted, fontSize: fontSizes.xs }}>{t('onboarding.project.created', { name: created })}</span>}
                {projectErr && <span style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{projectErr}</span>}
              </div>
            </div>
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.xs, lineHeight: 1.6 }}>{t('onboarding.project.note')}</div>
          </>)}

          {step === 2 && (<>
            <div>
              <div style={{ fontSize: fontSizes.xxl, fontWeight: 600 }}>{t('onboarding.view.title')}</div>
            </div>
            <div style={{ display: 'flex', gap: 12, flexWrap: 'wrap' }}>
              {([
                ['resident', 'sidebar.workerSelector.big.resident', 'sidebar.workerSelector.big.residentHint'],
                ['task', 'sidebar.workerSelector.big.workspace', 'sidebar.workerSelector.big.workspaceHint'],
              ] as const).map(([id, title, desc]) => (
                <div
                  key={id}
                  onClick={() => setMode(id)}
                  className="btn-hover"
                  style={{
                    // Same shape as the sidebar's view cards: name on its own
                    // line, the scenario under it, both starting at the card's
                    // left edge. The choice mark sits in the corner so it does
                    // not indent the text.
                    ...card, flex: '1 1 320px', cursor: 'pointer', position: 'relative',
                    display: 'flex', flexDirection: 'column', gap: 6,
                    padding: 20,
                    border: '1px solid ' + (mode === id ? colors.accent : colors.border),
                    background: mode === id ? colors.selectedBg : surface,
                  }}
                >
                  <span style={{
                    position: 'absolute', right: 16, top: 16,
                    width: 12, height: 12, borderRadius: '50%', boxSizing: 'border-box',
                    border: '1.5px solid ' + (mode === id ? colors.accent : colors.border),
                    background: mode === id ? colors.accent : 'transparent',
                  }} />
                  <strong style={{ fontSize: 22, fontWeight: 600, letterSpacing: -0.2 }}>{t(title)}</strong>
                  <div style={{ color: colors.textDimmed, fontSize: fontSizes.lg, lineHeight: 1.6 }}>{t(desc)}</div>
                </div>
              ))}
            </div>
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.base, lineHeight: 1.6 }}>{t('onboarding.view.note')}</div>
          </>)}
        </div>
      </div>

      {/* Footer: the three steps and the actions share one band, centred — the
          progress reads as part of "where you are in this", not as a toolbar. */}
      <div style={{ flexShrink: 0, display: 'flex', alignItems: 'center', justifyContent: 'center', gap: 28, flexWrap: 'wrap', padding: embedded ? '16px 32px' : '18px 40px', borderTop: '1px solid ' + colors.border }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 16, flexWrap: 'wrap' }}>
          {stepLabel(0, 'onboarding.step.provider')}
          <span style={{ color: colors.textDimmed }}>{'\u203a'}</span>
          {stepLabel(1, 'onboarding.step.project')}
          <span style={{ color: colors.textDimmed }}>{'\u203a'}</span>
          {stepLabel(2, 'onboarding.step.view')}
        </div>
        <span style={{ width: 1, height: 18, background: colors.borderLight }} />
        <div style={{ display: 'flex', alignItems: 'center', gap: 12 }}>
          {step > 0 && <TextButton size="sm" onClick={() => setStep((s) => (s - 1) as 0 | 1 | 2)}>{t('onboarding.back')}</TextButton>}
          {step < 2
            ? primary(t('onboarding.next'), () => setStep((s) => (s + 1) as 0 | 1 | 2))
            : primary(t('onboarding.finish'), () => onFinish(mode))}
        </div>
      </div>
    </div>
  )
  return embedded ? chrome : createPortal(chrome, document.body)
}
