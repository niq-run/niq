# niq

**English** · [简体中文](doc/help/README.zh-CN.md)

niq is an open-source **agent runtime** built on one idea: **collaboration is extension**.

It is one agent made of a group of **workers**: reasoning workers, tool workers,
workers around some service, and so on. Each listens to and handles events around its
own focus, with two faces — one toward its domain (the files in a project, a service it
fronts, a goal someone gave it), one toward the bus through which they talk to each
other. A person joining the collaboration, a reasoning unit joining, a tool unit
joining: exactly the same thing. niq extends by adding participants to the bus, and
none of them is the centre.

- **Any fact, anytime.** Facts arrive when they happen, not on a schedule — from a
  person, a timer, another worker or a tool result.
- **No sessions, no agent loop.** Nothing waits for a turn: each fact is handled as it
  lands, without blocking anyone else, so the agent keeps working between messages. That
  is what makes an always-on agent possible — advanced by what keeps happening, the way
  a real team works, not by a loop turning.
- **A down peer is a failed call.** Each worker has its own state and lifecycle; one
  going away degrades a capability, it does not crash the agent.
- **No human-in-the-loop either.** A person takes part through a user worker
  like any other member, and that same door lets other programs, or another niq bus,
  join the collaboration.

A participant is only an identity on the bus, so it can live inside the agent's
process, in a third-party process, or in a service you host elsewhere, in any language
that speaks the bus. Unlike a plugin API, extension is therefore not bounded by the
agent's process or by its language: putting the filesystem on another machine, or the
reasoning here and the hands there, needs no extra mechanism. It is the natural
consequence of collaboration being extension.

Docs: [install & CLI](doc/help/install-and-cli.md) · [build & test](doc/help/build-and-test.md) · [directory layout](doc/help/directory-layout.md) · [architecture](doc/architecture/README.md)

<!-- Absolute CDN URLs, not relative paths: GitHub serves relative images from
     raw.githubusercontent.com, which some networks cannot reach. An absolute URL
     is proxied through camo.githubusercontent.com instead. -->

<p align="center">
  <img src="https://cdn.jsdelivr.net/gh/niq-run/niq@main/doc/help/webui.png" width="49%" alt="The niq WebUI: a reasoning worker exploring the bus and reporting back">
  <img src="https://cdn.jsdelivr.net/gh/niq-run/niq@main/doc/help/tui.jpg" width="49%" alt="The niq TUI: the same conversation in the terminal">
</p>

## Get started

### Install

The CLI, three ways in; each puts the `niq` command on your PATH.

npm:

```sh
npm install -g @niq.run/niq
```

Install script:

```sh
curl -fsSL https://raw.githubusercontent.com/niq-run/niq/main/app/publish/cmd/install.sh | sh
```

From source (Go 1.26+ and Node 20+):

```sh
git clone https://github.com/niq-run/niq
cd niq
make build && make install
```

The desktop app has its own installer for macOS, Windows and Linux on the
[Releases](https://github.com/niq-run/niq/releases) page.

Upgrading, PATH behaviour, server deployment and every command and flag are in
**[doc/help/install-and-cli.md](doc/help/install-and-cli.md)**.

### Run

Open the desktop app, or run `niq`: both start the gateway.

The TUI and the WebUI are both clients connecting to that gateway. Run `niq` to
interact in the TUI, or open the gateway's WebUI — **http://localhost:9527** by
default (the desktop app opens it in a window).

The TUI and the desktop shell can also connect to a gateway running on another
machine; see **[doc/help/remote-gateway.md](doc/help/remote-gateway.md)**.

## Extending niq: write a worker

To add a capability, add a worker: an actor with its own identity on the bus that
declares the events it answers. It can run in the project's process, in its own
process, or on another machine — the bus is the only contract.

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

[doc/help/directory-layout.md](doc/help/directory-layout.md) is the full picture: the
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

[doc/help/build-and-test.md](doc/help/build-and-test.md) has the make targets, how to run
one package or one test, the WebUI dev server, the TypeScript SDK, the local
release dry run, and what is (and is not yet) covered.

## Data directory

Everything niq writes lives under `~/.niq` (`NIQ_HOME` relocates the root;
`NIQ_AUTH_CONFIG` / `NIQ_PROVIDER_CONFIG` override those two files wholesale).
The tree, which component owns each file, and what each process reads are in
[doc/help/install-and-cli.md §6](doc/help/install-and-cli.md#6-where-it-writes).

## License

MIT — see [LICENSE](LICENSE).
