# httptrans — the HTTP/SSE transport for remote workers

`httptrans` is how the bus reaches a worker outside its process. `Server` is
the bus's end — the listening "guard tower" a remote worker dials into — and
`WorkerSide` is the worker's end, used by the `niq` link worker, the ACP IDE
client and the Go SDK (`sdk/go/worker`). Above it, a worker holds a
`WorkerSideChannel` and the engine a `BusSideChannel`; only these two
implementations know the peer is remote.

## The wire and the two halves

The protocol is two endpoints on one HTTP server:

- `GET /events?credential=<token>` — an SSE stream. It creates a `busSide` (the
  `BusSideChannel`), attaches it with `eventbus.Attach`, and pushes routed
  events down the stream.
- `POST /publish` — a JSON `publishRequest` (`type` = `send`/`broadcast`,
  `events`, optional `targets`, `trace_id`) that becomes a `corebus.Request`
  on the `busSide`'s `toBus` channel, which the engine reads.

`busSide` keeps two 64-buffered channels, `toWorker` (the SSE goroutine reads)
and `toBus` (publish writes), and holds its mutex across `Send`/`Close`. `Send`
never blocks: a full buffer drops and returns `corebus.ErrDropped`, counted in
`DroppedCounter()` — blocking would hold the mutex and wedge the bus behind one
stalled consumer. `Close` closes both channels and is idempotent; the SSE
handler defers it so a dead stream detaches instead of staying "online". The
stream writes `: keepalive` every 25s and flushes headers up front, so the
client's connect handshake resolves before any event.

`WorkerSide` is the other end. `NewWorkerSide(baseURL, workerID, credential)`
pins the base URL; `Connect` opens the SSE GET (its `endpoint` argument is
ignored), and `readSSE` decodes `data: ` lines into `Receive`. `Send` requires a
target, `Broadcast` takes none; both POST to `/publish` with the credential. The
streaming GET disables keep-alives: a pooled connection the server already closed
would be retried transparently and become a second attach, killing the stream
being read.

## Authentication is the whole boundary

Every request is authenticated by the bus's signed token, and the worker id
comes from the token's claims — never from `?worker_id=` or the body's
`worker_id`. `authenticate` runs `signer.Verify`, then `registry.Lookup`, then
rejects an identity whose `Remote` is false (an in-process managed worker) with
`not_remote`. A `nil` signer is not a bypass: `Verify` returns
`eventbus.ErrNoSigner`, mapped to `unconfigured`.

Failures answer HTTP 401 with a stable `X-Niq-Auth-Error` header and a JSON
`{"error": code}` body. `authCode` maps `expired` / `revoked` / `unconfigured`
to the signer's errors, `unknown` and `not_remote` to registry rejections, else
`invalid`. `WorkerSide` turns the `expired` body into `ErrRemoteTokenExpired` —
the one signal a caller can act on by minting a fresh token.

A session is per token id: `/publish` finds the `busSide` stored by `/events`
for that id, or rejects with `worker not connected`, so a connection stays
pinned to the id its token proved. The entry is deleted only when it is still
the stored one, so a reconnect racing the old stream's teardown keeps the
replacement alive.

## Boundaries

It moves bytes; it does not route, match subscriptions, enforce
`PublishAllow` / `SubscribeAllow`, or persist — the engine does all of that. It
issues no session tokens (the credential is re-presented per request) and does
no TLS. It has no reconnect or backoff loop: `WorkerSide` is one connection,
and callers (`niq`'s `runLink`, the IDE client) own retry.

## Place in the ladder, and a sketch

It is `runtime/transport`, a mechanism beside `inprocess`. Workers never import
it; the assembly (`app/standalone/project/run.go`) and remote peers do.

```go
srv := httptrans.NewServer(engine, registry, signer, ":0")
addr, _ := srv.Bind()   // ":0" resolves to an ephemeral port
go srv.Start(ctx)       // blocks until ctx is cancelled

token, _ := signer.Mint("remote-w", 24*time.Hour)
side := httptrans.NewWorkerSide("http://"+addr, "remote-w", token)
if err := side.Connect(ctx, ""); err != nil { /* ... */ }
defer side.Close()      // cancels the SSE context
```

## Files

| File | Responsibility |
|---|---|
| `server.go` | `Server` (Bind/Start), auth codes, `/events`, `/publish` |
| `bus.go` | `busSide`: channel pair, guarded `Send`/`Close`, `DroppedCounter` |
| `worker.go` | `WorkerSide`: SSE client, `readSSE`, `Send`/`Broadcast` |
| `*_test.go` | token id, session pinning, bind/serve, flush, close safety |
