# worker — the standalone worker control plane

This package is the **complete worker control plane** for the standalone
deployment form. It owns every worker's manifest and lifecycle, assembles the
mechanisms it needs — the type table in `builtin`, the OS-child runtime in
`process`, and `workerctl` from core — and exposes stable exits for the host
worker and the WebUI. The assembly injects storage providers once; from then on
the control plane recovers, runs and stops on its own.

```mermaid
flowchart TB
    HOST["host worker · on the bus"]
    API["project/api · read-only"]

    subgraph plane["app/standalone/worker"]
        CP["ControlPlane · assemble, recover, stop"]
        BE["backend · placement, lifecycle, manifest edits"]
        TYPES["builtin · the type table"]
        MECH["mechanisms · workerctl and process"]
        MS["ManifestStore · storage boundary"]
    end

    HOST -->|"writes · a request on the bus"| BE
    API -->|"reads · in-process"| BE
    CP --> BE
    CP --> MECH
    CP --> MS
    BE --> TYPES
    BE --> MECH
    BE --> MS
```

The picture is about doors, not inventory: the WebUI has only one. It reads the
roster in-process through the injected `Manifest`, and every write it makes is a
bus request to the `host` worker — the path an agent's tool call takes.
`ControlPlane` assembles the backend and the two mechanisms and reads the
manifest set at recovery; the backend routes each placement to a mechanism, owns
the manifest edits, and persists through the injected `ManifestStore`.

The package's other inputs — the worker types it builds, `provider`, the
eventbus, the bus control plane — are inventory rather than shape; they are
listed in [Plane composition](#plane-composition) and [Files](#files).

## Plane composition

| piece | responsibility | where |
|---|---|---|
| `workerctl.Manager` | live instance lifecycle: build, spawn, suspend (snapshot), resume, restart, destroy, checkpoint | `core/runtime/workerctl` |
| `process.Supervisor` | OS child lifecycle: launch, crash restart with backoff, stop, shutdown kill-tree | `process/` |
| identity provisioning | mint credentials, register identities with the bus control plane | `process/provision.go` |
| `builtin.Registry` | which types exist, how each is built, which params each reads | `builtin/registry.go` |
| `ControlPlane` | owns the above, registers/recover direct builtins and the declared manifest set, exposes the exits | `controlplane.go` |

Neither library knows about placements. The control plane is what maps a
placement to mechanisms: `in-process` uses the manager, `managed-process` uses
the supervisor plus provisioning, `unmanaged-process` uses provisioning only.

## Direct builtins vs declarative manifests

Two kinds of worker meet in this package:

- **Direct builtins** (`host`, `directory`, `history`, `timer`, `program`) are
  injected by the assembly through `RegisterBuiltins` from the code-owned table
  in `builtin/workers/direct.go`. They have no manifest, fixed id/type and
  code-owned ACLs refreshed on every start; their state directory still lives
  under `workers/<id>/`, so the timer snapshot survives the transition. They
  appear in the roster as read-only `builtin` + `protected` entries and every
  host lifecycle/edit verb refuses them. App-hosted `credential` and `user`
  workers join the same synthetic roster through `RegisterHostedBuiltin`.
- **Declarative workers** (`reason`, `workspace`, `niq`, `mcp`) own the
  project's `workers.json` / `workers.archived.json` declarations and remain
  fully editable/spawnable. Templates only seed these types; migration removes
  legacy direct-builtin declarations from projects and templates.

## Manifest model

A manifest is one declarative worker's persisted definition (`workers.json` /
`workers.archived.json`):

```go
type Definition struct {
    ID     string
    Type   string
    Params map[string]any   // the ONLY construction input
}

type Manifest struct {
    Definition
    Placement Placement       // in-process / managed-process / unmanaged-process

    Label       string
    Tags        []string
    Description string

    Command []string          // managed-process
    Cwd     string            // managed-process
}
```

Bus identity — publish/subscribe grants and credentials — is **not** here. The
bus control plane (`core/itfs/bus.Control`, implemented by
`core/runtime/busctl`) is its single owner. `params` remains the single
construction bag:

| placement | params | validation |
|---|---|---|
| `in-process` | builder construction params | the type's contract in `builtin` |
| `managed-process` | the child's **environment** | flat string map, valid env keys, no `NIQ_*` |
| `unmanaged-process` | not passed | must be empty |

## Files

Three files, because the package holds three things: how the set is assembled
and recovered, what a manifest is, and what happens to one.

| File | Responsibility |
|---|---|
| `controlplane.go` | `Config` / `ControlPlane`: `New`, `RegisterBuiltins`, `RegisterHostedBuiltin`, `Recover`, `Stop`, `HostBackend`, `Manifest`, the declarative type table (`RegisterBuilders`, `RegisterBuilder`, `Types`), `Manager`, app-hosted state helpers. |
| `manifest.go` | The model and its storage boundary: `Definition` / `Manifest` for declarative workers, `Placement` / `PlacementOf`, display metadata validation, `SanitizeID`, `Instantiate` / `InstantiateForm`, the lowering to `WorkerConfig` / `WorkerSpec`, and the `ManifestStore` interface. |
| `backend.go` | `worker.Backend`: placement routing, lifecycle verbs, manifest edits, archive, protected ids, per-id serialization, and the read-only synthetic builtin roster. |
| `builtin/` | The type-table framework: the registry, the assembly context, the spawn-parameter contract machinery and the identity a builder ensures. See [its README](builtin/README.md). |
| `builtin/workers/` | The entries: one file per built-in type (contract + builder + registration). See [its README](builtin/workers/README.md). |
| `process/` | Third-party process runtime: its own input contract (`spec.go`), provisioning (`provision.go`), supervision (`supervisor.go`), log/state dir naming (`ids.go`), platform shims (unix/windows). |

Runtime state (`state.json` / snapshots) is `workerctl.WorkerStore`, defined in
`core/runtime/workerctl` and implemented by `store.NewState` (`app/standalone/store`).
The direction is one-way by design: `store` imports this package's value types
(`Manifest`) and owns the on-disk container around them (`WorkerSet`), while this
package never imports `store` — it drives the `ManifestStore` interface declared
here and receives a `*workerctl.Manager` from the assembly.

## Where a backend comes from

Two sources, one rule: **what a manifest can describe, the builder constructs;
what it cannot, the assembly injects.**

| backend | source | why |
|---|---|---|
| `reason`, `workspace`, `mcp`, `niq` | declarative builder from `params` + ambient services | project-owned, configurable, spawnable |
| `host`, `directory`, `history`, `timer`, `program` | **assembly direct injection** via `workers.Direct` + `ControlPlane.RegisterBuiltins` | fixed infrastructure singletons; no declaration, state still under `workers/<id>/` |
| `credential`, `user` (hosted) | **assembly** through `credential.New` / `user.New`, plus `RegisterHostedBuiltin` for the roster | process-local workers with no manifest or builder |

Those four declarative types are what `workers.Register` registers; the five
direct infrastructure types are returned by `workers.Direct` only. `type:
interface` and the hosted workers have no declarative builder, so they are not
spawnable.

## Flow

```
ManifestStore.List(false)
      │
      ▼
ControlPlane.Recover
      ├── in-process ....... workerctl.Manager.RecoverAll (snapshot replay)
      └── process .......... backend.Resume → provision → supervisor / identity only

ctx.Done (assembly)
      ▼
ControlPlane.Stop
      ├── manager.SnapshotAll   (while workers are still alive)
      ├── manager.StopAll
      └── supervisor.Shutdown
```

All lifecycle writes enter through `backend.go`, whether from the host worker,
the WebUI, or startup recovery.

## Exits

| exit | shape | consumer |
|---|---|---|
| `HostBackend()` | `worker.Backend` (Lifecycle + Manifest, no ACL) | the host worker, whose tools are on the bus |
| `Manifest()` | `worker.Manifest` (Get / List over `WorkerInfo`) | `project/api` — the WebUI's read view |
| `RegisterBuilders` / `RegisterBuilder` | the type table: one builder plus spawn-parameter check per type | the assembly (built-ins), out-of-tree types |
| `Manager()` | `*workerctl.Manager` | builders that checkpoint a worker whose durable state changed at runtime |
| HTTP | — | deferred |

The asymmetry is the design: **reads are in-process, writes are not.** `Manifest`
reaches `project/api` as an injected interface, so listing the roster costs no
round trip. Every write — spawn, suspend, resume, restart, destroy, archive, and
the `update` that edits a declaration — is a bus request to the `host` worker,
which calls the same backend an agent's tool call reaches. A human action and an
agent action are therefore one operation, in one event stream; the WebUI has no
privileged path of its own. ACL edits take neither road: identity is the bus
control plane's, so they never touch a lifecycle backend.

## Invariants

- **One-way dependency.** This package never imports `app/standalone/project`.
  Manifests go through `ManifestStore`; the process subpackage never imports
  this package.
- **One construction owner.** `params` is the only construction input; typed
  fields were folded into it by the migration and by the WebUI form.
- **The resolved manifest wins.** A builder may derive an id (workspace from its
  path); the manager records what the builder produced.
- **Identity is the bus control plane's.** Grants and credentials live in the
  bus identity store. Declarative workers seed a grant on first connect and
  never overwrite an existing one; direct/hosted builtins refresh their
  code-owned ACL on every start (`builtin.RefreshIdentity`) and the API refuses
  ACL edits for them.
- **Local process credentials are ephemeral.** managed-process tokens are minted
  per launch and never persisted; unmanaged-process credentials are durable.
- **Validation at the spawn boundary only.** Recovery deliberately skips the
  param check so an accepted manifest is not stranded by a retired key.
- **Legacy lives in the migration.** `store/migrate` converts old project and
  template files once at startup, gated by the `.compatibility` marker; runtime
  reads schema 2 only.

## Editing vs. lifecycle

`Update` and `Archive` are the two non-lifecycle verbs. Both take the same
per-id lock as the lifecycle verbs, so an edit cannot interleave with a stop.

- `Update` rewrites the manifest only, and validates the RESULT (display
  metadata limits plus the placement's param contract). Nothing is restarted:
  params are build input, so they apply on the next start.
- `Archive` is one move: stop a live worker, move the manifest to the archived
  file, drop the *runtime* identity (the durable grants stay, so a restore
  resumes with them). Restoring moves it back and starts it again. It is
  idempotent in both directions.

ACL editing is deliberately not here: it is an identity write, performed by the
WebUI against the bus control plane.
