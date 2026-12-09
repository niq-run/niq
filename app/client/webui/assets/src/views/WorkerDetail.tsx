import { useCallback, useEffect, useRef, useState } from 'react'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { isReasonFamilyType, REASONING_EFFORTS, type WorkerInfo, type WorkerDetailTab, type WorkerContextStatus, type ProviderOption, type ProviderSelection, type ModelCapability, type WatchEntry, type EventPayload } from '../types'
import { formatCompact } from '../components/talk-utils'
import ContextUsageReport from '../components/ContextUsageReport'
import TextButton from '../components/TextButton'
import SendEventForm from '../components/SendEventForm'
import SelectDropdown from '../components/SelectDropdown'
import DetailRow from '../components/DetailRow'
import CollapsibleCode from '../components/CollapsibleCode'
import { makeMdComponents } from '../components/MarkdownComponents'
import { PublishAllowRows, SubscribeAllowRows, type PublishRow, type SubscribeRow } from '../components/AllowEditors'
import { formStyles } from '../components/Form'
import { suspendWorker, resumeWorker, startWorker, stopWorker, restartWorker, deleteWorker, fetchWorkerProviders, switchWorkerProvider, fetchWorkerContext, fetchWorkerMounts, mutateWorkerMount, sendWorkerEvent, fetchEventsByRequest, updateWorkerAllow, updateWorkerMeta, updateWorkerParams, busURL } from '../services/api'

interface WorkerDetailProps {
  worker: WorkerInfo
  allWorkers: WorkerInfo[]
  // Capabilities this worker announced in its worker.ready "watch". Used to
  // render the "send event" form.
  watch: WatchEntry[]
  onClose: () => void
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
  // Tab to open on mount. Deep links (the talk badge's Readme entry) use it to
  // land directly on a tab; the caller keys the panel by this so a second
  // request for another tab remounts instead of being ignored by useState.
  initialTab?: WorkerDetailTab
}

export default function WorkerDetail({ worker, allWorkers, watch, onClose, archived, onToggleArchived, onDeleted, onRefresh, onOpenEvents, busPort, initialTab }: WorkerDetailProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const suspended = worker.managed && worker.state === 'suspended'
  const declStopped = worker.managed && worker.state === 'stopped'
  const isArchived = archived.has(worker.id)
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
  const tabs: { key: WorkerDetailTab; label: string }[] = [
    { key: 'info', label: t('wd.tab.info') },
    ...(isWorkspace ? [{ key: 'mounts' as WorkerDetailTab, label: t('wd.tab.mounts') }] : []),
    { key: 'readme', label: t('wd.tab.readme') },
    ...(reasonFamily ? [{ key: 'context' as WorkerDetailTab, label: t('wd.tab.context') }] : []),
    ...(reasonFamily ? [{ key: 'model' as WorkerDetailTab, label: t('wd.tab.model') }] : []),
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
    ((k === 'context' || k === 'model') && !reasonFamily) || (k === 'mounts' && !isWorkspace) ? 'info' : (k ?? 'info')
  const [tab, setTab] = useState<WorkerDetailTab>(usableTab(initialTab))
  const [draftLabel, setDraftLabel] = useState('')
  const [draftTags, setDraftTags] = useState('')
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

  // The action note (start/stop/restart feedback) states where the operation
  // stands: "restarting…" while the request is in flight, then a lasting
  // "restarted" result. Nothing clears on a timer — a hint that vanishes is
  // worse than one that stays — and the note is reset when the selected worker
  // changes so one worker's result never describes another.
  useEffect(() => {
    setUmNote('')
    setUmKind('')
    setUmBusy('')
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
    const tags = draftTags.split(',').map(x => x.trim()).filter(Boolean)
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

  const handleAction = async () => {
    if (suspended) await resumeWorker(worker.id)
    else await suspendWorker(worker.id)
  }

  // remoteConfig renders the env-var block a remote worker consumes to reach
  // the bus on its own (same convention as supervisor-launched workers).
  const remoteConfig = (): string => {
    const busBase = busURL(busPort)
    return [
      `NIQ_BUS_URL=${busBase}`,
      `NIQ_WORKER_ID=${worker.id}`,
      `NIQ_WORKER_CREDENTIAL=${worker.credential || ''}`,
      `# type=${worker.type || ''}`,
    ].join('\n')
  }

  const copyRemoteConfig = async () => {
    try {
      await navigator.clipboard.writeText(remoteConfig())
      setConfigNote(t('workers.create.copied'))
    } catch {
      setConfigNote(t('workers.create.copyFailed'))
    }
  }

  const fs = formStyles(colors)
  // The action status line: dim while the request is in flight, green once it
  // succeeded, red on failure. Rendered from every branch of the actions card.
  const umNoteColor = umKind === 'done' ? colors.toolCompleted : umKind === 'error' ? colors.toolFailed : colors.textDimmed
  const umNoteLine = umNote ? (
    <div style={{ fontSize: fontSizes.sm, color: umNoteColor, marginTop: 6, lineHeight: 1.5 }}>{umNote}</div>
  ) : null

  return (
    // Column shell: the header is a fixed band, only the card column below it
    // scrolls. The shell owns the height and hides overflow, so the scrollbar
    // belongs to the content area alone and never runs past the header.
    <div
      style={{
        flex: 1,
        width: '100%',
        minWidth: 0,
        minHeight: 0,
        display: 'flex',
        flexDirection: 'column',
        overflow: 'hidden',
        fontSize: fontSizes.base,
        background: colors.bg,
      }}
    >
      <div
        style={{
          flexShrink: 0,
          display: 'flex',
          flexDirection: 'column',
          gap: 12,
          background: colors.bg,
          borderBottom: '1px solid ' + colors.border,
          padding: '16px 16px 10px',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
          {/* The id is the identity; the label is a human alias that trails it
              in a quieter tone rather than competing for the headline. */}
          <span style={{ color: colors.text, fontSize: fontSizes.xxl, fontWeight: 600, letterSpacing: '-0.2px', lineHeight: 1.2 }}>
            {worker.id}
          </span>
          {worker.label && (
            <span style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{worker.label}</span>
          )}
          {worker.type && (
            <span
              style={{
                display: 'inline-block',
                padding: '0 7px',
                borderRadius: 4,
                fontSize: fontSizes.xs,
                lineHeight: '18px',
                color: colors.textDim,
                background: colors.bgChip,
                border: '1px solid ' + colors.borderLight,
              }}
            >
              {worker.type}
            </span>
          )}
          <span
            onClick={onClose}
            className="btn-hover"
            title={t('detail.close.tooltip')}
            style={{
              cursor: 'pointer',
              marginLeft: 'auto',
              alignSelf: 'center',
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
            only its own card(s); the rest are hidden via display, and the
            reason-only tabs wrap onto a second line on a narrow dialog. */}
        <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
          {tabs.map(({ key: k, label }) => (
            <span
              key={k}
              onClick={() => setTab(k)}
              className="btn-hover"
              style={{
                cursor: 'pointer',
                padding: '4px 14px',
                borderRadius: 4,
                userSelect: 'none',
                fontSize: fontSizes.sm,
                background: tab === k ? colors.accent : 'transparent',
                color: tab === k ? colors.bg : colors.textDim,
              }}
            >
              {label}
            </span>
          ))}
        </div>
      </div>

      {/* The only scroll container: a column of independent cards, each a bg
          block with a gap of bare page background between them (no separators). */}
      <div style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: 14 }}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4, fontSize: fontSizes.base, display: tab === 'info' ? undefined : 'none' }}>
            <div style={{ display: 'flex', alignItems: 'center', marginBottom: 6 }}>
              <span style={{ color: colors.detailLabel, fontSize: fontSizes.sm, textTransform: 'uppercase', letterSpacing: '0.5px' }}>{t('wd.meta.label')}</span>
              {/* Edit toggles an inline editor for tags / description / params.
                  Opening it hydrates the drafts from the current values. */}
              <TextButton
                onClick={() => { if (!editingMeta) { setDraftLabel(worker.label || ''); setDraftTags((worker.tags || []).join(', ')); setDraftDesc(worker.description || ''); setDraftParams(JSON.stringify(worker.params ?? {}, null, 2)); setMetaNote(''); setParamsSaved('') } setEditingMeta(v => !v) }}
                style={{ marginLeft: 'auto' }}
              >
                {editingMeta ? t('wd.meta.cancel') : t('wd.meta.edit')}
              </TextButton>
            </div>
            {editingMeta ? (
              <div style={{ maxWidth: 520 }}>
                <div style={{ marginBottom: 8 }}>
                  <label style={{ display: 'block', fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 3 }}>{t('wd.label')}</label>
                  <input
                    value={draftLabel}
                    onChange={e => setDraftLabel(e.target.value)}
                    placeholder={t('wd.label.placeholder')}
                    style={fs.input}
                  />
                  <div style={{ fontSize: fontSizes.xs, color: colors.detailLabel, marginTop: 3, lineHeight: 1.4 }}>{t('wd.label.hint')}</div>
                </div>
                <div style={{ marginBottom: 8 }}>
                  <label style={{ display: 'block', fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 3 }}>{t('wd.meta.tags')}</label>
                  <input
                    value={draftTags}
                    onChange={e => setDraftTags(e.target.value)}
                    placeholder="ops/backup, work"
                    style={fs.input}
                  />
                  <div style={{ fontSize: fontSizes.xs, color: colors.detailLabel, marginTop: 3, lineHeight: 1.4 }}>{t('wd.meta.tags.hint')}</div>
                </div>
                <div style={{ marginBottom: 8 }}>
                  <label style={{ display: 'block', fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 3 }}>{t('wd.meta.desc')}</label>
                  <input
                    value={draftDesc}
                    onChange={e => setDraftDesc(e.target.value)}
                    style={fs.input}
                  />
                </div>
                <div style={{ marginBottom: 8 }}>
                  <label style={{ display: 'block', fontSize: fontSizes.xs, color: colors.textDimmed, marginBottom: 3 }}>{t('wd.meta.params')}</label>
                  <textarea
                    value={draftParams}
                    onChange={e => setDraftParams(e.target.value)}
                    spellCheck={false}
                    rows={10}
                    style={fs.textarea}
                  />
                  <div style={{ fontSize: fontSizes.xs, color: colors.detailLabel, marginTop: 3, lineHeight: 1.4 }}>{t('wd.meta.params.hint')}</div>
                </div>
                {metaNote && <div style={{ fontSize: fontSizes.sm, color: colors.toolFailed, marginBottom: 8, lineHeight: 1.4 }}>{metaNote}</div>}
                <div style={{ display: 'flex', gap: 8 }}>
                  <span onClick={saveMeta} className="btn-hover" style={{ cursor: 'pointer', border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 12px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}>{t('wd.meta.save')}</span>
                  <span onClick={() => setEditingMeta(false)} className="btn-hover" style={{ cursor: 'pointer', border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 12px', color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none' }}>{t('wd.meta.cancel')}</span>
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
                <DetailRow label={t('wd.credential')} value={worker.credential || '\u2014'} colors={colors} />
                {worker.params && Object.keys(worker.params).length > 0 && (
                  <div style={{ marginTop: 10 }}>
                    <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, marginBottom: 6, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
                      {t('wd.params')}
                    </div>
                    <CollapsibleCode code={JSON.stringify(worker.params, null, 2)} language="json" />
                  </div>
                )}
                {paramsSaved && (
                  <div style={{ fontSize: fontSizes.sm, color: colors.accent, marginTop: 8, lineHeight: 1.5 }}>{paramsSaved}</div>
                )}
              </div>
            )}
            {onOpenEvents && (
              <div style={{ marginTop: 12, paddingTop: 10, borderTop: '1px solid ' + colors.border }}>
                <span
                  onClick={() => onOpenEvents(worker.id)}
                  className="btn-hover"
                  title={t('workers.viewEvents.tooltip', { id: worker.id })}
                  style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
                >
                  {t('wd.viewEvents')}
                </span>
              </div>
            )}
          </div>

          <div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4, display: tab === 'perms' ? undefined : 'none' }}>
            <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, marginBottom: 8, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
              {t('wd.publishAllow')}
              <span
                onClick={() => { setEditingPub((v) => !v); setPubNote('') }}
                style={{ cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm, textTransform: 'none', letterSpacing: 0, marginLeft: 10, userSelect: 'none' }}
              >
                {editingPub ? t('wd.close') : t('wd.edit')}
              </span>
            </div>
            {editingPub ? (
              <PublishAllowEditor worker={worker} allWorkers={allWorkers} onDone={(note) => { setEditingPub(false); setPubNote(note) }} />
            ) : (
              <PublishAllowEditor worker={worker} allWorkers={allWorkers} readOnly />
            )}
            {pubNote && (
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 6, lineHeight: 1.5 }}>{pubNote}</div>
            )}
            <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, margin: '16px 0 8px', textTransform: 'uppercase', letterSpacing: '0.5px' }}>
              {t('wd.subscribeAllow')}
              <span
                onClick={() => { setEditingSub((v) => !v); setSubNote('') }}
                style={{ cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm, textTransform: 'none', letterSpacing: 0, marginLeft: 10, userSelect: 'none' }}
              >
                {editingSub ? t('wd.close') : t('wd.edit')}
              </span>
            </div>
            {editingSub ? (
              <SubscribeAllowEditor key="edit" worker={worker} allWorkers={allWorkers} onDone={(note) => { setEditingSub(false); setSubNote(note) }} />
            ) : (
              <SubscribeAllowEditor key="view" worker={worker} allWorkers={allWorkers} readOnly />
            )}
            {subNote && (
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 6, lineHeight: 1.5 }}>{subNote}</div>
            )}
          </div>

          {/* Action area — its own card. */}
          <div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4, display: tab === 'info' ? undefined : 'none' }}>
            <div style={{ color: colors.detailLabel, fontSize: fontSizes.base, marginBottom: 10, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
              {t('wd.actions')}
            </div>
            {worker.managed && declStopped ? (
              /* Declared but not instantiated: start spawns it via the host
                 worker (same endpoint as an external worker's start). */
              <div>
                <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 6, lineHeight: 1.5 }}>
                  {t('wd.managedStart.desc')}
                </div>
                <span
                  onClick={() => unmanagedAction('start')}
                  className="btn-hover"
                  style={{ cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1, display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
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
                      style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
                    >
                      {suspended ? t('wd.resume') : t('wd.suspend')}
                    </span>
                    {/* Restart rebuilds from the declaration, which is how an
                        edited params map reaches the running worker. */}
                    <span
                      onClick={() => unmanagedAction('restart')}
                      title={t('wd.managedRestart.desc')}
                      className="btn-hover"
                      style={{ cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1, display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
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
                    style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
                  >
                    {isArchived ? t('wd.restore') : t('wd.archive')}
                  </span>
                </div>
              </>
            ) : worker.remote ? (
              <div>
                <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 6, lineHeight: 1.5 }}>
                  {t('wd.remote.desc')}
                </div>
                <pre style={{ margin: 0, padding: 8, background: colors.bg, border: '1px solid ' + colors.border, borderRadius: 4, fontSize: fontSizes.xs, color: colors.text, whiteSpace: 'pre-wrap', wordBreak: 'break-all', lineHeight: 1.6 }}>{remoteConfig()}</pre>
                <span
                  onClick={copyRemoteConfig}
                  className="btn-hover"
                  style={{ cursor: 'pointer', display: 'inline-block', marginTop: 8, border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 12px', color: colors.accent, fontSize: fontSizes.sm, userSelect: 'none' }}
                >
                  {t('workers.create.copyConfig')}
                </span>
                {configNote && (
                  <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 6, lineHeight: 1.5 }}>{configNote}</div>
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
                      style={{ cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1, display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
                    >
                      {umBusy === 'stop' ? t('wd.stopping') : t('wd.stop')}
                    </span>
                    <span
                      onClick={() => unmanagedAction('restart')}
                      className="btn-hover"
                      style={{ cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1, display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
                    >
                      {umBusy === 'restart' ? t('wd.restarting') : t('wd.restart')}
                    </span>
                  </div>
                ) : (
                  <span
                    onClick={() => unmanagedAction('start')}
                    className="btn-hover"
                    style={{ cursor: umBusy ? 'default' : 'pointer', opacity: umBusy ? 0.6 : 1, display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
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
					<div style={{ marginTop: 18 }}>
				                {confirmDel ? (
				                  <>
				                    <div style={{ color: colors.textDim, fontSize: fontSizes.sm, marginBottom: 8 }}>{t('wd.delete.confirm', { id: worker.id })}</div>
				                    <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
				                      <span
				                        onClick={doDelete}
				                        className="btn-hover"
				                        style={{ cursor: delBusy ? 'default' : 'pointer', opacity: delBusy ? 0.6 : 1, display: 'inline-block', border: '1px solid #' + 'c33', borderRadius: 4, padding: '4px 12px', color: '#c33', fontSize: fontSizes.md, userSelect: 'none' }}
				                      >
				                        {delBusy ? t('wd.deleting') : t('wd.confirmDelete')}
				                      </span>
				                      <span
				                        onClick={() => setConfirmDel(false)}
				                        className="btn-hover"
				                        style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 12px', color: colors.textDim, fontSize: fontSizes.md, userSelect: 'none' }}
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
				                    style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid #' + 'c33', borderRadius: 4, padding: '4px 12px', color: '#c33', fontSize: fontSizes.md, userSelect: 'none' }}
				                  >
				                    {t('wd.delete')}
				                  </span>
				                </>
				              )}
				      </div>
          </div>

					{/* Readme — the worker's own self-description, asked over the bus
							 (worker.readme). Mounted only while its tab is open so the query does
							 not fire for every selection. A worker whose announced watch does
							 not list worker.readme is reported as such without a round trip
							 (an unresolved watch still tries: the answer is quick). */}
					{tab === 'readme' && (
						<ReadmeSection
							key={worker.id}
							workerId={worker.id}
							supported={watch.length === 0 || watch.some((w) => w.event === 'worker.readme')}
						/>
					)}

					{/* Send the worker an event from its announced watch contract —
						 drive its behaviour/state from the UI. */}
					<div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4, display: tab === 'events' ? undefined : 'none' }}>
						<div style={{ color: colors.detailLabel, fontSize: fontSizes.base, marginBottom: 8, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
							{t('wd.sendEvent')}
						</div>
						<SendEventForm workerId={worker.id} watch={watch} />
					</div>

					{/* Context accounting alone: how full the window is and what fills it. */}
					{reasonFamily && tab === 'context' && (
						<ContextSection key={worker.id + '-context'} workerId={worker.id} />
					)}

					{/* Model / Provider: which model the worker runs on, and the switch.
								Its own tab so the accounting above stays a read-only report
								instead of carrying a form. */}
					{reasonFamily && tab === 'model' && (
						<ProviderSection key={worker.id + '-provider'} workerId={worker.id} />
					)}

					{/* Mounts — the workspace counterpart: the worker's mounted
							 directories are its read/write boundary; list, mount and
								 unmount them here. It has its own tab, so it is always
								 open while it is on screen. */}
					{isWorkspace && tab === 'mounts' && <MountsSection key={worker.id} workerId={worker.id} />}
        </div>
      </div>
    </div>
  )
}

// ReadmeSection shows the worker's own self-description: it asks the worker over
// the bus (worker.readme) and renders the text. Mounted by its tab, so the query
// fires when the human opens the tab rather than on every worker selection.
function ReadmeSection({ workerId, supported }: { workerId: string; supported: boolean }) {
  const { colors, dark } = useTheme()
  const { t } = useI18n()
  const [text, setText] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [nonce, setNonce] = useState(0) // refresh trigger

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
    <div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4 }}>
      <div style={{ display: 'flex', alignItems: 'center', marginBottom: 8 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.sm, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
          {t('wd.readme.label')}
        </span>
        {supported && (
          <span
            onClick={() => setNonce((n) => n + 1)}
            className="btn-hover"
            style={{ marginLeft: 'auto', cursor: 'pointer', color: colors.accent, fontSize: fontSizes.sm, border: '1px solid ' + colors.border, borderRadius: 4, padding: '2px 8px', userSelect: 'none' }}
          >
            {t('wd.readme.refresh')}
          </span>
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
function ContextSection({ workerId }: { workerId: string }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [status, setStatus] = useState<WorkerContextStatus | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [nonce, setNonce] = useState(0) // refresh trigger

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
  }, [workerId, nonce])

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
    <div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4, display: 'flex', flexDirection: 'column', gap: 10 }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <span style={{ color: colors.detailLabel, fontSize: fontSizes.base, textTransform: 'uppercase', letterSpacing: '0.5px' }}>
          {t('wd.context.title')}
        </span>
        <span
          onClick={() => setNonce((n) => n + 1)}
          className="btn-hover"
          style={{ cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm, marginLeft: 'auto', userSelect: 'none', padding: '2px 8px', borderRadius: 4 }}
        >
          {t('wd.context.refresh')}
        </span>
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
                value={new Date(status.last_round_at * 1000).toLocaleString()}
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
function ProviderSection({ workerId }: { workerId: string }) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [providers, setProviders] = useState<ProviderOption[]>([])
  const [current, setCurrent] = useState<ProviderSelection>({ provider: '', model: '' })
  const [selProvider, setSelProvider] = useState('')
  const [selModel, setSelModel] = useState('')
  const [selEffort, setSelEffort] = useState('')
  const [loading, setLoading] = useState(false)
  const [switching, setSwitching] = useState(false)
  const [doneNote, setDoneNote] = useState('')
  const [error, setError] = useState('')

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
    setDoneNote('')
  }

  const apply = async () => {
    setSwitching(true)
    setError('')
    setDoneNote('')
    try {
      // Send provider/model only when the selection actually changed; an
      // effort-only change must not rebuild the provider unnecessarily.
      const providerChanged = selProvider !== current.provider || selModel !== current.model
      const res = await switchWorkerProvider(
        workerId,
        providerChanged ? selProvider : '',
        providerChanged ? selModel : '',
        reasoningSupported ? selEffort : undefined,
      )
      if (!res.done) {
        setError(res.error || 'the worker refused the switch')
        return
      }
      setDoneNote(t('wd.switched'))
      await load(undefined, true)
    } catch (e) {
      setError((e as Error)?.message || 'provider switch failed')
    } finally {
      setSwitching(false)
    }
  }

  const providerUnchanged = selProvider === current.provider && selModel === current.model
  const effortUnchanged = !reasoningSupported || selEffort === (current.effort || 'medium')
  const unchanged = providerUnchanged && effortUnchanged

  // When the model changes and it no longer supports the stored effort, snap the
  // selector to the closest supported value so the control never shows an
  // impossible choice.
  useEffect(() => {
    if (reasoningSupported && effortOptions.length > 0 && !effortOptions.includes(selEffort)) {
      setSelEffort(effortOptions.includes('medium') ? 'medium' : effortOptions[0])
    }
  }, [reasoningSupported, effortOptions.join('|'), selEffort])

  return (
    <div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4 }}>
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
          <div style={{ marginBottom: 10 }}>
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginBottom: 4 }}>{t('wd.provider')}</div>
            <div style={{ maxWidth: 260 }}>
              <SelectDropdown
                value={selProvider}
                options={providers.map((p) => p.name)}
                placeholder={t('wd.provider')}
                onChange={pickProvider}
                allowClear={false}
              />
            </div>
          </div>

          <div style={{ marginBottom: 10 }}>
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginBottom: 4 }}>{t('wd.model')}</div>
            <div style={{ maxWidth: 260 }}>
              <SelectDropdown
                value={selModel}
                options={(models.includes(selModel) ? models : [selModel, ...models]).filter(Boolean)}
                placeholder={t('wd.model')}
                onChange={(v) => { setSelModel(v); setDoneNote('') }}
                allowClear={false}
              />
            </div>
          </div>

          <div style={{ marginBottom: 10 }}>
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm, marginBottom: 4 }}>{t('wd.effort')}</div>
            {reasoningSupported ? (
              <div style={{ maxWidth: 260 }}>
                <SelectDropdown
                  value={selEffort}
                  options={effortOptions}
                  placeholder={t('wd.effort')}
                  onChange={(v) => { setSelEffort(v); setDoneNote('') }}
                  allowClear={false}
                />
              </div>
            ) : (
              <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, lineHeight: 1.5 }}>
                {t('wd.effortUnsupported')}
              </div>
            )}
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
            <span
              onClick={() => { if (!switching && !unchanged) apply() }}
              className="btn-hover"
              style={{
                cursor: switching || unchanged ? 'default' : 'pointer',
                display: 'inline-block',
                border: '1px solid ' + colors.border,
                borderRadius: 4,
                padding: '4px 12px',
                color: unchanged ? colors.textDimmed : colors.textDim,
                fontSize: fontSizes.md,
                opacity: switching ? 0.6 : 1,
                userSelect: 'none',
              }}
            >
              {switching ? t('wd.updating') : unchanged ? t('wd.current') : t('wd.updateProvider')}
            </span>
            {switching && (
              <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
            )}
          </div>

          <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginTop: 6, lineHeight: 1.5 }}>
            {doneNote || t('wd.updateProvider.hint')}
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
  const [path, setPath] = useState('')
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState<'' | 'add' | 'remove'>('')
  const [busyPath, setBusyPath] = useState('')
  const [error, setError] = useState('')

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
    load(ac.signal)
    return () => ac.abort()
  }, [load])

  // applyMount runs an add or remove; a successful reply carries the fresh
  // mount snapshot, so the list updates without a second round trip.
  const applyMount = async (action: 'add' | 'remove', p: string) => {
    setBusy(action)
    setBusyPath(p)
    setError('')
    try {
      const res = await mutateWorkerMount(workerId, action, p)
      if (!res.done) {
        setError(res.error || 'the worker refused the change')
        return
      }
      if (res.mounts) {
        setMounts(res.mounts)
        setPrimary(res.primary || res.mounts[0] || '')
      } else {
        await load()
      }
      if (action === 'add') setPath('')
    } catch (e) {
      setError((e as Error)?.message || 'mount update failed')
    } finally {
      setBusy('')
      setBusyPath('')
    }
  }

  const submit = () => {
    if (path.trim() !== '' && busy === '') applyMount('add', path.trim())
  }

  const inputStyle: React.CSSProperties = formStyles(colors).inlineInput

  return (
    <div style={{ padding: '12px 14px', background: colors.detailBg, borderRadius: 4 }}>
          {loading && (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, color: colors.textDimmed, fontSize: fontSizes.sm }}>
              <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
              {t('wd.askingMounts')}
            </div>
          )}

          {!loading && error && (
            <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</div>
          )}

          {!loading && !error && mounts.length === 0 && (
            <div style={{ color: colors.textDimmed, fontSize: fontSizes.sm }}>{t('wd.noMounts')}</div>
          )}

          {!loading && mounts.length > 0 && (
            <div style={{ marginTop: 6 }}>
              {mounts.map((m) => (
                <div key={m} style={{ display: 'flex', gap: 6, marginBottom: 6, alignItems: 'center' }}>
                  <div style={{ position: 'relative', flex: 1, minWidth: 0 }}>
                    <input
                      value={m}
                      disabled
                      readOnly
                      style={{ ...inputStyle, width: '100%', boxSizing: 'border-box', opacity: 0.75, paddingRight: m === primary ? 70 : undefined }}
                    />
                    {/* The primary marker lives inside the field, at its end:
                        the first mount is what relative paths resolve against. */}
                    {m === primary && (
                      <span style={{ position: 'absolute', top: '50%', right: 8, transform: 'translateY(-50%)', color: colors.textDimmed, fontSize: fontSizes.xs, userSelect: 'none', pointerEvents: 'none' }}>
                        {t('wd.mounts.primary')}
                      </span>
                    )}
                  </div>
                  <span
                    onClick={() => { if (busy === '') applyMount('remove', m) }}
                    className="btn-hover"
                    title={t('wd.remove')}
                    style={{ cursor: busy === '' ? 'pointer' : 'default', opacity: busy === 'remove' && busyPath === m ? 0.5 : 1, color: colors.textDimmed, fontSize: fontSizes.md, userSelect: 'none', padding: '0 4px' }}
                  >
                    {'\u2715'}
                  </span>
                </div>
              ))}
            </div>
          )}

          <div style={{ fontSize: fontSizes.sm, color: colors.textDimmed, marginBottom: 8, lineHeight: 1.5 }}>
            {t('wd.mounts.hint')}
          </div>

          <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
            <input
              value={path}
              onChange={(e) => setPath(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') submit() }}
              placeholder={t('wd.mounts.pathPlaceholder')}
              style={inputStyle}
            />
            <span
              onClick={submit}
              className="btn-hover"
              style={{
                cursor: path.trim() === '' || busy !== '' ? 'default' : 'pointer',
                opacity: path.trim() === '' || busy !== '' ? 0.5 : 1,
                display: 'inline-block',
                border: '1px solid ' + colors.accentBorder,
                borderRadius: 4,
                padding: '4px 12px',
                color: colors.accent,
                fontSize: fontSizes.md,
                userSelect: 'none',
              }}
            >
              {busy === 'add' ? t('wd.mounts.adding') : t('wd.mounts.add')}
            </span>
          </div>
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
            className="btn-hover"
            style={{ cursor: saving ? 'default' : 'pointer', opacity: saving ? 0.6 : 1, display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 10px', color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none' }}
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
            className="btn-hover"
            style={{ cursor: saving ? 'default' : 'pointer', opacity: saving ? 0.6 : 1, display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 10px', color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none' }}
          >
            {saving ? t('wd.saving') : t('wd.save')}
          </span>
          {error && <span style={{ color: colors.toolFailed, fontSize: fontSizes.sm }}>{error}</span>}
        </div>
      )}
    </div>
  )
}
