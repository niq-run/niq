# core architecture (deployment-agnostic)

**English** · [简体中文](core.zh-CN.md)

> Status: as-built (2026-12-30). Covers the `core/` directory.
>
> This document describes only the **deployment-agnostic** contracts, parts, mechanisms, and worker implementations.
> For standalone assembly see [standalone.md](standalone/standalone.md); for distributed assembly see [distributed.md](distributed.md).

---

## 1. Scope and principles

`core/` contains only what both deployment forms can share:

1. **Contracts**: interfaces and value types for workers, bus identities, events, directories, mailboxes, and so on.
2. **Shared mechanisms and worker implementations**: event bus, mailbox, baseworker, and built-in worker types.

It knows nothing about:

- project file layout, `~/.niq`, or where manifests are stored;
- whether a worker runs as a local process, a Kubernetes Pod, or some other runtime;
- which database, broker, or HTTP framework is used;
- form-specific placement dispatch, process supervision, or UI/API product entry points.

Those belong to the assembly layer in `app/standalone` or `app/distributed`.

### Layering rules

```text
core/itfs      contracts: interfaces and value types only
   ↑
core/kit       parts: BaseWorker, helper, secret...
   ↑
core/runtime   mechanisms: eventbus, mailbox, lifecycle, transport...
   ↑
core/workers   finished workers: host, reason, workspace, directory...
```

Same-layer or downward dependencies are allowed; upward dependencies are forbidden.
`core/archtest/TestCoreLayering` enforces this. For example, `core/kit/baseworker`
depends only on the `Mailbox` interface in `core/itfs/worker`; the real mailbox
implementation is injected by the upper runtime layer, so kit never depends on runtime.

---

## 2. Core contracts (core/itfs)

### 2.1 Worker entity model

A worker is a logical participant (actor) on the bus, not a process or a goroutine. A worker entity is defined by five separable facets:

| Facet | Contract | Question it answers |
|---|---|---|
| **Identity** | `core/itfs/bus.IdentityController` / `Identity` | Who is it on the bus and what may it publish/subscribe to (ACL); credential authentication belongs to the ingress gateway |
| **Declaration** | `worker.ManifestController` / `WorkerManifest` / `WorkerPatch` / `WorkerInfo` | What the worker is supposed to be: type, params, placement, display metadata |
| **Runtime** | `worker.LifecycleController` / `Activation` / `Directory` / `WakeReason` | Is it alive right now, and which runtime/owner hosts it |
| **Execution and inbox** | `worker.Worker` / `ManagedWorker` / `SpawnSpec` / `Mailbox` | How an instance starts/stops/snapshots, and how events are delivered and acknowledged |
| **Self-configuration** | `worker.ConfigPatcher` | How the worker edits its own declaration under control |

Core invariants:

- **Identity is durable; instances are ephemeral**: the bus identity (id, type, ACL) is durable, while a process, Pod, or activation is only a host.
  Instance failure or migration does not change worker identity, and `EnsureActive` can idempotently establish a new activation.
- **Credential authentication belongs to the ingress gateway**: worker credentials/connection auth and client auth are gateway concerns
  (standalone `gateway`; distributed `bus-gateway` + `agent`), not part of the identity domain.
- **Declaration is separate from runtime**: a manifest holds desired state (it can exist while the worker is not running);
  `ManifestController` never changes runtime state, and startup/wakeup must go through `LifecycleController.EnsureActive`.
- **One mailbox per activation**: every activation owns an independent `Mailbox` with window 1 and closes when the activation ends;
  a sleeping worker has no mailbox, and a wake creates a fresh one from the worker declaration.
- **Runtime attention ≠ bus ACL**: `WorkerManifest.Subscribe` is only runtime attention and can narrow but never widen permissions;
  effective broadcast subscription = `Subscribe ∩ SubscribeAllow`, while `SubscribeAllow/PublishAllow` are authoritatively owned by identity.
- **Workers collaborate only through events**: an execution body never calls another worker directly; directed/broadcast events
  are routed by `eventbus`, and the inbox only handles delivery, expiry filtering, backpressure, and Ack.

Declaration/runtime state relationship:

```text
declared (active) ──EnsureActive──▶ running (Activation + Mailbox)
       │                                  │ │
       │                                  │ ├─ Deactivate ─▶ stopped (declaration kept)
       │                                  │ ├─ Suspend ───▶ suspended (snapshot + closed Mailbox)
       │                                  │ │                   │
       │                                  │ │◀── Resume ───────┘
       │                                  │ └─ Checkpoint ─▶ persist snapshot (still running)
       │                                  └──── Destroy ───▶ clear instance and runtime state (keep declaration/identity)
       └─ Archive(true) ─▶ archived (stop/clear live activation first)
```

### 2.2 Worker declaration and runtime contracts

#### Declaration plane: ManifestController

```go
type ManifestController interface {
    Get(id string) (WorkerInfo, bool, error)
    List(archived bool) []WorkerInfo
    Create(ctx context.Context, manifest WorkerManifest) (WorkerInfo, error)
    Update(ctx context.Context, id string, patch WorkerPatch) (WorkerInfo, error)
    Archive(ctx context.Context, id string, archived bool) error
    Delete(ctx context.Context, id string) error
    Protected(id string) bool
}
```

- `Create` validates and records a declaration only. It does not touch bus identity, credentials or runtime; `WorkerCreator` composes those in a creation transaction.
- `Archive` only toggles the archived set; the caller should stop a live worker before archiving it.
- `Delete` only removes the declaration; stopping the instance and unregistering the identity are composed separately via `LifecycleController.Destroy` and `IdentityController.Unregister`.
- `Protected` marks special assembly-owned workers (host, UI worker, and so on): they may never be suspended, restarted, archived, edited, or destroyed.

`WorkerManifest` is the single serializable worker declaration and the durable input for rebuilding an instance:

| Field | Meaning |
|---|---|
| `ID` | Unique worker identifier, also the bus identity |
| `Type` | Type label (reason, workspace, ...) that selects the builder and parameter contract |
| `Params` | Type-specific construction parameters |
| `Placement` | `in-process`, `managed-process`, `unmanaged-process` (empty defaults to `in-process`) |
| `Command` / `Cwd` | Only valid for `managed-process`; rejected for other placements |
| `Tags` / `Description` / `Label` | Display metadata only; not part of construction, routing, or identity |
| `Subscribe` | Runtime subscription/attention; empty means no extra narrowing (effective = `Subscribe ∩ SubscribeAllow`); not an ACL grant |

Identity data is deliberately absent from the manifest and is owned by the bus identity module:

```go
// core/itfs/bus
type IdentitySeed struct {
    PublishAllow   []PublishPattern
    SubscribeAllow []EventPattern
    AcceptFrom     []string
}

// core/itfs/worker
type CreateOptions struct {
    Identity  corebus.IdentitySeed
    Ephemeral bool
}

type WorkerCreator interface {
    CreateWorker(ctx context.Context, manifest WorkerManifest, opts CreateOptions) (WorkerInfo, error)
}
```

- `IdentitySeed` is creation-only input for the bus identity module; empty fields fall back to the worker type's configured default seed, and an existing durable ACL is never overwritten.
- Type defaults are declared explicitly by the type table (`builtin.Registry`), not inside connect closures; process placements use their remote default.
- `WorkerCreator` owns the creation transaction: resolve/validate the declaration, call the identity module's `SeedIdentity` to initialize ACL, write the manifest, activate the worker, and compensate on failure. Host workers call this one operation instead of composing controllers themselves.
- `Ephemeral` is used only by `unmanaged-process` workers: no manifest and no durable identity are written; the identity is temporary in the runtime registry and its gateway credential lives only in gateway memory.

`WorkerPatch` is a partial update of the declaration plane:

- `Label` / `Description` are pointers where nil means unchanged; `Tags` replaces when non-nil.
- `Params` merges by key: only the given keys are written, and a key with value nil removes that key; an empty map is a no-op.
- `Subscribe` replaces the runtime subscription when non-nil (an empty slice clears narrowing and returns to no extra restriction).
- **ACL fields are deliberately absent**: publish/subscribe grants belong to the bus identity and are not edited through the worker declaration plane.

`WorkerInfo` is the single read view (there is no second declaration view):

- `ID` / `Type` / `Placement`; `State` is `running`, `suspended`, or `stopped` (declared but not instantiated);
- `Archived` reports which set the worker belongs to (active view returns false, `List(true)` returns true);
- `Builtin` marks an assembly-injected read-only worker with no declaration; `Protected` marks assembly-owned lifecycle;
- `Label` / `Tags` / `Description` / `Params` / `Subscribe` are declaration metadata.

#### Runtime plane: LifecycleController and wakeups

```go
type LifecycleController interface {
    EnsureActive(ctx context.Context, workerID string, reason WakeReason) (Activation, error)
    Deactivate(ctx context.Context, workerID string) error
    Suspend(ctx context.Context, workerID string) error
    Resume(ctx context.Context, workerID string) error
    Restart(ctx context.Context, workerID string) error
    Checkpoint(ctx context.Context, workerID string) error
    Destroy(ctx context.Context, workerID string) error
}
```

- `EnsureActive`: idempotent “make sure it is alive”, safe under concurrent calls for the same worker; archived workers are refused.
  The returned `Activation` carries `WorkerID / RuntimeID / Endpoint / Epoch`; RuntimeID/Endpoint are empty in standalone.
- `Deactivate`: stops the running instance but keeps the declaration; no-op when not running.
- `Suspend` / `Resume`: snapshot and stop / restore from persisted state; `Restart`: restart while preserving persisted state;
  `Checkpoint`: persist current runtime state without stopping.
- `Destroy`: clears the running instance and runtime state; it does not delete the declaration or unregister the bus identity.

`WakeKind` / `WakeReason` / `WakeResolver`:

- `WakeKind`: `event.directed`, `event.subscribed`, `resume`, `restore`, `control`;
  deliberately no timer kind — a timer is an ordinary worker whose event wakes the target the same way as any other event.
- `WakeReason` carries kind, optional triggering event, and a diagnostic note; the triggering event may be delivered as the first item in the new mailbox (best effort).
- `WakeResolver.MatchSubscribed(ctx, evt)` finds sleeping workers whose effective subscription matches a broadcast;
  the effective subscription must be computed with `IdentityController`'s `SubscribeAllow` (`Subscribe ∩ SubscribeAllow`), and archived workers are excluded.

`Directory` / `Owner` / `RuntimeInfo`:

- `Owner` carries only `WorkerID / RuntimeID / Epoch / ExpiresAt`; dialable addresses exist only in `RuntimeInfo.Endpoint`.
- `EnsureOwner` means “ensure exactly one valid owner exists” (the directory may select a runtime and allocate a new epoch), not a plain acquire;
  `RenewOwner` / `ReleaseOwner` check the epoch.
- `Directory` is the distributed contract for location, unique activation, and runtime membership; standalone implements equivalent semantics with in-process locks and maps.

#### Execution body: Worker / ManagedWorker / SpawnSpec

The built-in Go worker interfaces are:

```go
type Worker interface {
    ID() string
    Start(ctx context.Context) error
}

type ManagedWorker interface {
    Worker
    Stop() error
    Snapshot() ([]byte, error)
    Restore(state []byte) error
}
```

- `Worker` is a built-in Go worker running inside a lifecycle manager; out-of-process/remote workers are constrained only by the bus protocol and do not implement this interface.
- `ManagedWorker` adds stop, snapshot, and restore for suspend/resume and crash recovery; `Restore` is called after construction and before `Start`.
- `WorkerState`: `running` (started and listening on the bus), `suspended` (goroutine stopped, connection released, not listening).

`SpawnSpec` decouples the instance from its bus connection:

- `Manifest WorkerManifest`: durable declaration, construction parameters, and launch fields; the single source of truth for rebuilding the instance.
- `LazyRestore bool`: the worker loads its persisted snapshot on first use instead of receiving it before `Start`.
- `Connect func() (corebus.WorkerSideChannel, error)`: returns a new independent connection each call, supporting reconnection after suspend.
- `Build func(ch corebus.WorkerSideChannel) ManagedWorker`: constructs the worker instance bound to the given channel.

`Connect` / `Build` are provided by the assembly layer and are not persisted; recovery re-materializes them from `Manifest`.

#### Self-configuration: ConfigPatcher

`ConfigPatcher.PatchConfig(ctx, patch)` is the controlled entry point for a worker to modify its own declaration.
It turns a flat patch into a validated declaration update; the implementation owns Subscribe ACL validation.
Mailbox `Subscribe` also goes through this path: persist to worker config first, then apply hot to the active mailbox;
failure must not alter the local snapshot of an already successful subscription.

### 2.3 bus: identity and ACL

`core/itfs/bus` keeps only identity control contracts:

```go
type IdentityController interface {
    Register(id Identity) error
    Unregister(workerID string) error
    SeedIdentity(id Identity, defaults, seed IdentitySeed) (created bool, error)
    UpdateACL(workerID string, publish []PublishPattern, subscribe []EventPattern) error
    Lookup(workerID string) (Identity, bool)
    List() []Identity
}
```

- `Identity` is the public view and contains **no credential**; worker credentials live in the gateway auth module (`gateway/auth`), keyed by project.
- `SeedIdentity` owns first-time bus ACL initialization and is idempotent for existing identities: it resolves defaults + explicit seed, fills only nil grant fields, and re-projects the durable identity into the runtime table. Existing durable ACL (including explicit deny-all) is authoritative.
- The online/ephemeral projection used for runtime routing is represented by the internal `eventbus.IdentityTable`; it is not part of the public `IdentityController` contract.
- `PublishAllow` / `SubscribeAllow` are bus ACLs; `WorkerManifest.Subscribe` is the worker's runtime attention, not an ACL.
  Effective broadcast subscriptions = `Subscribe ∩ SubscribeAllow`; `Subscribe` may only narrow, never widen.
- Credentials are not the identity domain: standalone `gateway` authenticates inbound clients and worker connections; distributed `bus-gateway` authenticates bus/worker access and `agent` handles application ingress; `bus-identity` owns only identity and ACL. Credential issue/verify/revoke/storage lives in `app/standalone/gateway/auth` (`client.json` / `worker.json`).

### 2.4 event: unified event envelope

`core/itfs/event` defines:

- `Event`: `ID / Type / WorkerId / RequestId / TraceID / DelegatorID / Payload / Timestamp`, plus `ExpiresAt` (Unix ms, 0 = never expires), `Attempt` (1-based retry round), and so on.
- `EventPattern` / `PublishPattern`: exact, `*`, `Prefix.*`, and source/target constraints.
- Pattern matching and containment (`EventPatternCovers`) live in `core/kit/helper`, so bus, mailbox, and ACL validation share the same semantics.

### 2.5 WorkerSideChannel

`core/itfs/bus.WorkerSideChannel` is the transport abstraction between a worker and the bus:

```go
type WorkerSideChannel interface {
    ID() string
    Send(ctx context.Context, evt event.Event, targets ...string) error
    Broadcast(ctx context.Context, evt event.Event) error
    Receive(ctx context.Context) (<-chan event.Event, error)
    Close() error
}
```

A worker does not care whether the transport underneath is an in-process channel, HTTP/SSE, or something else.

---

## 3. Runtime mechanisms (core/runtime + core/kit)

### 3.1 Mailbox: per-activation inbox

`core/runtime/mailbox` implements `worker.Mailbox`:

- Each activation gets an independent mailbox; ending the activation calls `Close`, which closes the injected channel as well.
- Bounded FIFO: default capacity 64, **including the current in-flight delivery**.
- Window = 1: the next item is delivered only after the previous `Ack(seq)`.
- Expiry filtering: events whose `ExpiresAt` has passed are dropped silently; no failure reply is sent.
- When full, new events are dropped; if a dropped event carries a `RequestId`, the runtime sends `request.rejected` back to the source on the worker's behalf (the send is bounded by `RejectTimeout`).
- `Subscribe` calls the injected `ConfigPatcher.PatchConfig({"subscribe": patterns})`:
  - a nil patcher returns `ErrConfigUnavailable`;
  - a failed patch leaves the local subscription snapshot untouched;
  - only after success is the local snapshot updated (hot application is composed by the upper layer).
- The mailbox **does not** route, enforce ACLs, or match subscriptions: it receives events that have already been routed by the bus.
- The worker-side SDKs (`sdk/go/worker`, `sdk/ts` `Mailbox`) provide the same mailbox semantics locally around their `WorkerSideChannel`; the server does not manage a remote worker's mailbox.

### 3.2 BaseWorker and Inbox

`core/kit/baseworker` is the common base for Go built-in workers:

- `BaseWorker` manages identity, presence, extension registry, request/reply, durable signals, lazy restore gate, activity timestamps, and config patch callbacks.
- The receive side goes through the `Inbox` abstraction:
  - the upper layer injects a `MailboxOpener` (real deployments inject `core/runtime/mailbox`);
  - embedding/test scenarios without an opener use a passthrough inbox;
  - `ServeInbox` / `serveSteps` call `Ack(seq)` after the handler returns, implementing window 1.
- `core/kit/baseworker` depends only on `core/itfs/*` and never imports `core/runtime/mailbox`; this preserves layering while still letting each deployment form inject its own mailbox configuration.

### 3.3 eventbus

`core/runtime/eventbus` provides:

- `Engine`: targeted send, broadcast routing, ACL checks, reply/undelivered handling, and event persistence hooks.
- `IdentityTable`: runtime identity projection interface (type, publish/subscribe ACL, remote marker, and so on).
- `LayeredRegistry`: durable layer + ephemeral layer (for example temporary identities of managed processes).
- `TokenSigner`: issuance, verification, and revocation of remote worker tokens.

Concrete identity storage is provided by each deployment (standalone's `busidentity.Controller`, distributed's bus-identity service).

### 3.4 lifecycle (shared local-instance mechanism)

`core/runtime/lifecycle` manages construction, connection, start, snapshot, suspend/resume, restart, and destruction of local in-process instances.
It is unaware of event types, placement, or concrete storage; the deployment layer injects `Builder` and `WorkerStore`.

Standalone uses it for local in-process workers; distributed's worker-runtime manages activations directly around mailboxes.

### 3.5 transport

`core/runtime/transport` provides two interchangeable `WorkerSideChannel` implementations:

- `inprocess`: same-process channel;
- `httptrans`: HTTP/SSE transport for out-of-process/remote workers.

Transport is responsible only for connectivity and event delivery; it does not decide worker declarations, placement, or identity ownership.

---

## 4. Built-in workers (core/workers)

Workers are bus participants that own their state and lifecycle and collaborate through events:

| Package | Responsibility |
|---|---|
| `host` | Lifecycle control-plane protocol: spawn/suspend/resume/restart/destroy/update/archive; depends only on `ManifestController + LifecycleController` |
| `directory` | Online worker roster and capability discovery; consumes `worker.ready/gone`, emits `worker.health` |
| `history` | Reads event history |
| `timer` | Timed wakeups and one-shot/periodic timers |
| `program` | Script storage and execution, tool-call proxy |
| `reason` | Reasoning family (reason and similar types): message input, tool calls, LLM interaction, state snapshots |
| `workspace` | Filesystem/terminal environment |
| `mcp` | MCP server proxy |
| `niq` | Remote niq bus bridge worker |
| `credential` | Credential/secret broker |
| `user` | Human/interface worker |

Shared conventions:

- depend only on core contracts and communicate through the bus;
- never write deployment state or project files directly;
- use `PatchConfig`/`ConfigPatcher` when changing their own declaration;
- use injected callback/state mechanisms when checkpoint/restore is needed;
- process exit or node migration is only a failed call and does not affect other workers.

---

## 5. Core architecture diagram

The diagram shows the deployment-agnostic core by **module responsibilities and runtime relationships**: deployment forms assemble and inject, while core provides the reusable worker base, runtime mechanisms, and finished workers. `core/itfs` is the shared semantic foundation and does not participate in runtime scheduling.

```mermaid
flowchart TB
  classDef boundary fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef contract fill:#f3e8ff,stroke:#7e22ce,color:#581c87
  classDef kit fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef runtime fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef worker fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph BOUNDARY["External boundary: deployment forms and participants"]
    forms["Assemble and drive core<br/>standalone / distributed: inject storage, identity, builder, ConfigPatcher; trigger lifecycle"]
    outside["Provide interaction, models, and external capabilities<br/>user interfaces · LLM providers · filesystem / tools · external workers"]
  end

  subgraph WORKERS["Finished workers (core/workers)"]
    host["Handle worker declaration / lifecycle protocol<br/>host"]
    human["Represent people / credentials on the bus<br/>user · credential"]
    domain["Provide domain capabilities and drive collaboration<br/>reason · workspace · program · mcp · timer<br/>directory · history · niq"]
  end

  subgraph KIT["Shared parts (core/kit)"]
    baseworker["Provide the Go worker runtime base<br/>BaseWorker: Inbox · presence · request/reply · durable signals"]
    helpers["Provide reusable adapters and pure helpers<br/>helper · provider · secret · wsbackend"]
  end

  subgraph MECH["Shared runtime mechanisms (core/runtime)"]
    eventbus["Route events, match subscriptions, and enforce ACL<br/>eventbus.Engine · IdentityTable · TokenSigner"]
    transport["Connect workers and transport events<br/>transport: in-process · HTTP / SSE"]
    mailbox["Receive and backpressure per activation<br/>mailbox: bounded FIFO · window=1 · expiry · Ack · rejection"]
    lifecycle["Manage local in-process instance lifecycle<br/>lifecycle: connect · build · start · snapshot/restore"]
  end

  subgraph FOUNDATION["Shared contracts and types (core/itfs)"]
    contracts["Define shared boundaries for worker / bus / event / llm / program / elicitation<br/>value types and contracts only; no runtime scheduling"]
  end

  outside <-->|"HTTP / SSE · bus protocol"| transport
  domain -->|"model / tool / external service calls"| outside
  forms -.->|"build / start workers and inject capabilities"| baseworker
  forms -.->|"inject identity / persistence / constraint implementations"| eventbus
  forms -.->|"manage local instances"| lifecycle
  host -->|"call declaration / lifecycle control plane"| forms

  host -->|"run on base"| baseworker
  human -->|"run on base"| baseworker
  domain -->|"run on base"| baseworker
  baseworker -->|"send / receive events"| transport
  transport <-->|"route / deliver events"| eventbus
  transport -->|"deliver into activation inbox"| mailbox
  mailbox -->|"Delivery / Ack"| baseworker
  lifecycle -->|"connect / build / start"| baseworker
  baseworker -->|"use reusable parts"| helpers
  domain -->|"use model / credential / tool adapters"| helpers
  eventbus -->|"use pattern matching and helpers"| helpers

  class forms,outside boundary
  class contracts contract
  class baseworker,helpers kit
  class eventbus,transport,mailbox,lifecycle runtime
  class host,human,domain worker
```

How to read it:

- **Main worker runtime path**: workers run on the BaseWorker base and connect to the bus through `transport`; `eventbus` routes events, `mailbox` buffers per activation and hands deliveries to the Inbox, and `Ack` after handling gives window 1.
- **Deployment forms only assemble**: storage, identity, builders, config adapters, and lifecycle management are injected by standalone / distributed; core knows nothing about concrete project directories, databases, brokers, or HTTP servers.
- **Built-in workers collaborate only through events**: host translates control protocol requests to the deployment-injected control plane, while domain workers such as reason/workspace interact with models, tools, and other workers through the bus.
- **`core/itfs` is the semantic foundation**: it provides shared types and boundary contracts to every module and does not schedule runtime work.

---

## 6. Invariants

- **core is deployment-agnostic**: no assumptions about project directories, databases, brokers, or HTTP servers.
- **Declaration is separate from runtime**: `ManifestController` changes the desired declaration; `LifecycleController` manages the current instance.
- **Identity and credentials are private**: public `Identity` contains no credential; ACLs can be changed only by the identity layer.
- **Runtime subscriptions can only narrow**: `Subscribe ⊆ SubscribeAllow`, validated by the ConfigPatcher/Manifest implementation.
- **Inboxes are isolated per activation**: window 1, bounded queue, expiry filtering, and request rejection when full.
- **Workers collaborate only through the bus**: a failed call never takes down other workers.
