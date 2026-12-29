# app/distributed

Distributed deployment form of niq. The service skeleton and shared packages
are in place; the mailbox-backed runtime, worker-directory and distributed
LifecycleController path are implemented in a first version while storage and
broker adapters remain skeleton work.

- Architecture: [English](../../doc/architecture/distributed.md) · [简体中文](../../doc/architecture/distributed.zh-CN.md)
- Build: `go build ./app/distributed/...`
- Run one service: `go run ./app/distributed/cmd/distributed <service>`

Services: `agent`, `bus-gateway`, `bus-identity`, `console`, `event-router`,
`events-api`, `manifest`, `reaper`, `worker-directory`, `worker-runtime`.

Configuration comes from `NIQ_DISTRIBUTED_*` environment variables (see
`pkg/config/config.go`); the chart under `helm/niq` sets them per service.

`app/distributed` sits beside `app/standalone`, the single-machine variant. The two
are separate builds: neither imports the other, and both are built on the
contracts under `core/itfs` (plus `core/runtime/mailbox`).
