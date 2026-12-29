# core architecture (deployment-agnostic)

**English** · [简体中文](core.zh-CN.md)

> Status: as-built (2026-12-30). Covers the `core/` directory.
>
> This document describes only the **deployment-agnostic** contracts, parts, mechanisms, and worker implementations.
> For standalone assembly see [standalone.md](standalone.md); for distributed assembly see [distributed.md](distributed.md).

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

### 2.1 worker: declaration plane separated from runtime plane

`core/itfs/worker` splits the worker control plane into two independent contracts:

```go
// Declaration plane: what the worker is
type ManifestController interface {
    Get(id string) (WorkerInfo, bool, error)
    List(archived bool) []WorkerInfo
    Create(ctx context.Context, spec WorkerSpec) (WorkerInfo, error)
    Update(ctx context.Context, id string, patch WorkerPatch) (WorkerInfo, error)
    Archive(ctx context.Context, id string, archived bool) error
    Delete(ctx context.Context, id string) error
    Protected(id string) bool
}

// Runtime plane: whether/how the worker is alive right now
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

Boundary rules:

- `ManifestController.Create` only writes the declaration; activation is done by `LifecycleController.EnsureActive`.
- `Destroy` only tears down the running instance and runtime state; callers compose declaration deletion and bus identity revocation.
- `Delete` deletes the declaration; whether to also clean up identity is decided by the deployment implementation/caller orchestration.
- `ConfigPatcher.PatchConfig(ctx, patch)` is the controlled path for a worker to modify its own declaration.
  It turns the patch into a validated declaration update; the implementation owns Subscribe ACL validation.
- `Placement` has only three values: `in-process`, `managed-process`, `unmanaged-process`.
  Forms may support a subset (distributed has no managed-process).

Other values/contracts:

- `WakeReason` / `WakeKind` / `Activation`: a wake or activation request and its result.
- `Directory` / `Owner` / `RuntimeInfo`:
  - `Owner` carries only `WorkerID / RuntimeID / Epoch / ExpiresAt`;
  - a dialable address exists only in `RuntimeInfo.Endpoint`;
  - `EnsureOwner` means "ensure there is exactly one valid owner", not a plain acquire.
- `Mailbox` / `Delivery`:
  - the receive endpoint of one activation;
  - window size 1, where `Ack(seq)` releases the next item;
  - expiry filtering, bounded queue, and request rejection when full;
  - `Subscribe` writes through `ConfigPatcher` to the declaration after ACL validation, then applies hot.
- `WorkerSpec` / `WorkerPatch` / `WorkerInfo`: declaration input, incremental patch, and unified read view.

### 2.2 bus: identity and ACL

`core/itfs/bus` keeps only identity control contracts:

```go
type IdentityController interface {
    Register(id Identity) error
    Unregister(workerID string) error
    UpdateACL(workerID string, publish []PublishPattern, subscribe []EventPattern) error
    IssueCredential(workerID string) (string, error)
    RevokeCredential(workerID string) error
    Lookup(workerID string) (Identity, bool)
    List() []Identity
}
```

- `Identity` is the public view and **never contains a plaintext credential**; credentials are held privately by the implementation.
- The online/ephemeral projection used for runtime routing is represented by the internal `eventbus.IdentityTable`; it is not part of the public `IdentityController` contract.
- `PublishAllow` / `SubscribeAllow` are bus ACLs; `WorkerConfig.Subscribe` is the worker's runtime attention, not an ACL.
  Effective broadcast subscriptions = `Subscribe ∩ SubscribeAllow`; `Subscribe` may only narrow, never widen.

### 2.3 event: unified event envelope

`core/itfs/event` defines:

- `Event`: `ID / Type / WorkerId / RequestId / TraceID / DelegatorID / Payload / Timestamp`, plus `ExpiresAt` (Unix ms, 0 = never expires), `Attempt` (1-based retry round), and so on.
- `EventPattern` / `PublishPattern`: exact, `*`, `Prefix.*`, and source/target constraints.
- Pattern matching and containment (`EventPatternCovers`) live in `core/kit/helper`, so bus, mailbox, and ACL validation share the same semantics.

### 2.4 WorkerSideChannel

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

## 5. Core interaction diagram

```mermaid
flowchart LR
  classDef contract fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef mech fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef worker fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph CONTRACTS["core/itfs (contracts)"]
    wc["worker<br/>Manifest / Lifecycle / Directory / Mailbox / ConfigPatcher"]
    bc["bus<br/>IdentityController · WorkerSideChannel"]
    ec["event<br/>Event · EventPattern · PublishPattern"]
  end

  subgraph MECHS["core/runtime + core/kit (shared mechanisms)"]
    mb["mailbox"]
    bw["baseworker<br/>Inbox · Request/Reply"]
    eb["eventbus<br/>Engine · IdentityTable · TokenSigner"]
    lc["lifecycle<br/>local instance management"]
    tr["transport<br/>inprocess · httptrans"]
  end

  subgraph WORKERS["core/workers (finished workers)"]
    host["host"]
    workers["reason · workspace · mcp · niq<br/>directory · history · timer · program<br/>credential · user"]
  end

  host -->|"ManifestController + LifecycleController"| wc
  workers -->|"ConfigPatcher · Mailbox · Bus"| wc
  bw --> mb
  bw --> wc
  mb --> wc
  mb --> bc
  eb --> bc
  eb --> ec
  tr --> bc
  tr --> ec
  host --> bw
  workers --> bw
  bw --> tr
  bw --> lc

  class wc,bc,ec contract
  class mb,bw,eb,lc,tr mech
  class host,workers worker
```

---

## 6. Invariants

- **core is deployment-agnostic**: no assumptions about project directories, databases, brokers, or HTTP servers.
- **Declaration is separate from runtime**: `ManifestController` changes the desired declaration; `LifecycleController` manages the current instance.
- **Identity and credentials are private**: public `Identity` contains no credential; ACLs can be changed only by the identity layer.
- **Runtime subscriptions can only narrow**: `Subscribe ⊆ SubscribeAllow`, validated by the ConfigPatcher/Manifest implementation.
- **Inboxes are isolated per activation**: window 1, bounded queue, expiry filtering, and request rejection when full.
- **Workers collaborate only through the bus**: a failed call never takes down other workers.
