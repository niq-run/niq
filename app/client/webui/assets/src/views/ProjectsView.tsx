import { useEffect, useRef, useState } from 'react'
import { isModifierKeyDown } from '../shortcuts'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { usePolling } from '../hooks/usePolling'
import ViewHeader from '../components/shell/ViewHeader'
import Modal from '../components/ui/Modal'
import { Field, TextInput, controlButtonStyles } from '../components/ui/Form'
import SelectDropdown from '../components/ui/SelectDropdown'
import { CONTROL, fetchProjects, fetchTemplates, createProject, linkProject, fetchDirs, startProject, stopProject, restartProject, fetchProviders, providersUsable, projectPath } from '../services/api'
import type { DirEntry } from '../services/api'
import type { ProjectInfo } from '../types'

// ProjectsView is the management surface shown in the control plane (and as a
// jump/start hop from a project instance): list projects, start one, and jump
// into the project's WebUI. Control-plane calls are same-origin (CONTROL), since
// the control plane serves both this page and every /p/<id>/ project page.
//
// Bringing a project in is a dialog, not a form baked into the page: the list
// stays the page, and 导入 / 新建 in the header open the two flows (link an
// existing directory, or create from a template).
interface ProjectsViewProps {
  onOpenProject?: (id: string) => void
  onGoToProviders?: () => void
}

type Dialog = 'new' | 'import' | null

export default function ProjectsView({ onOpenProject, onGoToProviders }: ProjectsViewProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  // Every button on this page is the shared control box: same height as the
  // inputs it sits beside.
  const cb = controlButtonStyles(colors)
  const [projects, setProjects] = useState<ProjectInfo[]>([])
  const [templates, setTemplates] = useState<string[]>([])
  const [dialog, setDialog] = useState<Dialog>(null)
  const [newName, setNewName] = useState('')
  const [newTemplate, setNewTemplate] = useState('')
  // The project currently being started or restarted, with which op — drives the
  // loading spinner. It is cleared once the control plane reports the project
  // ready (the backend blocks until the WebUI port is actually listening).
  const [busy, setBusy] = useState<{ id: string; op: 'start' | 'restart' | 'stop' } | null>(null)
  const [creating, setCreating] = useState(false)
  // Link-to-open an external project directory: type a path, or browse the
  // control plane's filesystem (server-side directory picker) and pick a folder.
  const [linkPath, setLinkPath] = useState('')
  const [linking, setLinking] = useState(false)
  const [showingPicker, setShowingPicker] = useState(false)
  const [pickerPath, setPickerPath] = useState('')
  const [pickerDirs, setPickerDirs] = useState<DirEntry[] | undefined>(undefined)
  const [pickerLoading, setPickerLoading] = useState(false)
  const [pickerError, setPickerError] = useState('')
  const [provNotice, setProvNotice] = useState(false)
  // 'create anyway' consumes this: the next create skips the provider check.
  const bypassProvCheck = useRef(false)
  const [error, setError] = useState('')

  // Whether a row can navigate: it needs a running project with a WebUI and a
  // handler to switch the SPA over to it.
  const canOpenProject = (p: ProjectInfo) =>
    Boolean(p.running && p.ports?.webui && onOpenProject)

  // Refresh the project list periodically so ports / running state stay fresh
  // (projects are launched/unlaunched from this or another WebUI).
  usePolling<ProjectInfo[]>(CONTROL + '/api/projects', 3000, setProjects, true)

  useEffect(() => {
    let active = true
    fetchTemplates()
      .then((list) => { if (active && list.length > 0) setNewTemplate(list[0]); setTemplates(list) })
      .catch(() => {})
    return () => { active = false }
  }, [])

  const openDialog = (d: Exclude<Dialog, null>) => {
    setError('')
    setProvNotice(false)
    setDialog(d)
  }
  const closeDialog = () => {
    setDialog(null)
    setError('')
    setProvNotice(false)
  }

  const create = async () => {
    const name = newName.trim()
    if (!name) { setError(t('projects.error.idRequired')); return }
    if (!newTemplate) { setError(t('projects.error.templateRequired')); return }
    setCreating(true)
    setError('')
    try {
      // Gate on a usable provider (mirrors provider.Configured): a project
      // without one starts up mute. The notice offers a jump to the
      // providers panel; 'create anyway' bypasses the check once.
      if (!provNotice && !bypassProvCheck.current) {
        const cfg = await fetchProviders()
        if (!providersUsable(cfg)) {
          setProvNotice(true)
          setCreating(false)
          return
        }
      }
      setProvNotice(false)
      bypassProvCheck.current = false
      await createProject(name, newTemplate)
      setNewName('')
      closeDialog()
      refresh()
    } catch (e) {
      setError(t('projects.error.create', { name }))
    }
    setCreating(false)
  }

  const start = async (id: string) => {
    setBusy({ id, op: 'start' })
    setError('')
    try {
      await startProject(id)
      refresh()
    } catch (e) {
      // The control plane's message carries why the instance refused to start
      // (exited during startup, log tail), so it is worth more than a generic
      // "could not start".
      setError((e as Error)?.message || t('projects.error.start', { id }))
    }
    setBusy(null)
  }

  const restart = async (id: string) => {
    setBusy({ id, op: 'restart' })
    setError('')
    try {
      await restartProject(id)
      refresh()
    } catch (e) {
      setError((e as Error)?.message || t('projects.error.restart', { id }))
    }
    setBusy(null)
  }

  // Force an immediate project-list refresh (the 3s poll would otherwise leave a
  // stale 'stopped' state up to an interval, briefly flashing the Start button).
  const refresh = async () => {
    try { setProjects(await fetchProjects()) } catch {}
  }

  const stop = async (id: string) => {
    setBusy({ id, op: 'stop' })
    setError('')
    try {
      await stopProject(id)
      // Refresh immediately so 'running' flips without waiting for the poll.
      refresh()
    } catch (e) {
      setError(t('projects.error.stop', { id }))
    }
    setBusy(null)
  }

  // link opens an external directory as a project by contacting the control
  // plane (which symlinks it into the niq root), then refreshes the list so the
  // new project appears without waiting for the poll.
  const link = async () => {
    const p = linkPath.trim()
    if (!p) { setError(t('projects.link.errorPath')); return }
    setLinking(true)
    setError('')
    try {
      await linkProject(p)
      setLinkPath('')
      closeDialog()
      refresh()
    } catch (e) {
      setError(t('projects.link.errorLink', { path: p }))
    }
    setLinking(false)
  }

  // parentOf strips the last path segment (handles both / and \ separators).
  const parentOf = (p: string | undefined): string | undefined => {
    if (!p) return undefined
    const i = Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'))
    if (i <= 0) return p
    return p.slice(0, i)
  }

  const loadDirs = async (path: string | undefined) => {
    setPickerLoading(true)
    setPickerError('')
    try {
      setPickerDirs(await fetchDirs(path))
      setPickerPath(path || '')
    } catch (e: any) {
      setPickerError(String((e as Error)?.message || e))
    }
    setPickerLoading(false)
  }

  const openPicker = () => {
    setShowingPicker(true)
    setPickerDirs(undefined)
    loadDirs(undefined) // start at the niq projects root
  }

  const pickDir = (p: string) => {
    setShowingPicker(false)
    setPickerDirs(undefined)
    setLinkPath(p)
  }

  // Header actions share one pill shape; the accent one is the primary entry.
  const headerPill = (label: string, onClick: () => void, accent = false) => (
    <span
      onClick={onClick}
      className="btn-hover"
      style={{
        cursor: 'pointer',
        fontSize: fontSizes.sm,
        color: accent ? colors.accent : colors.textDim,
        border: '1px solid ' + (accent ? colors.accent : colors.border),
        borderRadius: 4,
        padding: '3px 10px',
        userSelect: 'none',
        whiteSpace: 'nowrap',
      }}
    >
      {label}
    </span>
  )

  const dialogError = error && (
    <div style={{ color: colors.toolFailed, marginTop: 12, fontSize: fontSizes.sm, whiteSpace: 'pre-wrap' }}>{error}</div>
  )

  return (
    <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      <ViewHeader
        title={t('projects.title')}
        count={projects.length}
        right={<>
          {headerPill(t('projects.import'), () => openDialog('import'))}
          {headerPill(t('projects.new'), () => openDialog('new'), true)}
        </>}
      />
      <div style={{ flex: 1, minWidth: 0, overflowY: 'auto', padding: 24 }}>

      {/* Row-action errors (start / stop / restart) live on the page; the
          dialog flows show their own error inside the dialog. */}
      {error && !dialog && <div style={{ color: colors.toolFailed, marginBottom: 12, fontSize: fontSizes.sm, whiteSpace: 'pre-wrap' }}>{error}</div>}

      {projects.length === 0 ? (
        <div style={{ color: colors.textDim, fontSize: fontSizes.md }}>
          {t('projects.empty', { cmd: 'niq project create demo --template default' })}
        </div>
      ) : (
        // A running project with a webui opens from anywhere on its row, not
        // just the jump link. Buttons and links inside keep their own
        // behaviour: the row click ignores events that started on one.
        projects.map((p) => (
          <div
            key={p.id}
            className={canOpenProject(p) ? 'project-row project-row-open' : 'project-row'}
            onClick={canOpenProject(p) ? (e) => {
              if ((e.target as HTMLElement).closest('a,button')) return
              onOpenProject?.(p.id)
            } : undefined}
            style={{
              border: '1px solid ' + colors.border,
              borderRadius: 4,
              padding: '12px 16px',
              marginBottom: 10,
              display: 'flex',
              alignItems: 'center',
              gap: 12,
              cursor: canOpenProject(p) ? 'pointer' : undefined,
            }}
          >
            <div style={{ flex: 1, minWidth: 0 }}>
              <div style={{ color: colors.text, fontSize: fontSizes.md }}>{p.id}</div>
              {/* One line: run state, the project's port, then where it lives on
                  the control plane. A long directory is ellipsized; its title
                  carries the full path. */}
              <div style={{ fontSize: fontSizes.xs, color: colors.textDim, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                <span style={{ color: p.running ? colors.toolCompleted : colors.textDimmed }}>
                  {p.running ? t('projects.running') : t('projects.stopped')}
                </span>
                {p.ports?.webui ? ` · ${t('projects.port', { port: p.ports.webui })}` : ''}
                {p.dir && (
                  <>
                    {' · '}
                    <span title={p.dir} style={{ color: colors.textDimmed }}>{p.dir}</span>
                  </>
                )}
              </div>
            </div>
            {busy?.id === p.id ? (
              <span style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: fontSizes.sm, color: colors.textDim }}>
                <span className="niq-spinner" style={{ width: 13, height: 13, borderWidth: 2, borderColor: colors.accent, borderTopColor: 'transparent' }} />
                {busy.op === 'stop' ? t('projects.stopping') : busy.op === 'restart' ? t('projects.restarting') : t('projects.starting')}
              </span>
            ) : p.running ? (
              <>
                {p.ports?.webui && (
                  <a
                    href={projectPath(p.id)}
                    onClick={(e) => {
                      // Plain click stays in the SPA; let the browser handle a
                      // modified click (new tab, copy link) the usual way.
                      if (e.button !== 0 || isModifierKeyDown(e) || e.shiftKey || e.altKey) return
                      if (!onOpenProject) return
                      e.preventDefault()
                      onOpenProject(p.id)
                    }}
                    style={{ color: colors.accent, fontSize: fontSizes.sm, textDecoration: 'none' }}
                  >
                    {t('projects.jump')}
                  </a>
                )}
                <button
                  onClick={() => restart(p.id)}
                  className="btn-hover"
                  style={{ ...cb.base, padding: '8px 12px', color: colors.accent }}
                >
                  {t('projects.restart')}
                </button>
                <button
                  onClick={() => stop(p.id)}
                  className="btn-hover"
                  style={{ ...cb.base, padding: '8px 12px', color: colors.toolFailed }}
                >
                  {t('projects.stop')}
                </button>
              </>
            ) : (
              <button
                onClick={() => start(p.id)}
                style={{ ...cb.accent, padding: '8px 12px' }}
              >
                {t('projects.start')}
              </button>
            )}
          </div>
        ))
      )}

      {/* New project: pick a name + template, then create & start. */}
      {dialog === 'new' && (
        <Modal
          onClose={closeDialog}
          title={t('projects.new.title')}
          width={480}
          footer={(
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button onClick={closeDialog} className="btn-hover" style={cb.base}>{t('projects.link.cancel')}</button>
              <button
                onClick={create}
                disabled={creating}
                style={{ ...cb.accent, cursor: creating ? 'default' : 'pointer', opacity: creating ? 0.6 : 1 }}
              >
                {creating ? t('projects.creating') : t('projects.create')}
              </button>
            </div>
          )}
        >
          {provNotice && (
            <div style={{ border: '1px solid ' + colors.accent, borderRadius: 4, padding: '10px 14px', marginBottom: 16, display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
              <span style={{ color: colors.text, fontSize: fontSizes.sm, flex: 1, minWidth: 200 }}>{t('projects.noProvider')}</span>
              <span
                onClick={() => { closeDialog(); onGoToProviders?.() }}
                className="btn-hover"
                style={{ cursor: 'pointer', fontSize: fontSizes.sm, color: colors.accent, border: '1px solid ' + colors.accent, borderRadius: 4, padding: '3px 12px', userSelect: 'none' }}
              >
                {t('projects.goConfigure')}
              </span>
              <span
                onClick={() => { bypassProvCheck.current = true; setProvNotice(false); setError('') }}
                className="btn-hover"
                style={{ cursor: 'pointer', fontSize: fontSizes.sm, color: colors.textDim, border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 12px', userSelect: 'none' }}
              >
                {t('projects.createAnyway')}
              </span>
            </div>
          )}
          <Field label={t('projects.new.nameLabel')}>
            <TextInput
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') create() }}
              placeholder={t('projects.newId.placeholder')}
              autoFocus
            />
          </Field>
          <Field label={t('projects.new.templateLabel')}>
            {templates.length > 0 ? (
              <SelectDropdown
                size="field"
                value={newTemplate}
                options={templates}
                placeholder={t('projects.template.placeholder')}
                onChange={setNewTemplate}
                allowClear={false}
              />
            ) : (
              <div style={{ color: colors.textDim, fontSize: fontSizes.sm }}>{t('projects.new.noTemplates')}</div>
            )}
          </Field>
          {dialogError}
        </Modal>
      )}

      {/* Import: open an existing directory as a project. The directory may
          already be a niq project and resume as-is. */}
      {dialog === 'import' && (
        <Modal
          onClose={closeDialog}
          title={t('projects.import.title')}
          width={560}
          footer={(
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button onClick={closeDialog} className="btn-hover" style={cb.base}>{t('projects.link.cancel')}</button>
              <button
                onClick={link}
                disabled={linking}
                style={{ ...cb.accent, cursor: linking ? 'default' : 'pointer', opacity: linking ? 0.6 : 1 }}
              >
                {linking ? t('projects.linking') : t('projects.link')}
              </button>
            </div>
          )}
        >
          <Field label={t('projects.import.pathLabel')} hint={t('projects.import.hint')}>
            <div style={{ display: 'flex', gap: 8, alignItems: 'stretch' }}>
              <TextInput
                value={linkPath}
                onChange={(e) => setLinkPath(e.target.value)}
                onKeyDown={(e) => { if (e.key === 'Enter') link() }}
                placeholder={t('projects.link.placeholder')}
                autoFocus
                style={{ flex: 1, minWidth: 0, width: undefined }}
              />
              <span
                onClick={openPicker}
                role="button"
                className="btn-hover"
                style={{ ...cb.base, color: colors.accent, flexShrink: 0 }}
              >
                {t('projects.link.browse')}
              </span>
            </div>
          </Field>
          {dialogError}
        </Modal>
      )}

      {/* Server-side directory picker: browse the control plane's filesystem and
          pick a folder to open as a project. Works from localhost and remote alike
          because the listing happens on the server (browsers can't expose a real
          absolute path). */}
      {showingPicker && (
        <Modal
          onClose={() => setShowingPicker(false)}
          title={t('projects.link.pickerTitle')}
          width={560}
          headerBorder
          zIndex={500}
          padded={false}
          footer={(
            <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
              {pickerPath && (
                <span onClick={() => pickDir(pickerPath)} className="btn-hover" style={{ cursor: 'pointer', color: colors.accent, fontSize: fontSizes.sm, border: '1px solid ' + colors.accent, borderRadius: 4, padding: '5px 12px', userSelect: 'none' }}>{t('projects.link.selectHere')}</span>
              )}
              <span onClick={() => setShowingPicker(false)} className="btn-hover" style={{ cursor: 'pointer', color: colors.textDim, fontSize: fontSizes.sm, border: '1px solid ' + colors.border, borderRadius: 4, padding: '5px 12px', userSelect: 'none', marginLeft: 'auto' }}>{t('projects.link.cancel')}</span>
            </div>
          )}
        >
          {pickerError && <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm, padding: '10px 16px' }}>{pickerError}</div>}
          <div style={{ padding: '12px 16px', display: 'flex', alignItems: 'center', gap: 8 }}>
            <span onClick={() => loadDirs(parentOf(pickerPath))} className="btn-hover" style={{ cursor: 'pointer', color: colors.accent, fontSize: fontSizes.sm, border: '1px solid ' + colors.border, borderRadius: 4, padding: '4px 10px', userSelect: 'none', whiteSpace: 'nowrap' }}>{t('projects.link.up')}</span>
            <span style={{ color: colors.textDim, fontSize: fontSizes.sm, fontFamily: 'monospace', wordBreak: 'break-all', minWidth: 0 }}>{pickerPath || t('projects.link.root')}</span>
          </div>
          <div style={{ maxHeight: 320, overflowY: 'auto', padding: '4px 8px' }}>
            {pickerLoading && <div style={{ color: colors.textDim, fontSize: fontSizes.sm, padding: 12 }}>{t('projects.link.loading')}</div>}
            {!pickerLoading && !pickerError && (pickerDirs || []).length === 0 && (
              <div style={{ color: colors.textDim, fontSize: fontSizes.sm, padding: 12 }}>{t('projects.link.noDirs')}</div>
            )}
            {(pickerDirs || []).map((d) => (
              <div key={d.path} className="btn-hover" style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '7px 10px', borderRadius: 4, cursor: 'pointer' }} onClick={() => loadDirs(d.path)}>
                <span style={{ color: colors.textDim }}>📁</span>
                <span style={{ color: colors.text, fontSize: fontSizes.md }}>{d.name}</span>
                <span onClick={(e) => { e.stopPropagation(); pickDir(d.path) }} className="btn-hover" style={{ marginLeft: 'auto', color: colors.accent, fontSize: fontSizes.sm, border: '1px solid ' + colors.accent, borderRadius: 4, padding: '2px 10px', userSelect: 'none', whiteSpace: 'nowrap' }}>{t('projects.link.select')}</span>
              </div>
            ))}
          </div>
        </Modal>
      )}
      </div>

    </div>
  )
}
