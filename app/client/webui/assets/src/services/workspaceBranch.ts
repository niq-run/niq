// Workspace branch lookup from the browser: ask the workspace worker to run
// git through its existing bash tool over the normal bus event path (the
// generic POST /api/workers/{id}/event + GET /api/events/by-request pair).
// No dedicated branch event or backend endpoint is involved.
import type { EventPayload } from '../types'
import { sendWorkerEvent } from './api'
import { awaitReply } from './awaitReply'

export interface WorkspaceBranchRepo {
  // Absolute path of the repository directory; '' when the primary mount
  // itself is the git repository.
  dir: string
  branch: string
}

// Prints `<path>\t<branch>`: the primary mount's branch when it is a git repo
// (path `.`), otherwise the absolute path and branch of every immediate child
// directory that is a git repo. Non-git directories, detached HEAD, and git
// failures produce no line for that directory.
export const WORKSPACE_BRANCH_COMMAND = [
  'b=$(git symbolic-ref --short -q HEAD 2>/dev/null);',
  'if [ -n "$b" ]; then printf ".\\t%s\\n" "$b"; else',
  'p=$(pwd);',
  'for d in */; do [ -d "$d" ] || continue;',
  'b=$(git -C "$d" symbolic-ref --short -q HEAD 2>/dev/null);',
  '[ -n "$b" ] && printf "%s\\t%s\\n" "${p%/}/${d%/}" "$b";',
  'done; fi',
].join(' ')

function parseBashOutput(text: string): WorkspaceBranchRepo[] {
  const exit = /^Exit code:\s*(-?\d+)/.exec(text)
  if (!exit || Number(exit[1]) !== 0) return []
  const stdout = /\nSTDOUT:\n([\s\S]*?)(?:\nSTDERR:\n|$)/.exec(text)
  if (!stdout) return []
  const repos: WorkspaceBranchRepo[] = []
  for (const line of stdout[1].split('\n')) {
    const tab = line.indexOf('\t')
    if (tab < 0) continue
    const rawDir = line.slice(0, tab).trim()
    const branch = line.slice(tab + 1).trim()
    if (!rawDir || !branch) continue
    repos.push({ dir: rawDir === '.' ? '' : rawDir, branch })
  }
  return repos
}

function parseReply(reply: EventPayload): WorkspaceBranchRepo[] | null {
  if (reply.type !== 'request.completed') return null
  const body = reply.payload ?? {}
  const result = 'result' in body ? body.result : body
  return typeof result === 'string' ? parseBashOutput(result) : []
}

// queryWorkspaceBranches returns the repository branches found for a
// workspace (primary repo or immediate child repos), [] when none exist, or
// null when no answer arrived in time.
export async function queryWorkspaceBranches(workerId: string): Promise<WorkspaceBranchRepo[] | null> {
  let reqId = ''
  try {
    reqId = await sendWorkerEvent(workerId, 'bash', {
      command: WORKSPACE_BRANCH_COMMAND,
      timeout: 5,
    })
  } catch {
    return null
  }
  if (!reqId) return null
  const reply = await awaitReply(reqId)
  if (!reply) return null
  return parseReply(reply)
}
