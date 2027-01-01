# workspace — the agent's environment: files, shell, and skills

Workspace Worker provides file read, write, edit, shell command execution,
discovery of the skills installed in its mounts, and local **stdio MCP** servers
(configured per workspace and exposed through the same progressive discovery
surface as the remote `mcp` worker). It stands in for the "environment" a
mainstream cloud agent is given: a reason worker discovers it through the
directory worker, then discovers what it offers (including `skills`). Skill *use*
goes back through the ordinary file tools — discovery returns metadata, the
instructions are read with `read`.

## Architecture

Two layers:

```
bus (tool event → request.completed)
  |
  ▼
WorkspaceWorker        bus protocol: subscribe, dispatch, format
  |                    capability derivation via interface probing
  ▼
Backend                pure execution, bus-unaware
                       e.g. EmbeddedBackend: os operations, sh subprocess
```

The Worker speaks the bus protocol. The Backend touches the OS.

## Backend interfaces

```go
// FileOperator — file read, write, edit
type FileOperator interface {
    Read(ctx context.Context, path string) (string, error)
    Write(ctx context.Context, path, content string) error
    Edit(ctx context.Context, path, oldStr, newStr string) error
}

// BashOperator — shell command execution, capped by BashLimits
type BashOperator interface {
    Bash(ctx context.Context, command, cwd string, limits BashLimits) (BashResult, error)
    BashStream(ctx context.Context, command, cwd string, onLine func(line string), limits BashLimits) (BashResult, error)
}

type BashLimits struct {
    MaxBytes int // combined stdout+stderr byte cap; 0 = unlimited
    MaxLines int // combined line cap; 0 = unlimited
}

type BashResult struct {
    Stdout   string
    Stderr   string
    ExitCode int

    Truncated  bool // output exceeded limits; streams are head+tail slices
    TotalBytes int
    TotalLines int
}
```

Interfaces are defined by the workspace package. The Worker probes the Backend
at Start() via type assertions and derives its capability set automatically. A
Backend can implement any subset.

## Tool registration

| Backend interface | Tools registered |
|---|---|
| `FileOperator` | `read`, `write`, `edit` |
| `BashOperator` | `bash` |

Each handler closure extracts arguments from `map[string]any`, calls the Backend
method, and formats the result into LLM-readable text. For example, `bash`
produces:

```
Exit code: 0
STDOUT:
Hello, world!
```

Non-zero exit codes are not errors — they are returned in `BashResult` and
formatted as text. The LLM receives the full context and decides how to handle
it.

## Skill discovery (`skills`)

A skill is a directory whose entry is `SKILL.md` (the mainstream agent convention);
niq's Program store reads the same file, so a skill dropped alongside programs stays a
skill here. The `skills` capability walks the worker's **own mount set** and returns
only metadata for each skill it finds:

```json
{ "skills": [ { "name": "review", "description": "…", "path": "/abs/dir/review", "mount": "/abs/dir" } ],
  "total": 1 }
```

The list is flattened: one entry per skill, each carrying the directory to read. There
is no first-class skill object and no global (home-wide) scan — a skill is workspace
content, and this worker is the only participant that can see it. To make user-wide
skills visible, mount their root (e.g. `~/.agents`) into a workspace; the default
project template does so (mounted only when it exists — mounting never creates the
directory). Loading a skill's instructions is the ordinary `read` tool
on the returned `path`.

The scanning contract belongs to the backend, not the worker: `kit/wsbackend`
defines `SkillLister` — `Skills(ctx) ([]Skill, error)` — and `EmbeddedBackend`
implements it by walking its own mounts. A substitute backend provides skill
discovery without the worker changing. The worker side (`skills.go`) only projects
the interface as the `skills` tool and applies the optional `query` filter.
Discovery is agentic: nothing pre-scans or seeds the skill list at spawn. A reason
worker finds the workspace over the bus (directory → `worker.discover` →
`skills`), so no worker is coupled to this worker's event contract at compile time.

The scan is bounded so a large mount stays cheap (depth, total directories, entries);
known-heavy subtrees (`node_modules`, `.git`, `vendor`, …) are skipped, and a skill's
subtree is not descended into (a nested `SKILL.md` is not a second skill). An optional
`query` filters over name, description and path.

`skills` also accepts an optional `mount` parameter (a root path from `mount.list`):
when supplied, only that mounted directory is scanned and an unknown mount is an
error (the message lists the available mounts). Omitting it scans all mounts. When
scanning multiple mounts, directory and entry budgets are allocated per mount so a
large first mount cannot starve the others; the entry allowance is split evenly
across the mounts being scanned.

## Local (stdio) MCP servers

A workspace can declare local stdio MCP servers in `params.mcp_servers` (also
editable at runtime through the MCP management events). The workspace backend
owns process startup via the optional `wsbackend.CommandStarter` capability
(`EmbeddedBackend` implements it with `os/exec`; `cwd` resolves inside the mount
boundary and defaults to the primary mount).

```jsonc
{
  "mcp_servers": [
    {
      "name": "filesystem",
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/proj/workspace"],
      "cwd": ".",
      "env": { "API_KEY": "vault://demo/api-key" }, // resolved at spawn
      "allowed_tools": ["read_file", "list_directory"] // optional
    }
  ]
}
```

The bus surface mirrors the remote `mcp` worker's progressive tools:

| Event | Purpose |
|---|---|
| `mcp.server.list` | List configured servers (name, command, status, cached tool count, pid/protocol once connected). |
| `mcp.server.add` | Add a server at runtime, start it, list its tools, persist (`{ name, command, args?, cwd?, env?, allowed_tools? }`). |
| `mcp.server.update` | Change fields, replace the client, reconnect/re-list, persist (`{ name, ...fields }`). |
| `mcp.server.remove` | Remove the server, terminate its process, persist (`{ name }`). |
| `mcp.tool.list` | List one server's tools (name + one-line description only; `refresh` re-fetches). |
| `mcp.tool.desc` | Batch input/output schemas for chosen tools (`{ server, tools: [...] }`). |
| `mcp.tool.call` | Invoke a tool (`{ server, tool, arguments }`); `isError` becomes `request.failed`. |

Behavior and boundaries:

- **Lazy, shared session**: a server spawns on its first `tool.list` / `tool.call`
  (or eagerly on `server.add` to prime and validate the tool list), is shared by
  concurrent calls, and is respawned on the next call after a failure.
  `mcp.server.update` / `remove` / worker `Stop` close the session and terminate
  the process group (stdin close → grace period → SIGTERM/SIGKILL).
- **Persistence**: `params.mcp_servers` (or the standalone declaration's
  `mcp_servers` field) is the single source of truth, written through
  `PatchConfig`. Runtime changes roll back if the declaration write fails.
  `Snapshot()` carries no server config.
- **Approval and mode**: spawning a local command is host-level execution.
  `mcp.server.add` / `update` require the normal read/write mode and, like
  `mount.add`, a non-approver request parks behind `elicitation.request` until
  the approver accepts; `remove` narrows capability and is not approval-gated.
  `mcp.tool.call` also requires read/write mode. In read-only mode
  `mcp.server.list` works, and `tool.list` / `tool.desc` only serve the cache (or
  an already-running session) without spawning.
- **Environment**: children inherit only a minimal host environment (`PATH`,
  `HOME`, `USER`, `TMPDIR`, `LANG`, platform basics) and then the configured
  `env`, whose values are resolved against the shared credential resolver at
  spawn time (stdio env is fixed per process; restart/update to pick up a new
  secret). `env` values are never included in `mcp.server.list` or approval
  context (only key names are shown).
- **Progressive only**: remote tools never become individual bus extensions; the
  event surface stays the fixed `mcp.*` set above. `mcp.server.list` is also
  summarized in `worker.readme`.

## Tool routing

Routing is purely by `TargetWorkerID` on the event envelope. Tool names are bare
strings:

```
Event{Type: "read", TargetWorkerID: "ws-proj"}
  Payload: {"name": "read", "arguments": `{"path":"main.go"}`}
  → w.handlers["read"](ctx, {"path": "main.go"})
```

No prefix stripping. No string encoding of routing info in tool names.

## Bash progress and cancellation

Every tool call dispatch carries a cancellable context tracked by call id;
`request.cancel` cancels the matching in-flight call. The active-call record
keeps the original caller and trace, so even a cancel sent by the WebUI is
answered with a terminal `request.canceled` (`status: canceled`, optional
`result`/`error`) to the ORIGINAL caller (normally the reason worker). A call
parked on an approval is cancelled the same way; a cancel for no active call
replies `request.canceled` with `status: not_active` to the `caller_id` carried
in the cancel payload, when present. Tool calls inherit the worker's run
context, so stopping the worker also cancels background command goroutines.

For `bash`, the worker attaches a `wsbackend.WithOnUpdate` callback before
calling the handler. When the backend streams output, the callback accumulates
chunks and publishes one `request.progressed` event after a **3 second window
starting at the first chunk**; a later chunk starts a new window. The event is
directed to the caller with `RequestId = call id`, carries free-form `text`
(no structured progress fields, capped at 4KB), and is durable (not
`Transient`), so the meaningful process progress survives history replay and
WebUI pairing. A tail shorter than a full window is not sent separately because
the final `request.completed` result carries the complete bounded output.

## EmbeddedBackend

`EmbeddedBackend` is the built-in Backend implementation using Go standard library
for local filesystem and subprocess operations. It supports multiple mounted
directories: the first mount is the primary one (relative paths and the default
bash cwd resolve against it), and absolute paths are accepted when they fall
inside any mount.

```go
be := wsbackend.NewEmbeddedBackend([]string{"/path/to/project"})
ws := workspace.New(workspace.Config{
    ID:      "ws-proj",
    Bus:     bus,
    Backend: be,
    // The mount set and the approval role are configuration: a runtime
    // mount.add / mount.remove / approver.set writes them back to the worker's
    // declaration (params.mounts / params.approver).
    PatchConfig: onPatchConfig,
    // The mode and parked approvals ride the snapshot.
    OnDurableChange: onCheckpoint,
})
```

Path safety is enforced by `resolve()` — all paths are cleaned via
`filepath.Clean`, resolved absolutely, and checked against the mount
boundaries (symlink-aware).

## Runtime mount management

The worker exposes `mount.add` / `mount.list` / `mount.remove` extensions (same
pattern as the reason worker's provider events). `mount.add` takes
`{"path": "/abs/dir"}`, requires the directory to exist, and rejects
duplicates. On success the worker patches its declaration (`params.mounts`) and
only then reports success; a failed declaration write rolls the mount back.

The declaration is the mount set's single durable home. The state snapshot
deliberately carries no mount list: a second copy there used to override a
params edit on the next restore. Older snapshots still hold a `mounts` field;
the store migration moves it into the declaration and `Restore` ignores it.

## Boundary approval and read-only mode

`mount.add` is the runtime mount-update extension: requests from the
configured approver (default `user`, the app's user worker) apply directly; a request from any
other worker parks behind an elicitation — the worker sends `elicitation.request`
and only expands the boundary once `elicitation.response` accepts it, then
replies to the requester. Without a configured approver every request applies
directly.

The same approval pair covers tool escapes: when a tool path escapes every
mount and an approver is configured, the worker parks the call, sends
`elicitation.request`, and on accept mounts the path and re-dispatches the
call. Pending approvals travel in the worker's Snapshot.

An `elicitation.response` is accepted only from the responder it was sent to (or
the current approver, after a handover); a stray decision leaves the call
parked.

### Answering a request (self-describing by design)

The approver may be an automated worker, so the request carries everything
needed to answer it — no source reading, no out-of-band docs:

- **`elicitation.request` payload** — the two things the decision needs
  (`origin` = who triggered the operation, `action`, `path` = the directory the
  boundary must grow by) plus a `reply` block: the answer event
  (`elicitation.response`), the `target`, the `request_id`, a `payload_template`,
  what each verdict does (`approved_effect` / `denied_effect`) and a `hint`.
- **`elicitation.response` is a registered capability** — it is announced in
  `worker.ready` with `Parameters { request_id, approved, note? }` and a
  `Response { request_id, approved, resolved, mounted }`, so a reason worker
  sees it as a callable tool (e.g. `ws-proj__approval_decision`) whose
  description explains the verdict and its effects.

Two wire forms reach the same handler:

| Form | Payload | `RequestId` | Answered? |
|---|---|---|---|
| human UI worker (protocol reply) | `{approved, note}` | the approval request | no — nobody awaits it |
| automated approver (capability call) | `{request_id, approved, note?}` | the caller's own call id | yes — `request.completed/failed` for that call |

A capability call is always answered (unknown request, wrong sender, missing
`approved`), so an automated approver's tool call cannot hang; the parked
operation itself stays put until the real approver decides. On approval the
verdict names the mount (`mounted`) in the approver's reply, while the parked
call's own reply goes to the original caller.

### Handing the approver over (`approver.set`)

The approver is configuration (`Config.Approver`, which the app fills from the
spawn `approver` param) and can be reassigned at runtime with
`approver.set` `{"approver": "reason-auto", "reason"?: "…"}` — e.g. to a
reason worker that decides out-of-mount requests itself, so a human no longer
approves each one. The protocol does not change: the approver is just the
address `elicitation.request` is sent to.

- Once an approver is configured, **only that approver may reassign it**
  (delegation), so no worker can make itself approver and self-approve.
- With **no approver configured**, any worker may install one: an empty
  approver means `mount.add` applies directly and escapes fail, so installing
  a gate only narrows what callers can do.
- An empty `approver` clears the role (back to the no-approver semantics).
- Already-parked requests keep the approver they were sent to and stay
  decidable by it, so a handover does not strand a human-held request.
- The approver is **configuration**, like the mount set: `approver.set` writes
  `params.approver`, and the declaration is the only durable copy. The state
  snapshot carries no approver, so a params edit and a restart cannot disagree —
  and no stale id can outlive a worker rename.

`mode.set` switches between `readwrite` (default) and `readonly` at runtime.
Tools stay registered and listening in both modes — a write/edit/bash call
while read-only is answered with an explicit error. The mode is durable too.

## Custom Backend

Implement one or more interfaces to create a custom Backend:

```go
type MyBackend struct{}
func (b *MyBackend) Read(ctx context.Context, path string) (string, error) { ... }
func (b *MyBackend) Write(ctx context.Context, path, content string) error { ... }
// Only implement what you need — the Worker probes and registers accordingly.
```

## Files

| File | Responsibility |
|---|---|
| `worker.go` | WorkspaceWorker: bus protocol, route table, result formatting, Snapshot/Restore |
| `mounts.go` | mount.add / mount.list extensions + MountManager probing |
| `approval.go` | boundary-escape → elicitation.request flow (with the `reply` block), elicitation.response capability, parked-call resolution |
| `approver.go` | approver.set — runtime handover of the approval role |
| `mode.go` | mode.set (readwrite/readonly) extension |
| `tools.go` | tool handler assembly from backend interfaces |
| `skills.go` | `skills` tool: projects the backend's `SkillLister` as a capability, applies the mount selector and query filter, and summarizes skills in the readme |
| `mcp.go` | local stdio MCP servers: `params.mcp_servers` parsing, progressive `mcp.server.*` / `mcp.tool.*` extensions, approval-gated mutations, persistence, readme summary |
| `mcp_client.go` | one stdio MCP server behind the official go-sdk client: lazy spawn/connect, shared session, tool list/call, process/session cleanup |

## Design constraints

- **Backend is bus-unaware.** It does not import event or worker packages. It
  does not publish events or format results.
- **Tool names carry no routing info.** Routing is by TargetWorkerID on the
  envelope. Tool names are bare operation identifiers.
- **Worker formats results.** Backend returns raw data (`string`, `BashResult`,
  `[]string`). The Worker formats it into LLM-readable text.
- **Non-zero exit codes are results, not errors.** `bash` separates execution
  failure (binary not found) from exit code (process completed with non-zero
  status).
