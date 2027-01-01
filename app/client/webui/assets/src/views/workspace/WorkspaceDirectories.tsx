// Workspace directories: one list where each mounted directory shows its git
// branches and diff line counts, with inline remove and add controls. Paths use
// a middle ellipsis (keeping both ends readable) and reveal the full path on
// hover; each repository's branch/diff info sits immediately after its path.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { fontSizes, type Palette, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import { CONTROL_H, TextInput } from '../../components/ui/Form'
import EditableList from '../../components/ui/EditableList'
import TextButton from '../../components/ui/TextButton'
import type { WorkspaceRepoGit } from './workspaceGit'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

let mountDraftKey = 1

// AnimatedReveal smoothly expands/collapses its content as it appears or its
// measured height changes (the git rows arrive asynchronously, after the
// directories are already on screen). It keeps the real content in flow and
// animates the outer box so items below slide down/up instead of jumping.
function AnimatedReveal({ open, children }: { open: boolean; children?: ReactNode }) {
  const innerRef = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState<number | 'auto'>('auto')
  useLayoutEffect(() => {
    const el = innerRef.current
    if (!el) return
    const measure = () => setHeight(open ? el.scrollHeight : 0)
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [open])
  return (
    <div
      data-git-reveal={open ? 'open' : 'closed'}
      style={{
        height,
        overflow: 'hidden',
        opacity: open ? 1 : 0,
        transition: 'height 240ms cubic-bezier(0.2, 0, 0, 1), opacity 180ms ease',
      }}
    >
      <div ref={innerRef}>{children}</div>
    </div>
  )
}

let pathMeasureCtx: CanvasRenderingContext2D | null | undefined

// middleEllipsis shortens text to maxWidth pixels by keeping both ends and
// hiding the middle behind an ellipsis, so a path's leading root and trailing
// directory name both stay recognisable.
function middleEllipsis(text: string, maxWidth: number, font: string): string {
  if (typeof document === 'undefined' || !text) return text
  if (pathMeasureCtx === undefined) pathMeasureCtx = document.createElement('canvas').getContext('2d')
  const ctx = pathMeasureCtx
  if (!ctx || maxWidth <= 0) return text
  ctx.font = font
  const measure = (value: string) => ctx.measureText(value).width
  if (measure(text) <= maxWidth) return text
  let head = Math.ceil(text.length * 0.6)
  let tail = text.length - head
  const build = () => text.slice(0, head) + '\u2026' + (tail > 0 ? text.slice(text.length - tail) : '')
  while (measure(build()) > maxWidth && (head > 1 || tail > 1)) {
    if (head > tail * 1.2) head -= 1
    else tail -= 1
  }
  return build()
}

// PathWithMeta renders a path followed immediately by its metadata (primary
// marker, branch pill, diff counts). The row's width is measured so the path
// middle-ellipsizes to leave room for the metadata; title carries the full
// path for hover.
function PathWithMeta({
  path,
  meta,
  metaKey = '',
  fontSize,
  color,
  style,
}: {
  path: string
  meta?: React.ReactNode
  metaKey?: string
  fontSize: number
  color: string
  style?: CSSProperties
}) {
  const rowRef = useRef<HTMLSpanElement>(null)
  const metaRef = useRef<HTMLSpanElement>(null)
  const [shown, setShown] = useState(path)
  const font = `${fontSize}px ${MONO}`

  useLayoutEffect(() => {
    const row = rowRef.current
    if (!row) return
    const update = () => {
      const rowW = row.clientWidth
      if (rowW <= 0) return
      const metaW = metaRef.current ? metaRef.current.getBoundingClientRect().width : 0
      const gap = metaRef.current ? 8 : 0
      setShown(middleEllipsis(path, rowW - metaW - gap, font))
    }
    update()
    let ro: ResizeObserver | null = null
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(update)
      ro.observe(row)
      if (metaRef.current) ro.observe(metaRef.current)
    } else {
      window.addEventListener('resize', update)
    }
    return () => {
      if (ro) ro.disconnect()
      else window.removeEventListener('resize', update)
    }
  }, [path, font, metaKey])

  return (
    <span
      ref={rowRef}
      style={{ flex: '1 1 auto', minWidth: 0, display: 'flex', alignItems: 'center', gap: 8, ...style }}
    >
      <span
        title={path}
        style={{
          flex: '0 1 auto', minWidth: 0, overflow: 'hidden', whiteSpace: 'nowrap',
          fontFamily: MONO, fontSize, color, lineHeight: '20px',
        }}
      >
        {shown}
      </span>
      {meta && (
        <span ref={metaRef} style={{ flexShrink: 0, display: 'inline-flex', alignItems: 'center', gap: 8 }}>
          {meta}
        </span>
      )}
    </span>
  )
}

function RepoGitMeta({ repo, colors }: { repo: WorkspaceRepoGit; colors: Palette }) {
  return (
    <>
      <span
        title={repo.branch}
        style={{
          maxWidth: 160, boxSizing: 'border-box', padding: '1px 7px', borderRadius: 4,
          border: '1px solid ' + colors.accentBorder, background: colors.accentBg,
          color: colors.accent, fontFamily: MONO, fontSize: fontSizes.xs,
          lineHeight: '16px', textAlign: 'left', whiteSpace: 'nowrap',
          overflow: 'hidden', textOverflow: 'ellipsis',
        }}
      >
        {repo.branch || '\u2014'}
      </span>
      <span style={{
        display: 'inline-flex', alignItems: 'center', gap: 6,
        fontFamily: MONO, fontSize: fontSizes.xs, lineHeight: '16px',
      }}>
        <span style={{ color: repo.additions > 0 ? colors.toolCompleted : colors.textDimmed }}>
          +{repo.additions}
        </span>
        <span style={{ color: repo.deletions > 0 ? colors.toolFailed : colors.textDimmed }}>
          -{repo.deletions}
        </span>
      </span>
    </>
  )
}

export default function WorkspaceDirectories({
  mounts, primary, repos, loading, gitLoading = false, onAdd, onRemove,
}: {
  mounts: string[]
  primary: string
  repos: WorkspaceRepoGit[]
  loading: boolean
  // Git metadata is fetched after the directory list is already on screen;
  // while it runs, don't mislabel entries as non-git yet.
  gitLoading?: boolean
  onAdd: (path: string) => Promise<{ done: boolean; error?: string }>
  onRemove: (path: string) => Promise<{ done: boolean; error?: string }>
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [drafts, setDrafts] = useState<Array<{ key: number; path: string }>>([])
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  // Once git has answered for this workspace, keep git details revealed even
  // while a background refresh briefly re-runs the git query.
  const [gitReady, setGitReady] = useState(false)
  useEffect(() => {
    if (!loading && !gitLoading) setGitReady(true)
  }, [loading, gitLoading])

  const addDraft = () => {
    if (busy) return
    setError('')
    setDrafts((prev) => [...prev, { key: mountDraftKey++, path: '' }])
  }

  const patchDraft = (key: number, path: string) => {
    setDrafts((prev) => prev.map((d) => (d.key === key ? { ...d, path } : d)))
  }

  const cancelDraft = (key: number) => {
    setDrafts((prev) => prev.filter((d) => d.key !== key))
  }

  const submitDraft = async (key: number) => {
    const draft = drafts.find((d) => d.key === key)
    const trimmed = draft?.path.trim() || ''
    if (!draft || !trimmed || busy) return
    setBusy('add:' + key)
    setError('')
    const res = await onAdd(trimmed)
    if (res.done) setDrafts((prev) => prev.filter((d) => d.key !== key))
    else setError(res.error || t('workspaceView.mounts.failed'))
    setBusy('')
  }

  const removeMount = async (mount: string) => {
    if (busy) return
    setBusy('remove:' + mount)
    setError('')
    const res = await onRemove(mount)
    if (!res.done) setError(res.error || t('workspaceView.mounts.failed'))
    setBusy('')
  }

  const rows = mounts.map((mount) => {
    const mountRepos = repos.filter((repo) => repo.mount === mount)
    const removing = busy === 'remove:' + mount
    // A mount that is itself the git repository (no child repos) shows its
    // branch and diff counts inline after the directory path.
    const selfRepo = mountRepos.length === 1 && mountRepos[0].path === mount ? mountRepos[0] : null
    const primaryTag = mount === primary ? (
      <span style={{
        flexShrink: 0, color: colors.accent, fontSize: fontSizes.xs,
        lineHeight: '20px', whiteSpace: 'nowrap',
      }}>
        {t('workspaceView.mounts.primary')}
      </span>
    ) : null
    const mountMeta = (primaryTag || selfRepo) ? (
      <>
        {primaryTag}
        {selfRepo && <RepoGitMeta repo={selfRepo} colors={colors} />}
      </>
    ) : null
    return {
      key: mount,
      itemProps: { 'data-workspace-mount': mount },
      content: (
        <>
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
            <PathWithMeta
              path={mount}
              meta={mountMeta}
              metaKey={`${mount === primary}|${selfRepo?.branch || ''}|${selfRepo?.additions ?? 0}|${selfRepo?.deletions ?? 0}`}
              fontSize={fontSizes.sm}
              color={colors.text}
            />
            <span
              role="button"
              aria-label={t('workspaceView.mounts.remove')}
              data-workspace-remove={mount}
              className={(busy === '' ? 'btn-hover' : '')}
              onClick={() => { if (busy === '') void removeMount(mount) }}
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

          {!selfRepo && (
            <AnimatedReveal open={gitReady}>
              {gitReady && (
                <div style={{ minWidth: 0 }}>
                  {mountRepos.length === 0 ? (
                    <div style={{ display: 'flex', alignItems: 'center', gap: 10, paddingTop: 5, minWidth: 0 }}>
                      <span
                        title={t('workspaceView.mounts.nonGit')}
                        style={{
                          flex: 1, minWidth: 0, fontSize: fontSizes.xs, color: colors.textDimmed,
                          overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
                        }}
                      >
                        {t('workspaceView.mounts.nonGit')}
                      </span>
                    </div>
                  ) : mountRepos.map((repo) => (
                    <div
                      key={repo.path}
                      data-workspace-repo={repo.path}
                      data-workspace-branch={repo.branch}
                      style={{ display: 'flex', alignItems: 'center', marginTop: 5, minWidth: 0 }}
                    >
                      <PathWithMeta
                        path={repo.path}
                        meta={<RepoGitMeta repo={repo} colors={colors} />}
                        metaKey={`${repo.branch}|${repo.additions}|${repo.deletions}`}
                        fontSize={fontSizes.xs}
                        color={colors.textDimmed}
                      />
                    </div>
                  ))}
                </div>
              )}
            </AnimatedReveal>
          )}
        </>
      ),
    }
  })

  const draftRows = drafts.map((d) => ({
    key: 'draft-' + d.key,
    itemProps: { 'data-workspace-mount-draft': String(d.key) },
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
          placeholder={t('workspaceView.mounts.pathPlaceholder')}
          spellCheck={false}
          style={{
            flex: 1, minWidth: 0, width: 'auto', height: CONTROL_H, minHeight: CONTROL_H,
            padding: '0 10px', fontSize: fontSizes.sm,
          }}
        />
        <TextButton
          band
          tone="accent"
          disabled={!!busy || d.path.trim() === ''}
          onClick={() => { void submitDraft(d.key) }}
        >
          {busy === 'add:' + d.key ? t('workspaceView.mounts.adding') : t('workspaceView.mounts.add')}
        </TextButton>
        <TextButton band disabled={!!busy} onClick={() => cancelDraft(d.key)}>
          {t('wd.cancel')}
        </TextButton>
      </div>
    ),
  }))

  return (
    <section data-workspace-section="directories" style={{ minWidth: 0 }}>
      <EditableList
        variant="cards"
        title={t('workspaceView.mounts.title')}
        titleIcon={(
          <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="M1.75 4.25h4.1l1.3 1.5h7.1v6.5H1.75z" stroke="currentColor" strokeWidth="1.25" strokeLinejoin="round" />
          </svg>
        )}
        titleStyle={{ whiteSpace: 'nowrap' }}
        headerStyle={{ padding: '2px 2px 0' }}
        addLabel={t('workspaceView.mounts.add')}
        onAdd={addDraft}
        rows={[...(loading && mounts.length === 0 ? [] : rows), ...draftRows]}
        emptyText={loading ? t('workspaceView.loading') : t('workspaceView.mounts.empty')}
        error={error || undefined}
      />
    </section>
  )
}
