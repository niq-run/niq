# host — worker lifecycle

`host` is the bus-facing worker that owns other workers' lifecycles. It handles
the protocol — validate a tool call, shape the reply — and forwards every
operation to two injected shared controllers: `worker.ManifestController` for
declarations and `worker.LifecycleController` for runtime lifecycle. It knows
nothing about how a type is built, where manifests live, or how a process is
launched: those are deployment implementations. Its only job is protocol
composition over declarations and lifecycle; the fleet roster deliberately
lives elsewhere.

## The shape

Seven tool events, each its own type, all replying `request.completed` /
`request.failed`:

| Tool | Does | Reply |
|---|---|---|
| `spawn` | create a worker and start it | `{worker_id, status:"created", type, placement}` |
| `suspend` | stop a running worker (in-process is snapshotted first) | `{worker_id, status:"suspended"}` |
| `resume` | start a declared worker (also the "start" verb) | `{worker_id, status:"running"}` |
| `restart` | rebuild from the declaration; persisted state survives | `{worker_id, status:"running"}` |
| `destroy` | stop it and remove declaration, state, connection, identity | `{worker_id, status:"destroyed"}` |
| `update` | edit the declaration only; nothing starts or stops | `{worker_id, status:"updated"}` |
| `archive` | move a worker in/out of the archived set (keeps its declaration) | `{worker_id, archived}` |

`worker.readme` and `worker.discover` are the generic `baseworker` protocol;
`readme.go` and `notes.go` supply the guide text and per-capability notes.

`spawn` distinguishes control fields from construction input, and lifts each
before `params` reaches a builder: `type`/`id` (identity), `placement` /
`command` / `cwd` (where and how it runs), `label` / `tags` / `description`
(display metadata), `publish` / `subscriptions` (a *seed* for the bus identity,
not the manifest), `ephemeral` and `accept_from` (identity scope). Only the
remaining `params` object is type-specific construction input. Anything left at
the top level is **rejected** with the offending keys named — a silently dropped
`prompt` (a reason worker reads `instruction`/`goal`) would look like a
successful spawn that initialised nothing. The reply's `worker_id` is the id
actually used; a builder may derive one (e.g. a workspace from its path).

Three placements decide who owns the lifecycle:

- **`in-process`** (default) — the host builds it and it runs in the host
  process; full lifecycle including snapshot.
- **`managed-process`** — the host launches `command` (argv, no shell) and
  supervises the OS process; `cwd` must exist, and each `params` key becomes a
  child environment variable.
- **`unmanaged-process`** — a third party dials the bus itself; the host only
  declares it and issues an identity, launching nothing.

```go
h := host.New(host.Config{ID: "host", Bus: ch, Manifest: manifests, Lifecycle: lifecycle})
// peer: event.New(host.TypeSpawn, "reason",
//     map[string]any{"type": "reason", "id": "analyst", "params": map[string]any{"goal": "..."}})
```

## Boundaries

- **No roster, no search.** Who is online and what each serves is the directory
  worker's job; host must not be misread as able to enumerate capabilities.
- **No ACL editing.** `worker.WorkerPatch` has no ACL fields and no ACL tool is
  registered: publish/subscribe grants are bus identity data owned by the
  control plane, edited outside the lifecycle world.
- **Nothing to do for unmanaged-process.** `suspend`/`restart` are refused by
  the backend for a worker the host does not run; `resume` only re-ensures
  identity.
- **Protected ids.** `destroy` and `archive` call `Protected` up front and
  refuse; `suspend`/`resume`/`restart` are forwarded, so any protected refusal
  comes from the backend.

## Place in the ladder

A `workers` product: it embeds `baseworker.BaseWorker`, gets `ID`/`Bus`/`Params`
and the two shared controllers injected via `Config`, and imports only `itfs` and
`kit`. Deployment forms provide different controller implementations behind the
same contracts, leaving host untouched. It is stateless (`Snapshot`/`Restore`
are no-ops — the controllers own recovered lifecycle state).

## Files

| File | Responsibility |
|---|---|
| `worker.go` | `HostWorker` + `Config`/`Manifest`/`Lifecycle`; protocol composition and the event loop (`watch`/`process`, including best-effort `request.cancel` logging) |
| `tools.go` | the seven tool event types, `registerExtensions`, the argument lifts (`liftDisplayMeta` / `liftPlacement` / `liftACL` / `takeParams`) and the per-tool handlers |
| `readme.go` | `worker.readme` registration and the `hostReadme` guide |
| `notes.go` | the per-capability notes rendered by `discover({cap:…})` (`spawn`, lifecycle verbs, `update`, `archive`) |
