import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTheme, fontSizes } from '../theme'
import { useI18n } from '../i18n'
import { createWorker } from '../services/api'
import type { CreateWorkerResult, WorkerInfo } from '../types'
import { formStyles, buttonStyles, Field, TextInput } from '../components/ui/Form'
import TagInput from '../components/ui/TagInput'
import Modal from '../components/ui/Modal'
import { isValidWorkerId } from '../ids'

interface CreateWorkspaceDialogProps {
  open: boolean
  onClose: () => void
  onCreated: (r: CreateWorkerResult) => void
  // Live worker list: its tags are the project's existing ones, offered as
  // one-click suggestions in the tag field.
  workers?: WorkerInfo[]
}

// CreateWorkspaceDialog is the sidebar's workspace creator: the counterpart of
// CreateUnitDialog, kept to what a workspace actually needs (a name and the
// directories it owns) and folding display metadata away. The general
// CreateWorkerDialog stays the full-form escape hatch.
export default function CreateWorkspaceDialog({ open, onClose, onCreated, workers = [] }: CreateWorkspaceDialogProps) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const fs = formStyles(colors)
  const btn = buttonStyles(colors)

  const [id, setId] = useState('')
  // The directories this workspace owns, one editable row each. The first
  // non-empty row is the primary mount (its cwd); the list always keeps one
  // empty row to type into.
  const [mounts, setMounts] = useState<string[]>([''])
  const [displayName, setDisplayName] = useState('')
  const [tags, setTags] = useState<string[]>([])
  const [advanced, setAdvanced] = useState(false)
  const [advancedHover, setAdvancedHover] = useState(false)
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')

  // Open resets the form: it must not inherit the previous workspace's fields.
  useEffect(() => {
    if (!open) return
    setId('')
    setMounts([''])
    setDisplayName('')
    setTags([])
    setAdvanced(false)
    setNote('')
    setBusy(false)
  }, [open])

  if (!open) return null

  const dirs = mounts.map((m) => m.trim()).filter(Boolean)

  const submit = async () => {
    if (busy) return
    setNote('')
    if (!isValidWorkerId(id.trim())) {
      setNote(t('workers.create.errId'))
      return
    }
    if (dirs.length === 0) {
      setNote(t('ws.create.errMounts'))
      return
    }
    setBusy(true)
    try {
      const body: Record<string, unknown> = {
        type: 'workspace',
        id: id.trim(),
        placement: 'in-process',
        params: { mounts: dirs },
      }
      if (displayName.trim()) body.label = displayName.trim()
      if (tags.length > 0) body.tags = tags
      const r = await createWorker(body)
      onCreated(r)
    } catch (e) {
      setNote((e as Error)?.message || 'create failed')
    } finally {
      setBusy(false)
    }
  }

  // Portalled for the same reason as the unit creator: the sidebar is a
  // transformed drawer on mobile, which would re-anchor a fixed child.
  return createPortal(
    <Modal
      onClose={onClose}
      title={t('ws.create.title')}
      width={520}
      maxHeight="84vh"
      bodyStyle={{ padding: '4px 16px 12px' }}
      footer={(
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span style={{ flex: 1 }} />
          <span onClick={onClose} className="btn-hover" style={{ ...btn.ghost, lineHeight: '20px' }}>
            {t('unit.create.cancel')}
          </span>
          <span
            onClick={submit}
            className="btn-hover"
            style={{ ...btn.accent, lineHeight: '20px', cursor: busy ? 'default' : 'pointer', opacity: busy ? 0.6 : 1 }}
          >
            {busy ? t('unit.create.submitting') : t('unit.create.submit')}
          </span>
        </div>
      )}
    >
      <Field label={t('unit.create.name')}>
        <TextInput
          value={id}
          onChange={(e) => setId(e.target.value)}
          autoFocus
          onKeyDown={(e) => { if (e.key === 'Enter') submit() }}
        />
      </Field>

      <Field label={t('ws.create.mounts')}>
        {mounts.map((dir, i) => {
          const primary = i === mounts.findIndex((m) => m.trim() !== '')
          return (
            <div key={i} style={{ display: 'flex', gap: 6, marginBottom: 6, alignItems: 'center' }}>
              <input
                value={dir}
                onChange={(e) => setMounts(mounts.map((m, j) => (j === i ? e.target.value : m)))}
                placeholder={t('ws.create.mounts.placeholder')}
                className="niq-input"
                style={{ ...fs.input, flex: 1, minWidth: 0, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}
              />
              {/* The row that will become the workspace's cwd. */}
              {/* Only the primary row carries the label; reserving its space on
                  every row left a dead gap between the input and the button. */}
              {primary && (
                <span style={{ color: colors.accent, fontSize: fontSizes.xs, flexShrink: 0 }}>
                  {t('wd.mounts.primary')}
                </span>
              )}
              <span
                onClick={() => setMounts(mounts.length === 1 ? [''] : mounts.filter((_, j) => j !== i))}
                className="btn-hover"
                title={t('wd.remove')}
                aria-label={t('wd.remove')}
                style={{
                  // A square button the height of the input beside it, so the
                  // row reads as one line.
                  alignSelf: 'center', flexShrink: 0, boxSizing: 'border-box',
                  width: 40, height: 40,
                  display: 'inline-flex', alignItems: 'center', justifyContent: 'center',
                  // Same square-ish corners as the add-directory button below.
                  border: '1px solid ' + colors.border, borderRadius: 4,
                  color: colors.textDim, fontSize: fontSizes.md, lineHeight: 1,
                  cursor: 'pointer', userSelect: 'none',
                }}
              >
                {'\u2715'}
              </span>
            </div>
          )
        })}
        <span
          onClick={() => setMounts([...mounts, ''])}
          className="btn-hover"
          style={{ cursor: 'pointer', display: 'inline-block', border: '1px solid ' + colors.border, borderRadius: 4, padding: '3px 10px', color: colors.textDim, fontSize: fontSizes.sm, userSelect: 'none' }}
        >
          {t('ws.create.mounts.add')}
        </span>
      </Field>

      <div
        onClick={() => setAdvanced((v) => !v)}
        onMouseEnter={() => setAdvancedHover(true)}
        onMouseLeave={() => setAdvancedHover(false)}
        style={{
          cursor: 'pointer', userSelect: 'none', display: 'flex', alignItems: 'center',
          color: advancedHover ? colors.accent : colors.textDim,
          fontSize: fontSizes.sm, padding: '2px 0', marginBottom: advanced ? 10 : 0,
          transition: 'color 0.12s',
        }}
      >
        {advanced ? t('unit.create.advanced.collapse') : t('unit.create.advanced.expand')}
      </div>

      {advanced && (
        <>
          <Field label={t('unit.create.label')}>
            <TextInput
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              placeholder={t('unit.create.label.placeholder')}
            />
          </Field>

          <Field label={t('unit.create.tags')}>
            <TagInput
              value={tags}
              onChange={setTags}
              suggestions={Array.from(new Set(workers.flatMap((w) => w.tags ?? []))).sort()}
              placeholder={t('unit.create.tags.placeholder')}
            />
          </Field>
        </>
      )}

      {note && (
        <div style={{ color: colors.toolFailed, fontSize: fontSizes.sm, lineHeight: 1.5, marginTop: 2 }}>{note}</div>
      )}
    </Modal>,
    document.body,
  )
}
