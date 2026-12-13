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

Install the CLI with npm:

```sh
npm install -g @niq.run/niq
```

The install script, a source build and the desktop installers are covered in
**[doc/install-and-cli.md](doc/install-and-cli.md)**.

Run `niq`: it starts the gateway in the background and prints its address. Open
**http://localhost:9527** for the WebUI, or run `niq i` for the same interface in
the terminal. The desktop shell is the same thing in a window — install it from
the [Releases](https://github.com/niq-run/niq/releases) page, or run
`make desktop` from a source checkout; it bundles the CLI, starts its own gateway
and opens the WebUI.

The TUI and the desktop shell can also connect to a gateway on another machine:
`niq gateway add <name> --url … --token …` adds it for the CLI and TUI, and the
desktop's **网关** menu does the same. The walkthrough — exposing the port,
minting tokens, TLS and troubleshooting — is in
**[doc/remote-gateway.md](doc/remote-gateway.md)**.

## Extending niq: write a worker

A worker is niq's basic extension unit: an actor with its own identity on the
bus that declares the events it handles and answers them. A new capability is
another worker joining the bus, whether it runs in the project's process or in
its own process on another machine.

Workers are written with an SDK in one of two languages:

- **TypeScript** — [`@niq.run/worker-sdk`](https://www.npmjs.com/package/@niq.run/worker-sdk)
  connects a worker to the bus and is the fastest way to start. `hello` is the
  canonical reference worker — durable state, declared events, `worker.readme`,
  config patching, graceful shutdown and fake-bus tests. Run it with
  `npx @niq.run/hello-worker --state-dir ~/.hello`, or copy it and rename the
  events; its README is the full guide
  ([source](https://github.com/niq-run/workers)).
- **Go** — [`sdk/go/worker`](sdk/go/worker/README.md) is the same for a worker
  that dials the gateway bus over HTTP/SSE: it announces presence and runs the
  dispatch loop, so the program only registers its capabilities.

A remote worker's bus identity (publish/subscribe grants) is provisioned with
its credential, not by the SDK.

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
