# event — the wire vocabulary and store contracts of the event bus

`event` defines what an event is and how the bus talks about it: the `Event`
record, the universal event type names, the subscription and publish patterns,
the request/reply convention, and the read-side store interfaces. Nothing here
routes or persists anything — `runtime/eventbus` owns both — but every party
agrees on this vocabulary first. The bus engine, the identity registry, built-in
workers, `kit/baseworker`, the history worker and the event-log read paths all
import it.

## The shape

`Event` is the unit. It carries its own `ID` (a time-ordered UUIDv7), a `Type`,
the source `WorkerId`, an optional `TargetWorkerID` for directed sends, a
`RequestId` for request/reply pairing, `Async` on invocation requests whose
caller will not wait for the reply (replies do not echo it), the `Payload`, plus `TraceID`, `Transient`,
`ExcludeWorkerID`, `Recipients` (filled in by the engine while routing),
`ExpiresAt` (Unix ms freshness deadline; 0 = never) and `Attempt` (delivery attempt,
0/unset = first; `RequestId` stays stable across retries).
`event.New` stamps the defaults, including `SpecVersion` and `StatusCreated`;
`CanonicalizePayload` rewrites the payload to a JSON-generic tree so an in-process
event and a transport-decoded one reach a consumer in the same shape.

`EventType` constants are the universal protocol: presence and lifecycle
(`worker.ready`, `worker.gone`, `worker.health`, `worker.readme`, `worker.input`,
`worker.abort`, `worker.discover`), the reply family (`request.completed`,
`request.failed`, `request.rejected`, `request.canceled`, `request.progressed`, `request.cancel`), and
`elicitation.request` / `elicitation.response` / `elicitation.dismiss` (legacy
`approval.*` / `credential.prompt.*` names stay readable for old logs only).
Worker-specific families such as
`reason.*` and `timer.*` are deliberately absent — their owning workers define
them.

Two pattern types describe grants. `EventPattern` says what a worker receives:
a type rule plus an optional source restriction. `PublishPattern` says what a
worker may publish: a type rule plus an optional target restriction. They are
value types only: the matching and coverage rules live in `core/kit/helper`
(`PatternMatches`, `EventPatternMatches`, `PublishPatternSendAllowed`,
`PublishPatternBroadcastAllowed`, `EventPatternCovers`), so this contract package
stays interfaces and value types. `"*"`, exact, and `"Prefix.*"` (which also
matches the bare prefix) are the type syntax; an empty pattern matches nothing,
so a misconfigured subscription fails closed.

Replies follow one convention. A request carries `RequestId`; the responder
echoes it on a `request.*` event. `ReplyValue` returns the payload itself for an
object reply or its `"result"` entry otherwise, and `ReplyText` renders that as
text (a string verbatim, anything else as JSON). `"content"` is the second
reserved key, used by the reason worker to decode multi-modal blocks.

Persistence is read-only here: `EventStore` (`List`, `Get`), `AppendStore`
(`EventStore` plus `Append`, for backends), `QueryOpts` (limit, time and id
cursors, worker ids and `RoleSent`/`RoleReceived`, trace/request filters, type
include/exclude lists, ordering), and the `StatusCreated`/`StatusRouted`/
`StatusDelivered` stages.

## Boundaries

The package defines events, not a bus. It does not route, deliver, order or
persist; the engine performs the writes during routing and workers are told not
to call `Append` directly. It has no transport, no credentials and no worker
registry. Pattern matching is type/source selection only — authorization
decisions such as `BroadcastAllowed` are expressed here, but enforcement lives
in the engine. `New` only fills fields; it attaches no semantics to any type,
and there is no event-specific behaviour for `reason.*` domains.

## Place in the ladder

`event` is an `itfs` package: interfaces and value types only. Value-level code
here is limited to construction/serialization (`New`, `CanonicalizePayload`,
`ReplyValue`/`ReplyText`, pattern JSON decoding) — no IO and no routing. Pattern
matching/coverage rules live one layer up in `core/kit/helper`. Its
implementations sit above: `runtime/eventbus.MemoryEventStore` and the SQLite
store in `app/standalone/store/event` satisfy `AppendStore`/`EventStore`;
`core/itfs/bus` embeds the patterns in `Identity`.

## Usage sketch

```go
evt := event.New(event.TypeWorkerInput, "ui", map[string]any{"text": "hi"})

sub := event.NewPattern("worker.*") // any source
if sub.Matches(evt) { /* deliver */ }

reply := event.New(event.TypeRequestCompleted, "ws",
    map[string]any{"result": "ok"})
text := event.ReplyText(reply.Payload) // "ok"
```
