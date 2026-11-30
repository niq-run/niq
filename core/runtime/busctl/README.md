# busctl — the durable bus identity control plane

`busctl` owns the durable identity records — who may publish and subscribe —
and projects every change onto the runtime registry the engine routes through.
It is one half of a deliberate split: the **worker control plane**
(`app/standalone/worker`) answers "which worker exists and is running", while
`busctl` answers "who may say what on the bus". Neither imports the other; the
assembly wires them together so a worker's create/destroy registers/revokes its
identity — `app/standalone/project/run.go` calls `busctl.New(identityStore, registry)`
and `Seed`.

## The shape

`Manager` implements `corebus.Control` over two injected parts: a
`corebus.Store` — the single durable owner (a JSON file for standalone, a shared
key-value store for cluster, injected by the form) — and a
`corebus.IdentityRegistry`, the live projection the engine and transport read
(may be nil for callers that only want durable bookkeeping). `New(store, runtime)`
returns it, and the package asserts `var _ corebus.Control = (*Manager)(nil)`.
Every mutating method is durable first, projected second, so a crash can only
leave a grant that is already on disk:

- `Register` records a new identity (an existing id is an error), then projects.
- `SetCredential` writes a credential onto an existing identity, then projects;
  `UpdateACL` replaces both allow lists wholesale, then projects.
- `Revoke` deletes the durable record and clears the runtime projection; an
  unknown id is a no-op for the store, but the projection is still cleared, so a
  destroy cannot leave a temp/legacy identity routable.
- `Lookup` and `List` read the durable store (`List` sorts by worker id).

`Seed(exclude []string)` runs once at startup, before the bus serves connections,
so a remote worker authenticates on its first reconnect instead of waiting to be
re-provisioned. `exclude` names durable-but-not-routable ids (archived workers)
whose grants are kept for a restore; the assembly computes that set, so the
control plane stays ignorant of manifests. `project(runtime, id)` registers a
new id; for an existing one it re-registers when the credential or `Remote` flag
changed (that invalidates the connection the old credential authenticated) and
otherwise calls `runtime.Update` for the allow lists only.

## Boundaries

- **No IO of its own.** It never opens a file or database; persistence is the
  injected `corebus.Store`, and the live table is the injected registry.
- **Not the worker lifecycle.** It knows nothing of running processes; a
  suspension is a worker-control-plane event that merely calls `Revoke`/`Project`.
- **Host-launched children wait.** An identity that is `Remote` but has no
  `Credential` yet (`awaitingLaunch`) is reserved in the store but *not* projected:
  its credential is minted per launch into `eventbus.LayeredRegistry`'s temp tier,
  so its durable record must not appear routable before that launch provisions it.

## In the ladder, and a minimal use

`busctl` is `runtime`: it imports `itfs` (`corebus`, `event`) only and is imported
by the assembly and the worker-control-plane call sites. A minimal wiring:

```go
bus := busctl.New(store, registry) // store: corebus.Store from the form
if err := bus.Seed(archivedIDs); err != nil { /* startup */ }

_ = bus.Register(corebus.Identity{WorkerID: "asst", Type: "reason",
    PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")}})
_ = bus.Revoke("asst") // on worker destroy
```

The whole surface lives in `manager.go`: `Manager` and `New`, the `Control`
methods, and the `awaitingLaunch` / `project` helpers.
