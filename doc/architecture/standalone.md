# Standalone architecture

**English** · [简体中文](standalone.zh-CN.md)

> Status: as-built (2026-12-30). Covers `app/standalone/`.
>
> This document describes how the single-machine deployment form assembles core contracts and mechanisms.
> Shared core parts are in [core.md](core.md); the distributed form is in [distributed.md](distributed.md).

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

The diagram shows **real module responsibilities and runtime relationships**: **blue** is standalone-assembled
modules, **green** is reused core modules, **grey** is external participants, and **orange** is project disk.
Arrows represent runtime calls, event flow, or data flow — not Go interface dependencies. Inside the project
process, `project.runAssembly` is the composition root that creates and wires modules and performs initial recovery.

```mermaid
flowchart TB
  classDef external fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef standalone fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef core fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef storage fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph EXT["External participants / host boundary"]
    human["User · CLI · WebUI"]
    third["Third-party / unmanaged worker"]
    child["managed-process child<br/>npx / codex / pi ..."]
    llm["LLM provider"]
  end

  subgraph GW["gateway process (single-machine control plane)"]
    gateway["gateway<br/>project registry · auth · static assets · reverse proxy"]
  end

  subgraph PROJ["Project process (one per project; assembled by project.runAssembly)"]
    api["project/api.Server<br/>project HTTP / SSE data port"]
    userw["user worker<br/>bus handle for the human voice"]
    host["host worker<br/>worker declaration / lifecycle protocol entry"]

    subgraph CP["worker.ControlPlane (worker control plane)"]
      manifest["manifestController<br/>declaration read/write · validation · archive"]
      lifecycle["lifecycleController<br/>dispatch by placement: start / stop / suspend / resume"]
      local["localState<br/>shared dependencies · per-id locks · builtin roster"]
    end

    builtin["builtin.Registry + Builders<br/>build workers by type · inject mailbox / credentials / hooks"]
    identity["busidentity.Controller<br/>identity · ACL · credentials · runtime projection"]
    process["worker/process.Supervisor<br/>managed-process spawn · supervise · restart"]
    eventbus["eventbus.Engine<br/>routing · subscription matching · ACL · event log"]
    transport["transport<br/>in-process channel · HTTP / SSE bus"]
    inbox["mailbox + baseworker Inbox<br/>per activation: bounded FIFO · window=1 · Ack"]
    workers["core/workers/*<br/>directory · history · timer · program<br/>reason · workspace · mcp · niq · credential ..."]
  end

  subgraph STORE["Project disk"]
    disk[("workers.json · identities.json<br/>state/ · events.db · root_secret")]
  end

  human -->|"HTTP / SSE"| gateway
  gateway -->|"reverse proxy to project port"| api

  api -->|"human input / events / approvals"| userw
  api -->|"worker control / declaration requests"| host
  api -->|"ACL edits"| identity
  api -->|"read events / history"| eventbus
  api -->|"read worker declarations / state"| manifest
  eventbus -->|"live SSE events"| api

  userw -->|"publish events"| transport
  host -->|"declaration operations"| manifest
  host -->|"lifecycle operations"| lifecycle
  manifest -.->|"shared dependencies / locks"| local
  lifecycle -.->|"shared dependencies / locks"| local
  manifest -->|"persist"| disk
  identity -->|"persist"| disk
  identity -->|"identity / ACL projection"| eventbus

  lifecycle -->|"read declaration"| manifest
  lifecycle -->|"in-process: build and start"| builtin
  lifecycle -->|"managed-process: hand to supervisor"| process
  lifecycle -->|"unmanaged-process: register identity / credential"| identity
  builtin -->|"build worker"| workers
  builtin -->|"inject MailboxOpener"| inbox
  process -->|"spawn / supervise"| child

  eventbus <-->|"route / deliver"| transport
  transport -->|"deliver into activation inbox"| inbox
  inbox -->|"dispatch / Ack"| workers
  workers -->|"Send / Broadcast"| transport
  workers -->|"LLM / tool calls"| llm
  child <-->|"HTTP / SSE bus"| transport
  third <-->|"HTTP / SSE bus"| transport

  class human,third,child,llm external
  class gateway,api,userw,host,manifest,lifecycle,local,builtin,identity,process standalone
  class eventbus,transport,inbox,workers core
  class disk storage
```

### Module responsibilities

| Module | Responsibility |
|---|---|
| `project.runAssembly` | Composition root: open project stores, create and wire modules, register built-in types, recover active workers |
| `gateway` | Single-machine control plane: project list, auth, static assets, reverse proxy to project ports |
| `project/api.Server` | Project HTTP / SSE data port: read events and worker views; write human input, events, approvals, ACLs, and worker control requests |
| `user worker` | Bus handle for the human voice: publish input, events, and approval decisions onto the bus |
| `host worker` | Worker declaration and lifecycle protocol entry: turn control requests into manifest / lifecycle operations |
| `worker.ControlPlane` | Worker control plane: `manifestController` owns declarations, `lifecycleController` owns running instances, `localState` provides shared dependencies and locks |
| `builtin.Registry + Builders` | Type table and constructors: build workers by type and inject mailbox, credentials, activity/durable hooks |
| `busidentity.Controller` | Identity and permissions: persist identities/ACLs/credentials and project runtime identities into eventbus |
| `worker/process.Supervisor` | Local OS child-process lifecycle: spawn, supervise, backoff restart, stop |
| `eventbus.Engine` | Bus data plane: routing, subscription matching, ACL checks, reply/undelivered handling, event log |
| `transport` | Worker connection layer: in-process channel and HTTP/SSE bus |
| `mailbox + baseworker Inbox` | Per-activation inbox: bounded FIFO, window 1, expiry filtering, full-queue rejection, Ack advancement |
| `core/workers/*` | Built-in finished workers: directory, history, timer, program, reason, workspace, mcp, niq, credential, etc. |
| Project disk | All standalone durable state: declarations, identities, snapshots, events, signing root secret |

### Main runtime paths

1. **Human input**: user → gateway → project API → user worker → eventbus → target worker's mailbox → handler.
2. **Declaration and lifecycle control**: project API → host worker → manifestController / lifecycleController →
   persist declaration, or start/stop/suspend/resume workers through builder / supervisor / identity.
3. **Worker send/receive**: workers send events through transport to eventbus; after routing, eventbus delivers through
   transport into the target activation's mailbox, and the Inbox dispatches and calls `Ack(seq)` when done.
4. **External workers**: managed-process children are spawned and supervised by the supervisor and connect to transport
   over the HTTP bus; third-party/unmanaged workers dial into the HTTP bus themselves.
5. **Startup and recovery**: `runAssembly` opens stores, creates modules, registers built-in types, then recovers workers from active manifests.

## 3. Assembly layer

### 3.1 Process entry and project instance

- `app/publish/cmd` is the thin CLI entry; `cli.Main` dispatches user commands and the private `__project-run` child command.
- `launcher` starts/stops project processes using the durable port in each project's `project.json`; it keeps no parent/child tracking table and probes the port to decide whether an instance is running.
- Each project instance process runs `runAssembly` (`app/standalone/project/run.go`):
  1. open the project secret, identity store, manifest store, event store, and state store;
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
```

- `localState`: holds manager / supervisor / manifest store / identity table / bus control /
  token signer / engine / secrets / log, plus per-worker locks, protected set,
  built-in roster, ephemeral markers, and low-level helpers.
- `manifestController`: implements the declaration plane `Get/List/Create/Update/Archive/Delete/Protected`.
  - `Create` only writes a manifest (except ephemeral: no manifest is written; only a temporary identity/credential is registered);
  - `Update` validates metadata/params and checks `Subscribe ⊆ SubscribeAllow`;
  - `Archive` only changes archive membership and clears the live runtime projection on archive.
- `lifecycleController`: implements the runtime plane `EnsureActive/Deactivate/Suspend/Resume/Restart/Checkpoint/Destroy`,
  dispatching by placement to the instance manager, process supervisor, or external-worker semantics.
- The two controllers share only `localState` dependencies and low-level state; there is no `workerHostBackend`-style unified facade.

### 3.3 Identity and credentials

- `busidentity.Controller` implements `corebus.IdentityController`:
  - durable identity and private credentials live together in `identity.Store` (`identities.json`);
  - every change is persisted first, then projected into the runtime `eventbus.IdentityTable`;
  - `lookup` returns a public `Identity` without credentials;
  - ephemeral worker credentials live only in memory and are revoked/cleaned on `worker.gone`.
- `TokenSigner` uses the project root secret to issue tokens for managed-process / unmanaged / ephemeral workers.
- `RefreshIdentity` is used for code-declared builtins (host/directory/user/credential, etc.);
  ordinary declared workers go through `EnsureIdentity`, preserving user ACL edits in the identity store.

---

## 4. Worker types and placement

### 4.1 Type registry and construction

- `builtin.Registry` is the type table: each type registers a builder, parameter contract, and validation function.
- `BuildContext` gives assembly dependencies to builders:
  - `Bus corebus.IdentityController`
  - `Manifest coreworker.ManifestController`
  - `Lifecycle coreworker.LifecycleController`
  - `Manager *lifecycle.Controller`
  - provider binding, program directory, event store, credential and secret stores, state snapshot reader, etc.
- `builtin.inject` injects common capabilities after construction: credentials, activity hook, durable hook,
  and the **MailboxOpener** (the real `core/runtime/mailbox` factory).
- `builtin.NewConfigPatcher` maps a worker's flat patch to `WorkerPatch`:
  - `label` / `tags` / `description` → declaration fields
  - `subscribe` → `WorkerPatch.Subscribe` (then ACL-validated through `ManifestController.Update`)
  - other keys → `Params` merge

### 4.2 Placement

| Placement | Where it runs | Lifecycle | Notes |
|---|---|---|---|
| `in-process` | current project process | `core/runtime/lifecycle.Controller` + mailbox | Built by the type builder; supports snapshot/suspend/resume/restart |
| `managed-process` | local OS child process | `worker/process.Supervisor` | Started from `command/cwd/params`; a fresh token is issued per start and never persisted |
| `unmanaged-process` | external process/service | Declaration identity + credential only | Third parties dial into the HTTP bus themselves; ephemeral is a one-off temporary worker |

All three placements are dispatched by standalone's `lifecycleController`;
core workers are unaware of placement.

### 4.3 Startup and receive path

1. `EnsureActive` reads the manifest and starts according to placement:
   - in-process: `lifecycle.Manager` calls `Builder` to get a `SpawnSpec`, connects to create a channel, builds the worker, and starts it;
   - managed/unmanaged: provision identity and credential, then start a child process or wait for an external connection.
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
| `identities.json` | identity store | Durable identity + private credentials (including legacy migration) |
| `workers/<id>/...` | state store | Worker snapshots and state records |
| `events.db` (optional) | event store | Event history; in-memory when not configured |
| `root_secret` | signer | Local token-signing root key |
| `logs/` | logging | Project runtime logs |

`store` owns paths and layout; `migrate` owns legacy schema/field migration; core knows none of these paths.

---

## 6. API, WebUI, and gateway

- `api.Server` (`app/standalone/project/api`) serves this project's WebUI/API:
  - `/api/input` publishes `worker.input` through the user worker;
  - `/api/workers` reads the manifest/lifecycle view;
  - `/api/events/...` reads events;
  - `/api/workers/{id}/...` goes through the host worker/lifecycle control;
  - SSE `/api/stream` pushes live events.
- Gateway (`app/standalone/gateway`) is the single-machine control plane: project list, gateway auth,
  proxying to each project port's WebUI/API, and WebUI static assets.
- CLI/TUI/WebUI all connect through the HTTP contract exposed by the gateway and do not depend directly on project internal packages.

---

## 7. Concurrency, recovery, and failure boundaries

- **Serialized per worker id**: manifest and lifecycle operations share per-id locks to avoid create/destroy/archive races.
- **Snapshot and restore**: in-process worker `Snapshot/Restore` is managed by `core/runtime/lifecycle`;
  `SnapshotAll` persists on shutdown; lazy-restore workers load snapshots only on first need.
- **Process recovery**: `managed-process` restarts with backoff under the supervisor;
  for `unmanaged-process`, `worker.gone` clears the runtime projection, and ephemeral credentials are revoked at the same time.
- **Failure isolation**: worker offline or call failure only appears as a failed request or `worker.gone` and does not affect other workers.
- **Mailbox backpressure**: the per-activation queue isolates slow workers from the bus;
  when full, new events are dropped and requests receive `request.rejected`, preventing unbounded memory growth.

---

## 8. Extension points

| Extension point | Implementation | Purpose |
|---|---|---|
| `ManifestStore` | `store` / in-memory test implementation | Declaration persistence |
| `lifecycle.WorkerStore` | `store.State` | Runtime state/snapshots |
| `corebus.IdentityController` | `busidentity.Controller` | Identity, ACL, credentials |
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
