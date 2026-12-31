# Standalone architecture

**English** · [简体中文](standalone.zh-CN.md)

> Status: as-built (2026-12-30). Covers `app/standalone/`.
>
> This document describes how the single-machine deployment form assembles core contracts and mechanisms.
> Shared core parts are in [core.md](../core.md); the distributed form is in [distributed.md](../distributed.md); gateway internals are in [gateway.md](gateway.md).

---

## 1. Role

Standalone is niq's single-machine deployment form:

- one project instance per process;
- each process can run multiple in-process workers and manage local OS child processes or external workers;
- local JSON/disk files store manifests, identities, worker state, and events;
- WebUI/CLI interact with a project instance through the local HTTP API;
- all workers still collaborate only through the bus protocol; the form only handles assembly and lifecycle.

---

## 2. Overall architecture

The diagram shows **module responsibilities and runtime relationships**, with the **assembly layer** and the
**worker runtime layer** explicitly separated:

- **Assembly layer** (blue): standalone-specific entry points, control plane, type registry/builders, identity, and process supervision; it wires core modules into a runnable project process.
- **Worker runtime layer** (green): core-reused bus, transport, inbox, lifecycle management, and worker execution bodies; it cares only about routing, delivering, and executing events.
- **Surroundings**: gateway (the single HTTP entry: control APIs, auth/tokens, UI mount, and project proxying), external participants, and local disk.

Arrows represent runtime calls, event flow, or data flow — not Go interface dependencies. `project.runAssembly` is
the composition root: at startup it opens stores, creates and wires modules in both layers, registers built-in types,
and recovers active workers.

```mermaid
flowchart TB
  classDef external fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef standalone fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef core fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef storage fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph EXT["External participants / host boundary"]
    human["Drive interaction and observe results<br/>User · CLI · WebUI"]
    third["Provide external capability over the HTTP bus<br/>Third-party / unmanaged worker"]
    child["Run an external worker in its own process<br/>managed-process child (npx / codex / pi ...)"]
    llm["Provide model inference<br/>LLM provider"]
  end

  subgraph GW["gateway process (single-machine HTTP control plane)"]
    gateway["Provide the single HTTP entry, control APIs and inbound auth<br/>gateway: projects · templates · providers · context<br/>Basic Auth / API tokens / sessions · gateway/auth (client.json / worker.json)<br/>worker credential auth · UI mount · /p/{id}/ proxy"]
    launcher["Manage project instance processes and run state<br/>launcher: list / start / stop / restart (durable port in project.json)"]
  end

  subgraph ASM["Project process · Assembly layer (standalone-specific)"]
    api["Expose the project HTTP / SSE data port<br/>project/api.Server"]

    subgraph CP["worker.ControlPlane (control plane + CreateWorker creation transaction)"]
      manifest["Manage worker declarations: read/write / validate / archive<br/>manifestController"]
      lifecycle["Manage worker runtime instances and control actions<br/>lifecycleController: dispatch start / stop / suspend / resume by placement"]
      local["Hold shared control-plane dependencies and locks<br/>localState: shared dependencies · per-id locks · builtin roster"]
    end

    builtin["Build workers by type and inject capabilities<br/>builtin.Registry + Builders (mailbox / credential resolver / hooks)"]
    identity["Manage worker identity / ACL and runtime projection<br/>busidentity.Controller (identity + ACL only)"]
    process["Supervise local worker child processes<br/>worker/process.Supervisor: spawn · supervise · restart"]
  end

  subgraph RT["Project process · Worker runtime layer (core reused)"]
    eventbus["Route events and enforce subscription / ACL checks<br/>eventbus.Engine"]
    transport["Connect workers and transport events<br/>transport: in-process channel · HTTP / SSE bus"]
    lifecycleMgr["Manage local in-process instance lifecycle<br/>core/runtime/lifecycle: connect · build · start · snapshot"]
    inbox["Buffer events per activation and control delivery acknowledgment<br/>mailbox + baseworker Inbox: bounded FIFO · window 1 · Ack"]
    host["Handle worker declaration / lifecycle protocol requests<br/>host worker (core/workers/host)"]
    userw["Bridge human input and approvals onto the bus<br/>user worker (core/workers/user)"]
    workers["Provide built-in domain capabilities<br/>Other core/workers/*: directory · history · timer · program<br/>reason · workspace · mcp · niq · credential ..."]
  end

  subgraph STORE["Local disk"]
    hostDisk[("Persist gateway-managed host configuration<br/>niq home: templates · provider config · gateway/auth (client.json · worker.json)")]
    disk[("Persist project instance runtime state<br/>project directory: project.json · workers.json · identities.json<br/>state/ · events.db")]
  end

  human -->|"HTTP / SSE · /login · /p/{id}/..."| gateway
  gateway -->|"project operations: list / create / link / start / stop / restart"| launcher
  gateway -->|"/p/{id}/api/* reverse proxy (per-request port · unbuffered SSE)"| api
  gateway -->|"templates / provider config / gateway/auth"| hostDisk
  launcher -->|"read/write project.json / durable port"| disk
  launcher -->|"exec / stop / restart project process"| api

  api -->|"human input / events / approvals"| userw
  api -->|"worker control / declaration requests"| host
  api -->|"ACL edits"| identity
  api -->|"read events / history"| eventbus
  api -->|"read worker declarations / state"| manifest
  eventbus -->|"live SSE events"| api

  userw -->|"publish events"| transport
  host -->|"declaration operations (via ControlPlane)"| manifest
  host -->|"lifecycle operations (via ControlPlane)"| lifecycle
  manifest -.->|"shared dependencies / locks"| local
  lifecycle -.->|"shared dependencies / locks"| local
  manifest -->|"persist"| disk
  identity -->|"persist"| disk
  identity -->|"identity / ACL projection"| eventbus

  lifecycle -->|"read declaration"| manifest
  lifecycle -->|"in-process: hand to lifecycle manager"| lifecycleMgr
  lifecycleMgr -->|"Builder: connect / build / start"| builtin
  lifecycle -->|"managed-process: hand to supervisor"| process
  lifecycle -->|"managed/unmanaged-process: ensure identity"| identity
  builtin -->|"build worker"| workers
  builtin -->|"inject MailboxOpener"| inbox
  process -->|"spawn / supervise"| child

  eventbus <-->|"route / deliver"| transport
  transport -->|"deliver into activation inbox"| inbox
  inbox -->|"dispatch / Ack"| workers
  inbox -->|"dispatch / Ack"| host
  inbox -->|"dispatch / Ack"| userw
  workers -->|"Send / Broadcast"| transport
  workers -->|"LLM / tool calls"| llm
  child <-->|"loopback HTTP / SSE bus (trusted)"| transport
  third <-->|"HTTP / SSE via gateway worker auth"| gateway
  gateway -->|"/p/{id}/bus/* reverse proxy"| transport

  class human,third,child,llm external
  class gateway,launcher,api,manifest,lifecycle,local,builtin,identity,process standalone
  class eventbus,transport,lifecycleMgr,inbox,host,userw,workers core
  class hostDisk,disk storage
```

### Module responsibilities

| Module | Layer | Responsibility |
|---|---|---|
| `project.runAssembly` | Assembly (composition root) | Open project stores, create and wire modules in both layers, register built-in types, recover active workers |
| `gateway` | Surrounding edge (single HTTP entry) | UI static asset mounting; control APIs (projects / templates / providers / context); inbound auth: client Basic Auth / tokens / login sessions (loopback bypass) and worker credential auth; `/p/{id}/` proxies project `/api/*` and `/p/{id}/bus/*` (worker auth + trusted upstream header); startup template seeding/migration and port-conflict detection |
| `gateway/auth` | Gateway credential module | Owns `client.json` (kind `basic` / `token`) and `worker.json` (project-scoped worker credentials): issue, verify, rotate, revoke, digest storage; closes matching worker sessions on revoke; internal loopback API for local project processes |
| `launcher` | Assembly (control plane) | Project instance list / start / stop / restart; probe and switch via durable port in `project.json`; keeps no parent/child table |
| `project/api.Server` | Assembly (entry) | Project HTTP / SSE data port: read events and worker views; write input, events, approvals, ACLs, and worker control requests |
| `worker.ControlPlane` | Assembly | Worker control plane: `manifestController` owns declarations, `lifecycleController` owns running instances, `localState` provides shared dependencies and locks |
| `builtin.Registry + Builders` | Assembly | Type table and constructors: build workers by type and inject mailbox, outbound credential resolver, activity/durable hooks |
| `busidentity.Controller` | Assembly | Identity and permissions: persist identities/ACLs and project runtime identities into eventbus; no credentials |
| `worker/process.Supervisor` | Assembly | Local OS child-process lifecycle: spawn, supervise, backoff restart, stop |
| `core/runtime/lifecycle` | Worker runtime | Local in-process instance management: connect, build, start, snapshot, restore |
| `eventbus.Engine` | Worker runtime | Bus data plane: routing, subscription matching, ACL checks, reply/undelivered handling, event log |
| `transport` | Worker runtime | Worker connection layer: in-process channel and HTTP/SSE bus |
| `mailbox + baseworker Inbox` | Worker runtime | Per-activation inbox: bounded FIFO, window 1, expiry filtering, full-queue rejection, Ack advancement |
| `host worker` / `user worker` | Worker runtime (built-in / app-hosted) | Control protocol entry / human-voice handle; both are workers on the bus |
| Other `core/workers/*` | Worker runtime | Built-in finished workers: directory, history, timer, program, reason, workspace, mcp, niq, credential, etc. |
| `niq home` | Persistence | Templates, provider config, and auth/token stores managed by gateway |
| Project directory | Persistence | Project instance state: `project.json`, declarations, identities, snapshots, events |

### Main runtime paths

1. **Human input**: user → gateway → project API → user worker → transport / eventbus → target worker's mailbox → handler.
2. **Declaration and lifecycle control**: project API → host worker → manifestController / lifecycleController; controllers
   persist declarations, or hand in-process work to `core/runtime/lifecycle` + builder, managed-process to the supervisor,
   and register unmanaged identity.
3. **Worker send/receive**: workers send events through transport to eventbus; after routing, eventbus delivers through
   transport into the target activation's mailbox, and the Inbox dispatches and calls `Ack(seq)` when done.
4. **External workers**: managed-process children are spawned and supervised by the supervisor and connect to transport
   over the HTTP bus; third-party/unmanaged workers dial into the HTTP bus themselves.
5. **Startup and recovery**: `runAssembly` opens stores, creates modules in both layers, registers built-in types, then
   recovers workers from active manifests.

## 3. Assembly layer

### 3.1 Process entry and project instance

- `app/publish/cmd` is the thin CLI entry; `cli.Main` dispatches user commands and the private `__project-run` child command.
- `launcher` starts/stops project processes using the durable port in each project's `project.json`; it keeps no parent/child tracking table and probes the port to decide whether an instance is running.
- Each project instance process runs `runAssembly` (`app/standalone/project/run.go`):
  1. open the identity store, manifest store, event store, and state store;
  2. create the local `busidentity.Controller` and project durable identities;
  3. create `eventbus.Engine` and transports (in-process listener plus optional HTTP bus);
  4. create `ControlPlane` and local controllers;
  5. register built-in types and direct builtins;
  6. recover workers for active manifests and mount app-hosted user/credential workers;
  7. start the HTTP bus and WebUI API server according to configuration.

### 3.2 ControlPlane and local controllers

```text
ControlPlane
 ├── localState（shared dependencies and low-level state）
 ├── manifestCtl  *manifestController   → coreworker.ManifestController
 └── lifecycleCtl *lifecycleController  → coreworker.LifecycleController

ControlPlane.CreateWorker(ctx, manifest, opts) → coreworker.WorkerCreator (method on ControlPlane, not a separate controller)
```

- `localState`: holds manager / supervisor / manifest store / identity table / bus control /
  gateway credential manager / engine / secrets / log, plus per-worker locks, protected set,
  built-in roster, ephemeral markers, and low-level helpers.
- `manifestController`: implements the pure declaration plane `Get/List/Create/Update/Archive/Delete/Protected`.
  - `Create` only validates and writes a declaration — no bus identity, credentials, or activation;
  - `Update` validates metadata/params and checks `Subscribe ⊆ SubscribeAllow`;
  - `Archive` only changes archive membership and clears the live runtime projection on archive.
- `lifecycleController`: implements the runtime plane `EnsureActive/Deactivate/Suspend/Resume/Restart/Checkpoint/Destroy`,
  dispatching by placement to the instance manager, process supervisor, or external-worker semantics.
- `ControlPlane.CreateWorker` (defined in `controlplane.go`) is the single create transaction:
  resolve/validate manifest → seed bus identity through the identity module (`SeedIdentity` with type/placement defaults + `CreateOptions.Identity`) → write manifest → activate → compensate on failure (delete manifest / unregister identity). `Ephemeral` skips the manifest and durable identity and registers only a temporary runtime identity; its credential is issued by `gateway/auth`. It is a method on `ControlPlane`, not a separate controller abstraction.
- The controllers share only `localState` dependencies and low-level state; there is no combined backend facade. Host worker calls `Creator.CreateWorker` (implemented by `ControlPlane`) instead of composing controllers.

### 3.3 Identity, ACL, and inbound auth boundary

- **Boundary**: inbound authentication belongs to `gateway`, the single external entry:
  - client auth: Basic Auth, tokens (`kind=token`), login sessions/cookies;
  - worker auth: project-scoped worker credentials in `worker.json`, verified at `/p/{id}/bus/*`;
  - local project processes use loopback-trusted internal control APIs (no service credential);
  - the project bus is loopback-only and accepts a gateway-injected worker identity header.
- `identity` (`busidentity.Controller` + `identity.Store`) owns worker identity, type/remote flags, and publish/subscribe/accept-from ACL:
  - durable identity and ACL live in `identity.Store` (`identities.json`);
  - every change is persisted first, then projected into the runtime `eventbus.IdentityTable`;
  - `lookup` returns a public `Identity` without credentials.
- `IdentitySeed` (`PublishAllow` / `SubscribeAllow` / `AcceptFrom`) lives in `core/itfs/bus` and is creation-only input in `CreateOptions`.
- `busidentity.Controller.SeedIdentity` is the bus ACL initializer: it resolves type defaults + explicit seed,
  fills only nil grants, preserves an existing durable ACL (including explicit deny-all), and re-projects the identity.
  Creation and recovery call it; connect closures only call `ProjectIdentity` to re-apply existing durable grants.
- `gateway/auth` (`app/standalone/gateway/auth`) owns both credential files and the lifecycle:
  - `client.json`: `kind=basic` (operator) and `kind=token` (global API token), digests only for tokens;
  - `worker.json`: every record binds `project_id + worker_id`, stores only a SHA-256 digest, supports rotation/revocation, and ephemeral records stay in memory;
  - revocation closes matching active worker streams; local `worker.gone` revokes ephemeral credentials.
- `busidentity.Controller` stores no credentials; `httptrans.NewTrustedServer` is used for the loopback project bus and does not verify worker tokens.
- `TokenSigner` remains only for non-standalone transports/tests; standalone project processes no longer mint or verify bus tokens.
- `RefreshIdentity` is used for code-declared builtins (host/directory/user/credential, etc.) whose ACL is code-owned;
  ordinary declared workers go through `SeedIdentity` at creation/recovery, preserving user ACL edits in the identity store.

---

## 4. Worker types and placement

### 4.1 Type registry and construction

- `builtin.Registry` is the type table: each type registers a builder, parameter contract, validation function, and its explicit default `IdentitySeed` (consumed by the identity module, not by connect closures).
- `BuildContext` gives assembly dependencies to builders:
  - `Bus corebus.IdentityController`
  - `Manifest coreworker.ManifestController`
  - `Lifecycle coreworker.LifecycleController`
  - `Creator coreworker.WorkerCreator`
  - `Manager *lifecycle.Controller`
  - provider binding, program directory, event store, credential and secret stores, state snapshot reader, etc.
- `builtin.inject` injects common capabilities after construction: outbound credential resolver, activity hook, durable hook,
  and the **MailboxOpener** (the real `core/runtime/mailbox` factory).
- `builtin.NewConfigPatcher` maps a worker's flat patch to `WorkerPatch`:
  - `label` / `tags` / `description` → declaration fields
  - `subscribe` → `WorkerPatch.Subscribe` (then ACL-validated through `ManifestController.Update`)
  - other keys → `Params` merge

### 4.2 Placement

| Placement | Where it runs | Lifecycle | Notes |
|---|---|---|---|
| `in-process` | current project process | `core/runtime/lifecycle.Controller` + mailbox | Built by the type builder; supports snapshot/suspend/resume/restart |
| `managed-process` | local OS child process | `worker/process.Supervisor` | Started from `command/cwd/params`; connects to the project loopback bus without a worker credential |
| `unmanaged-process` | external process/service | Declaration identity + gateway worker credential | Third parties dial into the HTTP bus through gateway `/p/{id}/bus/*`; ephemeral is a one-off temporary worker with an in-memory gateway credential |

All three placements are dispatched by standalone's `lifecycleController`;
core workers are unaware of placement.

### 4.3 Startup and receive path

1. `EnsureActive` reads the manifest and starts according to placement:
   - in-process: `lifecycle.Manager` calls `Builder` to get a `SpawnSpec`, connects to create a channel, builds the worker, and starts it;
   - managed/unmanaged: ensure identity, then start a child process or wait for an external connection; unmanaged credentials are issued by `gateway/auth` when declared.
2. The worker's `Start` establishes the mailbox for this activation through `BaseWorker.OpenInbox(ctx)`:
   - the `MailboxOpener` injected by `builtin` creates a `core/runtime/mailbox`;
   - the mailbox wraps the receive side of the same `WorkerSideChannel`;
   - the worker calls `Ack(seq)` after its handler completes, with window size 1.
3. Events emitted by a worker go through `WorkerSideChannel` → `eventbus.Engine` routing/ACL checks →
   the target worker's mailbox.
4. `PatchConfig` / `Subscribe` goes back through `ConfigPatcher` to `ManifestController.Update`,
   so the control plane validates and persists uniformly; a failure does not change the worker's locally successful state.

### 4.4 Direct builtins and app-hosted workers

- Direct builtins (host/directory/history/timer/program) are injected by assembly code, do not write manifests,
  and do not expose spawn parameters; their identity/ACL is declared in code and refreshed at startup.
- App-hosted workers:
  - `credential`: joins the bus directly and handles secret/credential events;
  - `user`: represents the human voice of WebUI/CLI and receives `worker.input`, etc.;
  - their lifecycle is managed directly by the assembly; `ControlPlane` only registers them as read-only/protected builtins.

---

## 5. Local storage and directories

All state for a project instance lives in the project directory (`~/.niq/projects/<id>/`):

| File/directory | Owner | Contents |
|---|---|---|
| `project.json` | project/store | Project id, durable port, etc. |
| `workers.json` / `workers.archived.json` | manifest store | Active/archived worker declarations |
| `identities.json` | identity store | Durable identity + ACL only (legacy credential fields are dropped, not migrated) |
| `workers/<id>/...` | state store | Worker snapshots and state records |
| `events.db` (optional) | event store | Event history; in-memory when not configured |
| `logs/` | logging | Project runtime logs |

`store` owns paths and layout; `migrate` owns legacy schema/field migration; core knows none of these paths.

Gateway credentials live outside project directories under `<niq home>/gateway/auth/`: `client.json` (basic + token) and `worker.json` (project-scoped worker credentials). Legacy `gateway/host/auth.json` + `tokens.json` and old per-project worker credentials are not migrated; they must be re-issued/reconfigured.

---

## 6. API, WebUI, and gateway

- `api.Server` (`app/standalone/project/api`) serves this project's WebUI/API:
  - `/api/input` publishes `worker.input` through the user worker;
  - `/api/workers` reads the manifest/lifecycle view;
  - `/api/events/...` reads events;
  - `/api/workers/{id}/...` goes through the host worker/lifecycle control;
  - SSE `/api/stream` pushes live events.
- Gateway (`app/standalone/gateway`) is the single HTTP entry:
  - UI mounting: serves the embedded SPA/static assets by the longest `UIMount` prefix; `/api/context` reports control mode;
  - control APIs: `/api/projects` (list, directory picker, link, create/start, stop, restart, template preview),
    `/api/templates` (CRUD, zip import, preview), `/api/providers` (read/write provider config);
  - auth and sessions: `gateway/auth` owns `client.json` (`kind=basic` / `kind=token`, token digests, revocable/rotatable) and `worker.json` (project-scoped worker credentials); `/login` and HttpOnly cookies; loopback control APIs are trusted;
  - `/p/{id}/bus/*`: gateway verifies the worker credential, injects trusted `X-Niq-Worker-ID`, and proxies to the project loopback bus; revocation closes matching streams;
  - `/p/{id}/` proxy: proxies only project `/api/*` (preserves query, `X-Forwarded-*`, unbuffered SSE, resolves port per request);
    other paths always fall back to the embedded project UI, so even a stopped project renders its shell with a start button;
  - seeds built-in templates and runs a one-time compatibility migration at startup, detects port conflicts; delegates project process operations to `launcher` and never runs a project in the gateway process.
- CLI/TUI/WebUI all connect through the HTTP contract exposed by the gateway and do not depend directly on project internal packages.

---

## 7. Concurrency, recovery, and failure boundaries

- **Serialized per worker id**: manifest and lifecycle operations share per-id locks to avoid create/destroy/archive races.
- **Snapshot and restore**: in-process worker `Snapshot/Restore` is managed by `core/runtime/lifecycle`;
  `SnapshotAll` persists on shutdown; lazy-restore workers load snapshots only on first need.
- **Process recovery**: `managed-process` restarts with backoff under the supervisor;
  for `unmanaged-process`, `worker.gone` clears the runtime projection; an ephemeral worker's gateway credential is revoked at the same time.
- **Failure isolation**: worker offline or call failure only appears as a failed request or `worker.gone` and does not affect other workers.
- **Mailbox backpressure**: the per-activation queue isolates slow workers from the bus;
  when full, new events are dropped and requests receive `request.rejected`, preventing unbounded memory growth.

---

## 8. Extension points

| Extension point | Implementation | Purpose |
|---|---|---|
| `ManifestStore` | `store` / in-memory test implementation | Declaration persistence |
| `lifecycle.WorkerStore` | `store.State` | Runtime state/snapshots |
| `corebus.IdentityController` | `busidentity.Controller` | Identity, ACL only; worker credential auth lives in `gateway/auth` |
| `coreworker.ConfigPatcher` | `builtin.NewConfigPatcher` | Worker self-service declaration update |
| `baseworker.MailboxOpener` | `builtin.MailboxOpener` | Inject the real mailbox |
| `coreworker.Directory` | Standalone uses local state/roster directly; distributed uses an HTTP directory | Location/activation |
| `process.Supervisor` | `worker/process` | managed-process lifecycle |

---

## 9. Boundary with distributed

Standalone and distributed share `core/`: contracts, mailbox, baseworker, worker implementations, eventbus, and transport.
They differ only in assembly:

- standalone uses local `manifestController` / `lifecycleController` / `busidentity.Controller` and disk stores;
- distributed uses manifest service, bus-identity service, worker-directory, and worker-runtime,
  composing owner leases and remote runtime activation through the distributed `LifecycleController` adapter.

Any change to a core mechanism should first confirm it does not leak deployment assumptions;
any standalone-specific logic stays in `app/standalone`.
