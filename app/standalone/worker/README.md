# worker — the standalone worker control plane

This package is the **complete worker control plane** for the standalone
deployment form. It owns every worker's declaration and lifecycle, assembles the
mechanisms it needs — the type table in `builtin`, the OS-child runtime in
`process`, and `core/runtime/lifecycle` — and exposes stable exits for the host
worker and the WebUI. The assembly injects storage providers once; from then on
the control plane recovers, runs and stops on its own.

```mermaid
flowchart TB
    HOST["host worker · on the bus"]
    API["project/api · read-only"]

    subgraph plane["app/standalone/worker"]
        CP["ControlPlane · assemble, recover, stop, CreateWorker transaction"]
        LOCAL["localState · shared dependencies / per-id locks"]
        MAN["manifestController · declarations only"]
        LIFE["lifecycleController · runtime + placement dispatch"]
        TYPES["builtin · the type table"]
        MECH["mechanisms · core/runtime/lifecycle and process"]
        MS["ManifestStore · storage boundary"]
    end

    HOST -->|"create transaction (CreateWorker)"| CP
    HOST -->|"writes · a request on the bus"| MAN
    HOST -->|"writes · a request on the bus"| LIFE
    API -->|"reads · in-process"| MAN
    CP --> MAN
    CP --> LIFE
    MAN --> LOCAL
    LIFE --> LOCAL
    MAN --> TYPES
    LIFE --> TYPES
    LIFE --> MECH
    MAN --> MS
```

`ControlPlane` owns the shared `localState` and focused controllers.
`manifestController` owns what a worker is; `lifecycleController` owns whether
and where it runs. `ControlPlane.CreateWorker` owns the cross-domain create transaction
(identity seed → manifest → activation → rollback) as a method on ControlPlane,
not a third controller abstraction. They share only dependencies
and per-worker locks through `localState` — there is no combined backend facade.

## Plane composition

| piece | responsibility | where |
|---|---|---|
| `core/runtime/lifecycle.Controller` | live in-process lifecycle: build (runtime or legacy channel), start, suspend (snapshot), resume, restart, destroy, checkpoint | `core/runtime/lifecycle` |
| `worker/runtimegateway.Gateway` | standalone WorkerRuntimeGateway: EventBus consumer owning per-worker logical inbox, activation lease/epoch, `ExternalSource`, and worker-runtime delivery | `worker/runtimegateway` |
| `process.Supervisor` | OS child lifecycle: launch, crash restart with backoff, stop, shutdown kill-tree | `process/` |
| identity provisioning | write identity/ACL for process placements; credentials are issued by gateway/auth | `process/provision.go` |
| `builtin.Registry` | which types exist, how each is built, which params each reads | `builtin/registry.go` |
| `ControlPlane` | owns the above, registers/recover direct builtins and the declared manifest set, exposes the exits | `controlplane.go` |

Neither library knows about placements. The control plane is what maps a
placement to mechanisms: `in-process` uses `lifecycle.Controller` plus the
local `runtimegateway.Gateway` (internal workers are built with `BuildRuntime`, an
injected `EventSender`, and a mailbox fed by a per-activation
`ExternalSource`); `managed-process` uses the supervisor plus provisioning;
`unmanaged-process` uses provisioning only. External/process workers still use
the legacy direct transport channel in this phase.

## Direct builtins vs declarative manifests

Two kinds of worker meet in this package:

- **Direct builtins** (`host`, `directory`, `history`, `timer`, `program`) are
  injected by the assembly through `RegisterBuiltins` from the code-owned table
  in `builtin/workers`. They have no manifest, fixed id/type and code-owned ACLs
  refreshed on every start; their state directory still lives under
  `workers/<id>/`. They appear in the roster as read-only `builtin` +
  `protected` entries and every host lifecycle/edit verb refuses them.
  App-hosted `credential` and `user` workers join the same synthetic roster
  through `RegisterHostedBuiltin`.
- **Declarative workers** (`reason`, `workspace`, `niq`, `mcp`) own the
  project's `workers.json` / `workers.archived.json` declarations and remain
  fully editable/spawnable.

## Manifest model

`worker.Manifest` is an alias of `core/itfs/worker.WorkerManifest`; standalone
persists that shape directly (no second declaration type):

```go
type WorkerManifest struct {
    ID          string
    Type        string
    Params      map[string]any
    Placement   Placement    // in-process / managed-process / unmanaged-process
    Command     []string     // managed-process
    Cwd         string       // managed-process
    Label       string
    Tags        []string
    Description string
    Subscribe   []event.EventPattern // runtime attention, not bus ACL
}
```

Bus identity — publish/subscribe grants, `AcceptFrom`, and runtime identity — is **not**
in the manifest. Creation-only input travels in `CreateOptions.Identity`
(`corebus.IdentitySeed`) and `CreateOptions.Ephemeral`. The unified create
transaction is `ControlPlane.CreateWorker`: it asks the bus identity
module (`SeedIdentity`) to initialize ACL from the type/placement default plus
the explicit seed, writes the manifest, activates, and compensates on failure.
`manifestController.Create` only writes the declaration.

`params` remains the single construction bag:

| placement | params | validation |
|---|---|---|
| `in-process` | builder construction params | the type's contract in `builtin` |
| `managed-process` | the child's **environment** | flat string map, valid env keys, no `NIQ_*` |
| `unmanaged-process` | not passed | must be empty |

## Files

| File | Responsibility |
|---|---|
| `controlplane.go` | `Config` / `ControlPlane`: `New`, `RegisterBuiltins`, `RegisterHostedBuiltin`, `Recover`, `Stop`, `CreateWorker` (unified create transaction), `Creator`, `ManifestController`, `LifecycleController`, the declarative type table (`RegisterBuilders`, `RegisterBuilder`, `Types`), `Manager`, app-hosted state helpers. |
| `local_state.go` | `localConfig` / `localState`: dependencies, per-id locks, protected set, builtin roster, ephemeral markers, manifest lookup helpers. |
| `manifest_controller.go` | `manifestController`: pure declaration plane `Get` / `List` / `Create` / `Update` / `Archive` / `Delete` / `Protected`. |
| `lifecycle_controller.go` | `lifecycleController`: runtime plane `EnsureActive` / `Deactivate` / `Suspend` / `Resume` / `Restart` / `Checkpoint` / `Destroy`, placement dispatch. |
| `roster_controller.go` | `WorkerRosterController`: management-plane worker list read model; merges identity/declaration/presence/activity and keeps the event-fed activity cache. |
| `manifest.go` | The declaration model alias, `Placement` helpers, display metadata validation, `SanitizeID`, `Instantiate` / `InstantiateForm`, and the `ManifestStore` interface. |
| `builtin/` | The type-table framework: registry, assembly context, spawn-parameter contract machinery and the identity a builder ensures. See [its README](builtin/README.md). |
| `builtin/workers/` | The entries: one file per built-in type (contract + builder + registration). See [its README](builtin/workers/README.md). |
| `process/` | Third-party process runtime: input contract (`spec.go`), provisioning (`provision.go`), supervision (`supervisor.go`), log/state dir naming (`ids.go`), platform shims. |

Runtime state (`state.json` / snapshots) is `lifecycle.WorkerStore`, implemented
by `store.NewState` (`app/standalone/store`). The direction is one-way by
design: `store` imports this package's value types (`Manifest`) and owns the
on-disk container (`WorkerSet`), while this package never imports `store` — it
drives the `ManifestStore` interface declared here and receives a
`*lifecycle.Controller` from the assembly.

## Flow

```
ManifestStore.List(false)
      │
      ▼
ControlPlane.Recover
      ├── direct builtins ........ identity refresh + lifecycle.Controller recover
      ├── in-process manifests ... lifecycle.Controller.RecoverAll (snapshot replay)
      └── process manifests ...... lifecycleController.Resume → provision → supervisor / identity only

ctx.Done (assembly)
      ▼
ControlPlane.Stop
      ├── manager.SnapshotAll   (while workers are still alive)
      ├── manager.StopAll
      └── supervisor.Shutdown
```

All lifecycle writes enter through `manifestController` / `lifecycleController`,
whether from the host worker, the WebUI, or startup recovery.

## Exits

| exit | shape | consumer |
|---|---|---|
| `ManifestController()` / `Manifest()` | `worker.ManifestController` (Get / List / Create / Update / Archive / Delete) | host worker, `project/api` |
| `LifecycleController()` | `worker.LifecycleController` | host worker, assembly recovery |
| `Creator()` | `worker.WorkerCreator` (unified create transaction) | host worker |
| `RegisterBuilders` / `RegisterBuilder` | the type table: one builder plus spawn-parameter check per type | the assembly (built-ins), out-of-tree types |
| `Manager()` | `*lifecycle.Controller` | builders that checkpoint a worker whose durable state changed at runtime |

The asymmetry is the design: **reads are in-process, writes are not.** The
manifest controller reaches `project/api` as an injected interface, so listing
the roster costs no bus round-trip.
