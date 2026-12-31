# @niq.run/worker-sdk

TypeScript SDK for authoring **niq Workers** that connect to a niq event bus
over HTTP (SSE + POST).

> **This is one implementation of the niq bus protocol.** The transport is the
> contract — you can connect a Worker written in any language that speaks HTTP
> + SSE. This package is just the TS convenience layer.

## What it is / is not

| Included | Not included |
|---|---|
| Connect to a bus over HTTP (`GET /events` SSE stream) | Identity registration (control-plane / `registryapi`) |
| `send` (directed) and `broadcast` (subscription-matched) | Worker runtime / swarm assembly |
| Receive routed events (`request.completed`, etc.) | Program compilation |
| Base worker (`BaseWorker`: extension registry, tool replies, presence announcement, optional config patch + durable state) | — |
| Worker-side mailbox (`Mailbox`: bounded FIFO, window 1, Ack, expiry filtering, full-queue rejection) | — |
| One-call main entrypoint (`runWorkerMain`: env bootstrap, setup, start, SIGINT/SIGTERM) | — |
| Protocol event type constants | — |
| Event construction helpers (`createEvent`, correctly timestamped + UUIDv7 ids) | — |

Identity must already be registered on the bus (offline, by the control plane)
before a worker connects. This SDK only establishes the connection.

## Usage

```ts
import { HTTPWorkerClient, createEvent, EventType } from "@niq.run/worker-sdk";

const worker = new HTTPWorkerClient({
  baseURL: "http://localhost:8080",
  workerID: "my-worker@me",
  credential: "the-credential-issued-at-registration",
});

await worker.connect();

// Handle events routed to this worker.
for await (const evt of worker.events()) {
  // respond to request.completed, worker.input, ...
}

// Directed delivery — "I know who should handle this."
await worker.send(
  createEvent(EventType.RequestCompleted, { result: "ok" }),
  "reason.0",
);

// Broadcast — "whoever subscribes handles it."
await worker.broadcast(createEvent("stats.heartbeat", { uptime: 42 }));

await worker.close();
```

```ts
import { HTTPWorkerClient, readBusEnv } from "@niq.run/worker-sdk";

// Launched by the niq supervisor? Connect straight from the environment.
const client = new HTTPWorkerClient(readBusEnv());
```

### Declaring a tool's schemas

**What the contract accepts.** `parameters` (the request) and `response` (the
reply) are typed `SchemaSource` (`object`): registration normalizes whatever you
pass to plain JSON Schema, and that plain schema is what rides the `responds_to` contract (worker.discover).
Accepted sources, all verified against the built SDK:

| You pass | Accepted | Why |
|---|---|---|
| plain JSON Schema object | ✅ as-is | already the wire form |
| `s.object({...})` | ✅ as-is | the builders emit JSON Schema |
| TypeBox `Type.Object({...})` | ✅ as-is | TypeBox *is* JSON Schema |
| zod 4 `z.object({...})` | ✅ converted | the schema exposes `.toJSONSchema()` |
| arktype `type({...})` | ✅ converted | exposes `.toJsonSchema()` |
| valibot / zod 3 | ✅ after converting | no converter method: pass `toJsonSchema(...)` / `zod-to-json-schema` output |
| valibot / zod 3 **raw** | ❌ throws at registration | their schemas carry library keys (`kind`, `_def`); announcing them would put internals on the wire |
| a string / number | ❌ compile error | a schema is an object |

Write them with the `s` builders instead of by hand:

```ts
import { s } from "@niq.run/worker-sdk";

worker.register(
  {
    event: "lark.send",
    description: "Send a message to a chat",
    parameters: s.object({
      target: s.string("chat_id, open_id or user_id"),
      text: s.string("message body"),
      file: s.optional(s.string("local path or http(s) URL")),
      mode: s.optional(s.enumOf(["fast", "deep"])),
    }),
    response: s.object({ messageId: s.string(), ok: s.boolean() }),
  },
  handler,
);
```

Properties are required unless wrapped in `s.optional(...)`; arrays, enums and
free-form values are `s.array(...)`, `s.enumOf([...])`, `s.any()`.

Both schemas ride the capability contract (worker.discover → `responds_to`),
so a caller sees `parameters` / `response` before invoking the event. `response` is what lets an agent
— in particular a PTC script, written before anything runs — plan how to parse a
reply; declare it whenever the reply is structured.

**Bring your own schema library** — the SDK depends on none, and normalizes
whatever you pass:

| Library | What you write | Note |
|---|---|---|
| **zod 4** | `parameters: z.object({…})` | schemas expose `.toJSONSchema()`; the SDK calls it for you |
| **arktype** | `parameters: type({…})` | same, via `.toJsonSchema()` |
| **TypeBox** | `parameters: Type.Object({…})` | TypeBox *is* JSON Schema — passes through untouched |
| **valibot** | `parameters: toJsonSchema(v.object({…}))` | convert once at registration (`@valibot/to-json-schema`) |
| plain | `parameters: { type: "object", … }` | a JSON Schema object is used as-is |
| `s` helpers | `parameters: s.object({…})` | no dependency at all; see above |

Registration normalizes both schemas to plain JSON Schema, so the announced
contract (and every peer's tool list) is identical whichever route you take. A
value that is neither a schema nor convertible throws, naming the extension —
**including a library schema with no converter** (valibot, zod 3): those carry
`type`/`kind` at the top level, and announcing them would put library internals on
the wire, so they are rejected rather than silently passed through.

Validating args is your call, in the handler — nothing on the bus validates. With
zod/valibot the schema you already declared does it.

> **Full inference from TypeScript types** (a `handler(args: { text: string })`
> signature becoming a schema) is only possible at build time, because types are
> erased at runtime. The mature route is [typia](https://typia.io)
> (`typia.json.schemas<[Args]>()`, via a ts-patch transformer) or a CLI
> generator such as `ts-json-schema-generator`. Schema-first libraries
> (TypeBox, zod) are the usual trade-off: write the schema, derive the TS type
> from it (`Static<typeof T>`, `z.infer<T>`).

### Reply shape

`request.completed` payloads follow one rule (the same as the Go `baseworker`):

- an **object** reply *is* the payload — no wrapper;
- anything else (text, a number, an array) is wrapped as `{ result: value }`.

So a tool that returns structured data just passes the object:
`replyCompleted(caller, callID, { mounts, primary })`; text goes through
unchanged: `replyCompleted(caller, callID, "Exit code: 0")`. `replyObject(...)`
and `replyString(...)` are the same calls with the shape made explicit.

`result` and `content` are reserved top-level keys (the latter for multi-modal
blocks), so a structured reply should pick its own field names.

Reading a peer's reply uses the mirror helpers:

```ts
import { replyValue, replyText } from "@niq.run/worker-sdk";

const listing = replyValue(evt.payload); // the object itself, or the result value
const line = replyText(evt.payload);     // string verbatim, else JSON
```

### Base worker

`BaseWorker` (mirrors Go `pkg/baseworker`) layers the shared worker plumbing
on top of a `WorkerSideChannel`: an extension registry (what the worker
responds to and how), tool-request reply plumbing, and presence. Presence is
transient (live-only, never persisted): `worker.ready` carries type +
description; `worker.health` is a request answered with `request.completed` +
presence; and a directed `worker.discover` request is answered with
`request.completed` + contract.

```ts
import { BaseWorker, HTTPWorkerClient, parseToolCall, EventType } from "@niq.run/worker-sdk";

const worker = new BaseWorker({
  id: "echo@me",
  subscriptions: [{ type: "tool.invoke" }],
  channel: new HTTPWorkerClient({
    baseURL: "http://localhost:8080",
    workerID: "echo@me",
    credential: "...",
  }),
});

// Declare what this worker responds to. Safe at any time — before or after
// connecting. Same (event, keyField, key) re-registration replaces the handler.
worker.register(
  { event: "tool.invoke", keyField: "name", key: "echo", description: "Echo a message" },
  (evt) => {
    const call = parseToolCall(evt);
    worker.replyCompleted(call.callerID, call.callID, `echo: ${call.args["text"] ?? ""}`, call.traceID);
  },
);

// Broadcast presence (type + description, transient, self excluded) and serve.
// start() connects, opens the worker-side mailbox and runs the delivery loop.
worker.setPresence({ type: "echo", description: "Echoes messages" });
await worker.start();
// await worker.done(); // resolves when the bus closes or stop() is called
```

#### Mailbox: bounded receive window

`BaseWorker.start()` opens a local `Mailbox` around the channel. The bus only
delivers raw events; the worker process owns the mailbox semantics, mirroring
the built-in Go workers:

- bounded FIFO (default 64, including the current in-flight delivery);
- window 1: the next event is released only after the current `step()` returns
  and the mailbox calls `ack(seq)` (async handlers are not awaited, matching
  `BaseWorker.dispatchExtension`);
- events with `expires_at` in the past are dropped silently;
- when full, new events are dropped; a dropped request is answered with a
  best-effort `request.rejected` (payload `reason` is `worker mailbox is full`);
- `worker.subscribe(patterns)` goes through the config patcher only after the
  patch succeeds; without a patcher it throws `ConfigUnavailableError`.

`BaseWorker` accepts `mailboxCapacity` and `mailboxRejectTimeoutMs` options.
For a custom receive loop, use the exported `Mailbox` directly:

```ts
import { Mailbox } from "@niq.run/worker-sdk";

const mailbox = new Mailbox({ workerID: "echo@me", channel });
for await (const { event, seq } of mailbox.receive()) {
  await handle(event);
  mailbox.ack(seq);
}
```

#### Meta capabilities and discovery (`worker.readme` / `worker.discover`)

`registerReadme` adds the generic self-description capability; capability
discovery is protocol-level, so every worker answers `worker.discover` without
registering anything. Both are reached through the normal request/reply path
(they are not LLM tools unless a tool-list policy names them).

```ts
// worker.readme — this worker's own guide. A declaration may replace it with
// `readme`, extend it with `readme_append`, and interpolate `{{key}}` from
// params.
worker.registerReadme(
  "Read this worker's usage guide: what it does and how to call it.",
  () => "# echo\n\nEchoes the text you send.",
  { name: "echo" },
);

// Optional prose for one capability: discover's cap mode returns it as `notes`.
worker.registerCapabilityNotes({
  echo: (params) => (params["mode"] === "fast" ? "# fast echo" : ""),
});
```

`worker.discover` is answered in two progressive levels:

- `{}` — the capability index: `{event, desc}` per peer-visible capability.
- `{cap: ["echo", ...]}` — the named capabilities' schemas plus their `notes`;
  `params` selects a more specific note. A single string is also accepted. An
  unknown capability is answered with `request.failed`.

Every reply carries `{worker_id, type, responds_to, publishes, detail}`, plus
`cap` (the requested names, as an array) in the cap mode; `responds_to` is always
an array, so a parser does not branch on the mode. Mirrors Go's
`BaseWorker.CapabilityIndex` / `Contract` / `RegisterCapabilityNotes`.

#### Config updates: the worker asks, the owner writes

A worker never writes its own declaration. `patchConfig` only forwards to a
provider installed by whoever **composes** the worker — that layer owns
validation, locking, persistence and the "applies on next start" contract.

```ts
worker.setConfigPatcher(async (patch) => {
  // Persist the MERGE patch: only the given keys change, `null` clears a key.
});

await worker.patchConfig({ remote_url: "http://other-bus", stale_key: null });
```

- **No provider by default.** Without one, `patchConfig` throws
  `ConfigUnavailableError`, and the worker decides whether that is fatal (keep
  the change for this process only, or fail the call).
- **Not a tool.** It is an internal method; whether to expose anything on the
  bus is the worker's own design decision.
- **Merge semantics** — `null` removes a key, everything else is replaced, so
  patching one field never clobbers the rest.
- **Applies on the next start.** Construction params are build input; nothing
  live is touched. Restart the worker to apply the change now.
- **The SDK does not call a host worker for you.** A host worker is an ordinary
  worker: it may be absent, and its tool surface is not a contract this SDK
  promises. A managed-process worker that needs a config change reaches
  whatever owns its declaration itself; a remote or embedded worker gets a
  patcher from whoever composes it — or none.

#### Durable state: the worker owns the bytes, the caller owns the location

```ts
// The location comes from outside. Either the host injects NIQ_STATE_DIR, or the
// composing code passes durableDir. With neither, the worker keeps state in
// memory only — the SDK never invents a directory.
const worker = new BaseWorker({
  id: "echo@me",
  channel,
  durableDir: "/var/lib/niq/echo", // optional: wins over NIQ_STATE_DIR
});

const st = (await worker.loadState<{ count: number }>()) ?? { count: 0 };
st.count++;
await worker.saveState(st); // atomic replace of state.json
```

- **Off unless the caller offers a directory.** No `durableDir` and no
  `NIQ_STATE_DIR` in the environment means nothing is persisted; that is the
  default, not an error. Precedence: `durable` store > `durableDir` option >
  `NIQ_STATE_DIR` > memory only.
- **Default store**: one `state.json` under that directory, written to a
  temporary sibling and renamed into place, so a crash mid-write keeps the
  previous value.
- **Overridable**: pass `durable: myStore` to the constructor, or call
  `worker.setDurableStore(myStore)` later. A store is just
  `{ load(): Promise<string | undefined>; save(data: string): Promise<void> }`,
  so a database row or remote KV fits as well as a file.
  `MemoryDurableStore` covers tests and runs with no writable disk;
  `setDurableStore(null)` turns persistence off.
- **`loadState`** returns `undefined` when nothing was ever saved, and throws
  when a saved value is not valid JSON (corruption is reported, not hidden).
- **`saveState`** is a full replace, not a merge, and throws
  `StateUnavailableError` when no store is configured — guard optional
  persistence with `hasDurableStore()`.

### One-call main entrypoint: `runWorkerMain`

`runWorkerMain` is the TypeScript counterpart of Go's `worker.Main`: it resolves
the bus connection, constructs `HTTPWorkerClient` + `BaseWorker`, runs `setup`,
starts serving, and stops cleanly on `SIGINT` / `SIGTERM` (or an injected
`AbortSignal`).

```ts
import { runWorkerApp, runWorkerMain, parseToolCall } from "@niq.run/worker-sdk";

await runWorkerApp(() =>
  runWorkerMain(
    {
      // baseURL / workerID / credential fall back to NIQ_BUS_URL /
      // NIQ_WORKER_ID / NIQ_WORKER_CREDENTIAL when omitted.
      type: "echo",
      description: "Echoes messages",
    },
    (worker) => {
      worker.register({ event: "echo.send" }, (evt) => {
        const call = parseToolCall(evt);
        void worker.replyString(call.callerID, call.callID, "ok", call.traceID);
      });
    },
  ),
);
```

- Connection resolution: explicit `baseURL` / `workerID` / `credential` win;
  omitted values come from `NIQ_BUS_URL` / `NIQ_WORKER_ID` /
  `NIQ_WORKER_CREDENTIAL` (or pass a custom `channel`, which only needs
  `workerID`).
- `type` / `description` / `publishes` install presence before `setup`; `setup`
  can still call `setPresence` itself and registers extensions on the live
  `BaseWorker`.
- Remaining `BaseWorker` options (`subscriptions`, `durable`, `durableDir`,
  `mailboxCapacity`, `mailboxRejectTimeoutMs`) pass through unchanged.
- `runWorkerMain` rejects on failure; wrap it in `runWorkerApp(...)` if you want
  the shared error log and `process.exitCode = 1` behavior. For tests/custom
  embedding, pass `channel`, `fetchImpl`, `env`, or `signal`.

### CLI helpers (writing a worker `start` entrypoint)

Out-of-process workers ship a `src/start.ts` (compiled to the package `bin`) to
run the worker as its own process. `cli` provides the shared launch glue:

```ts
import { busConnFromArgs, parseCliArgs, runWorkerApp, HTTPWorkerClient } from "@niq.run/worker-sdk";

const { help, opts } = parseCliArgs(process.argv);
if (help) { printUsage(); process.exit(0); }

await runWorkerApp(async () => {
  const client = new HTTPWorkerClient(busConnFromArgs(opts)); // CLI flags layered over NIQ_BUS_* env
  await client.connect();
  // ... run your worker ...
});
```

- `parseCliArgs(argv)` — parse `--key value` / `--key`, flag `--help` / `-h`.
- `busConnFromArgs(opts, env?)` — merge bus connection params: explicit
  `--bus-url` / `--worker-id` / `--credential` flags override the
  supervisor-injected env (`NIQ_BUS_URL` / `NIQ_WORKER_ID` / `NIQ_WORKER_CREDENTIAL`).
- `runWorkerApp(main)` — run the app body, log + set `process.exitCode = 1` on failure.

A host may also inject `NIQ_STATE_DIR` (read with `readStateDir()`) to give the
worker a place to keep its own state; see “Durable state” above. It is optional —
without it the worker persists nothing.

## Protocol notes

- **Every request carries its own `worker_id` + `credential`** — no session
  token. The SSE stream is the connection anchor: the bus requires it open
  before it accepts publishes, and keeps one live connection per worker.
- **You must supply `id` and `timestamp`** — the bus does not fill them.
  Use `createEvent` (UUIDv7 id + unix-millisecond timestamp + `specversion`).
- **Do not set `worker_id` yourself** — the bus overwrites it on receipt
  (anti-spoofing, design D8). The client stamps it at publish time.
- `send` requires at least one target; use `broadcast` for undirected delivery.
- **Environment bootstrap**: when the niq project supervisor launches an
  external worker, it injects `NIQ_BUS_URL`, `NIQ_WORKER_ID` and
  `NIQ_WORKER_CREDENTIAL`. Use `readBusEnv()` to read them (throws, naming the
  missing variables, when absent) and construct the client from the result:
- If no one subscribes, a broadcast silently disappears — that is a valid end
  of the execution path, not an error.

## Development

```sh
npm install
npm run typecheck
npm test       # vitest
npm run build  # tsc → dist/
```

## Status

Early, moving fast. Pre-1.0; the wire protocol is stabilizing alongside
`core/bus` and the Go `httptrans` transport.

`node >= 18` (uses global `fetch` and `ReadableStream`).
## Bus participation: serve, request, listen

`BaseWorker` is both a service and a participant. It answers what is addressed
to it (its registered extensions), and it can ask a peer a question and wait for
the answer — the reply is an ordinary `request.completed` event addressed back
to this worker, and only the side holding the event stream can pair it with the
request. Because of that, request correlation lives next to the serve loop:

```ts
import { BaseWorker, createEvent } from "@niq.run/worker-sdk";

const worker = new BaseWorker({ id: "feishu", channel }); // channel: any WorkerSideChannel
worker.setPresence({ type: "bridge", description: "Feishu bridge" });

worker.register(
  { event: "feishu.send", description: "Send a Feishu message" },
  async (evt) => {
    await worker.replyCompleted(evt.worker_id, evt.request_id ?? "", "sent", evt.trace_id);
  },
);

// Observe the conversation this worker forwards (it is not a tool of ours, so
// the subscription owns the message and it is not answered as unknown).
worker.onEvent((evt) => forward(evt), ["worker.input"]);

await worker.start();   // connect, announce presence, run the loop
await worker.done();    // resolves when the bus closes the stream
await worker.stop();    // unblock in-flight requests, detach subscriptions
```

- `worker.request(target, evt, opts?)` — send and await the correlated reply;
  a `request.failed`/`request.rejected` rejects with `ReplyError` (its `.reply`
  carries the event). Timeout rejects; `stop()` fails whatever is in flight.
- `worker.onEvent(fn, filter?)` — inbound interest; each registration is
  isolated, so a throwing subscriber cannot break the loop or another one. A
  matching subscriber OWNS the event: it is not also dispatched as a tool.
- `worker.step(evt)` — the same routing for a worker that owns a loop of its
  own; `connectBus()` / `startServing()` split `start()` when the worker must
  restore state or connect an outward service in between.
- What it does NOT do: edit ACLs or render the global event stream. Those are the
  app's own bus handles, the same split as in Go.

There is no separate "interface worker" class: a bridge is a `BaseWorker` that
holds the outward connection (a chat client, an agent SDK, a remote link) and
serves its tools. The outward half receives the worker itself as its bus handle.

### Stateless: `InterfaceSession`

`InterfaceSession` is the other half of the same contract: an ephemeral worker
for CLIs, scripts and one-shot tools. It dials, sends/requests/streams, and
closes. It keeps no presence (`worker.ready`), no backends and no state after
`close()` — the SSE session exists only for the object's lifetime.

```ts
import { HTTPWorkerClient, InterfaceSession, createEvent } from "@niq.run/worker-sdk";

const session = new InterfaceSession({
  channel: new HTTPWorkerClient({ baseURL, workerID, credential }),
  requestTimeoutMs: 30_000,
  connectTimeoutMs: 15_000,
});
await session.connect();

await session.send(createEvent("worker.input", { text: "hi" }), "reason.0");
const reply = await session.request(
  "hello@bus",
  createEvent("hello.greet", { name: "niq" }),
);

for await (const evt of session.events()) {
  // live events routed to this identity; ends on close() or channel end
}
await session.close();
```

| | `BaseWorker` (stateful) | `InterfaceSession` (stateless) |
|---|---|---|
| Lifetime | process | one command/scope |
| Presence | `worker.ready` + health + discover | none |
| Tools | yes | no |
| Request correlation | yes | yes |
| Reconnect | caller-owned (currently) | no; fail fast |
| Typical use | bridge, daemon, UI backend | CLI, script, one-shot tool |

Both share the reply convention: `request.completed` resolves,
`request.failed`/`request.rejected` reject with `ReplyError`; a timeout rejects
with a plain error. `matchesType(pattern, type)` mirrors the bus's exact / `*` /
`prefix.*` filtering; `events()` is a single-consumer, buffered stream.
