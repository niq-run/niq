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

The diagram centers on the current standalone form. **Green** is the deployment-agnostic core shared layer;
**blue** is standalone-specific assembly; **grey** is external participants/processes and local storage.

```mermaid
flowchart TB
  classDef shared fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef standalone fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef external fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef storage fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph EXT["External / host boundary"]
    human["User · CLI · WebUI<br/>HTTP / SSE"]
    third["Third-party / unmanaged worker"]
    child["managed-process child<br/>npx / codex / pi ..."]
    llm["LLM provider"]
  end

  subgraph SA["Standalone assembly and local control plane"]
    api["api.Server<br/>/api/input · /api/workers · SSE"]
    assembly["project.runAssembly<br/>composition root"]
    cp["ControlPlane"]
    local["localState<br/>locks · protected · builtins · ephemeral"]
    mctl["manifestController<br/>ManifestController"]
    lctl["lifecycleController<br/>LifecycleController"]
    bid["busidentity.Controller<br/>IdentityController"]
    builtin["builtin.Registry + Builders<br/>BuildContext · inject"]
    process["worker/process<br/>Supervisor · Provision"]
    creds["credentials.Store"]
  end

  subgraph CORE["core shared layer (deployment-agnostic)"]
    contracts["core/itfs<br/>worker · bus · event contracts"]
    mailbox["core/runtime/mailbox<br/>bounded FIFO · window=1 · Ack · expiry filtering"]
    baseworker["core/kit/baseworker<br/>BaseWorker · Inbox"]
    workers["core/workers/*<br/>host · directory · history · timer · program<br/>reason · workspace · mcp · niq · credential · user"]
    lifecycle["core/runtime/lifecycle<br/>shared local instance management"]
    eventbus["core/runtime/eventbus<br/>Engine · IdentityTable · TokenSigner"]
    transport["core/runtime/transport<br/>inprocess · httptrans"]
  end

  disk[("Project disk<br/>workers.json · identities.json<br/>state · events.db")]

  human -->|"HTTP / SSE"| api
  api -->|"publish worker.input<br/>(user worker)"| eventbus
  eventbus -->|"events / SSE"| api

  assembly --> api
  assembly --> cp
  assembly --> builtin
  assembly --> process
  assembly --> bid
  assembly --> creds

  cp --> local
  mctl --> local
  lctl --> local
  mctl --> disk
  bid --> disk
  bid -->|"runtime identity projection"| eventbus

  builtin -->|"EnsureIdentity / inject opener"| mctl
  builtin --> bid
  builtin --> workers

  lctl --> lifecycle
  lctl --> process
  lctl --> bid
  process --> child
  child --> transport
  third --> transport

  eventbus <-->|"route / deliver"| transport
  transport <-->|"WorkerSideChannel"| mailbox
  mailbox -->|"Delivery{Event,Seq}"| baseworker
  baseworker -->|"Ack(seq) + handler"| workers
  workers -->|"Send / Broadcast"| transport
  workers -->|"LLM / tool calls"| llm

  mailbox -.->|"ConfigPatcher.PatchConfig<br/>{subscribe: ...}"| contracts
  contracts -.-> mctl
  contracts -.-> lctl
  contracts -.-> bid

  baseworker -.->|"lazy restore · checkpoint"| lctl

  class human,third,child,llm external
  class disk storage
  class api,assembly,cp,local,mctl,lctl,bid,builtin,process,creds standalone
  class contracts,mailbox,baseworker,workers,lifecycle,eventbus,transport shared
```

---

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
