# core — contracts, parts, mechanisms, workers

`core` holds everything that does not depend on a **deployment form**. `app/`
supplies the form (process model, placements, on-disk layout, binaries). Inside
`core` the packages sit on one monotonic ladder, and that ladder is enforced by
a test, not by convention.

```
core/
├── itfs/       contracts: interfaces and value types only — no implementation, no IO
├── kit/        parts: put inside a worker someone else wrote; no identity of their own
├── runtime/    mechanisms: they do no work, but let workers exist, connect and recover
├── workers/    products: each one is a worker that does work
└── archtest/   tests only — the layering rules of this tree (no production code)
```

## The ladder

| Layer | Membership test | May import |
|---|---|---|
| `itfs` | interfaces and value types; implemented by several parties | `itfs` |
| `kit` | goes inside another worker; **does not decide who it is** (id, type and backends are injected by its holder) | `itfs`, `kit` |
| `runtime` | makes workers exist, connect and recover; never a worker itself | `itfs`, `kit`, `runtime` |
| `workers` | is itself a roster identity that peers address over the bus | everything above, plus **declared** worker edges |

Upward imports are forbidden. A worker → worker import is not: it is **declared**
— see "The rule is executable" below.

The distinction that matters most is `kit` vs `workers`: if the thing has no
identity of its own and its holder decides what it is, it is a part
(`baseworker`, `wsbackend`, the `provider` adapters). If it
announces a fixed type on the bus and peers call it by name, it is a product.

## Where does my code go?

| You are adding | Home |
|---|---|
| an interface or value type that others implement | `core/itfs/<domain>` |
| plumbing a worker embeds or a template a worker instantiates | `core/kit/*` |
| something that makes workers exist, connect or recover (bus, transport, lifecycle, identity) | `core/runtime/*` |
| a worker type that peers address on the bus | `core/workers/<type>` |
| a way to run something (a transport, an executor, a storage backend) | `core/kit` if it is a part, `core/runtime` if it participates in the bus lifecycle |
| a check on this tree's structure | `core/archtest/layering_test.go` |

If a worker seems to need another worker's Go package, prefer one of:

1. **inject it** — the assembly layer (in `app/`) reads both and passes a value
   or an event type into the worker's `Config` (this is how `reason` gets the
   workspace guide and how `program` gets the roster probe event);
2. **go over the bus** — the peer's contract is discovered, not imported;
3. **declare the edge** — only when the two workers are one family and share
   more than a contract (today none).

## What lives where

| Package | What it is |
|---|---|
| `itfs/{worker,bus,event,program,llm}` | shared contracts: worker controllers/directory/mailbox, bus identity/channel, event, program, llm |
| `kit/baseworker` | the shared worker base: identity, extensions, presence, the bus loop (request / onEvent), approvals |
| `kit/wsbackend` | filesystem / bash backend (was `embedws`) |
| `kit/provider/{anthropic,openai,openairesponses}` | LLM provider adapters |
| `kit/helper` | small shared helpers (tool-call name/argument replay repair) |
| `runtime/eventbus` (+ `api`, `registryapi`) | the routing engine and its HTTP faces |
| `runtime/transport/{httptrans,inprocess}` | remote SSE and same-process channels |
| `runtime/lifecycle` | local in-process instances: build/spawn/snapshot/suspend/resume/restart/destroy |
| `runtime/mailbox` | per-activation inbox mechanism (planned; see design doc) |
| `workers/reason` (+ `transcript`, `requesttracker`) | the reasoning engine + the generic reason worker |
| `workers/*` | `reason`, `workspace`, `program` (+ `quickjsexec`, `pgbackend`), `directory`, `history`, `host`, `user`, `mcp`, `niq`, `timer` |

Each package carries its own README for the detail; `doc/help/directory-layout.md`
(and its Chinese counterpart) has the full tree and the `app/` side.

## The rule is executable

```sh
go test ./core/archtest/
```

`TestCoreLayering` reads the `go list` import edges of `core/...` and fails on
any upward edge (`kit → runtime`, `runtime → workers`, …). It sees direct
imports only, and non-test ones: test packages may import what they need.

A worker → worker edge must be declared in `workerEdges` in
`core/archtest/layering_test.go`, with a reason. That table is a declaration
point, not a ban: a genuine need is expected to appear there and be justified
case by case. The test also refuses to pass vacuously — if `go list` yields too
little of the tree it fails instead of reporting zero violations.

## Changing the rules

- **A new layer**: teach `layer()` in `core/archtest/layering_test.go`, then
  update this file and `doc/help/directory-layout.md`.
- **A new worker→worker need**: add one line to `workerEdges` with the reason,
  or prefer injection / the bus if either will do.
- **Renaming a package**: `go test ./core/archtest/` is the cheapest way to
  confirm no cross-layer import came along for the ride.
