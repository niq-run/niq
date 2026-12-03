# inprocess — the same-process transport

`inprocess` carries the bus protocol between workers and the engine that share
a process. `InProcListener` is the bus's end; `NewWorkerSide` returns the
worker's end. It is the default transport for host-managed workers: the
assembly creates one listener, accepts bus sides in a loop and attaches each
with `eventbus.Attach`, and every in-process worker connects through
`NewWorkerSide(id, listener)`.

The pattern is "the worker brings its own walkie-talkie, then throws the paired
bus side at the guard tower": `workerSide.Connect` builds the channels and
constructs a `busSide`, then pushes it onto the listener's `acceptCh`. `Accept`
blocks until a worker connects and hands the `corebus.BusSideChannel` back.
There is no serialization — a connection is a channel pair, not a socket.

## Shape

`workerSide.Connect` makes `toBus` and `toWorker` (both 64-buffered) and a
`busSide` that owns them, then calls `listener.pushBusSide`. On a cancelled
context it closes both channels directly — safe because the bus side was never
handed off and this function holds the only reference. `Send` and `Broadcast`
wrap the event in a `corebus.Request` (`RequestSend` / `RequestBroadcast`) and
push it to `toBus`; `Receive` returns `toWorker`.

`busSide` is the single owner of the pair. Its mutex serializes `Send` and
`Close`, so a broadcast racing a worker's teardown can never send on a closed
channel; on a full buffer `Send` returns `corebus.ErrDropped` rather than
blocking a caller that already holds the mutex. `workerSide.Close` runs once
through `sync.Once` and delegates to `busSide.Close`, so the pair has exactly
one idempotent close path — two independent closers produced "send on closed
channel" panics during host suspend.

## Boundaries

The listener does not authenticate: identity registration and the
`registry.Lookup` check happen before connect, and a worker here is trusted
because it is in the same process. There is no framing, token, or dropped
counter (unlike `httptrans`). `Connect` ignores its `endpoint` argument — the
listener came from the constructor. No reconnect: a closed pair is done.

## Place in the ladder, and a sketch

It is `runtime/transport`, the sibling of `httptrans`, implementing the same
`WorkerSideChannel` / `BusSideChannel` contracts so a worker's code does not
change when its bus moves out of process.

```go
listener := inprocess.NewInProcListener()
go func() {
    for {
        ch, err := listener.Accept(ctx)
        if err != nil { return }
        eventbus.Attach(ctx, engine, ch.WorkerID(), ch)
    }
}()

ch := inprocess.NewWorkerSide("timer", listener)
if err := ch.Connect(ctx, "inproc://niq"); err != nil { /* ... */ }
```

## Files

| File | Responsibility |
|---|---|
| `listener.go` | `InProcListener`: `Accept`, internal `pushBusSide` |
| `worker.go` | `workerSide`: `Connect`, `Send`/`Broadcast`, `sync.Once` `Close` |
| `bus.go` | `busSide`: channel pair, mutex-guarded `Send`/`Close` |
| `bus_test.go` | send-after-close and concurrent send/close do not panic |
