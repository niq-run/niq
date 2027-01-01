import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { isReasonFamilyType, REASONING_EFFORTS, type IssuedWorkerCredential, type WorkerInfo, type WorkerDetailTab, type WorkerContextStatus, type ProviderOption, type ProviderSelection, type ModelCapability, type WatchEntry, type EventPayload } from '../types'
import { ContextWindowField, ModelSelect } from '../components/ui/ModelPicker'
import { formatCompact } from '../components/talk/talk-utils'
import ContextUsageReport from '../components/talk/ContextUsageReport'
import TextButton from '../components/ui/TextButton'
import SendEventForm from '../components/worker/SendEventForm'
import ProgramsSection from '../components/worker/ProgramsSection'
import WorkspacesSection from '../components/worker/WorkspacesSection'
import WorkspaceMcpSection from '../components/worker/WorkspaceMcpSection'
import WorkerIOSection, { isAgentBridgeType } from './WorkerIO'
import DetailRow from '../components/ui/DetailRow'
import Modal from '../components/ui/Modal'
import CollapsibleCode from '../components/ui/CollapsibleCode'
import TagInput from '../components/ui/TagInput'
import EditableList from '../components/ui/EditableList'
import { copyText } from '../services/clipboard'
import PaneViewTitle, { type PaneViewSwitch } from '../components/shell/PaneViewTitle'
import { makeMdComponents } from '../components/talk/MarkdownComponents'
import { workerDetailExtensionsFor } from '../workerDetailExtensions'
import { PublishAllowRows, SubscribeAllowRows, type PublishRow, type SubscribeRow } from '../components/security/AllowEditors'
import { buttonStyles, Field, TextInput, TextArea, SelectInput } from '../components/ui/Form'
import { suspendWorker, resumeWorker, startWorker, stopWorker, restartWorker, deleteWorker, fetchWorkerProviders, switchWorkerProvider, fetchWorkerContext, fetchWorkerMounts, mutateWorkerMount, sendWorkerEvent, fetchEventsByRequest, updateWorkerAllow, updateWorkerMeta, updateWorkerParams, issueWorkerCredential, busURL } from '../services/api'

// The dialog sizes itself to the active tab. A pane still waiting on the bus
// reports that here, so the dialog holds its height instead of easing down to a
// loading shell that is much shorter than the answer is going to be. Reports are
// keyed by tab: a hidden pane that happens to be reloading must not pin the
// height of the tab the human is actually looking at.
const DetailBusyContext = createContext<(tab: WorkerDetailTab, busy: boolean) => void>(() => {})
function useReportDetailBusy(tab: WorkerDetailTab, busy: boolean) {
  const report = useContext(DetailBusyContext)
  // Called on purpose during render: the parent's layout effect measures right
  // after this render and must already know the pane has not settled yet.
  report(tab, busy)
}

interface WorkerDetailProps {
  worker: WorkerInfo
  allWorkers: WorkerInfo[]
  // Whether the worker's watch contract has been answered yet: an empty list is
  // "still asking" until then, not "nothing to send".
  watchResolved?: boolean
  // Capabilities this worker announced in its worker.ready "watch". Used to
  // render the "send event" form.
  watch: WatchEntry[]
  onClose: () => void
  // Per-pane history buttons placed immediately after the header title.
  headerAfter?: ReactNode
  // View-switch menu for the pane header title (absent in dialogs).
  viewSwitch?: PaneViewSwitch
  archived: Set<string>
  onToggleArchived: (id: string) => void
  onDeleted: (id: string) => void
  // Called after a display-metadata edit so the caller refreshes the worker
  // list and this detail reflects the change immediately.
  onRefresh?: () => void
  // Jumps to this worker's event stream. Kept as an explicit button in the
  // Info tab: clicking the worker id in the list used to navigate by accident.
  onOpenEvents?: (id: string) => void
  // Event-bus port, used to render a remote worker's connect configuration.
  busPort?: number
  // Attached project id, used to issue a fresh inbound credential for a
  // remote worker from its detail panel.
  projectId?: string
  // Tab to open on mount. Deep links (the talk badge's Readme entry) use it to
  // land directly on a tab; the caller keys the panel by this so a second
  // request for another tab remounts instead of being ignored by useState.
  initialTab?: WorkerDetailTab
  // fillHeight makes the shell occupy its container instead of shrinking to
  // the measured content height. A dialog wants the measured height (it sizes
  // to the tab and stays centred); a side panel is a full-height surface, where
  // a content-sized shell leaves the background short below the cards.
  fillHeight?: boolean
}

export default function WorkerDetail({ worker, allWorkers, watch, watchResolved = true, onClose, headerAfter, viewSwitch, archived, onToggleArchived, onDeleted, onRefresh, onOpenEvents, busPort, projectId, initialTab, fillHeight = false }: WorkerDetailProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const suspended = worker.managed && worker.state === 'suspended'
  const declStopped = worker.managed && worker.state === 'stopped'
  const isArchived = archived.has(worker.id)
  // Assembly-injected builtins have no declaration: metadata, grants, params
  // and lifecycle are owned by the binary, so every editor is hidden.
  const readOnly = !!(worker.builtin || worker.protected)
  const connection = worker.online === false ? t('worker.offline') : t('worker.online')
  const lifecycle = worker.managed
    ? (declStopped ? t('worker.stopped') : suspended ? t('worker.suspended') : t('worker.running'))
    : '\u2014'
  // Reason-family workers are the ones with context accounting and a
  // switchable model, so they get the Context and Model tabs; other worker
  // types keep the original four tabs.
  const reasonFamily = isReasonFamilyType(worker.type)
  // A workspace's mounted directories are its read/write boundary, so they get
  // their own tab right after Info instead of living under Events.
  const isWorkspace = worker.type === 'workspace'
  // Reason workers bind workspace workers and can mount/unmount them live.
  const canMountWorkspaces = reasonFamily
  // Coding-agent bridges (pi / codex) have no talk conversation in the UI; their
  // input/output history gets a tab of its own.
  const isAgentBridge = isAgentBridgeType(worker.type)
  // Worker types can add their own detail tabs (workspace file viewer, git
  // diff, …) without touching the generic tab list or body below.
  const extraTabs = workerDetailExtensionsFor(worker.type)
  const tabs: { key: WorkerDetailTab; label: string }[] = [
    { key: 'info', label: t('wd.tab.info') },
    ...(isWorkspace ? [{ key: 'mounts' as WorkerDetailTab, label: t('wd.tab.mounts') }] : []),
    ...(isWorkspace ? [{ key: 'mcp' as WorkerDetailTab, label: t('wd.tab.mcp') }] : []),
    { key: 'readme', label: t('wd.tab.readme') },
    ...(isAgentBridge ? [{ key: 'io' as WorkerDetailTab, label: t('wd.tab.io') }] : []),
    ...(reasonFamily ? [{ key: 'context' as WorkerDetailTab, label: t('wd.tab.context') }] : []),
    ...(reasonFamily ? [{ key: 'model' as WorkerDetailTab, label: t('wd.tab.model') }] : []),
    ...(reasonFamily ? [{ key: 'programs' as WorkerDetailTab, label: t('wd.tab.programs') }] : []),
    ...(canMountWorkspaces ? [{ key: 'workspaces' as WorkerDetailTab, label: t('wd.tab.workspaces') }] : []),
    ...extraTabs.map((ext) => ({ key: ext.id, label: ext.label })),
    { key: 'events', label: t('wd.sendEvent') },
    { key: 'perms', label: t('wd.permissions') },
  ]
  // Display metadata (label / tags / description) inline editing.
  const [editingMeta, setEditingMeta] = useState(false)
  const [metaNote, setMetaNote] = useState('')
  // Tabs: Info / Readme / Context / Model / Events / Permissions.
  // A deep link that names a tab this worker does not have (a stale bookmark,
  // or 'context' on a type that lost it) falls back to Info instead of landing
  // on a panel with every card hidden.
  const usableTab = (k: WorkerDetailTab | undefined): WorkerDetailTab =>
    k && tabs.some((tab) => tab.key === k) ? k : 'info'
  const [tab, setTab] = useState<WorkerDetailTab>(usableTab(initialTab))
  // Bumped after a provider/model switch so the mounted Context tab refetches
  // its context.status snapshot instead of keeping the old effective window.
  const [contextRefreshKey, setContextRefreshKey] = useState(0)
  const [draftLabel, setDraftLabel] = useState('')
  const [draftTags, setDraftTags] = useState<string[]>([])
  const [draftDesc, setDraftDesc] = useState('')
  const [draftParams, setDraftParams] = useState('')
  // Set after a params save: params are build-time input, so the edit only
  // takes effect when the worker is restarted.
  const [paramsSaved, setParamsSaved] = useState('')
  const [editingSub, setEditingSub] = useState(false)
  const [subNote, setSubNote] = useState('')
  const [editingPub, setEditingPub] = useState(false)
  const [pubNote, setPubNote] = useState('')
  const [umBusy, setUmBusy] = useState('')
  // umNote + umKind are one status line: the action in progress, or its result.
  // The kind picks the colour (dim while working, green when done, red on
  // failure) so the state is readable at a glance.
  const [umNote, setUmNote] = useState('')
  const [umKind, setUmKind] = useState<'' | 'busy' | 'done' | 'error'>('')
  const [confirmDel, setConfirmDel] = useState(false)
  const [delBusy, setDelBusy] = useState(false)
  const [configNote, setConfigNote] = useState('')
  // Remote worker credentials are one-time secrets: a credential issued from
  // this panel lives only in local state until the panel closes (the gateway
  // list API never returns the plaintext).
  const [issuedCred, setIssuedCred] = useState<IssuedWorkerCredential | null>(null)
  const [credBusy, setCredBusy] = useState(false)
  const [credError, setCredError] = useState('')

  // The action note (start/stop/restart feedback) states where the operation
  // stands: "restarting…" while the request is in flight, then a lasting
  // "restarted" result. Nothing clears on a timer — a hint that vanishes is
  // worse than one that stays — and the note is reset when the selected worker
  // changes so one worker's result never describes another.
  useEffect(() => {
    setUmNote('')
    setUmKind('')
    setUmBusy('')
    setIssuedCred(null)
    setCredBusy(false)
    setCredError('')
    setConfigNote('')
  }, [worker.id])

  const doDelete = async () => {
    setDelBusy(true)
    try {
      await deleteWorker(worker.id)
      onDeleted(worker.id)
    } catch (e) {
      setUmKind('error')
      setUmNote((e as Error)?.message || 'delete failed')
      setConfirmDel(false)
    } finally {
      setDelBusy(false)
    }
  }

  // Save edits to a worker's declaration: display metadata (label / tags /
  // description),
  // which the running worker ignores, and construction params, which apply on
  // the next restart. onRefresh reloads the worker list so the UI reflects the
  // change immediately.
  const saveMeta = async () => {
    setMetaNote('')
    const tags = draftTags.map(x => x.trim()).filter(Boolean)
    let params: Record<string, unknown> = {}
    if (draftParams.trim() !== '') {
      let parsed: unknown
      try {
        parsed = JSON.parse(draftParams)
      } catch {
        setMetaNote(t('wd.meta.params.invalid'))
        return
      }
      if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
        setMetaNote(t('wd.meta.params.invalid'))
        return
      }
      params = parsed as Record<string, unknown>
    }
    try {
      await updateWorkerMeta(worker.id, { label: draftLabel.trim(), tags, description: draftDesc.trim() })
      await updateWorkerParams(worker.id, params)
      setEditingMeta(false)
      setParamsSaved(t('wd.params.saved'))
      onRefresh?.()
    } catch (e) {
      setMetaNote((e as Error)?.message || 'save failed')
    }
  }

  const unmanagedAction = async (op: 'start' | 'stop' | 'restart') => {
    setUmBusy(op)
    // In-flight state, mirrored in the note line so the progress is explicit
    // even when the button label alone is easy to miss.
    setUmKind('busy')
    setUmNote({ start: t('wd.starting'), stop: t('wd.stopping'), restart: t('wd.restarting') }[op])
    try {
      if (op === 'start') await startWorker(worker.id)
      else if (op === 'stop') await stopWorker(worker.id)
      else await restartWorker(worker.id)
      // Done: replace the in-progress text with a result that stays until the
      // next action (or another worker is selected), so the outcome is never
      // ambiguous.
      setUmKind('done')
      setUmNote({ start: t('wd.actionDone.start'), stop: t('wd.actionDone.stop'), restart: t('wd.actionDone.restart') }[op])
      onRefresh?.()
    } catch (e) {
      setUmKind('error')
      setUmNote((e as Error)?.message || op + ' failed')
    } finally {
      setUmBusy('')
    }
  }

  // Suspend / resume the host-managed worker through the host (the bus's
  // suspend / resume events), reporting a refusal in the shared status line
  // instead of dropping the error.
  const handleAction = async () => {
    const op = suspended ? 'resume' : 'suspend'
    try {
      if (suspended) await resumeWorker(worker.id)
      else await suspendWorker(worker.id)
      onRefresh?.()
    } catch (e) {
      setUmKind('error')
      setUmNote((e as Error)?.message || op + ' failed')
    }
  }

  // remoteConfig renders the env-var block a remote worker consumes to reach
  // the bus on its own (same convention as supervisor-launched workers). The
  // credential is only available when it was just issued (or returned by an
  // older backend): the new credential model never persists the secret in the
  // worker identity.
  const remoteConfig = (credential: string): string => {
    const busBase = busURL(busPort)
    return [
      `NIQ_BUS_URL=${busBase}`,
      `NIQ_WORKER_ID=${worker.id}`,
      `NIQ_WORKER_CREDENTIAL=${credential}`,
      `# type=${worker.type || ''}`,
    ].join('\n')
  }

  const remoteCredential = issuedCred?.credential || worker.credential || ''

  const copyRemoteConfig = async () => {
    try {
      await copyText(remoteConfig(remoteCredential))
      setConfigNote(t('workers.create.copied'))
    } catch {
      setConfigNote(t('workers.create.copyFailed'))
    }
  }

  const issueRemoteCredential = async () => {
    if (!projectId || credBusy) return
    setCredBusy(true)
    setCredError('')
    setConfigNote('')
    try {
      const res = await issueWorkerCredential(projectId, { worker_id: worker.id })
      setIssuedCred(res)
    } catch (e) {
      setCredError((e as Error)?.message || 'issue credential failed')
    } finally {
      setCredBusy(false)
    }
  }

  // One shell height for the active tab, measured from its content and animated:
  // without it the dialog resized and re-centred on every tab switch, which read
  // as a flicker.
  const shellRef = useRef<HTMLDivElement>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const [shellH, setShellH] = useState<number | null>(null)
  const measuredTab = useRef<WorkerDetailTab | null>(null)
  const tabRef = useRef(tab)
  tabRef.current = tab
  // The scroller's own scrollHeight echoes the shell height it is given, so it
  // can never report a shrink; the content column inside it is measured instead.
  const contentHeight = useCallback((): number | null => {
    const shell = shellRef.current
    const body = bodyRef.current
    if (!shell || !body) return null
    const header = shell.firstElementChild as HTMLElement | null
    const headerH = header?.getBoundingClientRect().height ?? 0
    const inner = body.firstElementChild as HTMLElement | null
    if (!inner) return null
    const cs = getComputedStyle(body)
    const pad = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom)
    // The card is capped at 84vh by the Modal; clamping here keeps the
    // animation starting from the visible height instead of a huge one.
    return Math.min(
      Math.ceil(headerH + inner.getBoundingClientRect().height + pad),
      Math.round(window.innerHeight * 0.84),
    )
  }, [])
  // Tabs that fetch over the bus (Context, Model, Readme, Mounts) report while
  // they wait: their loading shell is shorter than the answer, so sizing to it
  // would bounce the dialog down and back up. Hold the height until it settles.
  const busyRef = useRef<Map<WorkerDetailTab, boolean>>(new Map())
  const reportBusy = useCallback((t: WorkerDetailTab, busy: boolean) => { busyRef.current.set(t, busy) }, [])
  const measureShell = useCallback(() => {
    // A filling shell is sized by its container, not its content.
    if (fillHeight) return
    if (busyRef.current.get(tabRef.current)) return
    const next = contentHeight()
    if (next !== null) setShellH(next)
  }, [contentHeight, fillHeight])
  // Content that arrives after the switch changes the height again; following
  // it through a ResizeObserver lets the same transition ease to the final size
  // instead of snapping when the reply lands.
  useEffect(() => {
    const inner = bodyRef.current?.firstElementChild
    if (!inner) return
    const ro = new ResizeObserver(() => measureShell())
    ro.observe(inner)
    return () => ro.disconnect()
  }, [measureShell])
  // Once opened, a tab's pane stays mounted (hidden while another tab is
  // active): remounting it would re-ask the worker and force a loading dip even
  // when the human just stepped away for a moment. The ref is filled during
  // render so the target pane mounts on the same frame as the switch.
  const visitedRef = useRef<Set<WorkerDetailTab>>(new Set([tab]))
  visitedRef.current.add(tab)
  useLayoutEffect(() => {
    const body = bodyRef.current
    if (!body) return
    measureShell()
    let raf = 0
    if (measuredTab.current !== null && measuredTab.current !== tab) {
      body.scrollTop = 0
      // Fade the new tab in while the height eases, so the switch reads as a
      // soft change instead of a flash of new content.
      body.style.transition = 'none'
      body.style.opacity = '0'
      raf = requestAnimationFrame(() => {
        body.style.transition = 'opacity 180ms ease'
        body.style.opacity = '1'
      })
    }
    measuredTab.current = tab
    return () => { if (raf) cancelAnimationFrame(raf) }
  }, [tab, measureShell])

  // The params popup (the Info tab's read-only view of the declaration).
  const [paramsOpen, setParamsOpen] = useState(false)
  // The action status line: dim while the request is in flight, green once it
  // succeeded, red on failure. Rendered from every branch of the actions card.
  const umNoteColor = umKind === 'done' ? colors.toolCompleted : umKind === 'error' ? colors.toolFailed : colors.textDimmed
  const umNoteLine = umNote ? (
    <div style={{ fontSize: fontSizes.sm, color: umNoteColor, marginTop: 6, lineHeight: 1.5 }}>{umNote}</div>
  ) : null

  return (
    <DetailBusyContext.Provider value={reportBusy}>
    {/* Column shell: the header is a fixed band, only the card column below it
        scrolls. The shell owns the height and hides overflow, so the scrollbar
        belongs to the content area alone and never runs past the header. One
        surface throughout (the panel material every dialog uses): the header is
        not a differently-coloured band. */}
    <div
      ref={shellRef}
      style={{
        // A dialog is sized by the measured height below (flex-basis 0 + grow
        // would ignore it, and a height transition would then never run); a
        // side panel fills its container instead.
        flex: fillHeight ? '1 1 auto' : '0 0 auto',
        width: '100%',
        minWidth: 0,
        minHeight: 0,
        // Explicit, measured height: the dialog then resizes with a transition
        // instead of snapping (and re-centring) on every tab switch.
        ...(fillHeight ? { height: '100%' } : shellH !== null ? { height: shellH } : null),
        transition: fillHeight ? undefined : 'height 240ms cubic-bezier(0.4, 0, 0.2, 1)',
        display: 'flex',
        flexDirection: 'column',
        overflow: 'hidden',
        fontSize: fontSizes.base,
        background: colors.panelBg,
      }}
    >
      {/* Title band: same surface as the content, separated only by layout. */}
      <div
        style={{
          flexShrink: 0,
          display: 'flex',
          flexDirection: 'column',
          gap: 28,
          padding: '18px 16px 12px',
          position: 'relative',
          zIndex: 1,
        }}
      >
        <div style={{ position: 'relative', display: 'flex', alignItems: 'center', gap: 8, minHeight: 24, paddingRight: 36 }}>
          {/* One centred line: the id is the identity, the type qualifies it.
              The label is a human alias edited in the Info tab; it does not
              compete for the headline. */}
          <PaneViewTitle current="detail" viewSwitch={viewSwitch}>
            <span style={{ color: colors.text, fontSize: fontSizes.xxl, fontWeight: 600, letterSpacing: '-0.2px', lineHeight: 1.2, textAlign: 'left', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {worker.id}
              {worker.type && (
                <span style={{ color: colors.textDimmed, fontWeight: 400 }}>{' [' + worker.type + ']'}</span>
              )}
            </span>
          </PaneViewTitle>
          {headerAfter}
          <span
            onClick={onClose}
            className="btn-hover"
            title={t('detail.close.tooltip')}
            style={{
              position: 'absolute',
              right: 0,
              cursor: 'pointer',
              borderRadius: 4,
              padding: '2px 8px',
              color: colors.textDim,
              fontSize: fontSizes.md,
              lineHeight: '20px',
              userSelect: 'none',
            }}
          >
            {'\u2715'}
          </span>
        </div>
        {/* Top tabs: Info / Readme / Context / Model / Events / Permissions (the
            last two of those only for reason-family workers). Each tab shows
            only its own card(s); the rest are hidden via display. The strip
            scrolls sideways instead of wrapping, bled to the dialog's edges so
            the first tab's text still lines up with the title. */}
        <div
          className="tab-scroll"
          style={{
            display: 'flex', gap: 2, whiteSpace: 'nowrap',
            overflowX: 'auto', overflowY: 'hidden',
            // 16px header inset minus the tab's 10px side padding: the first
            // tab's *text* starts at the title's left edge while its full box
            // (hover band and active underline) stays unclipped.
            margin: '0 -16px', padding: '0 16px 0 6px',
            borderBottom: '1px solid ' + colors.border,
          }}
        >
          {tabs.map(({ key: k, label }) => (
            <span
              key={k}
              onClick={() => setTab(k)}
              className="btn-hover"
              style={{
                cursor: 'pointer',
                padding: '7px 10px',
                flexShrink: 0,
                userSelect: 'none',
                fontSize: fontSizes.sm,
                // An underline tab, not a pill: the active one is the accent
                // rule sitting on the strip's border.
                borderBottom: '2px solid ' + (tab === k ? colors.accent : 'transparent'),
                marginBottom: -1,
                color: tab === k ? colors.text : colors.textDim,
              }}
            >
              {label}
            </span>
          ))}
        </div>
      </div>

      {/* The only scroll container: a column of independent cards, each a bg
          block with a gap of bare page background between them (no separators). */}
      <div ref={bodyRef} style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: 14 }}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4, fontSize: fontSizes.base, display: tab === 'info' ? undefined : 'none' }}>
            <div style={{ display: 'flex', alignItems: 'center', marginBottom: 6 }}>
              <span style={{ color: colors.detailLabel, fontSize: fontSizes.sm, textTransform: 'uppercase', letterSpacing: '0.5px' }}>{t('wd.meta.label')}</span>
              {/* Edit toggles an inline editor for tags / description / params.
                  Opening it hydrates the drafts from the current values. */}
              {!readOnly && (
                <TextButton
                  onClick={() => { if (!editingMeta) { setDraftLabel(worker.label || ''); setDraftTags([...(worker.tags || [])]); setDraftDesc(worker.description || ''); setDraftParams(JSON.stringify(worker.params ?? {}, null, 2)); setMetaNote(''); setParamsSaved('') } setEditingMeta(v => !v) }}
                  style={{ marginLeft: 'auto' }}
                >
                  {editingMeta ? t('wd.meta.cancel') : t('wd.meta.edit')}
                </TextButton>
              )}
            </div>
            {editingMeta ? (
              <div style={{ maxWidth: 520 }}>
                <Field label={t('wd.label')} hint={t('wd.label.hint')} style={{ marginBottom: 10 }}>
                  <TextInput value={draftLabel} onChange={e => setDraftLabel(e.target.value)} placeholder={t('wd.label.placeholder')} />
                </Field>
                <Field label={t('wd.meta.tags')} hint={t('wd.meta.tags.hint')} style={{ marginBottom: 10 }}>
                  <TagInput
                    value={draftTags}
                    onChange={setDraftTags}
                    suggestions={Array.from(new Set((allWorkers ?? []).flatMap(w => w.tags ?? []))).sort()}
                    placeholder={t('workers.create.tags.placeholder')}
                  />
                </Field>
                <Field label={t('wd.meta.desc')} style={{ marginBottom: 10 }}>
                  <TextInput value={draftDesc} onChange={e => setDraftDesc(e.target.value)} />
                </Field>
                <Field label={t('wd.meta.params')} hint={t('wd.meta.params.hint')} style={{ marginBottom: 10 }}>
                  <TextArea value={draftParams} onChange={e => setDraftParams(e.target.value)} spellCheck={false} rows={10} />
                </Field>
                {metaNote && <div style={{ fontSize: fontSizes.sm, color: colors.toolFailed, marginBottom: 8, lineHeight: 1.4 }}>{metaNote}</div>}
                <div style={{ display: 'flex', gap: 8 }}>
                  <span onClick={saveMeta} className="btn-hover" style={buttonStyles(colors).accent}>{t('wd.meta.save')}</span>
                  <span onClick={() => setEditingMeta(false)} className="btn-hover" style={buttonStyles(colors).ghost}>{t('wd.meta.cancel')}</span>
                </div>
              </div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column' }}>
                {worker.label && (
                  <DetailRow label={t('wd.label')} value={worker.label} colors={colors} />
                )}
                <DetailRow label={t('wd.id')} value={worker.id} colors={colors} />
                <DetailRow label={t('wd.type')} value={worker.type || '(none)'} colors={colors} />
                {(worker.tags && worker.tags.length > 0) && (
                  <DetailRow label={t('wd.tags')} value={'#' + worker.tags.join('  #')} colors={colors} />
                )}
                {worker.description && (
                  <DetailRow label={t('wd.description')} value={worker.description} colors={colors} />
                )}
                <DetailRow label={t('wd.connection')} value={connection} colors={colors} />
                <DetailRow label={t('wd.lifecycle')} value={lifecycle} colors={colors} />
                <DetailRow label={t('wd.managed')} value={worker.managed ? t('wd.yes') : t('wd.no')} colors={colors} />
                {worker.builtin && <DetailRow label={t('wd.builtin')} value={t('wd.yes')} colors={colors} />}
                {worker.credential ? (
                  <DetailRow label={t('wd.credential')} value={worker.credential} colors={colors} />
                ) : worker.remote ? (
                  <DetailRow label={t('wd.credential')} value={t('wd.credential.notStored')} colors={colors} dim />
                ) : null}
                {paramsSaved && (
                  <div style={{ fontSize: fontSizes.sm, color: colors.accent, marginTop: 8, lineHeight: 1.5 }}>{paramsSaved}</div>
                )}
              </div>
            )}
            {(onOpenEvents || (worker.params && Object.keys(worker.params).length > 0)) && (
              // No borderTop: the last DetailRow above already owns the divider
              // between the fields and these actions, and two hairlines a few
              // pixels apart read as a doubled line.
              <div style={{ marginTop: 12, paddingTop: 10, display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                {worker.params && Object.keys(worker.params).length > 0 && (
                  <span
                    onClick={() => setParamsOpen(true)}
                    className="btn-hover"
                    title={t('wd.params')}
                    style={{ ...buttonStyles(colors).ghost, height: 28, padding: '0 12px', fontSize: fontSizes.sm }}
                  >
                    {t('wd.params')}
                  </span>
                )}
                {onOpenEvents && (
                  <span
                    onClick={() => onOpenEvents(worker.id)}
                    className="btn-hover"
                    title={t('workers.viewEvents.tooltip', { id: worker.id })}
                    style={{ ...buttonStyles(colors).accent, height: 28, padding: '0 12px', fontSize: fontSizes.sm }}
                  >
                    {t('wd.viewEvents')}
                  </span>
                )}
              </div>
            )}
            {paramsOpen && (
              <Modal onClose={() => setParamsOpen(false)} title={t('wd.params')} width={620} maxHeight="80vh">
                {/* The same code block the rest of the app uses for payloads:
                    syntax highlighting, a wrap toggle and a fold for long JSON,
                    instead of a bare <pre> that ran off the dialog. */}
                <CollapsibleCode code={JSON.stringify(worker.params ?? {}, null, 2)} language="json" />
              </Modal>
            )}
          </div>

          <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4, display: tab === 'perms' ? undefined : 'none' }}>
            <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, marginBottom: 8, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
              {t('wd.publishAllow')}
              {!readOnly && (
                <TextButton
                  onClick={() => { setEditingPub((v) => !v); setPubNote('') }}
                  style={{ marginLeft: 10, textTransform: 'none', letterSpacing: 0 }}
                >
                  {editingPub ? t('wd.close') : t('wd.edit')}
                </TextButton>
              )}
            </div>
            {editingPub && !readOnly ? (
              <PublishAllowEditor worker={worker} allWorkers={allWorkers} onDone={(note) => { setEditingPub(false); setPubNote(note) }} />
            ) : (
              <PublishAllowEditor worker={worker} allWorkers={allWorkers} readOnly />
            )}
            {pubNote && (
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 6, lineHeight: 1.5 }}>{pubNote}</div>
            )}
            <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, margin: '16px 0 8px', textTransform: 'uppercase', letterSpacing: '0.5px' }}>
              {t('wd.subscribeAllow')}
              {!readOnly && (
                <TextButton
                  onClick={() => { setEditingSub((v) => !v); setSubNote('') }}
                  style={{ marginLeft: 10, textTransform: 'none', letterSpacing: 0 }}
                >
                  {editingSub ? t('wd.close') : t('wd.edit')}
                </TextButton>
              )}
            </div>
            {editingSub && !readOnly ? (
              <SubscribeAllowEditor key="edit" worker={worker} allWorkers={allWorkers} onDone={(note) => { setEditingSub(false); setSubNote(note) }} />
            ) : (
              <SubscribeAllowEditor key="view" worker={worker} allWorkers={allWorkers} readOnly />
            )}
            {subNote && (
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 6, lineHeight: 1.5 }}>{subNote}</div>
            )}
          </div>

          {/* Action area — its own card. */}
          <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4, display: tab === 'info' ? undefined : 'none' }}>
            <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, marginBottom: 10, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
              {t('wd.actions')}
            </div>
            {readOnly ? (
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, lineHeight: 1.5 }}>
                {t('wd.builtin.desc')}
              </div>
            ) : worker.managed && declStopped ? (
              /* Declared but not instantiated: start spawns it via the host
                 worker (same endpoint as an external worker's start). */
              <div>
                <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 6, lineHeight: 1.5 }}>
                  {t('wd.managedStart.desc')}
                </div>
                <span
                  onClick={() => unmanagedAction('start')}
                  className="btn-hover"
                  style={{ ...buttonStyles(colors).ghost, cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1 }}
                >
                  {umBusy === 'start' ? t('wd.starting') : t('wd.start')}
                </span>
                {umNoteLine}
              </div>
            ) : worker.managed ? (
              <>
                <div style={{ marginBottom: 22 }}>
                  <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 6, lineHeight: 1.5 }}>
                    {suspended
                      ? t('wd.resume.desc')
                      : t('wd.suspend.desc')}
                  </div>
                  <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                    <span
                      onClick={handleAction}
                      className="btn-hover"
                      style={{ ...buttonStyles(colors).ghost }}
                    >
                      {suspended ? t('wd.resume') : t('wd.suspend')}
                    </span>
                    {/* Restart rebuilds from the declaration, which is how an
                        edited params map reaches the running worker. */}
                    <span
                      onClick={() => unmanagedAction('restart')}
                      title={t('wd.managedRestart.desc')}
                      className="btn-hover"
                      style={{ ...buttonStyles(colors).ghost, cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1 }}
                    >
                      {umBusy === 'restart' ? t('wd.restarting') : t('wd.restart')}
                    </span>
                  </div>
                  <div style={{ fontSize: fontSizes.xs, color: colors.detailLabel, marginTop: 6, lineHeight: 1.4 }}>{t('wd.managedRestart.desc')}</div>
                  {umNoteLine}
                </div>
                <div>
                  <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 6, lineHeight: 1.5 }}>
                    {isArchived
                      ? t('wd.restore.desc')
                      : t('wd.archive.desc')}
                  </div>
                  <span
                    onClick={() => onToggleArchived(worker.id)}
                    className="btn-hover"
                    style={{ ...buttonStyles(colors).ghost }}
                  >
                    {isArchived ? t('wd.restore') : t('wd.archive')}
                  </span>
                </div>
              </>
            ) : worker.remote ? (
              <div>
                <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 6, lineHeight: 1.5 }}>
                  {remoteCredential ? t('wd.remote.desc') : t('wd.remote.credentialMissing')}
                </div>
                {credError && (
                  <div style={{ fontSize: fontSizes.sm, color: colors.toolFailed, marginBottom: 8, lineHeight: 1.5, wordBreak: 'break-all' }}>{credError}</div>
                )}
                {!remoteCredential && projectId && (
                  <span
                    onClick={() => { if (!credBusy) void issueRemoteCredential() }}
                    className={credBusy ? undefined : 'btn-hover'}
                    style={{ ...buttonStyles(colors).accent, cursor: credBusy ? 'default' : 'pointer', opacity: credBusy ? 0.6 : 1, height: 28, padding: '0 12px', fontSize: fontSizes.sm }}
                  >
                    {credBusy ? t('wd.remote.issuing') : t('wd.remote.issueCredential')}
                  </span>
                )}
                {remoteCredential && (
                  <>
                    {issuedCred && (
                      <div style={{ fontSize: fontSizes.xs, color: colors.warn, marginBottom: 6, lineHeight: 1.5 }}>
                        {t('wd.remote.oneTime')}
                      </div>
                    )}
                    <pre style={{ margin: 0, padding: 8, background: colors.bg, border: '1px solid ' + colors.border, borderRadius: 4, fontSize: fontSizes.xs, color: colors.text, whiteSpace: 'pre-wrap', wordBreak: 'break-all', lineHeight: 1.6 }}>{remoteConfig(remoteCredential)}</pre>
                    <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center', marginTop: 8 }}>
                      <span
                        onClick={copyRemoteConfig}
                        className="btn-hover"
                        style={{ ...buttonStyles(colors).accent, height: 28, padding: '0 12px', fontSize: fontSizes.sm }}
                      >
                        {t('workers.create.copyConfig')}
                      </span>
                      {projectId && (
                        <span
                          onClick={() => { if (!credBusy) void issueRemoteCredential() }}
                          className={credBusy ? undefined : 'btn-hover'}
                          style={{ ...buttonStyles(colors).ghost, cursor: credBusy ? 'default' : 'pointer', opacity: credBusy ? 0.6 : 1, height: 28, padding: '0 12px', fontSize: fontSizes.sm }}
                        >
                          {credBusy ? t('wd.remote.issuing') : t('wd.remote.reissue')}
                        </span>
                      )}
                    </div>
                    {configNote && (
                      <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 6, lineHeight: 1.5 }}>{configNote}</div>
                    )}
                  </>
                )}
              </div>
            ) : worker.unmanaged ? (
              <div>
                <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 6, lineHeight: 1.5 }}>
                  {worker.unmanaged_state === 'running'
                    ? t('wd.unmanaged.running.desc')
                    : t('wd.unmanaged.start.desc')}
                </div>
                {worker.unmanaged_state === 'running' ? (
                  <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                    <span
                      onClick={() => unmanagedAction('stop')}
                      className="btn-hover"
                      style={{ ...buttonStyles(colors).ghost, cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1 }}
                    >
                      {umBusy === 'stop' ? t('wd.stopping') : t('wd.stop')}
                    </span>
                    <span
                      onClick={() => unmanagedAction('restart')}
                      className="btn-hover"
                      style={{ ...buttonStyles(colors).ghost, cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1 }}
                    >
                      {umBusy === 'restart' ? t('wd.restarting') : t('wd.restart')}
                    </span>
                  </div>
                ) : (
                  <span
                    onClick={() => unmanagedAction('start')}
                    className="btn-hover"
                    style={{ ...buttonStyles(colors).ghost, cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1 }}
                  >
                    {umBusy === 'start' ? t('wd.starting') : t('wd.start')}
                  </span>
                )}
                {umNoteLine}
              </div>
			        ) : (
			        	<span style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.notManaged')}</span>
			        )}

					{/* Danger: permanently remove this worker. — within the actions card */}
					{!readOnly && (
					<div style={{ marginTop: 18 }}>
				                {confirmDel ? (
				                  <>
				                    <div style={{ color: colors.textDim, fontSize: fontSizes.sm, marginBottom: 8 }}>{t('wd.delete.confirm', { id: worker.id })}</div>
				                    <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
				                      <span
				                        onClick={doDelete}
				                        className="btn-hover"
				                        style={{ ...buttonStyles(colors).danger, cursor: delBusy ? 'default' : 'pointer', opacity: delBusy ? 0.6 : 1 }}
				                      >
				                        {delBusy ? t('wd.deleting') : t('wd.confirmDelete')}
				                      </span>
				                      <span
				                        onClick={() => setConfirmDel(false)}
				                        className="btn-hover"
				                        style={{ ...buttonStyles(colors).ghost }}
				                      >
				                        {t('wd.cancel')}
				                      </span>
				                    </div>
				                  </>
				                ) : (
				                <>
				                  <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 8, lineHeight: 1.5 }}>{t('wd.delete.desc')}</div>
				                  <span
				                    onClick={() => { setConfirmDel(true); setUmNote('') }}
				                    className="btn-hover"
				                    style={{ ...buttonStyles(colors).danger }}
				                  >
				                    {t('wd.delete')}
				                  </span>
				                </>
				              )}
				      </div>
					)}
          </div>

					{/* Readme — the worker's own self-description, asked over the bus
							 (worker.readme). Mounted only while its tab is open so the query does
							 not fire for every selection. A worker whose announced watch does
							 not list worker.readme is reported as such without a round trip
							 (an unresolved watch still tries: the answer is quick). */}
					{visitedRef.current.has('readme') && (
						<div style={{ display: tab === 'readme' ? undefined : 'none' }}>
						<ReadmeSection
							key={worker.id}
							workerId={worker.id}
							supported={watch.length === 0 || watch.some((w) => w.event === 'worker.readme')}
						/>
						</div>
					)}

					{/* Agent-bridge I/O: the prompts sent to pi/codex, their streamed
							 process events and the final results. Reads the worker's own event
							 history, so it works without the global stream being loaded. */}
					{isAgentBridge && visitedRef.current.has('io') && (
						<div style={{ display: tab === 'io' ? undefined : 'none' }}>
							<WorkerIOSection key={worker.id + '-io'} workerId={worker.id} />
						</div>
					)}

					{/* Send the worker an event from its announced watch contract —
						 drive its behaviour/state from the UI. */}
					<div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4, display: tab === 'events' ? undefined : 'none' }}>
						<SendEventForm key={worker.id} workerId={worker.id} watch={watch} resolved={watchResolved} />
					</div>

					{/* Context accounting alone: how full the window is and what fills it. */}
					{reasonFamily && visitedRef.current.has('context') && (
						<div style={{ display: tab === 'context' ? undefined : 'none' }}>
							<ContextSection key={worker.id + '-context'} workerId={worker.id} refreshKey={contextRefreshKey} />
						</div>
					)}

					{/* Model / Provider: which model the worker runs on, and the switch.
								Its own tab so the accounting above stays a read-only report
								instead of carrying a form. */}
					{reasonFamily && visitedRef.current.has('model') && (
						<div style={{ display: tab === 'model' ? undefined : 'none' }}>
							<ProviderSection key={worker.id + '-provider'} workerId={worker.id} onContextChanged={() => setContextRefreshKey((n) => n + 1)} />
						</div>
					)}

					{/* Programs mounted on this reason worker (declared in its
							 params), with attach/detach over the bus. */}
					{reasonFamily && visitedRef.current.has('programs') && (
						<div style={{ display: tab === 'programs' ? undefined : 'none' }}>
							<ProgramsSection key={worker.id + '-programs'} workerId={worker.id} params={worker.params} />
						</div>
					)}

					{/* Workspaces mounted on a reason worker (declared in its
							 params), with runtime attach/detach over the bus. */}
					{canMountWorkspaces && visitedRef.current.has('workspaces') && (
						<div style={{ display: tab === 'workspaces' ? undefined : 'none' }}>
							<WorkspacesSection
								key={worker.id + '-workspaces'}
								workerId={worker.id}
								params={worker.params}
								allWorkers={allWorkers}
								onRefresh={onRefresh}
							/>
						</div>
					)}

					{/* Mounts — the workspace counterpart: the worker's mounted
							 directories are its read/write boundary; list, mount and
								 unmount them here. It has its own tab, so it is always
								 open while it is on screen. */}
					{isWorkspace && visitedRef.current.has('mounts') && (
						<div style={{ display: tab === 'mounts' ? undefined : 'none' }}>
							<MountsSection key={worker.id} workerId={worker.id} />
						</div>
					)}

					{/* Local stdio MCP servers: configured in params.mcp_servers and
					     managed live through mcp.server.list/add/update/remove. */}
					{isWorkspace && visitedRef.current.has('mcp') && (
						<div style={{ display: tab === 'mcp' ? undefined : 'none' }}>
							<WorkspaceMcpSection
								key={worker.id + '-mcp'}
								worker={worker}
								onRefresh={onRefresh}
								readOnly={readOnly}
							/>
						</div>
					)}

					{/* Worker-type extension tabs (e.g. a workspace file viewer or
					     git diff): kept mounted after first visit like the built-in
					     tabs, so switching tabs does not re-query. */}
					{extraTabs.map((ext) => visitedRef.current.has(ext.id) && (
						<div key={ext.id} style={{ display: tab === ext.id ? undefined : 'none' }}>
							{ext.render({ worker, allWorkers, onRefresh })}
						</div>
					))}
        </div>
      </div>
    </div>
    </DetailBusyContext.Provider>
  )
}

// ReadmeSection shows the worker's own self-description: it asks the worker over
// the bus (worker.readme) and renders the text. Mounted by its tab, so the query
// fires when the human opens the tab rather than on every worker selection.
function ReadmeSection({ workerId, supported }: { workerId: string; supported: boolean }) {
  const { colors, dark } = useTheme()
  const { t } = useI18n()
  const [text, setText] = useState('')
  const [loading, setLoading] = useState(supported)
  const [error, setError] = useState('')
  const [nonce, setNonce] = useState(0) // refresh trigger
  useReportDetailBusy('readme', loading)

  useEffect(() => {
    if (!supported) return
    let cancelled = false
    setLoading(true)
    setError('')
    setText('')

    // Same ask-reply path the "send event" form uses: publish worker.readme as
    // HIW, then poll the request id until the worker's reply lands.
    const load = async () => {
      try {
        const reqId = await sendWorkerEvent(workerId, 'worker.readme', {})
        if (!reqId) throw new Error('no request id')
        for (let i = 0; i < 20 && !cancelled; i++) {
          // Look before waiting: the reply is normally persisted by the time
          // the send returns.
          if (i > 0) await new Promise((r) => setTimeout(r, 150))
          const evts = await fetchEventsByRequest(reqId).catch(() => [] as EventPayload[])
          const reply = evts.find((e) =>
            e.type === 'request.completed' || e.type === 'request.failed' || e.type === 'request.rejected')
          if (!reply) continue
          const p = reply.payload ?? {}
          if (reply.type === 'request.completed') {
            setText(typeof p.result === 'string' ? p.result : JSON.stringify(p))
          } else {
            setError(String(p.error ?? p.reason ?? 'readme failed'))
          }
          if (!cancelled) setLoading(false)
          return
        }
        if (!cancelled) {
          setError('no reply from ' + workerId)
          setLoading(false)
        }
      } catch (e) {
        if (cancelled) return
        setError((e as Error)?.message || 'failed to read readme')
        setLoading(false)
      }
    }
    void load()

    return () => {
      cancelled = true
    }
  }, [workerId, supported, nonce])

  return (
    <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4 }}>
      <div style={{ display: 'flex', alignItems: 'center', marginBottom: 8 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.sm, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
          {t('wd.readme.label')}
        </span>
        {supported && (
          <TextButton onClick={() => setNonce((n) => n + 1)} tone="accent" style={{ marginLeft: 'auto' }}>
            {t('wd.readme.refresh')}
          </TextButton>
        )}
      </div>
      {!supported ? (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.readme.unsupported')}</div>
      ) : loading ? (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('app.loading')}</div>
      ) : error ? (
        <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</div>
      ) : text ? (
        <div className="md-content" style={{ color: colors.text, fontSize: fontSizes.base, lineHeight: 1.6 }}>
          <Markdown remarkPlugins={[remarkGfm]} components={makeMdComponents(dark, colors)}>
            {text}
          </Markdown>
        </div>
      ) : (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.readme.empty')}</div>
      )}
    </div>
  )
}

// ContextSection is the reason worker's context view: it asks the worker over the
// bus for its context state (the context.status event) and renders the last
// round's accounting — occupancy, the prompt's composition, cache, transcript
// size and the compression budgets. Mounted by its tab, so the query fires when
// the human opens the tab rather than on every worker selection.
function ContextSection({ workerId, refreshKey = 0 }: { workerId: string; refreshKey?: number }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [status, setStatus] = useState<WorkerContextStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [nonce, setNonce] = useState(0) // refresh trigger
  useReportDetailBusy('context', loading)

  useEffect(() => {
    const ac = new AbortController()
    setLoading(true)
    setError('')
    fetchWorkerContext(workerId, ac.signal)
      .then((s) => setStatus(s))
      .catch((e) => {
        if ((e as Error)?.name === 'AbortError') return
        setError((e as Error)?.message || 'failed to load context')
      })
      .finally(() => setLoading(false))
    return () => ac.abort()
  }, [workerId, nonce, refreshKey])

  // Usage fields only exist once a round has completed; before that the state
  // still has the window, transcript size and budgets.
  const hasRound = !!status && typeof status.input_tokens === 'number'
  const cache = status ? {
    read: status.cache_read_tokens ?? 0,
    creation: status.cache_creation_tokens ?? 0,
    hitPercent: status.cache_hit_percent ?? 0,
    reported: typeof status.cache_read_tokens === 'number',
  } : undefined
  const pct = (r: number) => Math.round(r * 100) + '%'

  return (
    <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4, display: 'flex', flexDirection: 'column', gap: 10 }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.base, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
          {t('wd.context.title')}
        </span>
        <TextButton onClick={() => setNonce((n) => n + 1)} style={{ marginLeft: 'auto' }}>
          {t('wd.context.refresh')}
        </TextButton>
        {loading && (
          <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
        )}
      </div>

      {!status && loading && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('wd.context.asking')}
        </div>
      )}

      {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</div>}

      {status && (
        <>
          {hasRound ? (
            <ContextUsageReport
              contextWindow={status.context_window}
              used={status.used_tokens ?? 0}
              breakdown={status.breakdown ?? []}
              cache={cache}
            />
          ) : (
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.context.noRound')}</div>
          )}

          <div>
            <DetailRow label={t('wd.context.transcript')} value={formatCompact(status.transcript_tokens)} colors={colors} />
            <DetailRow label={t('wd.context.messages')} value={String(status.messages)} colors={colors} />
            <DetailRow label={t('wd.context.rounds')} value={String(status.rounds)} colors={colors} />
            <DetailRow label={t('wd.context.budgets')} value={pct(status.budget_soft) + ' / ' + pct(status.budget_hard)} colors={colors} />
            {status.last_round_at ? (
              <DetailRow
                label={t('wd.context.lastRound')}
                // last_round_at is unix milliseconds (see context.status), not seconds.
                value={new Date(status.last_round_at).toLocaleString()}
                colors={colors}
              />
            ) : null}
          </div>
        </>
      )}
    </div>
  )
}

// ProviderSection is a bespoke model switcher for a reason worker: it asks the
// worker itself for its selectable providers (the provider.list event) and
// switches the active pair (the provider.switch event). A later pass will
// generalise this from the worker's declared capabilities into a form.
//
// It fills its own tab, so there is no fold control: the card is the tab. The
// current pair still rides in the header, as a readout of what the form is
// about to change.
function ProviderSection({ workerId, onContextChanged }: { workerId: string; onContextChanged?: () => void }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [providers, setProviders] = useState<ProviderOption[]>([])
  const [current, setCurrent] = useState<ProviderSelection>({ provider: '', model: '' })
  const [selProvider, setSelProvider] = useState('')
  const [selModel, setSelModel] = useState('')
  const [selEffort, setSelEffort] = useState('')
  const [selContextWindow, setSelContextWindow] = useState(0)
  const [loading, setLoading] = useState(true)
  const [switching, setSwitching] = useState(false)
  const [error, setError] = useState('')
  useReportDetailBusy('model', loading)

  // A quiet reload (after a switch) keeps the form on screen: flipping
  // `loading` unmounts it, and the shrunken scroll content drags the drawer
  // back toward the top.
  const load = useCallback(async (signal?: AbortSignal, quiet = false) => {
    if (!quiet) setLoading(true)
    setError('')
    try {
      const res = await fetchWorkerProviders(workerId, signal)
      const list = res.providers || []
      const cur = res.current || { provider: '', model: '' }
      // Fall back to the first provider when the worker reports no current
      // choice, so the selects always show something concrete instead of an
      // empty selection that also reads as "current" (and so stays disabled).
      const provider = cur.provider || list[0]?.name || ''
      const opt = list.find((p) => p.name === provider)
      setProviders(list)
      setCurrent(cur)
      setSelProvider(provider)
      setSelModel(cur.model || opt?.default || opt?.models?.[0] || '')
      setSelEffort(cur.effort || 'medium')
      setSelContextWindow(cur.context_window_cap ?? 0)
    } catch (e) {
      if ((e as Error)?.name === 'AbortError') return
      setError((e as Error)?.message || 'failed to load providers')
    } finally {
      if (!quiet) setLoading(false)
    }
  }, [workerId])

  // Fetched when the tab mounts, not on worker selection: the answer comes from
  // the worker over the bus and can take seconds, so it must not fire for every
  // row in the list (the worker list also re-polls every few seconds).
  useEffect(() => {
    const ac = new AbortController()
    load(ac.signal)
    return () => ac.abort()
  }, [load])

  const active = providers.find((p) => p.name === selProvider)
  const models = active?.models ?? []

  // Capability of the model the form is currently pointing at: prefer the
  // provider's per-model detail, else the worker's reported current detail (they
  // are equal when the form still shows the current selection).
  const detailFor = (provider: string, model: string): ModelCapability | undefined => {
    const opt = providers.find((p) => p.name === provider)
    const fromList = opt?.model_details?.find((d) => d.id === model)
    if (fromList) return fromList
    if (provider === current.provider && model === current.model) return current.model_detail
    return undefined
  }
  const selDetail = detailFor(selProvider, selModel)
  // Undeclared capability defaults to SUPPORTED (matches the backend default):
  // only an explicit reasoning:false hides the control.
  const reasoningSupported = !selDetail || selDetail.reasoning !== false
  const effortOptions: string[] = reasoningSupported
    ? REASONING_EFFORTS.filter((e) => !selDetail?.reasoning_efforts?.length || selDetail!.reasoning_efforts!.includes(e))
    : []

  const pickProvider = (name: string) => {
    const opt = providers.find((p) => p.name === name)
    setSelProvider(name)
    setSelModel(opt?.default || opt?.models?.[0] || '')
  }

  const apply = async () => {
    setSwitching(true)
    setError('')
    try {
      // Send provider/model only when the selection actually changed; an
      // effort-only or window-only change must not rebuild the provider
      // unnecessarily. context_window 0 clears the cap to the model maximum.
      const providerChanged = selProvider !== current.provider || selModel !== current.model
      const effortChanged = reasoningSupported && selEffort !== (current.effort || 'medium')
      const contextChanged = selContextWindow !== (current.context_window_cap ?? 0)
      const res = await switchWorkerProvider(
        workerId,
        providerChanged ? selProvider : '',
        providerChanged ? selModel : '',
        effortChanged ? selEffort : undefined,
        contextChanged ? selContextWindow : undefined,
      )
      if (!res.done) {
        setError(res.error || 'the worker refused the switch')
        return
      }
      // The effective window may have changed (model switch or new cap), so
      // ask the mounted Context tab to refetch its occupancy snapshot.
      onContextChanged?.()
      await load(undefined, true)
    } catch (e) {
      setError((e as Error)?.message || 'provider switch failed')
    } finally {
      setSwitching(false)
    }
  }

  const providerUnchanged = selProvider === current.provider && selModel === current.model
  const effortUnchanged = !reasoningSupported || selEffort === (current.effort || 'medium')
  const contextWindowUnchanged = selContextWindow === (current.context_window_cap ?? 0)
  const unchanged = providerUnchanged && effortUnchanged && contextWindowUnchanged

  // When the model changes and it no longer supports the stored effort, snap the
  // selector to the closest supported value so the control never shows an
  // impossible choice.
  useEffect(() => {
    if (reasoningSupported && effortOptions.length > 0 && !effortOptions.includes(selEffort)) {
      setSelEffort(effortOptions.includes('medium') ? 'medium' : effortOptions[0])
    }
  }, [reasoningSupported, effortOptions.join('|'), selEffort])

  return (
    <div style={{ padding: '12px 14px', background: 'transparent', borderRadius: 4 }}>
      {/* The selects below already show the current pair, so the card carries no
          second copy of it — only the section title. */}
      <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, textTransform: 'uppercase', letterSpacing: '0.5px', marginBottom: 12 }}>
        {t('wd.modelProvider')}
      </div>

      {loading && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, color: colors.textDimmed, fontSize: fontSizes.sm }}>
          <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
          {t('wd.askingProviders')}
        </div>
      )}

      {!loading && error && (
        <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</div>
      )}

      {!loading && !error && providers.length === 0 && (
        <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.noProviders')}</div>
      )}

      {!loading && !error && providers.length > 0 && (
        <>
          <Field label={t('wd.provider')} style={{ marginBottom: 10 }}>
            <SelectInput
              value={selProvider}
              options={providers.map((p) => p.name)}
              placeholder={t('wd.provider')}
              onChange={pickProvider}
              searchable
              maxHeight={340}
            />
          </Field>

          <Field label={t('wd.model')} style={{ marginBottom: 10 }}>
            <ModelSelect
              provider={selProvider}
              models={(models.includes(selModel) ? models : [selModel, ...models]).filter(Boolean)}
              value={selModel}
              placeholder={t('wd.model')}
              onChange={setSelModel}
              searchable
              maxHeight={340}
            />
          </Field>

          <div style={{ marginBottom: 10 }}>
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginBottom: 4 }}>{t('wd.effort')}</div>
            {reasoningSupported ? (
              <div>
                <SelectInput value={selEffort} options={effortOptions} placeholder={t('wd.effort')} onChange={setSelEffort} />
              </div>
            ) : (
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, lineHeight: 1.5 }}>
                {t('wd.effortUnsupported')}
              </div>
            )}
          </div>
          <div style={{ marginBottom: 10 }}>
            <ContextWindowField
              modelMax={selDetail?.context_window ?? 0}
              value={selContextWindow}
              onChange={setSelContextWindow}
            />
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
            <span
              onClick={() => { if (!switching && !unchanged) apply() }}
              className={switching || unchanged ? undefined : 'btn-hover'}
              aria-disabled={switching || unchanged || undefined}
              style={{
                ...buttonStyles(colors).accent,
                cursor: switching || unchanged ? 'default' : 'pointer',
                opacity: switching || unchanged ? 0.5 : 1,
              }}
            >
              {switching ? t('wd.updating') : t('wd.updateProvider')}
            </span>
            {switching && (
              <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
            )}
          </div>
        </>
      )}
    </div>
  )
}

// MountsSection is the workspace counterpart of ProviderSection: it asks the
// worker for its mounted directories (mount.list) and mounts / unmounts
// directories (mount.add / mount.remove) over the bus. A UI add applies
// directly — the workspace's default approver is this UI's HIW; with another
// approver configured the request parks behind an approval and times out.
// It has its own tab, so it is always open while on screen.
function MountsSection({ workerId }: { workerId: string }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [mounts, setMounts] = useState<string[]>([])
  const [primary, setPrimary] = useState('')
  const [drafts, setDrafts] = useState<Array<{ key: number; path: string }>>([])
  const nextDraftKey = useRef(1)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  useReportDetailBusy('mounts', loading)

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true)
    setError('')
    try {
      const res = await fetchWorkerMounts(workerId, signal)
      setMounts(res.mounts || [])
      setPrimary(res.primary || (res.mounts || [])[0] || '')
    } catch (e) {
      if ((e as Error)?.name === 'AbortError') return
      setError((e as Error)?.message || 'failed to load mounts')
    } finally {
      setLoading(false)
    }
  }, [workerId])

  // Fetched when the tab opens: the answer comes from the worker over the bus,
  // so it must not fire for every worker selection (the worker list also
  // re-polls every few seconds).
  useEffect(() => {
    const ac = new AbortController()
    void load(ac.signal)
    return () => ac.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [load])

  const addDraft = () => {
    if (busy) return
    setError('')
    setDrafts((prev) => [...prev, { key: nextDraftKey.current++, path: '' }])
  }

  const patchDraft = (key: number, path: string) => {
    setDrafts((prev) => prev.map((d) => (d.key === key ? { ...d, path } : d)))
  }

  const cancelDraft = (key: number) => {
    setDrafts((prev) => prev.filter((d) => d.key !== key))
  }

  const applyMounts = (res: { mounts?: string[]; primary?: string }) => {
    if (res.mounts) {
      setMounts(res.mounts)
      setPrimary(res.primary || res.mounts[0] || '')
    }
  }

  const submitDraft = async (key: number) => {
    const draft = drafts.find((d) => d.key === key)
    const p = draft?.path.trim() || ''
    if (!draft || !p || busy) return
    setBusy('add:' + key)
    setError('')
    try {
      const res = await mutateWorkerMount(workerId, 'add', p)
      if (!res.done) {
        setError(res.error || 'the worker refused the change')
        return
      }
      if (res.mounts) applyMounts(res)
      else await load()
      setDrafts((prev) => prev.filter((d) => d.key !== key))
    } catch (e) {
      setError((e as Error)?.message || 'mount update failed')
    } finally {
      setBusy('')
    }
  }

  const removeMount = async (p: string) => {
    if (busy) return
    setBusy('remove:' + p)
    setError('')
    try {
      const res = await mutateWorkerMount(workerId, 'remove', p)
      if (!res.done) {
        setError(res.error || 'the worker refused the change')
        return
      }
      if (res.mounts) applyMounts(res)
      else await load()
    } catch (e) {
      setError((e as Error)?.message || 'mount update failed')
    } finally {
      setBusy('')
    }
  }

  const mountRows = mounts.map((m) => {
    const removing = busy === 'remove:' + m
    return {
      key: m,
      itemProps: { 'data-worker-mount': m },
      content: (
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
          <span
            title={m}
            style={{
              flex: '1 1 auto', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis',
              whiteSpace: 'nowrap', fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
              fontSize: fontSizes.sm, color: colors.text, lineHeight: '20px',
            }}
          >
            {m}
          </span>
          {m === primary && (
            <span style={{
              flexShrink: 0, color: colors.accent, fontSize: fontSizes.xs,
              lineHeight: '20px', whiteSpace: 'nowrap',
            }}>
              {t('wd.mounts.primary')}
            </span>
          )}
          <span
            role="button"
            aria-label={t('workspaceView.mounts.remove')}
            data-worker-mount-remove={m}
            className={busy === '' ? 'btn-hover' : undefined}
            onClick={() => { if (busy === '') void removeMount(m) }}
            title={t('workspaceView.mounts.remove')}
            style={{
              flexShrink: 0, padding: '1px 6px', borderRadius: 4, fontSize: fontSizes.xs,
              lineHeight: '18px', whiteSpace: 'nowrap',
              color: removing ? colors.toolFailed : colors.textDimmed,
              cursor: busy === '' ? 'pointer' : 'default',
              opacity: busy !== '' && !removing ? 0.5 : 1,
            }}
          >
            {removing ? t('workspaceView.mounts.removing') : t('workspaceView.mounts.remove')}
          </span>
        </div>
      ),
    }
  })

  const draftRows = drafts.map((d) => ({
    key: 'draft-' + d.key,
    itemProps: { 'data-worker-mount-draft': String(d.key) },
    content: (
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
        <TextInput
          autoFocus
          value={d.path}
          onChange={(e) => { patchDraft(d.key, e.target.value); setError('') }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') { e.preventDefault(); void submitDraft(d.key) }
            else if (e.key === 'Escape') cancelDraft(d.key)
          }}
          placeholder={t('wd.mounts.pathPlaceholder')}
          spellCheck={false}
          style={{ flex: 1, minWidth: 0, width: 'auto' }}
        />
        <TextButton
          band
          tone="accent"
          disabled={!!busy || d.path.trim() === ''}
          onClick={() => { void submitDraft(d.key) }}
        >
          {busy === 'add:' + d.key ? t('wd.mounts.adding') : t('wd.mounts.add')}
        </TextButton>
        <TextButton band disabled={!!busy} onClick={() => cancelDraft(d.key)}>
          {t('wd.cancel')}
        </TextButton>
      </div>
    ),
  }))

  return (
    <div style={{ padding: '12px 14px', minWidth: 0 }}>
      <EditableList
        variant="cards"
        title={t('wd.mounts')}
        titleIcon={(
          <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="M1.75 4.25h4.1l1.3 1.5h7.1v6.5H1.75z" stroke="currentColor" strokeWidth="1.25" strokeLinejoin="round" />
          </svg>
        )}
        titleStyle={{ whiteSpace: 'nowrap' }}
        headerStyle={{ padding: '2px 2px 0' }}
        addLabel={!loading ? t('wd.mounts.add') : undefined}
        onAdd={!loading ? addDraft : undefined}
        toolbar={loading ? (
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, color: colors.textDimmed, fontSize: fontSizes.sm }}>
            <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
            {t('wd.askingMounts')}
          </div>
        ) : undefined}
        error={error || undefined}
        rows={loading ? [] : [...mountRows, ...draftRows]}
        emptyText={!loading && !error ? t('wd.noMounts') : undefined}
        footer={!loading ? (
          <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 10, lineHeight: 1.5 }}>
            {t('wd.mounts.hint')}
          </div>
        ) : undefined}
      />
    </div>
  )
}

// SubscribeAllowEditor renders the worker's subscribe grants. It shares the row
// editor used by the create form (built-in event-type picker, source dropdown,
// and the "pick a worker's published events" helper); this wrapper owns the
// draft, the save round trip to the bus registry, and the read-only view.
function SubscribeAllowEditor({ worker, allWorkers = [], readOnly = false, onDone }: { worker: WorkerInfo; allWorkers?: WorkerInfo[]; readOnly?: boolean; onDone?: (note: string) => void }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [draft, setDraft] = useState<SubscribeRow[]>(() =>
    (worker.subscribe_allow || []).map((p) => ({ type: p.type, source: p.source || '*' })),
  )
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  // Read-only view tracks the worker prop directly (the draft would go stale
  // as the list polls); edit mode drafts on its own state. An omitted source is
  // normalized to the canonical "any source" wildcard.
  const rows: SubscribeRow[] = readOnly
    ? (worker.subscribe_allow || []).map((p) => ({ type: p.type, source: p.source || '*' }))
    : draft

  const save = async () => {
    const valid = draft.filter((r) => r.type.trim() !== '')
    if (valid.length === 0 && draft.length > 0) {
      setError(t('wd.rowNeedsType'))
      return
    }
    setSaving(true)
    setError('')
    try {
      await updateWorkerAllow(worker.id, {
        subscribe_allow: valid.map((r) => ({ type: r.type.trim(), source: r.source || '*' })),
      })
      onDone?.(t('wd.saved'))
    } catch (e) {
      setError((e as Error)?.message || 'save failed')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div style={{ marginTop: 6 }}>
      <SubscribeAllowRows rows={rows} onChange={setDraft} allWorkers={allWorkers} disabled={readOnly} />
      {!readOnly && (
        <div style={{ display: 'flex', gap: 10, alignItems: 'center', marginTop: 8, flexWrap: 'wrap' }}>
          <span
            onClick={save}
            className={saving ? undefined : 'btn-hover'}
            style={{ ...buttonStyles(colors).ghost, cursor: saving ? 'default' : 'pointer', opacity: saving ? 0.6 : 1 }}
          >
            {saving ? t('wd.saving') : t('wd.save')}
          </span>
          {error && <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</span>}
        </div>
      )}
    </div>
  )
}

// PublishAllowEditor edits/views the worker's publish grants. Symmetric to
// SubscribeAllowEditor: each row is an event type plus an optional target
// restriction. An empty target means "any target" (*) — a broadcast or a
// directed send to any worker.
function PublishAllowEditor({ worker, allWorkers = [], readOnly = false, onDone }: { worker: WorkerInfo; allWorkers?: WorkerInfo[]; readOnly?: boolean; onDone?: (note: string) => void }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const toDraft = (): PublishRow[] =>
    (worker.publish_allow || []).map((p) => ({ type: p.type, target: p.target === '*' || !p.target ? '' : p.target }))
  const [draft, setDraft] = useState<PublishRow[]>(toDraft)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const prevReadOnly = useRef(readOnly)
  // Re-baseline the draft when *entering* edit mode (or the worker changes):
  // start exactly from the current persisted grants, so toggling edit never
  // carries stale rows forward or accumulates fresh ones.
  useEffect(() => {
    if (readOnly) return
    if (prevReadOnly.current !== readOnly) setDraft(toDraft())
    prevReadOnly.current = readOnly
  }, [readOnly, worker])

  const rows: PublishRow[] = readOnly
    ? (worker.publish_allow || []).map((p) => ({ type: p.type, target: p.target === '*' || !p.target ? '' : p.target }))
    : draft

  const save = async () => {
    const valid = draft.filter((r) => r.type.trim() !== '')
    if (valid.length === 0 && draft.length > 0) {
      setError(t('wd.rowNeedsType'))
      return
    }
    setSaving(true)
    setError('')
    try {
      await updateWorkerAllow(worker.id, {
        publish_allow: valid.map((r) => ({ type: r.type.trim(), target: r.target.trim() || '*' })),
      })
      onDone?.(t('wd.saved'))
    } catch (e) {
      setError((e as Error)?.message || 'save failed')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div style={{ marginTop: 6 }}>
      <PublishAllowRows rows={rows} onChange={setDraft} allWorkers={allWorkers} disabled={readOnly} />
      {!readOnly && (
        <div style={{ display: 'flex', gap: 10, alignItems: 'center', marginTop: 8, flexWrap: 'wrap' }}>
          <span
            onClick={save}
            className={saving ? undefined : 'btn-hover'}
            style={{ ...buttonStyles(colors).ghost, cursor: saving ? 'default' : 'pointer', opacity: saving ? 0.6 : 1 }}
          >
            {saving ? t('wd.saving') : t('wd.save')}
          </span>
          {error && <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</span>}
        </div>
      )}
    </div>
  )
}
