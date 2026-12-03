# quickjsexec — the in-process script executor

`quickjsexec` runs `FormType:script` programs in a fresh QuickJS VM per session
(`modernc.org/quickjs`, the engine compiled to Go — no cgo, no `node`
subprocess). It is the *execution half* of a `program.ProgramBackend`, the
sibling of `pgbackend`'s storage half. It has no bus identity of its own: the
world is reachable only through the `program.ToolCaller` and
`program.MessageSender` it is handed, which the program worker relays onto the
bus.

## The shape

`Executor` holds only `Options` (a per-run `MemoryLimit`, default 64 MiB, and a
JS call-depth `MaxStackSize`, default 1 MiB — zero means the default).
`Start` builds a `session` and hands it to its own goroutine; the VM is created
there, never on the caller's, because a QuickJS VM may only be touched by the
goroutine that made it.

```go
exec := quickjsexec.New(quickjsexec.Options{}) // zero value = defaults
sess, _ := exec.Start(ctx, src, args, call, msg)
for line := range sess.Logs() { /* mirror sdk.log */ }
out, err := sess.Result(ctx) // the script's value, or a located error
```

Inside `session.go` one owner goroutine drives the VM. It evaluates the embedded
`prelude.js` (the `sdk` facade, `console` mapped onto `sdk.log`, and the
`__niq_*` hooks), appends the script as the body of an
`(async () => { … })()`, and then loops: run `ExecutePendingJobs`, apply at most
one queued reply, and — when idle with calls in flight — wait on a reply,
`ctx.Done()` (the run deadline), or `quit`. With nothing runnable and nothing
pending it fails fast (`errStalled`) instead of hanging. A watchdog `Interrupt()`
from another goroutine stops a pure CPU loop; `Cancel` closes `quit` and is the
only other cross-goroutine contact.

A script's `sdk.call`/`sdk.message` becomes `__niq_send`, whose relay runs on a
goroutine and posts a `__settle`/`__reject` back as an `apply` — resolving the
promise touches the VM, so it happens on the owner. `sdk.result` (last call
wins) or a top-level `return` becomes the value `collect` reads back through
`__niq_take` as JSON, preserving the script's type. `errors.go` maps `<eval>`
frames back to the caller's own source line by subtracting the prelude's line
count from the reported line.

## Boundaries

- **Not a security boundary.** The engine is a large C program in niq's address
  space; the limits (memory, call depth, watchdog interrupt) bound *misuse*, not
  a deliberate attacker. A harder boundary is a different `program.Executor` —
  wasm, a container, a remote sandbox.
- **No globals beyond the prelude.** No `process`, `require`, `fetch`, dynamic
  `import`, filesystem or sockets exist; anything needing them goes through
  `sdk.call` to another worker.

## Files

| File | Responsibility |
|---|---|
| `executor.go` | `Options` / `Executor` / `New`; embeds `prelude.js`; `Start` (one goroutine per session) |
| `session.go` | the VM owner goroutine, the job loop, host functions (`__niq_log`/`__niq_send`/`__niq_finish`/`__niq_abort`), args injection, cancellation, result collection |
| `errors.go` | map engine `<eval>` frames onto the script's own line (`locate`/`describe`) |
| `prelude.js` | the embedded SDK facade: `sdk.args/log/result/call/message`, `console`, `__settle`/`__reject`/`__niq_take` |
