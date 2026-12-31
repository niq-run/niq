# cli — the entry point and the gateway's lifecycle

The command-line **entry** and the **daemon lifecycle** for niq.

`publish/cmd` owns the binary's `main`, injects the build identity, declares
which UIs this distribution ships, and calls `cli.Main`. Everything after that
— dispatching a verb, deciding whether a gateway is already running, starting or
stopping it, and reporting on it — lives here.

This package is not a UI client. Terminals that *talk to* a gateway live in
`app/client` (`tui` is the interactive one); they only need a `contract.Client`
and a base URL. `cli` is the layer that makes sure such a gateway exists, which
is why it is also the only place that holds process/port policy.

## Where it sits

```
publish/cmd ──► cli ──► gateway ──► launcher ──► project
                 │
                 ├──► client/tui   (only for the bare-`niq` picker)
                 └──► helper, store, contract
```

Two roles share this package, and they are worth keeping distinct when adding
code:

| Role | Who | May it prompt the user? |
|---|---|---|
| **Front-end** (short-lived) | `runInteractive`, `runShell`, `runStatus`, `runRestart`, `runStop` | Yes — it owns the terminal. |
| **Daemon start path** (long-lived) | `runShellForeground` → `gateway.Run` | No — `startBackground` spawns it with the null device as stdio. |

The port-conflict choice (below) belongs to the front-end for exactly that
reason: the daemon process has no stdin to ask on. The same holds for the
one-time "who may reach the gateway?" question (`startpref.go`, below).

## Start address and the bind preference

Where to listen is resolved **before** the daemon is spawned, in
`startpref.go`, by `resolveStartAddr`. The order is:

1. an explicit switch — `--addr`, or the per-run `--remote` / `--local`
   (`startRequest`; `runShell` uses `fs.Visit` so "not set" stays
   distinguishable from "set to the default");
2. the remembered preference in `<root>/gateway/inbound/config.json`
   (`{"default_addr": ":9527"}`);
3. `defaultAddr` (loopback).

`--remote` and `--local` change only the host and keep the port (the remembered
one, else the default), are mutually exclusive, are rejected alongside `--addr`
(`startRequest.validate`), and write nothing — they are the scriptable form of
the prompt, for a unit file or a one-off.

An absent preference is not "loopback": it means the operator has not decided,
so a start on a terminal asks once and offers to remember the answer. Declining
"remember" persists nothing, which is the deliberate "ask me again next time".

`gateway.New("")` keeps its own loopback default and is not touched: the
resolution layer is the CLI's, and by the time the gateway runs the address is
already a `--addr` argument.

**Auth is a precondition for a remote bind.** `--remote` fails outright without
credentials. A remembered or prompted non-loopback address is ignored instead
(loopback is used, with an explanation) when `gateway/inbound/auth/client.json` has no
credentials — credentials can be deleted after the fact, and a silent
unauthenticated exposure is worse than a local-only start the operator can see.
An explicit `--addr` still binds regardless, which is what the docs promise;
that path only warns.

The status report prints the exposure (`loopback only` / `all interfaces` /
`on <host>`) plus, when remote-reachable, the URL another machine would open
(`helper.LanAddr` provides a concrete address for a wildcard bind).

`gateway/inbound/config.json` is deliberately **not** the live runtime
record `gateway/inbound/runtime.json`, which is cleared on stop and reads as "not running" when stale. The
preference must outlive any single run.

## Port conflicts

The gateway only **detects** a taken address (`gateway.PortInUseError`). What to
do about it is a lifecycle decision that needs a terminal, so it lives here in
`ensure.go` and runs *before* the daemon is spawned.

Every start path (bare `niq`, `niq w`, `niq restart`) goes through
`ensureGateway`/`resolvePortConflict`:

1. **Our own gateway first.** If `gateway/inbound/runtime.json` names a live gateway, the request
   is reported (same address) or rejected (different address) — never offered as
   a process to kill. `niq w -f` keeps the same check before resolving.
2. **Pre-flight.** `helper.ProbeListen` binds and immediately closes the exact
   listen address; a dynamic port (`:0`) skips this, since it cannot conflict.
   A failure that is not `EADDRINUSE` (permission, bad address) is returned as-is:
   stopping a process would not fix it.
3. **Decide.** With a terminal (`term.IsTerminal(stdin)`) the operator chooses:
   - `k` — stop the holder. `helper.Kill` sends `SIGTERM`, waits up to 3s, then
     `SIGKILL`s whatever still listens; the address is re-probed before starting.
     On platforms without discovery this becomes "choose another port".
   - `n` — start elsewhere. The suggestion is the next bindable port on the
     same host (`nextFreeAddr`), so exposure is unchanged; an explicit port is
     accepted and re-probed until it is free.
   - `c` — cancel, exiting quietly.
   Without a terminal the conflict becomes an actionable error that names the
   holder (`pid 123 (nginx)`) and the two ways out; the detached child
   (`w --foreground`, null stdio) never blocks on a prompt.
4. **Spawn.** The resolved address is handed to `startBackground`, so the child
   (`w --foreground --addr <resolved>`) binds what was chosen and records it in
   `gateway/inbound/runtime.json` through `OnReady`.

Port-holder discovery and signalling, address probing and bind shaping all
come from `app/standalone/helper` — the stdlib-only package underneath the
single-machine form. Discovery is best-effort (lsof) and reports
`ErrUnsupported` elsewhere, which still leaves "start on another port"
available. The decision itself is covered by a table test in `ensure_test.go`
through injected `portOps` (no real socket or process).

## Files

| File | Responsibility |
|---|---|
| `main.go` | Entry point (`Main`), verb dispatch (bare `niq`, `w`, `s`/`status`, `-p`/`--project`, `stop`, `restart`, `update`, `completion`), `--help` text, and the browser-shell start path. |
| `daemon.go` | Background lifecycle: the `gateway/inbound/runtime.json` record, `startBackground`/`runShellForeground`, liveness probing, stop/restart, and the status report (gateway + project table). |
| `ensure.go` | Port-conflict resolution before starting the daemon: pre-flight probe, the injected asker, and the non-interactive actionable error. |
| `startpref.go` | Where to listen: the remembered bind preference (`gateway/inbound/config.json`), its resolution order, and the one-time terminal question (with the auth precondition for a remote bind). |
| `project.go` | `niq -p <project>` / `niq --project <project>`: resolve the gateway, then enter that project's TUI directly rather than through the picker. |
| `status_json.go` | `niq status --json`: the same snapshot as the human report, for clients that render their own UI (the macOS app). |
| `ui.go` | Terminal presentation only: colour detection, the banner, rows, labels, path shortening. No lifecycle logic. |
| `complete.go` | `niq completion <shell>`: generates bash/zsh/fish completion scripts. |
| `completion_install.go` | `niq completion install`: writes that script into a directory the shell already scans (idempotent). |
| `update.go` | The npm-backed updater: `niq update`, plus the timid once-a-day passive check behind `niq status` / `niq s`. |
| `detach_unix.go` | Unix platform primitives: `Setsid` detach, `SIGTERM` to stop, signal-0 liveness. |
| `detach_windows.go` | Windows equivalents: detached process creation flags, hard kill, `FindProcess` liveness. |
| `ensure_test.go` | The conflict decision table, driven through fake `portOps` and askers (no sockets, no signals). |
| `startpref_test.go` | Resolution precedence, the preference round-trip, and the prompt branch table (injected reader). |
| `daemon_test.go` | The `gateway/inbound/runtime.json` round-trip. |
| `update_test.go` | Version comparison and update-cache behaviour. |

## Invariants

- The daemon is always started detached (`startBackground`), so closing the
  terminal does not stop it; `niq stop`/`niq restart` operate on the recorded
  pid, never on a guessed one.
- A stale `gateway/inbound/runtime.json` never reads as "running": liveness needs both a live pid
  and an answering address.
- Nothing in this package imports `app/client` except `main.go`/`daemon.go`
  reaching for the bare-`niq` picker; the reverse never happens.
