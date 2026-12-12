# Extending niq with a new worker

> Companion to `using-niq/PROGRAM.md`. Read it when the user needs a capability
> niq does not have yet: an external API, a device, a service, or a
> domain-specific tool.

## Two ways to grow the system

| Move | What it adds | Use it when |
|---|---|---|
| Spawn a reason worker (resident or temporary) | **attention** — another independent context | the work needs focused reasoning and memory |
| Add a worker | **capability** — a new actor serving events | the work is a repeatable action or integration |

Adding a worker is the right move when the need is repeatable and event-shaped
("send to X", "query Y", "watch Z"), when the domain has its own state or schema,
or when other workers should be able to call it. It is the wrong move for a
one-off need: use an existing capability or a temporary reason worker instead.

Adding a worker is also how you add an **event source**: a GitHub worker can
forward PR activity, a Feishu worker can forward external messages, and a calendar
worker can forward upcoming meetings. Those events can wake reason workers without
a user prompt.

## Build it with the SDK

The usual path is a TypeScript worker on `@niq.run/worker-sdk` (HTTP + SSE; any
language that speaks the protocol works, and a Go SDK also exists).

- Start from the reference worker: `npx @niq.run/hello-worker --state-dir ~/.hello`.
  It already has durable state, declared events, `worker.readme`, config patching,
  graceful shutdown and fake-bus tests; copy it and rename the events.
- Use `BaseWorker` for a worker with a domain of its own, `InterfaceWorker` for a
  service or bridge, and `InterfaceSession` for a one-shot client.
- Declare each event's `parameters` and `response`. That contract is what peers
  see through `worker.discover`, so any reason worker can call it without
  guessing.
- Give it a `worker.readme`: what it does, when to use it, and what it expects.
- Keep durable state under the injected `NIQ_STATE_DIR`.

## Join it to the bus through the host

A new worker is declared with `request(host, "spawn", {...})`: `type` is its
identity label, `id` is how peers address it, and `placement` decides who runs it.

- **`managed-process`** — the host launches and supervises the OS process. The
  child receives `NIQ_BUS_URL`, `NIQ_WORKER_ID`, `NIQ_WORKER_CREDENTIAL` and
  `NIQ_STATE_DIR`; `params` become the child's environment (flat string values,
  `env://VAR` for secrets). This is the practical shape when the reason worker is
  adding a capability for the user.
- **`unmanaged-process`** — the host only declares the identity and issues a
  durable credential; the worker dials in on its own. Use it when the user owns
  the process. It takes no `params`, and the credential is deliberately not in the
  spawn reply — read it from the declaration or the WebUI.

Example of a managed capability:

```json
{
  "type": "weather",
  "id": "weather",
  "placement": "managed-process",
  "command": ["npx", "-y", "@acme/weather-worker"],
  "params": {"WEATHER_API_KEY": "env://WEATHER_API_KEY"},
  "description": "Weather lookups for the user's locations"
}
```

After it starts, check `worker.discover` and `worker.readme`, then call one of its
events to verify the integration. From then on it is a normal peer: directory
lists it, other workers can call it, and it survives a restart because it is
declared.

## Make it a trigger source

A capability that observes the outside world — GitHub, Feishu, mail, calendar — is
most useful when it publishes events instead of waiting to be polled. That turns
it into a reason worker's trigger source.

Decide delivery when you declare it:

- **Targeted** — the source sends each event to a known handler, e.g. a Feishu
  worker delivers external messages to a dedicated Feishu worker.
- **Broadcast** — the source publishes, and the worker that cares listens, e.g. a
  GitHub worker broadcasts PR activity to a release-tracking worker.

Both are supported. Choose by whether the worker can target or only broadcast, and
by how many consumers the stream has. Give every stream an owner: an event with no
consumer is noise.

## Contract discipline

- Use stable, domain-specific event names; do not mirror another worker's events
  unless you mean to replace it.
- Publish a schema for both request and response; return structured data when the
  answer has structure.
- Keep the readme current — it is the first thing a reasoning worker reads.
- Make effects observable and, where possible, retry-safe; a caller may repeat a
  call after a timeout.
- Keep reasoning in reason workers. The new worker should do its domain well, not
  become a second general assistant.

## After it exists

- A long-term capability should stay declared; a temporary one should be
  `destroy`ed when its job is done.
- If it is a trigger source, its readme should say which events it publishes and
  who is expected to consume them.
- If the integration needs a human decision or a credential, hand that back to the
  user rather than embedding secrets in a program.
- If the need changes from "a missing ability" to "a separate focus", spawn a
  reason worker and let it call the capability — do not grow one worker into both.
