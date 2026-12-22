import type { ApprovalEntry, ElicitationEntry } from '../../types'

// approvalEntryFromElicitation projects a decision elicitation into the legacy
// ApprovalEntry shape still consumed by the approval pill/notifications and
// the talk stream renderer. The backend does the same projection for
// /api/approvals; doing it locally lets the WebUI poll one unified inbox.
export function approvalEntryFromElicitation(e: ElicitationEntry): ApprovalEntry {
  const ctx = e.context ?? {}
  const str = (k: string) => (typeof ctx[k] === 'string' ? (ctx[k] as string) : '')
  let decision: ApprovalEntry['decision'] = null
  if (e.response) {
    decision = {
      approved: e.response.action === 'accept',
      note: e.response.note,
      timestamp: e.response.timestamp ?? e.timestamp,
    }
  }
  return {
    id: e.id,
    request_id: e.id,
    worker_id: e.worker_id,
    action: str('action'),
    tool: str('tool'),
    path: str('path'),
    trace_id: e.trace_id,
    timestamp: e.timestamp,
    payload: ctx,
    decision,
  }
}

// approvalsFromElicitations returns pending decision requests followed by the
// durable decided history, matching the legacy /api/approvals ordering.
export function approvalsFromElicitations(
  pending: ElicitationEntry[],
  decided: ElicitationEntry[],
): ApprovalEntry[] {
  const out: ApprovalEntry[] = []
  for (const e of pending) {
    if (e.mode === 'decision') out.push(approvalEntryFromElicitation(e))
  }
  for (const e of decided) {
    if (e.mode === 'decision') out.push(approvalEntryFromElicitation(e))
  }
  return out
}

// elicitationOrigin is who set the request in motion (a reason worker / human),
// falling back to the requester worker id when no origin is declared.
export function elicitationOrigin(e: ElicitationEntry): string {
  const origin = e.context?.origin
  return typeof origin === 'string' && origin !== '' ? origin : e.worker_id
}

export function elicitationModeLabel(e: ElicitationEntry): string {
  return e.mode
}
