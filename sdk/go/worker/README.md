# Go worker SDK (`sdk/go/worker`)

The startup scaffolding for an out-of-process (remote) niq worker written in
Go: the HTTP/SSE transport to the gateway's project bus, the presence
announcement, and the dispatch/reply run loop. `Run` is the whole lifecycle;
the capabilities are yours.

The in-process workers in this repository embed `baseworker` directly and let
the host wire their transport. This package is for a worker that dials in from
its own process — the Go counterpart of the TypeScript SDK's `BaseWorker` +
`HTTPWorkerClient`. Like the built-in workers, the remote worker manages its
own receive-side mailbox locally around its `WorkerSideChannel`; the bus only
transports events and does not manage it.

## Write a worker

```go
import worker "github.com/niq-run/niq/sdk/go/worker"

w, _ := worker.New(worker.Options{
    BusURL:      "http://localhost:9527/p/demo/bus",
    WorkerID:    "weather",
    Credential:  cred,
    Type:        "weather",
    Description: "weather lookups",
    Publishes:   []map[string]any{{"type": "weather.report"}},
})

w.Register(worker.Extension{
    Event:       "weather.now",
    Description: "current conditions for a city",
    Parameters:  map[string]any{
        "city": map[string]any{"type": "string"},
    },
    Response: map[string]any{"type": "string"},
}, func(evt worker.Event) {
    tc := worker.ParseToolCall(evt)
    w.ReplyCompleted(tc.CallerID, tc.CallID, "sunny in "+fmt.Sprint(tc.Args["city"]), tc.TraceID)
})

ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
defer cancel()
defer w.Close()
if err := w.Run(ctx); err != nil {
    log.Fatal(err)
}
```

That is the whole lifecycle: `Run` connects, announces presence, and serves
until the stream closes or ctx is cancelled; `Close` releases the transport.

## One-call entrypoint from `main`

`worker.Main` wraps the common launch path for a program's `main`: it fills
missing `BusURL` / `WorkerID` / `Credential` from the supervisor-injected
`NIQ_BUS_URL` / `NIQ_WORKER_ID` / `NIQ_WORKER_CREDENTIAL` (or explicit
`Options` win), runs your setup callback, handles `SIGINT` / `SIGTERM`, and
closes the transport on exit:

```go
func main() {
    if err := worker.Main(worker.Options{
        Type:        "weather",
        Description: "weather lookups",
    }, func(w *worker.Worker) error {
        w.Register(worker.Extension{
            Event:       "weather.now",
            Description: "current conditions for a city",
        }, func(evt worker.Event) {
            tc := worker.ParseToolCall(evt)
            w.ReplyCompleted(tc.CallerID, tc.CallID, "sunny", tc.TraceID)
        })
        return nil
    }); err != nil {
        log.Fatal(err)
    }
}
```

Use `worker.ReadBusEnv()` directly when you manage the lifecycle yourself; the
environment variable names are exported as `EnvBusURL`, `EnvWorkerID`, and
`EnvCredential`.

## What the worker gets for free

- **Protocol events**: `worker.discover` (index / detail / cap) and
  `worker.health` are answered before your extensions run, rendered from the
  registry — `register` is both documentation and dispatch.
- **Replies**: `ReplyCompleted` / `ReplyFailed` / `ReplyRejected` echo the
  request id and trace id.
- **Presence**: `SetPresence` / `SetDescription` / `AnnounceReady`; transient,
  live-only.
- **Mailbox**: `Run` serves through `core/runtime/mailbox` on the worker side —
  bounded FIFO (default 64, including the in-flight delivery), one delivery at
  a time, `Ack` after each handler returns, expiry filtering for `expires_at`,
  and best-effort `request.rejected` when a dropped event is a request.
  `Options.MailboxCapacity` overrides the capacity. Runtime subscription
  attention is managed by the bus/control plane, not by a mailbox method.

## Identity and ACL

The bus identity (publish/subscribe grants) is registered by whoever
provisions the remote worker — the WebUI's remote-worker block, or `niq`'s
provisioning — and the credential it mints authenticates the connection.
Broadcast delivery depends on the grants; directed calls (tool invocations,
`worker.discover`, `worker.health`) always arrive. The SDK itself never
registers an identity.

## Testing

`Options.Channel` overrides the transport: pass a fake bus, and the worker
runs against it — the SDK's own tests do exactly that
([worker_test.go](worker_test.go)).
