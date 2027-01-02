# builtin — the framework of the type table

`builtin` is what a worker type registers into. It owns the registry, the
assembly context a builder reads, the spawn-parameter contract machinery, and
the bus identity a builder ensures — and nothing about any particular type.

The types themselves are one directory down, in
[`builtin/workers`](workers/README.md): one file per type. The split is the
point — a table is *a registry plus entries*, and a different deployment form
can keep this framework and ship a different set of entries.

```
worker (control plane)      manifest model, placement, lifecycle
        │  workers.Register(ctx, registry)      ← the entries
        ▼
builtin/workers             one file per type: contract + builder + registration
        │
        ▼
builtin                     Registry, BuildContext, contract machinery, identity
        │
        ├── core/workers/*   the worker implementations themselves
        └── worker/process        for the types that need an OS child
```

## The registry

`Registry` is the table: type label → builder + parameter check, plus the
accepted-key list each registration recorded.

| method | who calls it |
|---|---|
| `Build(cfg)` | `lifecycle.Controller`, as its one injected `Build` function |
| `Validate(cfg)` | the backend, at the two write boundaries (create, update) |
| `RegisterType(typ, specs, ctx, defaultIdentity, build)` | the entries, through `workers.Register` |
| `RegisterBuilder(typ, build, check)` | the seam for out-of-tree types and tests |

`Validate` is deliberately not called on recovery: a manifest already accepted
must not be stranded by a stricter check added later.

`Build` receiving one function is why `lifecycle.Controller` never learns that types
exist — and why the entries can move without touching it.

## The contract machinery

`CheckSpawnParams(typ, accepted)` turns a type's accepted-key list into the
validator `RegisterType` installs: an unknown key is rejected with the list of
keys the type does read. `ValidateProcessParams` is the separate rule for the
one placement whose params are not construction input but the child's
environment (a flat string map, no `NIQ_*`).

## Identity defaults and projection

Each `RegisterType` carries the type's explicit default `corebus.IdentitySeed`;
the creation/recovery path reads it via `Registry.DefaultIdentity(typ)` and the
bus identity module initializes the ACL. Builders no longer seed identity inside
their connect closure. `ProjectIdentity(control, identity)` is the connect-time
entry point: it re-projects an already-existing durable identity (for example
after an archive dropped the runtime projection) and errors if identity was
never initialized.

## Files

| File | Responsibility |
|---|---|
| `registry.go` | The package doc, and `Registry`, `NewRegistry`, `RegisterType`, `RegisterBuilder`, `Build`, `Validate`, `Types`, `Accepted`, plus the `SpecFunc` signature a type's builder has. |
| `names.go` | Fixed worker ids/types and the direct-builtin type predicate (`IsDirectBuiltinType` / `IsDirectBuiltinID`) shared by migration and the assembly. |
| `direct.go` | `Direct` descriptor and `RefreshIdentity`: code-owned identity/ACL refresh for assembly-injected builtins (declarative workers use the bus identity module at creation/recovery). |
| `context.go` | `BuildContext`: what the assembly injects into a builder — the bus control plane, the standalone internal inbox dispatcher (or legacy listener for isolated tests), the instance manager for checkpoints, the provider loader, the programs root, the event store, and the lifecycle backend the host worker drives. A field is here only if some builder reads it. |
| `params.go` | `CheckSpawnParams`, `ValidateProcessParams`. |
| `identity.go` | `ProjectIdentity` (re-project an existing durable identity at connect); `RefreshIdentity` in `direct.go` (authoritative for builtins). |
| `identity_test.go` | Projection of durable grants and missing-identity error. |

## Invariants

- **No type knowledge.** Nothing here names a worker type; the constants are the
  three ids the *assembly* needs, and the interface type is named only to say it
  has no builder.
- **`BuildContext` carries only what a builder reads.** It is an injection bag,
  not a mirror of the assembly: a field nobody reads is removed rather than
  filled.
- **One build function out.** `Registry.Build` is the single `Build` that
  `lifecycle.Controller` sees.
- **Validation is a write-boundary check.** Unknown parameters fail before a
  worker exists and before a manifest is persisted; recovery skips the check.
- **A stored grant is authoritative.** Identity seeding lives in the bus module;
  this framework only supplies type defaults and projects existing identity.
