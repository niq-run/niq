# lifecycle — live worker instances and their lifecycle

`lifecycle` owns what actually runs. It turns a serializable
`worker.WorkerManifest` into a `worker.SpawnSpec` through an injected `Builder`,
then builds, connects, starts, snapshots, suspends, resumes, restarts and
destroys the instance. The control plane and the project assembly drive it, and
it deliberately knows nothing about event types, subscriptions or placements.

External effects are two explicit ports, not imports:

- `WorkerStore` (`SaveState` / `LoadAll` / `Delete`) persists the runtime half
  of a worker — `StateRecord{ID, State, Snapshot}`. The definition half (id,
  type, params) belongs to the declaring layer. Optional point-read extensions
  (`LoadState(id)` / `LoadStateStatus(id)`) let recovery avoid scanning every
  worker file and let lazy workers check only their lifecycle state without
  loading a snapshot.
- `SetSpawnHook` records a worker created at runtime so it survives a restart;
  if the hook fails, `Create` rolls the worker back rather than leaving a live
  instance with no durable declaration.

## Lifecycle

`New(Config{Store, Build})`; `Store` is optional (nil disables persistence).
`Create` builds the spec, then `spawn` connects, builds and starts it, and
returns the spec's *resolved* `Manifest` (a builder may derive the id). A
duplicate is rejected before a connection is opened, and a race that slips
past is stopped and closed rather than leaked.

`Suspend` snapshots before stopping (for a consistent state), then stops the
instance and closes its channel, keeping the spec and snapshot for a later
`Resume`, which reconnects, rebuilds, restores the snapshot and starts.
`Checkpoint` is the worker's own "durable state changed" signal: it snapshots a
running worker and persists it without waiting for a suspend. `Destroy` stops
first and deletes persisted state only if the stop succeeded. `Restart` is
suspend-then-rebuild: it replays the state the worker already persisted, except
across a type change, where the blob belongs to another implementation and is
dropped.

Recovery has two entry points: `RestoreAndRun` (build + restore + start from
persisted params and snapshot) and `RestoreSuspended` (materialize as suspended,
keeping the snapshot for a later `Resume`). `RecoverAll` is the single startup
call — it builds the specs first, reads only the records each one needs (using
the point/status extensions when available), then re-materializes each declared
config per its persisted state, treating "declared but never started" as a
fresh start. A `SpawnSpec` marked `LazyRestore` starts without receiving a
snapshot: it uses its own assembly-injected callback to load state on first
use, and recovery never writes an empty snapshot over the persisted one.
`SnapshotAll` and `StopAll` are the shutdown path; `SnapshotAll` skips an
untouched lazy worker (one exposing `Restored() == false`) so shutdown does not
force the load it deferred.

## Concurrency

Lifecycle operations are serialized per worker id by a mutex from the `locks`
map; the registry mutex protects only the entry table, and slow work (Build,
Connect, Start, Stop, Snapshot, store I/O) runs outside it. `Checkpoint`
intentionally skips the per-id lock — it runs on the worker's own goroutine
and may overlap a suspend — and uses a snapshot sequence number so a checkpoint
that completed while a worker was stopping is not overwritten by the older
snapshot taken before `Stop`. `suspendLocked` keeps a newer checkpoint's blob,
and `Checkpoint` refuses to resurrect a worker that is no longer running.

## Boundaries

The `Builder` comes from the assembly, which owns the type registry and the
transport; validation there is what makes a rejected spawn leave nothing
behind. The store's on-disk layout belongs to the assembly. `List` reports
identity, type and state — placement is filled in by the control plane from
the manifest, not here. The protected set (workers that may not be suspended,
restarted or destroyed) is supplied to `RecoverAll`, not decided here. There is
no event, subscription or ACL logic anywhere in this package.

## Place in the ladder, and a sketch

It is `runtime/lifecycle`: a mechanism above the transport, used by
`app/standalone/worker/controlplane.go` and the workers' builders.

```go
mgr := lifecycle.New(lifecycle.Config{Store: stateStore, Build: types.Build})
mgr.SetSpawnHook(declareWorker)          // func(worker.WorkerManifest) error
if err := mgr.RecoverAll(ctx, configs, protect); err != nil { /* ... */ }

cfg, err := mgr.Create(ctx, requested)   // cfg is the resolved manifest
_ = mgr.Suspend("timer")
_ = mgr.Resume(ctx, "timer")
```

Three files: `lifecycle.go` (the `Controller` and every operation), `store.go`
(`WorkerStore` and `StateRecord`), `manager_test.go` (recovery, restart,
checkpoint, protection, rollback).
