# niq event bus — core protocol

The bus is the sole communication medium for all workers in a niq swarm. This
package declares the transport-neutral protocol contracts; concrete routing,
queues, wake activation and transports live in runtime/deployment packages.

## Contract layers

```text
Identity / ACL / effective subscription     (control-plane semantics)
        │
Bus operations: EventSender / Router / EventSink  (transport-neutral semantics)
        │
Worker-facing port + activation mailbox     (no connection lifecycle)
        │
Deployment transport adapter                (in-process / HTTP / SSE / MQ)
```

## Identity and ACL

`Identity` is an offline registration record. It persists independently of any
runtime activation. It carries:

- `WorkerID` — unique bus address
- `Type` — worker type label
- `Remote` — whether the identity may connect over remote transport
- `PublishAllow` — what the worker may publish
- `SubscribeAllow` — subscription grant/upper bound
- `AcceptFrom` — optional directed-send allowlist

`IdentityController` is the authoritative control-plane contract for identity
and ACL state. Credential authentication belongs to the ingress gateway.

## Subscription and attention

- `Identity.SubscribeAllow` is the authorization cap (what the bus is allowed to
  deliver).
- `WorkerManifest.Subscribe` is the worker's runtime attention, a narrowing
  subset of `SubscribeAllow`; empty means no extra narrowing.
- Effective broadcast subscription is
  `manifest.Subscribe ∩ identity.SubscribeAllow`.
- Subscription matching belongs to bus routing/ingress, not to a mailbox. It is
  an identity/manifest fact that survives suspend/resume.

## EventSender, Router and EventSink

Workers and callers use the event-facing outbound capability:

```go
type EventSender interface {
    Send(ctx context.Context, evt event.Event, targets ...string) error
    Broadcast(ctx context.Context, evt event.Event) error
}
```

There is no connection ID, no `Receive`, no `Close`, no bus/channel concept and
no assumption that a live channel exists.

The EventBus authenticated operation surface is `Router`:

```go
type Router interface {
    Send(ctx context.Context, from string, evt event.Event, targets ...string) error
    Broadcast(ctx context.Context, from string, evt event.Event) error
}
```

`from` is the authenticated sender identity passed by the transport/API
adapter. Router owns ACL, target resolution and effective subscription matching.
Routed target events go to one or more downstream `EventSink`s:

```go
type EventSink interface {
    Deliver(ctx context.Context, target string, evt event.Event) error
}
```

The EventBus is conceptually `Router + Store`; the downstream
`WorkerRuntimeGateway` is a consumer of the EventBus, not part of it, and owns
the per-worker inbox, activation lease/epoch, wake and final delivery to worker
runtimes.

## Inbound delivery

Inbound contracts live in `core/itfs/worker`:

- `Mailbox.Take(ctx)` claims the next activation-local delivery;
- `Mailbox.Ack(seq)` releases the local window and acknowledges an external
  delivery to its source;
- `CloseInbound` / `Drain` provide graceful shutdown;
- `ExternalSource.Take/Ack` is the deployment-supplied external feed
  (per-worker queue/lease); `InternalSource.Take` + `InternalSink.Submit` are
  activation-local self-inbound events.

A worker identity's logical inbox/queue is deployment-owned and intentionally
not a core bus service contract: standalone uses its local WorkerRuntimeGateway, while a
distributed deployment can use an intake topic → per-worker queue/LiteTopic →
RPC delivery pump. The bus does not call `EnsureActive` and does not own worker
lifecycle.

## Direct-connection transport compatibility

`BusSideChannel` and `WorkerSideChannel` in this package are direct-connection
(standalone/HTTP/SSE) transport adapters kept transitionally. They are not the
core distributed bus model: MQ/queue transports have no bus-side per-worker
connection. New worker code must depend on `EventSender`, not
`WorkerSideChannel`.

## Presence

`worker.ready` / `worker.gone` are activation-lifecycle events. They must not be
derived implicitly from a transport channel connecting/disconnecting or from a
logical inbox being registered.
