// Workspace directories: one list where each mounted directory shows its git
// branches and diff line counts, with inline remove and add controls. Paths use
// a middle ellipsis (keeping both ends readable) and reveal the full path on
// hover; each repository's branch/diff info sits immediately after its path.
import { useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { fontSizes, type Palette, useTheme } from '../../theme'
import { useI18n } from '../../i18n'
import { CONTROL_H, TextInput, controlButtonStyles } from '../../components/ui/Form'
import type { WorkspaceRepoGit } from './workspaceGit'
import WorkspaceSection from './WorkspaceSection'

const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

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
  mounts, primary, repos, loading, onAdd, onRemove,
}: {
  mounts: string[]
  primary: string
  repos: WorkspaceRepoGit[]
  loading: boolean
  onAdd: (path: string) => Promise<{ done: boolean; error?: string }>
  onRemove: (path: string) => Promise<{ done: boolean; error?: string }>
}) {
  const { colors } = useTheme()
  const { t } = useI18n()
  const [path, setPath] = useState('')
  const [busy, setBusy] = useState<'' | 'add' | 'remove'>('')
  const [busyPath, setBusyPath] = useState('')
  const [error, setError] = useState('')

  const submitAdd = async () => {
    const trimmed = path.trim()
    if (!trimmed || busy) return
    setBusy('add')
    setBusyPath(trimmed)
    setError('')
    const res = await onAdd(trimmed)
    if (res.done) setPath('')
    else setError(res.error || t('workspaceView.mounts.failed'))
    setBusy('')
    setBusyPath('')
  }

  const removeMount = async (mount: string) => {
    if (busy) return
    setBusy('remove')
    setBusyPath(mount)
    setError('')
    const res = await onRemove(mount)
    if (!res.done) setError(res.error || t('workspaceView.mounts.failed'))
    setBusy('')
    setBusyPath('')
  }

  return (
    <WorkspaceSection
      id="directories"
      title={t('workspaceView.mounts.title')}
      icon={(
        <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path d="M1.75 4.25h4.1l1.3 1.5h7.1v6.5H1.75z" stroke="currentColor" strokeWidth="1.25" strokeLinejoin="round" />
        </svg>
      )}
      aside={<span style={{ fontSize: fontSizes.xs, color: colors.textDimmed }}>{mounts.length}</span>}
    >
      {loading && mounts.length === 0 ? (
        <div style={{ padding: '12px 14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.loading')}
        </div>
      ) : mounts.length === 0 ? (
        <div style={{ padding: '14px', color: colors.textDimmed, fontSize: fontSizes.sm }}>
          {t('workspaceView.mounts.empty')}
        </div>
      ) : mounts.map((mount, i) => {
        const mountRepos = repos.filter((repo) => repo.mount === mount)
        const removing = busy === 'remove' && busyPath === mount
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
        return (
          <div
            key={mount}
            data-workspace-mount={mount}
            style={{
              padding: '9px 14px',
              borderTop: i > 0 ? '1px solid ' + colors.borderLight : undefined, minWidth: 0,
            }}
          >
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

            {!selfRepo && mountRepos.length === 0 && (
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginTop: 5, minWidth: 0 }}>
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
            )}
            {!selfRepo && mountRepos.map((repo) => (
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
        )
      })}

      <div style={{
        display: 'flex', flexDirection: 'column', gap: 6, padding: '10px 14px',
        borderTop: '1px solid ' + colors.border,
      }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
          <TextInput
            value={path}
            onChange={(e) => { setPath(e.target.value); setError('') }}
            onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); void submitAdd() } }}
            placeholder={t('workspaceView.mounts.pathPlaceholder')}
            spellCheck={false}
            style={{
              flex: 1, minWidth: 0, width: 'auto', height: CONTROL_H, minHeight: CONTROL_H,
              padding: '0 10px', fontSize: fontSizes.sm,
            }}
          />
          <span
            role="button"
            className={path.trim() === '' || busy !== '' ? undefined : 'btn-hover'}
            onClick={() => { if (path.trim() !== '' && busy === '') void submitAdd() }}
            style={{
              ...controlButtonStyles(colors).accent,
              height: CONTROL_H, padding: '0 14px', fontSize: fontSizes.sm, flexShrink: 0,
              cursor: path.trim() === '' || busy !== '' ? 'default' : 'pointer',
              opacity: path.trim() === '' || busy !== '' ? 0.5 : 1,
            }}
          >
            {busy === 'add' ? t('workspaceView.mounts.adding') : t('workspaceView.mounts.add')}
          </span>
        </div>
        {error && <div style={{ color: colors.toolFailed, fontSize: fontSizes.xs }}>{error}</div>}
      </div>
    </WorkspaceSection>
  )
}
