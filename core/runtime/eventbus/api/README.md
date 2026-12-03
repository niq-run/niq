# api — the event-log and SSE face of the bus

`api` is the read-only observation face of the bus: it turns the `eventbus`
engine's routed events into a live stream and its persisted store into
paginated history. A WebUI, a CLI, or any external observer reads the system's
event flow here without being a worker on the bus. The standalone app
(`app/standalone/project/api`) consumes it — it builds an `EventLog`, registers
`engine.OnEvent(log.Hook())`, and serves results through its own HTTP mux.

## The shape

`EventLog` binds the `*eventbus.Engine` (real-time source) and an
`event.EventStore` (history). `NewEventLog(engine, store)` builds it; `Hook()`
returns the `func(event.Event)` callback the engine invokes for every routed
event, and the log fans each one out to matching subscribers.

`Filter` selects what a subscriber sees: `WorkerIDs` (with `WorkerRoles` to
narrow source vs target/recipient), `TraceID`, `RequestID`, `Type`, plus a
`Types` whitelist and an `ExcludeTypes`/`ExcludeTypePrefixes` blacklist where
`KeepTypes` lets a named few survive a hiding prefix (hide `worker.*` yet keep
`worker.input`). An empty field matches everything.

The reading methods:

- `FollowLive(ctx, filter)` subscribes live and returns a channel plus a
  **watermark** (the newest persisted event ID at subscription, filter-agnostic)
  and, when that newest event matches the filter, the event itself (`gapEvt`);
  it is in no history page, so this is its only delivery path. Events older than
  the watermark are skipped because `LoadBefore` will page them in.
- `LoadBefore(ctx, filter, anchor, limit)` pages history strictly before an
  anchor, newest-first.
- `ListByRequest(ctx, requestID)` returns every persisted event carrying a
  `request_id` (an invocation and its `request.*` reply) as a one-shot query.
- `Subscribe(ctx, filter)` is the raw real-time channel; `FollowLive` layers
  the watermark over it.

`Server` is a self-contained HTTP face (`NewServer(log, engine, addr)`, `Start`,
`Handler`) exposing `GET /api/stream` (SSE + history),
`GET /api/events/before/{id}` (pagination), and `GET /api/workers` (online
ids). The app here builds its own mux around `EventLog`/`Filter` rather than
mounting `Server`, so `Server` is available standalone but not wired in.

## Boundaries and place in the ladder

It only **observes**: no writes, no routing, no identity management. A slow
subscriber drops events rather than blocking the engine. It reads `itfs`
(`event`) and `runtime/eventbus`, and is consumed by `app/`, never `kit`. The
HTTP handlers do no filtering themselves; they pass a `Filter` to the log so
the live stream and history share one matching rule.
