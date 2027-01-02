# project/api — one project's data port and its bus half

`project/api` is the HTTP surface of a single project, plus the object that makes
the project visible on its own event bus. On the HTTP side it is a **data port**:
JSON and SSE for workers, events, approvals, uploads and programs, bound to a
loopback address by the assembly. It serves no SPA and performs no auth — the
gateway authenticates the operator and serves the bundle, then proxies here.

The other half is the bus handle in `bus.go`. The app holds the project's human
worker (`core/workers/user`, a `BaseWorker`), so one `*Server` serves HTTP to
the human and events to the bus: the worker faces the bus, the app faces the
human.

## Where it sits

```
browser ──► gateway (auth, SPA) ──proxy──► api.Server  (127.0.0.1)
                                                 │
                                                 │ SetWorker
                                                 ▼
                          user.Worker (a BaseWorker, type user)
                                                 │
                                                 ▼
                                            project event bus
```

The assembly constructs `api.New(...)` first; it then builds the user worker
(`webui.New`), hands it to the app with `SetWorker`, and starts it — the handle
is installed before the app binds and serves.

## Endpoint groups

Here `...` stands for `/api/workers/{id}`.

| group | routes |
|---|---|
| stream and history | `GET /api/stream` (SSE), `GET /api/events/before/{id}`, `GET /api/events/by-request/{requestId}` |
| input and abort | `POST /api/input`, `POST /api/abort` |
| uploads | `POST /api/upload` |
| worker read | `GET /api/workers`, `GET /api/archived` |
| worker ACL | `PUT .../allow` |
| worker lifecycle | `POST .../suspend`, `.../resume`, `.../start`, `.../stop`, `.../restart`, `DELETE /api/workers/{id}`, `POST .../archived` |
| worker declaration | `PUT .../meta`, `PUT .../params`, `POST /api/workers/create` |
| worker introspection | `GET`/`POST .../providers`, `.../provider`, `GET .../mounts`, `POST .../mounts/add`, `.../mounts/remove`, `POST .../event` |
| approvals | `GET /api/approvals`, `POST /api/approvals/{id}/decision` |
| programs | `GET /api/programs`, `{name}`, `{name}/content`, `PUT`, `DELETE` |
| context | `GET /api/context` |

The stream is a live tail: `FollowLive` advertises a watermark as the first
control event, heartbeats every 15 seconds, and history is paged separately
through `before`. The worker table comes from the assembly's `WorkerRosterController` read model
(identity, declaration, presence, last-active, generic activity JSON); `api`
adapts its entries to `WorkerView` and decodes generic activity into the
reason-specific typed field. Programs degrade to an empty list when the
program worker is absent; provider and mount calls report the worker offline.

## The bus half

`SetWorker` installs the worker's `UserWorker` (the `BaseWorker` itself);
`busHandler` returns an actionable error while it is missing, so reads keep
working and writes do not silently no-op. Everything the human says goes through
that one handle: `sendInput` publishes `worker.input`, `sendEvent` publishes a
declared event and returns its request id, and `sendApprovalDecision` forwards a
verdict through the worker's `baseworker.Inbox`. Approvals are owned — and
persisted — by the user worker; the server is a thin view.

Not every write is a bus event, and the split is deliberate:

| write | path |
|---|---|
| lifecycle and declaration (start/stop/restart, suspend/resume, destroy, archive, spawn, meta, params) | a request to the host worker, correlated by trace id |
| ACL (`PUT .../allow`) | a direct call to the bus identity control plane |
| human input, arbitrary events, approval decisions | the installed `UserWorker` (the user worker) |
| reads (stream, history, worker table) | the app's own `EventLog`, registry and catalog |

## Files

| File | Responsibility |
|---|---|
| `server.go` | `Server`, `New` and the full route table, bind/serve, upload-directory resolution, SSE, every handler group, the `ContextInfo`/`WorkerView`/`ProgramSummary` shapes, and `cors`. |
| `bus.go` | The bus half: `UserWorker`, `SetWorker`, the human's writes (`sendInput`, `sendEvent`), and approval-inbox access (`inbox`, `approvals`, `sendApprovalDecision`). |
| `server_test.go` | Routing and IO: ephemeral bind, ACL through bus control, context mode, program list/parse, upload persistence, input target rules, worker-table merge, lifecycle via host, create/duplicate conflicts, params and meta. |

## Invariants

- **Loopback, no auth, no SPA.** The caller binds a loopback address; the gateway
  owns authentication and the bundle.
- **Core only.** Nothing here imports another `app/standalone` package or knows
  `store`, `worker` or `launcher` types.
- **One write path for the human.** Every human write goes through the installed
  `UserWorker`; a missing handle is an error, never a silent drop.
- **Lifecycle is the host's.** No handler here acts on a worker directly; it asks
  the host worker, which owns the declaration, the state and the lock.
- **ACL is not lifecycle.** Grants are written to the bus identity control plane,
  the one durable owner of who may say what.
- **Nothing is persisted here.** Approvals belong to the user worker and
  programs to the program worker; the server holds no state of its own.
