# niq

**English** · [简体中文](doc/README.zh-CN.md)

niq is an **event-driven agent runtime**. It is a single agent composed of many **Workers** that collaborate over an event bus — each worker handles its own focus, and together they form the complete agent.

niq has exactly three core concepts:

- **Worker** — a unit that can do things, like an **actor**: it has its own state and communicates only by sending and reacting to messages. A Worker subscribes to events, processes them, and publishes new events. The Worker is niq's only extension point.
- **Program** — the source code of a Worker's capability: a natural-language prompt (like the skills of mainstream agents) or a DSL script (like programmatic tool calling, PTC). Both forms are source code for generating tool calls.
- **Event** — the only communication language between Workers, delivered over the event bus.

> **Collaboration is extension.**

niq grows not by adding new abstractions, but by adding more participants that cooperate over the event bus. Every capability (reasoning, tool execution, safety guards, lifecycle) is a Worker. Extending a capability and having a human join the collaboration are the same act — a user is just another collaborating participant, and there can be one or many of them. In niq, everything is workers collaborating over the event bus.

> **Status: early, fast-moving development.** The design is still evolving; APIs and behavior may change without notice.

![The niq WebUI: a reasoning worker exploring the bus and reporting back](doc/webui.png)

## Get started

`niq` has one entry point: install it, then run it.

```sh
npm install -g @niq.run/niq   # or: the install script, or a source build
niq                           # starts the gateway in the background and reports
```

That prints the gateway's address, its log, and every project with its ports —
then gets out of the way. From there, **http://localhost:9527** is the WebUI, and
`niq i` is the same thing in the terminal.

If the gateway's port is already taken, `niq` asks instead of failing: stop the
process holding it, start on another port, or cancel. With no terminal (a script)
it reports who holds the port and the two ways out.

Installation (three channels), upgrading, every command and flag, server
deployment and the environment variables are all in
**[doc/install-and-cli.md](doc/install-and-cli.md)**.

## Remote gateway

The gateway binds loopback by default. To use it from another machine, mint a
token on the gateway host, expose it, then add it on the client:

```sh
# gateway host
niq token new laptop
niq stop           # if a loopback gateway is already running
niq --remote

# client
niq gateway add laptop --url http://192.168.1.10:9527 --token niq_… --use
```

The desktop app does the same from **网关 → 添加或管理网关… → 连接新网关**: it
probes the gateway with the token, keeps it in the WebView as an HttpOnly cookie,
and lists the gateway in the 网关 menu. Pages and live updates authenticate
without a second login.

The full walkthrough — address discovery, `niq gateway generate`, Basic auth,
TLS and tunnels, token rotation and troubleshooting — is in
**[doc/remote-gateway.md](doc/remote-gateway.md)**.

## Extending niq: write a worker

A worker is niq's basic extension unit — an actor with an identity on the bus
that registers events and answers them. Everything in niq is one, so a new
capability is not bolted on: it is another worker joining the bus.

The fastest way to write one is the TypeScript worker SDK:

```sh
npx @niq.run/hello-worker --state-dir ~/.hello
```

`hello` is the reference worker built on
[@niq.run/worker-sdk](https://www.npmjs.com/package/@niq.run/worker-sdk): a
complete, small worker — durable state, served events with declared schemas,
`worker.readme`, config patching, graceful shutdown, fake-bus tests. Copy it,
rename the events, and you have a worker; its README is the full guide
([source](https://github.com/niq-run/workers)).

Go works too: [`sdk/go/worker`](sdk/go/worker/README.md) is the startup
scaffolding for a remote worker — it dials the gateway bus over HTTP/SSE,
announces presence, and runs the dispatch loop, so a Go program only registers
its capabilities:

```go
w, _ := worker.New(worker.Options{
    BusURL:     busURL,   // http://<gateway>/p/<project>/bus
    WorkerID:   "weather",
    Credential: cred,     // minted when the remote worker is provisioned
    Type:       "weather",
})
w.Register(worker.Extension{
    Event:       "weather.now",
    Parameters:  map[string]any{"city": map[string]any{"type": "string"}},
    Response:    map[string]any{"type": "string"},
}, func(evt event.Event) { /* reply with w.ReplyCompleted */ })
w.Run(ctx)
```

The bus identity (publish/subscribe grants) is provisioned with the
credential, not by the SDK — broadcast delivery depends on it, while directed
calls always arrive.

## Model provider

The `reason` worker talks to an LLM provider. Provider settings (endpoint, model, API key) live in `~/.niq/common/providers/provider.json`; `api_key` and header values support environment-variable expansion — e.g. `"api_key": "${OPENAI_API_KEY}"` keeps secrets out of stored files.

## Project layout

`core/` holds contracts and the mechanisms that do not depend on a deployment
form; `app/` holds the forms and the product entry, with `app/client/` for the
interfaces and `app/publish/` for the distributions.

[doc/directory-layout.md](doc/directory-layout.md) is the full picture: the
as-built tree, the ownership rules behind it, where new things go, and the
dependency checks that enforce them.

## Build & test

Go alone builds, vets and tests the backend — the WebUI bundle is committed and
`go:embed`-ed, so no Node is needed to compile the CLI:

```sh
go build ./... && go vet ./...
go test ./...            # ~6 s
make build               # ./bin/niq (the desktop shell is `make desktop`)
```

[doc/build-and-test.md](doc/build-and-test.md) has the make targets, how to run
one package or one test, the WebUI dev server, the TypeScript SDK, the local
release dry run, and what is (and is not yet) covered.

## Data directory

Everything niq writes lives under `~/.niq` (`NIQ_HOME` relocates the root;
`NIQ_AUTH_CONFIG` / `NIQ_PROVIDER_CONFIG` override those two files wholesale).
The tree, which component owns each file, and what each process reads are in
[doc/install-and-cli.md §6](doc/install-and-cli.md#6-where-it-writes).

## License

MIT — see [LICENSE](LICENSE).
