// Workspace git queries, run through the workspace worker's existing `bash`
// tool over the normal bus event path. Kept in the workspace view's own source
// folder so future git/file/terminal capabilities can grow here without
// weighing down the generic worker detail.
import type { WorkerInfo } from '../../types'
import type { EventPayload } from '../../types'
import { fetchWorkerMounts, sendWorkerEvent } from '../../services/api'
import { awaitReply } from '../../services/awaitReply'

export interface WorkspaceMountInfo {
  mounts: string[]
  primary: string
}

export interface WorkspaceRepoGit {
  /** The mounted directory this repo was discovered under. */
  mount: string
  /** Git worktree root (absolute path). */
  path: string
  /** Current branch, or the short commit hash when detached. */
  branch: string
  additions: number
  deletions: number
  files: number
}

export interface BashResultText {
  exitCode: number
  stdout: string
  stderr: string
  truncated: boolean
}

function shellQuote(s: string): string {
  return "'" + s.replace(/'/g, "'\\''") + "'"
}

function parseBashText(raw: string): BashResultText {
  const exit = /^Exit code:\s*(-?\d+)/.exec(raw)
  const exitCode = exit ? Number(exit[1]) : 0
  const truncated = /\]?\n?\[Output truncated:/.test(raw) || raw.includes('[Output truncated:')
  let rest = exit ? raw.slice(exit[0].length) : raw
  const truncIdx = rest.indexOf('\n[Output truncated:')
  if (truncIdx >= 0) rest = rest.slice(0, truncIdx)
  let stdout = ''
  let stderr = ''
  const stdoutMatch = /\nSTDOUT:\n/.exec(rest)
  const stderrMatch = /\nSTDERR:\n/.exec(rest)
  if (stdoutMatch) {
    const start = stdoutMatch.index + stdoutMatch[0].length
    const end = stderrMatch && stderrMatch.index > stdoutMatch.index ? stderrMatch.index : rest.length
    stdout = rest.slice(start, end)
  }
  if (stderrMatch) {
    const start = stderrMatch.index + stderrMatch[0].length
    stderr = rest.slice(start)
  }
  return { exitCode, stdout, stderr, truncated }
}

async function runWorkspaceBash(workerId: string, command: string, timeoutSec: number): Promise<BashResultText> {
  const reqId = await sendWorkerEvent(workerId, 'bash', { command, timeout: timeoutSec })
  if (!reqId) throw new Error('workspace did not return a request id')
  const reply: EventPayload | null = await awaitReply(reqId, { tries: 80, intervalMs: 150 })
  if (!reply) throw new Error('workspace did not answer')
  if (reply.type !== 'request.completed') {
    const body = reply.payload ?? {}
    throw new Error(String(body.error ?? body.reason ?? 'workspace command failed'))
  }
  const body = reply.payload ?? {}
  const result = 'result' in body ? body.result : body
  if (typeof result !== 'string') {
    return { exitCode: 0, stdout: '', stderr: '', truncated: false }
  }
  return parseBashText(result)
}

function buildWorkspaceGitCommand(mounts: string[]): string {
  const list = mounts.map(shellQuote).join(' ')
  return [
    'is_repo_root() {',
    '  d="$1"',
    '  [ -d "$d" ] || return 1',
    '  r=$(git -C "$d" rev-parse --show-toplevel 2>/dev/null) || return 1',
    '  [ -n "$r" ] || return 1',
    '  dr=$(cd "$d" 2>/dev/null && pwd -P)',
    '  rr=$(cd "$r" 2>/dev/null && pwd -P)',
    '  [ -n "$dr" ] && [ -n "$rr" ] && [ "$dr" = "$rr" ]',
    '}',
    'emit_repo() {',
    '  d="$1"',
    '  b=$(git -C "$d" symbolic-ref --short -q HEAD 2>/dev/null || git -C "$d" rev-parse --short HEAD 2>/dev/null)',
    '  if git -C "$d" rev-parse --verify -q HEAD >/dev/null 2>&1; then',
    '    s=$(git -C "$d" diff --numstat HEAD -- 2>/dev/null)',
    '  else',
    '    s=$(git -C "$d" diff --numstat --cached -- 2>/dev/null)',
    '  fi',
    '  st=$(printf \'%s\\n\' "$s" | awk -F \'\\t\' \'BEGIN{a=0;d=0;n=0} { if ($1 ~ /^[0-9]+$/) a+=$1; if ($2 ~ /^[0-9]+$/) d+=$2; n++ } END { printf "%d\\t%d\\t%d", a, d, n }\')',
    '  printf \'%s\\t%s\\t%s\\t%s\\n\' "$m" "$d" "$b" "$st"',
    '}',
    'for m in ' + list + '; do',
    '  [ -d "$m" ] || continue',
    '  m="${m%/}"; [ -n "$m" ] || m="/"',
    '  if is_repo_root "$m"; then',
    '    emit_repo "$m"',
    '  else',
    '    for d in "$m"/*/; do',
    '      [ -d "$d" ] || continue',
    '      d="${d%/}"',
    '      if is_repo_root "$d"; then',
    '        emit_repo "$d"',
    '      fi',
    '    done',
    '  fi',
    'done',
  ].join('\n')
}

function toCount(raw: string): number {
  const n = Number.parseInt(raw, 10)
  return Number.isFinite(n) && n > 0 ? n : 0
}

function parseWorkspaceRepos(stdout: string): WorkspaceRepoGit[] {
  const repos: WorkspaceRepoGit[] = []
  const seen = new Set<string>()
  for (const rawLine of stdout.split('\n')) {
    const line = rawLine.replace(/\r$/, '')
    if (!line) continue
    const parts = line.split('\t')
    if (parts.length < 6) continue
    const [mount, path, branch, additions, deletions, files] = parts
    const key = mount + '\0' + path
    if (!mount || !path || seen.has(key)) continue
    seen.add(key)
    repos.push({
      mount,
      path,
      branch: branch || '',
      additions: toCount(additions),
      deletions: toCount(deletions),
      files: toCount(files),
    })
  }
  return repos
}

/** Resolve the workspace's mounted directories, falling back to its declared
 *  params when the live mount.list query is unavailable. */
export async function resolveWorkspaceMounts(worker: WorkerInfo): Promise<WorkspaceMountInfo> {
  try {
    const res = await fetchWorkerMounts(worker.id)
    const mounts = (res.mounts || []).filter((m): m is string => typeof m === 'string' && m.length > 0)
    return { mounts, primary: res.primary || mounts[0] || '' }
  } catch (err) {
    const raw = worker.params?.mounts
    const mounts = Array.isArray(raw)
      ? raw.filter((m): m is string => typeof m === 'string' && m.length > 0)
      : []
    if (mounts.length > 0) return { mounts, primary: mounts[0] }
    throw err
  }
}

/** Discover git repositories under the mounts and fetch branch + diff line
 *  counts in one short bash query. */
export async function queryWorkspaceGit(workerId: string, mounts: string[]): Promise<WorkspaceRepoGit[]> {
  if (mounts.length === 0) return []
  const result = await runWorkspaceBash(workerId, buildWorkspaceGitCommand(mounts), 10)
  if (result.exitCode !== 0 && !result.stdout.trim()) {
    throw new Error(result.stderr.trim() || `git query failed (exit ${result.exitCode})`)
  }
  return parseWorkspaceRepos(result.stdout)
}
