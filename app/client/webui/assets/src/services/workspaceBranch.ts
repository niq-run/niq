// Workspace branch lookup from the browser: ask the workspace worker to run
// git through its existing bash tool over the normal bus event path (the
// generic POST /api/workers/{id}/event + GET /api/events/by-request pair).
// No dedicated branch event or backend endpoint is involved.
import type { EventPayload } from '../types'
import { sendWorkerEvent } from './api'
import { awaitReply } from './awaitReply'

// Prints the checked-out branch only. Non-git directories, detached HEAD, and
// git failures exit non-zero with empty stdout; all of those mean "no branch".
export const WORKSPACE_BRANCH_COMMAND = 'git symbolic-ref --short -q HEAD 2>/dev/null'

function parseBashOutput(text: string): string {
  const exit = /^Exit code:\s*(-?\d+)/.exec(text)
  if (!exit || Number(exit[1]) !== 0) return ''
  const stdout = /\nSTDOUT:\n([\s\S]*?)(?:\nSTDERR:\n|$)/.exec(text)
  if (!stdout) return ''
  return stdout[1].split('\n').map((line) => line.trim()).find(Boolean) ?? ''
}

function parseReply(reply: EventPayload): string {
  if (reply.type !== 'request.completed') return ''
  const body = reply.payload ?? {}
  const result = 'result' in body ? body.result : body
  return typeof result === 'string' ? parseBashOutput(result) : ''
}

// queryWorkspaceBranch returns the current branch, '' when the workspace has
// no branch (non-git/detached/error), or null when no answer arrived in time.
export async function queryWorkspaceBranch(workerId: string): Promise<string | null> {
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
