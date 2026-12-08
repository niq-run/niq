import { useRef, useState } from 'react'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { createTemplate, fetchTemplatePreview, importTemplate } from '../services/api'
import { formStyles, buttonStyles } from '../components/Form'
import Modal from '../components/Modal'
import ChoicePills from '../components/ChoicePills'

interface CreateTemplateDialogProps {
  open: boolean
  templates: string[]
  projects: string[]
  onClose: () => void
  // From a template: the clone lands on disk immediately.
  onCreated: (id: string) => void
  // From a project: the export opens as an editable draft in the drawer.
  // fromProject/includeProgram ride along and take effect when the draft is
  // saved (the programs/ resources are copied at that point).
  onDraft: (id: string, body: any, opts: { fromProject: string; includeProgram: boolean }) => void
}

// CreateTemplateDialog is the templates-view "new template" form, styled after
// the workers' create dialog: a centered overlay. The source is either another
// template (a whole-directory clone, immediate) or an existing project (its
// worker configurations open as an editable draft in the drawer, optionally
// carrying the project's programs).
export default function CreateTemplateDialog({ open, templates, projects, onClose, onCreated, onDraft }: CreateTemplateDialogProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [source, setSource] = useState<'template' | 'project' | 'zip'>('template')
  const [id, setId] = useState('')
  const [copyFrom, setCopyFrom] = useState('')
  const [fromProject, setFromProject] = useState('')
  const [includeProgram, setIncludeProgram] = useState(false)
  const [file, setFile] = useState<File | null>(null)
  const fileRef = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')

  if (!open) return null

  const { input, label, field, hint } = formStyles(colors)
  const btn = buttonStyles(colors)
  const submit = async () => {
    if (busy) return
    setNote('')
    const trimmed = id.trim()
    // Zip import tolerates an empty id (derived from the folder name); the
    // other sources require a valid id.
    if (source !== 'zip') {
      if (!/^[A-Za-z0-9._-]+$/.test(trimmed)) { setNote(t('templates.error.required')); return }
    }
    if (source === 'template' && !copyFrom) { setNote(t('templates.error.required')); return }
    if (source === 'project' && !fromProject) { setNote(t('templates.error.required')); return }
    if (source === 'zip' && !file) { setNote(t('templates.create.fileRequired')); return }

    setBusy(true)
    try {
      if (source === 'template') {
        await createTemplate(trimmed, copyFrom)
        onCreated(trimmed)
      } else if (source === 'project') {
        const preview = await fetchTemplatePreview(fromProject, includeProgram)
        onDraft(trimmed, preview, { fromProject, includeProgram })
      } else {
        await importTemplate(trimmed, file!)
        onCreated(trimmed || file!.name.replace(/\.zip$/i, ''))
      }
    } catch (e) {
      setNote((e as Error)?.message || t('templates.error.create', { id: trimmed }))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      onClose={onClose}
      title={t('templates.create.title')}
      width={460}
      footer={(
        <div style={{ display: 'flex', gap: 8 }}>
          <span
            onClick={submit}
            className="btn-hover"
            style={{ ...btn.accent, cursor: busy ? 'default' : 'pointer', opacity: busy ? 0.6 : 1 }}
          >
            {busy ? t('templates.create.saving') : t('templates.create.submit')}
          </span>
          <span
            onClick={onClose}
            className="btn-hover"
            style={btn.ghost}
          >
            {t('wd.cancel')}
          </span>
        </div>
      )}
    >

        {/* Source: another template (immediate clone), a project (draft), or a shared zip package. */}
        <ChoicePills
          value={source}
          onChange={(v) => { setSource(v); setNote('') }}
          options={[
            { value: 'template', label: t('templates.create.sourceTemplate') },
            { value: 'project', label: t('templates.create.sourceProject') },
            { value: 'zip', label: t('templates.create.sourceZip') },
          ]}
          style={{ marginBottom: 8 }}
        />
        <div style={{ fontSize: fontSizes.xs, color: colors.textDimmed, lineHeight: 1.5, marginBottom: 12 }}>
          {source === 'template' ? t('templates.create.sourceTemplateHint') : source === 'project' ? t('templates.create.sourceProjectHint') : t('templates.create.sourceZipHint')}
        </div>

        <div style={field}>
          <label style={label}>{source === 'zip' ? t('templates.create.idOptionalZip') : t('templates.create.id')}</label>
          <input style={input} value={id} onChange={e => setId(e.target.value)} placeholder={t('templates.newId.placeholder')} />
        </div>
        {source === 'zip' ? (
          <div style={field}>
            <label style={label}>{t('templates.create.file')}</label>
            <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
              <span
                onClick={() => fileRef.current?.click()}
                className="btn-hover"
                style={{ cursor: 'pointer', border: '1px solid ' + colors.border, borderRadius: 2, padding: '4px 12px', color: file ? colors.accent : colors.textDim, fontSize: fontSizes.sm, userSelect: 'none', whiteSpace: 'nowrap' }}
              >
                {file ? file.name : t('templates.create.filePlaceholder')}
              </span>
              {file && (
                <span
                  onClick={() => setFile(null)}
                  className="btn-hover"
                  title={t('templates.create.file')}
                  style={{ cursor: 'pointer', color: colors.textDimmed, fontSize: fontSizes.md, userSelect: 'none' }}
                >
                  {'✕'}
                </span>
              )}
              <input
                ref={fileRef}
                type="file"
                accept=".zip"
                style={{ display: 'none' }}
                onChange={e => { setFile(e.target.files?.[0] ?? null); setNote('') }}
              />
            </div>
          </div>
        ) : (
          <div style={field}>
            <label style={label}>{source === 'template' ? t('templates.templatePlaceholder') : t('templates.projectPlaceholder')}</label>
            {source === 'template' ? (
              <select style={input} value={copyFrom} onChange={e => setCopyFrom(e.target.value)}>
                <option value=""></option>
                {templates.map(x => <option key={x} value={x}>{x}</option>)}
              </select>
            ) : (
              <select style={input} value={fromProject} onChange={e => setFromProject(e.target.value)}>
                <option value=""></option>
                {projects.map(x => <option key={x} value={x}>{x}</option>)}
              </select>
            )}
          </div>
        )}

        {/* From a project only: carry the project's programs into the template. */}
        {source === 'project' && (
          <label style={{ display: 'flex', alignItems: 'center', gap: 6, marginBottom: 10, cursor: 'pointer', userSelect: 'none' }}>
            <input
              type="checkbox"
              checked={includeProgram}
              onChange={e => setIncludeProgram(e.target.checked)}
              style={{ margin: 0, accentColor: colors.accent }}
            />
            <span style={{ fontSize: fontSizes.sm, color: colors.textDim }}>{t('templates.create.includeProgram')}</span>
          </label>
        )}

        {note && (
          <div style={{ fontSize: fontSizes.sm, color: colors.toolFailed, marginBottom: 10, lineHeight: 1.5, wordBreak: 'break-all' }}>{note}</div>
        )}
    </Modal>
  )
}
