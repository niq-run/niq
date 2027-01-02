# eventbus — the routing engine and the pieces a bus needs to exist

`eventbus` is the built-in implementation of the bus protocol declared in
`core/itfs/bus`: it holds every online worker's channel, decides where each
event goes, keeps the identity table the router consults, and defines the
token and persistence seams remote transports build on. It is a mechanism, not
a worker — it lets workers connect, route, and recover, but does no work itself.
The assembly (`app/`) builds an `Router`, seeds the local identity table, and
attaches transports (`httptrans`, `inprocess`) that call into it.

## The routing loop

`Router` is a data structure with methods, not a goroutine owner. It owns the
`registry`, an optional `store`, a slice of `corebus.EventSink`s (currently the
standalone WorkerRuntimeGateway) and `onEvent` hooks; `NewRouter(registry,
store)` builds it, and a nil `store` disables persistence. Legacy direct/external
connections are still carried by `channels map[string]BusSideChannel` during the
external-worker migration; internal workers are delivered through `EventSink`s,
never per-worker endpoints.

`Attach(ctx, engine, workerID, ch)` makes it live: it calls `Router.Connect`,
then starts one `watch` goroutine that reads `corebus.Request`s from
`ch.Receive(ctx)` and calls `Router.HandleRequest(ctx, req, workerID)` for each,
then `DisconnectChannel` when the stream closes. Both legs are `recover`-guarded
because routing is the widest surface and a goroutine panic is process-fatal.
`HandleRequest` dispatches on `corebus.RequestSend` (deliver to each target via a
legacy channel or an EventSink; a single-target send records
`TargetWorkerID`) and `corebus.RequestBroadcast` (deliver to online workers
whose `SubscribeAllow` matches via `patternMatchesAny`, which delegates to
`event.EventPattern.Matches`). The authenticated operation surface is
`Router.Send(ctx, from, ...)` / `Router.Broadcast(ctx, from, ...)`.

Each event is canonicalized at ingress (`ingressEvent` → `event.CanonicalizePayload`),
giving a uniform JSON-generic payload and an owned deep copy; an `auditCopy` is
taken before delivery so a handler mutating its payload cannot rewrite history or
race the log's encoder. `Connect` lets a reconnect replace a stale channel;
`Disconnect`/`DisconnectChannel` broadcast a transient `worker.gone` for legacy
transport connections. Internal worker activation end calls
`Router.BroadcastGone` from the WorkerRuntimeGateway. Sends are
checked against the sender's `PublishAllow` and the target's `AcceptFrom`;
broadcasts against `PublishAllow` alone. An undeliverable request gets a
`request.rejected`/`request.failed` reply rather than a silent drop.

## Identity, memory tiers and tokens

The eventbus-local `IdentityTable` contract is a runtime read projection, not
the bus authority: durable identity, ACL and credential transactions belong to
`bus.IdentityController` implementations. Three implementations cover runtime
testing/contexts: `MemoryIdentityRegistry` (the runtime table), `FileIdentityRegistry`
(a JSON file for standalone hosts and tests — explicitly *not* a project's durable
owner), and `LayeredRegistry` (a memory tier read through to a durable table,
holding host-launched temp identities; temp and durable ids cannot shadow each
other, and the tier dies with the process).

Persistence is a hook: `persistEvent` writes to `store.Append` when configured and
always fans out to `onEvent`. `Transient` events (streaming deltas, presence) are
delivered live but never written, so they do not crowd durable history; a reply
echoing a transient `request_id` inherits that non-durability for a
`transientReqTTL` window. `request.progressed` is durable stage progress; even
if a legacy producer marks it `Transient`, the bus never treats its
`request_id` as a transient request, so the final `request.completed` still
persists. `PersistStats` exposes `(total, dropped)` counters;
`MemoryStore` is an in-memory `AppendStore`/`Store` with the same
filter and pagination rules as the durable stores.

Signed bus tokens live here, not in any one transport: `TokenSigner` mints and
verifies HMAC-SHA256 tokens over `TokenClaims{WorkerID, IAT, EXP, JTI}`, and
`httptrans` calls `Verify` at its connect/publish boundary to derive the caller's
identity from the token rather than a self-declared `worker_id`. `Identity.Remote`
gates who may do so; managed in-process workers stay `Remote=false`. Verification
failures return typed sentinels (`ErrNoSigner`, `ErrInvalidToken`,
`ErrTokenExpired`, `ErrTokenRevoked`).

## Boundaries

- Starts no goroutines of its own — concurrency lives in the transport's
  `Attach`/`watch` goroutine and the observer's `Subscribe`.
- Does not own durable identity: that belongs to the deployment's
  `bus.IdentityController`; this package only carries the local live projection.
- Speaks no wire protocol: `httptrans`/`inprocess` implement `BusSideChannel`.
- Is never a worker: no roster identity, and peers never address it over the bus.

## In the ladder, and a minimal wiring

`eventbus` sits in `runtime` — it imports `itfs` (`corebus`, `event`) only and is
imported by `runtime/transport` and the `workers` assembly, never by `kit`.

```go
reg := eventbus.NewMemoryIdentityRegistry() // or a LayeredRegistry over a seeded tier
store := eventbus.NewMemoryStore()     // nil to disable persistence
router := eventbus.NewRouter(reg, store)
router.AddSink(workerRuntime) // internal WorkerRuntimeGateway

eventbus.Attach(ctx, router, workerID, ch)  // legacy external/direct connection only
```

A transport's accept loop calls `Attach` (`inprocess/listener.go` shows the
pattern); remote transports hold a `*TokenSigner` and call it after `Verify`.

## Files

| File | Responsibility |
|---|---|
| `router.go` | `Router`: ACL checks, Send/Broadcast routing over EventSink(s), legacy channel compatibility, transient-request tracking, persist hook, `onEvent` hooks, `PersistStats` |
| `attach.go` | `Attach`/`watch`: `Connect` + the per-connection goroutine that reads `Request`s, calls `HandleRequest`, then `DisconnectChannel` |
| `memory_registry.go` | `MemoryIdentityRegistry`: the runtime identity table |
| `registry.go` | `FileIdentityRegistry`: JSON-file identity registry; also carries the package doc |
| `layered.go` | `LayeredRegistry`: memory tier over a durable registry for process-lifetime temp identities |
| `store.go` | `MemoryStore`: in-memory `AppendStore`/`Store` with filtering and pagination |
| `token.go` | `TokenSigner`, `TokenClaims`, sentinel errors: self-contained signed bus tokens for remote transports |
