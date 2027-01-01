export interface EventPayload {
  id: string
  type: string
  worker_id: string
  target_worker_id: string
  // Unix milliseconds, the bus's unit (rows written before it moved off
  // seconds are normalized on the way out of the store).
  timestamp: number
  trace_id: string
  request_id?: string
  // Set only on an invocation request whose caller does not await its reply;
  // request.* progress/replies correlate via request_id and never echo it.
  async?: boolean
  // delegator_id names the worker that delegated this event when one worker
  // acts for another (e.g. the program worker relaying a script's tool call for
  // the reason worker that ran program.run). Absent = the sender acted for
  // itself.
  delegator_id?: string
  // parent_request_id is the request id of the call that spawned this event
  // (the program.run request id), forming the parent edge of an invocation
  // tree. Absent = a top-level event.
  parent_request_id?: string
  // origin_worker_id is the flat conversation attribution of indirect work
  // (workspace approvals, delegated sub-calls). Absent = direct event.
  origin_worker_id?: string
  recipients?: string[]
  // Live-only UI queries (read-only asks such as provider.list). Delivered on
  // the stream but never persisted; their replies carry the same request_id.
  transient?: boolean
  payload: Record<string, any>
}

// InvalidToolCallPayload is the payload of reason.invalid_tool_call: a model
// tool call that failed local validation and was never dispatched to a
// capability. No capability event or request.* reply exists for it, so it is
// rendered as its own terminal failed-call card rather than paired by request_id.
export interface InvalidToolCallPayload {
  call_id: string
  name: string
  status: 'invalid'
  error: string
  raw_arguments: string
}

// WatchEntry is one capability a worker declares in the contract it answers a
// directed worker.discover with (request.completed "responds_to"): the event
// type (its identity) plus an optional parameter schema (JSON Schema object
// form) and a description. worker.ready carries presence only — no watch.
export interface WatchEntry {
  event: string
  desc?: string
  parameters?: Record<string, any>
}

export interface EventPattern {
  type: string
  // "*" (canonical) or absent both mean "any source"; a worker id restricts
  // the subscription to events that worker published.
  source?: string
}

// PublishPattern is a worker's publish grant: an event type, optionally
// restricted to a directed target worker.
export interface PublishPattern {
  type: string
  target?: string
}

export interface TrackedTool {
  call_id: string
  name: string
  event?: string
  target_id?: string
  status: string
  park_cause?: string
  issued_at?: number
}

// ScheduledTimer is one future timer task the worker scheduled on the timer
// worker, mapped onto the caller's roster entry by the backend.
export interface ScheduledTimer {
  timer_id: string
  tick_type: string
  purpose?: string
  fire_at: string
  duration_ms?: number
  interval_ms?: number
}

// WorkerActivity is the reason worker's self-reported activity facts
// (worker.activity.status / worker.activity.changed), merged onto its entry in
// GET /api/workers. Raw facts only: the UI derives "working" itself.
export interface WorkerActivity {
  reasoning: boolean
  unhandled: number
  urgent: number
  pending_tools: number
  tracked_tools?: TrackedTool[]
  compacting: boolean
  rate_limit_pending: boolean
  rate_limit_remaining: number
}

export interface WorkerInfo {
  id: string
  type: string
  credential?: string
  publish_allow?: PublishPattern[]
  subscribe_allow?: EventPattern[]
  online?: boolean
  // managed = an in-process worker the host supervises ("协程托管").
  // unmanaged = an OS process the swarm launched and supervises ("子进程").
  // Neither = a third-party worker that connected on its own ("三方 worker").
  managed?: boolean
  // managed: "running" | "suspended" | "stopped" — stopped means declared in
  // project.json but not instantiated; start spawns it via the host worker.
  state?: string
  unmanaged?: boolean
  unmanaged_state?: string // "running" | "stopped" (unmanaged only)
  // placement: where the worker runs — in-process (built by the host),
  // managed-process (the host launches and supervises its OS process), or
  // unmanaged-process (the third party dials in; nothing is launched here).
  placement?: string
  // remote = a third-party worker that connected on its own: the project
  // issued its credential but does not launch any process, so there is no
  // unmanaged start/stop. Shown for the connect configuration to copy.
  remote?: boolean
  // builtin = an assembly-injected worker with no declaration. Its id, type,
  // grants and construction are code-owned, so the detail view is read-only.
  builtin?: boolean
  // protected = its lifecycle cannot be suspended, restarted or deleted.
  protected?: boolean
  // Display metadata from the worker declaration: tags form a slash-path
  // hierarchy used to group workers in the target picker, description is a
  // short purpose note shown as a dimmed second line, and label is the
  // display name the UI shows in place of the id when set.
  label?: string
  tags?: string[]
  description?: string
  // Declared construction params (project.json `params`), shown in the Info tab.
  params?: Record<string, unknown>
  // last_active_at is when the worker was last used (RFC3339 UTC; read-only
  // queries do not count). The server returns the list ordered by it, most
  // recent first; the sidebar's "last active" sort mode uses the field
  // directly, while manual mode ignores it. Absent for a worker that has
  // never been addressed.
  last_active_at?: string
  // Activity facts for reason workers; absent for workers that do not report
  // them or are offline.
  activity?: WorkerActivity
  // Future timer tasks this worker has scheduled on the timer worker.
  timers?: ScheduledTimer[]
}

// USER_WORKER_ID is the id of the human's own worker: the user worker the
// assembly joins so the SPA has a voice on the bus (builtin.DefaultUserWorkerID
// on the Go side). The talk view uses it to align the user's own messages on the
// right and to tell "me" apart from other transports of the same human. Keep it
// in one place: the id was once `webui-hiw`, then `webui`, and a stale copy
// silently pushed the user's messages to the left.
export const USER_WORKER_ID = 'user'

// The set of worker types that can be a talk conversation partner: ones that
// consume worker.input. The reason worker reasons and answers in the
// conversation; a niq worker accepts worker.input and bridges it to another
// niq instance; on the far side such a link is registered as a niq worker (the
// local side of a niq link), which is likewise a valid talk partner. This is
// the single gate the mention component and the talk worker selector use.
export const TALK_PARTNER_TYPES = ['reason', 'niq'] as const

// TALK_OBSERVER_TYPES are workers whose traffic is worth reading in talk even
// though they are not conversation partners: coding-agent bridges (pi / codex)
// do not consume worker.input, so they are selectable for viewing but stay out
// of the @-mention target list.
export const TALK_OBSERVER_TYPES = ['pi', 'codex'] as const

// The reason FAMILY: workers built on the shared reasoning mechanism. They all
// emit the reason.* event stream and produce left-side conversation bubbles, so
// talk-view layout (avatars, alignment, direction) must treat them alike.
export const REASON_FAMILY_TYPES = ['reason'] as const

// isReasonFamilyType reports whether a worker type is a reasoning worker.
export function isReasonFamilyType(type: string): boolean {
  return (REASON_FAMILY_TYPES as readonly string[]).includes(type)
}

// isTalkPartnerType reports whether a worker type can be a talk partner.
export function isTalkPartnerType(type: string): boolean {
  return (TALK_PARTNER_TYPES as readonly string[]).includes(type)
}

// isWorkerAsleep reports whether the host has parked the worker — the state
// behind the WebUI's 休眠 (hibernate) action. An in-process worker is suspended
// (snapshotted, stopped and disconnected by the host); a managed-process worker
// is stopped by the process supervisor; a remote (unmanaged-process) worker
// runs outside this host and never sleeps here.
export function isWorkerAsleep(w: WorkerInfo): boolean {
  if (w.managed) return w.state === 'suspended'
  if (w.unmanaged && !w.remote) return w.unmanaged_state === 'stopped'
  return false
}

// canToggleWorkerSleep reports whether the host can park or wake this worker
// through its lifecycle (suspend / resume): in-process and managed-process
// workers, unless they are protected infrastructure or code-owned builtins.
// A declared-but-never-started in-process worker has no live instance to
// snapshot, and an unmanaged-process (remote) worker runs outside the host.
export function canToggleWorkerSleep(w: WorkerInfo): boolean {
  if (w.builtin || w.protected) return false
  if (w.managed) return w.state === 'running' || w.state === 'suspended'
  return !!w.unmanaged && !w.remote && (w.unmanaged_state === 'running' || w.unmanaged_state === 'stopped')
}

// workerTimers returns the worker's still-future timers, soonest first.
// Backend already filters to future tasks; the frontend re-checks against its
// clock so a timer that has just fired stops marking the row before the next
// roster poll.
export function workerTimers(w: WorkerInfo): ScheduledTimer[] {
  const now = Date.now()
  return (w.timers ?? [])
    .filter(timer => {
      const at = Date.parse(timer.fire_at)
      return Number.isFinite(at) && at > now
    })
    .sort((a, b) => Date.parse(a.fire_at) - Date.parse(b.fire_at))
}

// isWorkerWorking is the sidebar's "工作中" verdict: any activity fact that
// says there is work in flight or queued. Offline or silent workers are idle.
// Shared with the talk jump-to-bottom button's live-activity animation so both
// surfaces agree on what "working" means.
export function isWorkerWorking(w: WorkerInfo): boolean {
  const a = w.activity
  if (!a || w.online === false) return false
  return a.reasoning || a.unhandled > 0 || a.urgent > 0 || a.pending_tools > 0
}

// asyncTrackedTools lists the fire-and-forget tool calls still tracked by an
// online worker. They are Parked in the tracker (park_cause=async) and are not
// counted in pending_tools, so the sidebar shows them as a separate idle state.
export function asyncTrackedTools(w: WorkerInfo): TrackedTool[] {
  if (!w.activity || w.online === false) return []
  return (w.activity.tracked_tools ?? []).filter(tool => tool.park_cause === 'async')
}

// isTalkVisibleType reports whether a worker can be selected in the talk view's
// worker picker: partners plus read-only observers (agent bridges).
export function isTalkVisibleType(type: string): boolean {
  return isTalkPartnerType(type) || isAgentBridgeType(type)
}

// isAgentBridgeType reports whether a worker is a coding-agent bridge (pi /
// codex): its events are adapted for the talk rows (see views/talk/agentEvents).
export function isAgentBridgeType(type: string): boolean {
  return (TALK_OBSERVER_TYPES as readonly string[]).includes(type)
}

// RESPONSE_ONLY_TYPES is the whitelist the talk view's response-only mode keeps:
// the events that are visible when intermediate process (thinking, reasoning
// interruptions, tool invocations, request.* lifecycle) is hidden. It is sent to
// the backend as the ?type= whitelist so the stream AND history are filtered
// server-side — `events` is then exactly what renders, and the scroll/load-more
// math needs no extra client pass over the full set.
export const RESPONSE_ONLY_TYPES = [
  'worker.input',
  'worker.abort',
  'timer.timeout',
  'reason.response',
  // Included for its meta.usage (a round's accounting), not as a row: the view
  // skips reason boundaries in response-only mode, so it renders nothing while
  // the turn totals still cover every round — including tool-only ones, which
  // publish no response.
  'reason.end',
  'approval.request',
  'elicitation.request',
  // Decisions are not rows of their own; they feed the inline approval state
  // beside the request that is still shown in response-only mode.
  'elicitation.response',
  'approval.decision',
] as const

// CreateWorkerResult is what POST /api/workers/create returns.
export interface CreateWorkerResult {
  id: string
  type: string
  managed: boolean
  remote?: boolean
  placement?: string
  credential?: string
}

// ClientCredential is one gateway caller credential from client.json: either
// the operator Basic Auth record (kind=basic) or a named API token
// (kind=token). The list API never returns passwords, token hashes or secrets.
export interface ClientCredential {
  id: string
  kind: 'basic' | 'token' | string
  name: string
  user?: string
  created_at: string
  expires_at?: string
}

// IssuedClientCredential is the one-time result of issuing/rotating a client
// token. `credential` is the plaintext token and cannot be retrieved again.
export interface IssuedClientCredential {
  id: string
  kind: 'token' | string
  name: string
  credential: string
  created_at: string
}

// WorkerCredential is one inbound gateway worker credential record. The
// gateway stores only a digest; the plaintext secret is never listed.
export interface WorkerCredential {
  id: string
  project_id: string
  worker_id: string
  status: 'active' | 'revoked' | string
  issued_by?: string
  created_at: string
  expires_at?: string
  revoked_at?: string
  last_used_at?: string
}

// IssuedWorkerCredential is the one-time issue response. `credential` is the
// plaintext secret and is returned only here (never again from the list API).
export interface IssuedWorkerCredential {
  id: string
  project_id: string
  worker_id: string
  credential: string
  created_at: string
  expires_at?: string
}

// IssueWorkerCredentialInput is the body of POST
// /api/projects/{id}/worker-credentials. Omitting ttl_seconds uses the
// gateway default; ephemeral ignores TTL and lasts for the connection.
export interface IssueWorkerCredentialInput {
  worker_id: string
  ttl_seconds?: number
  ephemeral?: boolean
  issued_by?: string
}

// ProviderOption is one selectable LLM provider of a reason worker, as
// reported by the worker itself via the provider.list event.
export interface ProviderOption {
  name: string
  default: string
  models: string[]
  // model_details carries per-model capability metadata (context window, input
  // modalities, reasoning support, ...). Snake_case keys mirror llm.ModelInfo.
  model_details?: ModelCapability[]
}

// ModelCapability is the capability record of a single model.
export interface ModelCapability {
  id: string
  name?: string
  context_window?: number
  max_output?: number
  input_types?: string[]
  reasoning?: boolean
  reasoning_efforts?: string[]
}

// ReasoningEffort is the canonical thinking-intensity vocabulary; the backend
// defines the same set (llm.ReasoningEffort).
export type ReasoningEffort = 'none' | 'minimal' | 'low' | 'medium' | 'high' | 'xhigh' | 'max' | 'ultra'
export const REASONING_EFFORTS: ReasoningEffort[] = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra']

// ProviderSelection is a provider/model pair — both the worker's current
// choice and the target of a switch. effort + model_detail are present on the
// worker's current choice (the detailed provider.current / provider.list answer).
export interface ProviderSelection {
  provider: string
  model: string
  effort?: string
  // context_window is the effective window (min of model maximum and worker
  // cap; 0 = unknown); context_window_cap is the worker's selected cap (0 =
  // use model maximum); model_context_window is the model's own maximum.
  context_window?: number
  context_window_cap?: number
  model_context_window?: number
  model_detail?: ModelCapability
}

// ProviderListResult is what GET /api/workers/{id}/providers returns.
export interface ProviderListResult {
  providers: ProviderOption[]
  current: ProviderSelection
}

// ProviderSwitchResult is what POST /api/workers/{id}/provider returns.
export interface ProviderSwitchResult {
  done: boolean
  provider: string
  model: string
  effort?: string
  context_window?: number
  error?: string
}

// ContextSection is one part of a prompt's composition, as the reason worker
// reports it (context.status and reason.response's meta.usage.breakdown).
// The keys are the worker's stable identifiers; the UI maps them to labels.
export interface ContextSection {
  key: string
  tokens: number
}

// WorkerContextStatus is what GET /api/workers/{id}/context returns: the
// reason worker's ContextStatus snapshot (see core/impl/reason/contextstatus.go).
// Usage fields are absent until the worker completes its first round.
export interface WorkerContextStatus {
  context_window: number
  model_context_window?: number
  context_window_cap?: number
  transcript_tokens: number
  messages: number
  budget_soft: number
  budget_hard: number
  rounds: number
  used_tokens?: number
  input_tokens?: number
  output_tokens?: number
  total_tokens?: number
  cache_read_tokens?: number
  cache_creation_tokens?: number
  cache_hit_percent?: number
  breakdown?: ContextSection[]
  // Unix milliseconds of the last completed round.
  last_round_at?: number
}

// ApprovalDecision is the approver's verdict on one approval request.
export interface ApprovalDecision {
  approved: boolean
  note?: string
  timestamp: number
}

// ApprovalEntry is one approval request tracked by the HIW (the default
// approver): the boundary-expansion a worker asked for and, once decided, the
// verdict. payload carries the request's full data so the UI can render any
// approval kind generically.
export interface ApprovalEntry {
  id: string
  request_id: string
  worker_id: string
  action?: string
  tool?: string
  path?: string
  trace_id?: string
  timestamp: number
  payload?: Record<string, any>
  decision?: ApprovalDecision | null
}

export interface ApprovalListResult {
  approvals: ApprovalEntry[]
}

// Unified human elicitation protocol (core/itfs/elicitation):
// decision approvals, schema-driven forms and URL/OAuth flows share one
// user-worker-owned inbox and one response shape.
export type ElicitationMode = 'decision' | 'form' | 'url'
export type ElicitationAction = 'accept' | 'decline' | 'cancel'

export interface ElicitationResponse {
  action: ElicitationAction
  content?: Record<string, any>
  note?: string
  timestamp?: number
}

export interface ElicitationEntry {
  id: string
  worker_id: string
  trace_id?: string
  mode: ElicitationMode
  purpose?: string
  message?: string
  requested_schema?: Record<string, any>
  url?: string
  presentation?: Record<string, any>
  context?: Record<string, any>
  expires_at?: string
  ephemeral?: boolean
  timestamp: number
  response?: ElicitationResponse | null
}

export interface ElicitationListResult {
  pending: ElicitationEntry[]
  decided: ElicitationEntry[]
}

export type ViewMode = 'talk' | 'events' | 'approvals' | 'workers' | 'mcp' | 'programs'

// McpServerInfo is one remote MCP server as mcp.server.list reports it. An mcp
// worker is an ordinary worker; a single one can front several servers.
export interface McpServerInfo {
  name: string
  url?: string
  protocol?: string
  // "connected" (a live session) | "configured" (not connected yet)
  status?: string
  // Cached tool count; agentic mode only fills it once the tool list is read.
  tools?: number
  // Local stdio transport fields (workspace worker's MCP bridge).
  transport?: string
  command?: string
  cwd?: string
  pid?: number
  protocol_version?: string
  server_info?: { name?: string; version?: string }
  last_error?: string
}

// McpServerWriteBody is the shared mutation payload for mcp.server.add /
// mcp.server.update. Remote mcp workers read url/protocol/headers; workspace
// workers read command/args/cwd/env. Both accept allowed_tools.
export interface McpServerWriteBody {
  name: string
  url?: string
  protocol?: string
  headers?: Record<string, string>
  command?: string
  args?: string[]
  cwd?: string
  env?: Record<string, string>
  allowed_tools?: string[]
}

// McpToolInfo is one tool. mcp.tool.list reports name + description only;
// mcp.tool.desc adds the JSON-schema of its arguments ("response" is the
// optional result schema). In a desc reply a name that is unknown or filtered
// out carries "error" instead of a definition.
export interface McpToolInfo {
  name: string
  description?: string
  schema?: unknown
  response?: unknown
  error?: string
}

// StagedAttachment is one attachment composed in the talk input. Images ride
// inline as base64; files are uploaded first and referenced by path. On send
// these become blocks of the structured worker.input "content" array.
export type StagedAttachment =
  // `n` is the reference number shown in the draft as an inline token and on
  // the attachment chip, so a message with several attachments stays tellable
  // apart in the text.
  | { id: string; kind: 'image'; name: string; mime: string; data: string; size: number; n?: number }
  | { id: string; kind: 'file'; name: string; path: string; size: number; n?: number }

// InputContent is one block of the structured worker.input "content" array —
// the llm-like shape HIW sends instead of the legacy <attachment> text
// envelope. Text, image (base64) and file (path on disk) are the kinds the
// reason input converter understands.
export type InputContent =
  | { type: 'text'; text: string }
  | { type: 'image'; name?: string; mime?: string; data: string; size?: number }
  | { type: 'file'; name?: string; path: string; size?: number }

// ViewSettings are the talk/events view preference toggles, persisted to
// localStorage across sessions.
export interface ViewSettings {
  thinkingExpanded: boolean
  streamingMode: boolean
  responseOnly: boolean
  // The default open state of a turn's process run (thinking, tool cards,
  // interruptions). On: a run starts folded; off: it starts expanded. Process
  // rows always group behind a summary chip; this only picks its starting state.
  collapseEvents: boolean
  // Reading text size of the conversation, as a multiplier over the theme's
  // body size (1 = as designed). It applies to message bodies (a reply, and a
  // message someone sent) and nothing else: tool cards, thinking, code and the
  // chrome keep their designed size.
  fontScale: number
  // The conversation column's width (the bubbles' measure cap): a fixed pixel
  // measure, with 100 meaning the full talk pane. Fixed rather than a share of
  // the pane so folding the sidebar does not re-flow the text. Separate from
  // the reader's width: the two surfaces are read at different lengths.
  talkWidth: number
  // The same multiplier for the full-screen reading view, kept separate: the
  // reader is a different task (long-form, one column), so resizing it must not
  // also resize the conversation behind it, or the other way round.
  fullscreenFontScale: number
  // The full-screen reader's column width as a percentage of the available
  // reading area (its measure cap). Kept beside the reader's font size so the
  // corner control can tune both, and separate from the conversation for the
  // same reason the size is.
  fullscreenWidth: number
  // centered puts both sides in ONE centered column of the same width, so a
  // message's side is told only by where its avatar sits — not by which edge the
  // bubble hugs.
  centered: boolean
  // Whether Command/Ctrl + wheel over the conversation or full-screen reader
  // adjusts the reading text size. Off avoids accidental resizes.
  wheelZoom: boolean
}

// ViewSettingKey names the settings the popover renders as on/off switches.
// fontScale is not one of them: it is a choice, edited by its own control.
export type ViewSettingKey = 'thinkingExpanded' | 'streamingMode' | 'responseOnly' | 'collapseEvents' | 'centered' | 'wheelZoom'

// ContextInfo is what /api/context returns: which mode the SPA is in and, in
// project mode, which project it is attached to.
export interface ContextInfo {
  mode: 'control' | 'project'
  project?: string
  bus_port?: number
  // bus_url is the gateway-relative bus proxy base (…/p/<id>/bus), present in
  // project mode when the request came through the gateway.
  bus_url?: string
}

// ProjectInfo is a project's definition as exposed by the control-plane API.
// OnboardingState is the first-run guide's persisted state, served by the
// gateway. It is shown only while both flags are false; finishing sets done,
// dismissing sets skipped.
export interface OnboardingState {
  done: boolean
  skipped: boolean
}

export interface ProjectInfo {
  id: string
  created_at?: string
  ports?: { bus?: number; webui?: number }
  // The project's directory on the control plane (resolved by the gateway, so
  // clients never have to know how projects are laid out on disk).
  dir?: string
  running?: boolean
}

// ProgramInfo is a read-only summary of one program under the attached
// project, as served by /api/programs.
export interface ProgramInfo {
  name: string
  content_type?: string
  form_type?: string
  description?: string
  tags?: string[]
  locked?: boolean
  contents?: number
}

// ProgramDetail is the full content view of one program (metadata + entry
// body + sub-content paths), as served by GET /api/programs/{name}.
export interface ProgramDetail {
  name: string
  content_type?: string
  form_type?: string
  description?: string
  tags?: string[]
  locked?: boolean
  body: string
  contents?: string[]
}

// ProgramContent is one sub-content file's body, as served by
// GET /api/programs/{name}/content?path=….
export interface ProgramContent {
  name: string
  body: string
}

// ProjectStartResult is what {id}/start returns so the UI can redirect. The UI
// navigates to /p/<id>/ (see App.goToProjectWebui), so the ports are
// informational only.
export interface ProjectStartResult {
  project?: string
  webui_port?: number
  bus_port?: number
}

// WorkerDetailTab names one tab of the worker detail panel. Deep links (e.g.
// the talk badge's "Readme" menu entry) also use it to open a specific tab.
// 'context' holds a reason worker's context accounting, 'model' its
// model/provider configuration and 'programs' the programs mounted on it; all
// three are only offered for reason workers; 'workspaces' (mounted workspace
// workers, workspace.attach / workspace.detach) is likewise offered for reason
// workers. 'io' is the input/output history of an agent-bridge worker
// (pi / codex).
export type WorkerDetailTab = 'info' | 'mounts' | 'mcp' | 'readme' | 'io' | 'context' | 'model' | 'programs' | 'workspaces' | 'events' | 'perms' | (string & {})

// WorkerSkill is one skill a workspace worker exposes in its mounts: the
// SKILL.md frontmatter metadata plus the directory to read for instructions.
export interface WorkerSkill {
  name: string
  description?: string
  path: string
  mount?: string
}

// WorkerSkillListResult is what GET /api/workers/{id}/skills returns.
export interface WorkerSkillListResult {
  skills: WorkerSkill[]
  total?: number
}
