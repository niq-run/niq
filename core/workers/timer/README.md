# timer — timers and reminders as a bus worker

`timer` is the worker behind the `timeout` and `elapse` conventions a reason
worker relies on, plus absolute (`at`) and repeating (`interval`) reminders and
the `list` / `cancel` tools. Scheduling returns immediately with
`{"status":"scheduled"}`; the fire comes later, as a directed event to the
caller. Pending timers live in the worker's snapshot, so they survive a restart.

## What it answers, and what it fires

Each tool is a `baseworker.Extension` on its own event type: `timeout`,
`elapse`, `at`, `interval`, `list`, `cancel`. A `timeout` call forces
`tick_type=tool_call_timeout`; `elapse` and `at` force `reminder`; `interval`
uses `interval`. `at` / `interval` read the first fire from `fire_at` (RFC3339)
or `unix_ms`, and `interval` rejects a non-positive `interval_ms`. Beyond the
tools, `process` routes `request.cancel` to `handleCancelEvent`, cancelling the
timer named by `payload["timer_id"]` — how a reason worker cancels its round
timer once the watched calls resolve.

A firing event is chosen by `timerSpec.reminder()`: `tick_type` `reminder` or
`interval` yields a directed `worker.input{text: purpose}` (default
`"[reminder]"`), a gentle wake-up; anything else yields
`timer.timeout{timer_id, caller_id, result}`, where `result` is a JSON string of
`tick_type`, `purpose`, `duration_ms`, `fire_at` (RFC3339) and, when recurring,
`interval_ms`. Only `timer.timeout` is in `timerPublishes`; a reminder is an
addressed `worker.input`, not a timer-domain event.

## Scheduling and persistence

`schedule` arms `time.AfterFunc` with `timerSpec.delay()` — clamping a `fire_at`
already past to zero — sends to `CallerID` with the spec's `TraceID`, then runs
`onFire` on the timer's goroutine. `arm` wires that callback: a one-shot timer
leaves the index, a recurring one is re-armed at `fired.FireAt + IntervalMs`,
anchored to the previous fire time so the beat stays stable. Each change calls
`NotifyDurableChange`.

`timerSpec` is the persisted unit. `Snapshot` encodes the pending set
(earliest-fire first; empty yields `nil`), and `Restore` re-arms it, replacing
existing entries so a stale set can never double-schedule. `Start` receives
from the bus channel, starts `watch` and the durable-change loop, then
`AnnounceReady`; `Stop` stops every timer and cancels the run context.

## Boundaries

It does not persist itself: `OnDurableChange` is baseworker machinery, which the
assembly turns into a `lifecycle.Controller` checkpoint. It does not track whether a
timeout's watched calls succeeded — cancellation is the caller's move. A fire
due while the worker was down is not replayed as such: on `Restore` a past
`fire_at` fires immediately. It is no job queue; an `at` or `interval` reminder
is only a wake-up, carried across a restart by the snapshot.

## Place in the ladder, and a sketch

It is `workers/timer`: a product, registered as type `timer` and addressed by
peers by name. Reason-family workers reach it via `Config.TimerWorkerID` (the
assembly passes `"timer"`) for the round watchdog (`timeout`) and `elapse`.

```go
w := timer.New(timer.Config{
    ID:  "timer",
    Bus: ch,
    OnDurableChange: func() { _ = mgr.Checkpoint("timer") },
})
_ = w.Restore(snap)   // re-arm persisted timers
_ = w.Start(ctx)
snap, _ = w.Snapshot()
```

Three files: `worker.go` (tools, handlers, `Start`/`Stop`, `Snapshot`/`Restore`),
`timer.go` (`timerSpec`, `Entry`, `schedule`, `fireEvent`), `worker_test.go`.
