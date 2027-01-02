# worker — worker declarations, lifecycle, directory and mailbox contracts

`worker` is the contract layer for the workers a host owns: what they are, how
they are declared, whether/how they run, where they are active, and how they
receive events. It is a pure `itfs` package: interfaces and value types only, no
IO and no execution.

## Core controllers

`ManifestController` is the declaration/metadata control plane:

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

`Create` only validates and records a declaration; it does not seed bus
identity, provision credentials, or start an instance. The cross-domain create
transaction is `WorkerCreator.CreateWorker(ctx, manifest, CreateOptions)`:
identity seed → manifest write → activation → compensation on failure. `CreateOptions` carries `corebus.IdentitySeed` and the `Ephemeral` mode. Archive is a
declaration-set change; callers stop a live worker through the lifecycle
controller first. Delete removes the declaration; runtime teardown and bus
identity unregistration are composed by the caller (standalone's Delete also
cleans its local identity as an implementation detail).

`LifecycleController` is the runtime lifecycle control plane (it replaces the
old `Activator`):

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

`EnsureActive` is the idempotent wake/ensure path. `Destroy` tears down the
runtime instance and its runtime state only; deleting the declaration and
unregistering the bus identity are separate steps. Standalone implements this
controller over its local placements (in-process, managed-process,
unmanaged-process); distributed composes `worker-directory` + `worker-runtime`.

`ConfigPatcher` is the per-worker, scoped handle for editing the worker's own
declared configuration (it replaces the old `Control` name):

```go
type ConfigPatcher interface {
    PatchConfig(ctx context.Context, patch map[string]any) error
}
```

Validation, ACL checks and persistence belong to the injected implementation.
Subscription changes go through the declaration/control plane and update bus
routing; mailbox has no `Subscribe` method.

`WorkerRosterController` is the read-only management-plane roster contract:

```go
type WorkerRosterController interface {
    List(ctx context.Context, query WorkerRosterQuery) ([]WorkerRosterEntry, error)
}
```

Where `ManifestController`/`LifecycleController` own the declaration and write
facets, the roster aggregates those authorities with bus online presence and
activity for management consumers. `WorkerRosterEntry.Activity` is generic JSON
(`json.RawMessage`) so this core contract does not depend on a worker family;
presentation layers may decode it into a typed shape. Implementations own any
event-fed activity cache and live lazy reconciliation; they never mutate worker
state.

## Runtime/routing contracts

- `WakeKind` (`event.directed`, `event.subscribed`, `resume`, `restore`,
  `control`; no timer), `WakeReason`, `Activation`, and `WakeResolver` describe
  wake triggers and target resolution.
- `Directory` is the distributed placement/ownership contract. `Owner` carries
  only `WorkerID`, `RuntimeID`, `Epoch`, `ExpiresAt`; `RuntimeInfo` is the single
  owner of `Endpoint`, labels, capacity and last-seen. The interface exposes
  `Lookup`, `Runtime`, `EnsureOwner`, `RenewOwner`, `ReleaseOwner`,
  `RegisterRuntime`, `HeartbeatRuntime` and `Runtimes`. `EnsureOwner` means
  "ensure exactly one valid owner exists" (selecting a runtime if needed), not
  "the caller acquires ownership".
- `EventSender` (in `core/itfs/bus`) is the worker-facing outbound event
  capability; workers do not see the bus/router.
- `Mailbox` / `Delivery`: the activation-local receive endpoint — bounded FIFO,
  window=1 (`Ack` releases the next), expiry filtering and local flow control.
  Worker/runtime calls `Take(ctx)` to claim a delivery and `Ack(seq)` after the
  handler returns; `CloseInbound` / `Drain` support graceful shutdown.
- Inbound producers/sources:
  - `ExternalSource { Take(ctx); Ack(ctx, messageID) }` is the deployment-fed
    external input (per-worker queue/lease); `Ack` confirms consumption to that
    source (LiteTopic/MQ/queue), distinct from local `Mailbox.Ack`.
  - `InternalSource { Take(ctx) }` and `InternalSink { Submit(ctx, evt) }` are
    activation-local self-inbound completion/progress events.
- Subscription (`manifest.Subscribe`, attention) is part of bus routing, not a
  mailbox method: effective subscription is
  `manifest.Subscribe ∩ identity.SubscribeAllow` and is matched before an event
  enters a worker's logical inbox.

## Value types

`Worker` (`ID`, `Start`) and `ManagedWorker` (`Stop`, `Shutdown`, `Snapshot`,
`Restore`) name the executable contract; `WorkerState` is `running` /
`suspended`. `Shutdown(ctx)` is the graceful-stop primitive; `Stop()` is kept
for compatibility callers that do not need a timeout-bounded shutdown.
`Placement` names where a worker runs (`in-process`, `managed-process`,
`unmanaged-process`). `WorkerManifest` is the single serializable declaration
(identity, params, placement/launch fields, display metadata, runtime
`Subscribe`); `SpawnSpec` wraps it with non-persisted `Connect` / `Build`
closures (transitional direct-connection assembly seam; standalone adaptation
replaces this with the deployment's worker port + activation inbox opener). `CreateOptions` carries the creation-only `corebus.IdentitySeed` and
`Ephemeral` flag outside the manifest; ACL initialization itself belongs to the
bus identity module (`IdentityController.SeedIdentity`). `WorkerPatch` is the partial edit
surface — `Params` merges, `Subscribe` replaces runtime interest when non-nil,
and ACL fields are deliberately absent. `WorkerInfo` is the single read view
(`running` / `suspended` / `stopped`, archived, protected, metadata).

## Boundaries

This package declares contracts, not mechanisms. Implementations live above:
`app/standalone` implements the local controllers and `core/runtime/lifecycle`
manages in-process instances; `app/distributed` provides manifest, identity,
directory and runtime services; `core/workers/host` consumes only
`ManifestController + LifecycleController`. `Subscribe` is runtime attention persisted in the worker config (effective =
`Subscribe ∩ SubscribeAllow`), not a bus ACL grant; `SubscribeAllow` belongs to
`core/itfs/bus.IdentityController`, and matching happens in bus routing. Credential
authentication is an ingress-gateway concern, not part of this contract layer.
