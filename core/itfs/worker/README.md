# worker — worker identity, placement and lifecycle contracts

`worker` is the contract layer for the workers a host owns: who they are, where
they run, how they are built and how their existence changes. It holds the
`Worker` / `ManagedWorker` interfaces, the `Placement` vocabulary, the serializable
`WorkerConfig` and `SpawnSpec`, the `WorkerInfo` read view, the `Tool`
declaration, and `Backend` — the single control surface a host worker depends
on. Implementations live above: `app/standalone/worker` implements `Backend`,
`runtime/workerctl` drives live `ManagedWorker` instances, and built-in workers
satisfy `ManagedWorker`.

## The shape

Two runtime interfaces. `Worker` is `ID()` plus `Start(ctx)` — the idle loop.
`ManagedWorker` adds `Stop()`, `Snapshot() ([]byte, error)` and `Restore([]byte)`,
the opaque-state pair that makes suspend/resume and crash recovery possible.
`WorkerState` names the two live states, `StateRunning` and `StateSuspended`.

`Placement` answers where a worker runs and who owns it. `PlacementInProcess` is
built by a type builder inside the host and fully host-managed (create, suspend,
resume, restart, destroy); `PlacementManagedProcess` is an OS process the host
launches and supervises (backoff restart, group kill); `PlacementUnmanagedProcess`
starts itself and dials in, so the host only declares it and issues its identity. An
empty placement in a `WorkerSpec` defaults to in-process.

Construction is split by durability. `WorkerConfig` is the serializable definition
— `ID`, `Type`, `Params`, display metadata (`Tags`, `Description`, `Label`), and
`PublishAllow` / `SubscribeAllow` as a seed for the bus identity. `SpawnSpec` adds
the non-persisted `Connect` / `Build` closures an assembly supplies to (re)create
a connection and instance, which is how a worker can disconnect on suspend and
reconnect on resume. `WorkerSpec` embeds `WorkerConfig` plus the launch fields
(`Command`, `Cwd`, `AcceptFrom`, `Ephemeral`).

`Backend` is `Lifecycle` + `Manifest`. `Lifecycle` is the runtime half: `Create`,
`Suspend`, `Resume`, `Restart`, `Destroy`, `Archive`, and `Protected` (may this
id never be suspended, restarted, archived or destroyed?). `Manifest` is the
declaration half: `Get`, `List(archived)`, and `Update(patch)`. `WorkerInfo` is
the one read view — identity, placement, state (`running` / `suspended` /
`stopped`), archived flag, and display metadata. `WorkerPatch` edits the
declared half with merge semantics for `Params`; the ACL is deliberately absent.

`Tool` is a schema-only capability declaration (`Name`, `Description`, JSON-Schema
`Parameters`, `Provider`). `ToolFunc` is the shared handler signature
`(ctx, args) (any, error)`, used by the workspace worker, returning
JSON-serializable content rather than an `llm` type.

## Boundaries

The package declares lifecycle, it does not perform it. There is no snapshot
format, no process supervision, no manifest store and no bus attachment here —
`workerctl` runs instances, the assembly implements `Backend`, and the bus control
plane owns durable ACLs. `Backend` intentionally excludes recovery: restoring
declared workers is the control plane's startup step and process liveness belongs
to the assembly. `WorkerPatch` cannot edit publish/subscribe grants, and an
unmanaged process is never launched or supervised by the host.

## Place in the ladder

An `itfs` package: interfaces and value types, no IO and no execution. The only
code is value-level (`SpawnSpec.ID`, `SpawnSpec.Type`, placement defaults). Above
it, `app/standalone/worker` satisfies `Backend`, `runtime/workerctl` holds
`ManagedWorker` instances, `workers/host` consumes `Backend`, and the project API
reads `worker.Manifest`.

## Usage sketch

```go
spec := worker.WorkerSpec{
    WorkerConfig: worker.WorkerConfig{ID: "w1", Type: "reason", Params: p},
    Placement:    worker.PlacementInProcess,
}
info, err := backend.Create(ctx, spec) // backend is a worker.Backend
```

The returned `WorkerInfo` is the identity the bus and the manifest use; for an
in-process worker the builder may have derived it (a workspace from its path).
