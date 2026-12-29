# app/cluster

Distributed deployment form of niq. The service skeleton and shared packages
are in place; the mailbox-backed runtime, worker-directory and distributed
LifecycleController path are implemented in a first version while storage and
broker adapters remain skeleton work.

- Architecture: [doc/architecture.zh-CN.md](doc/architecture.zh-CN.md)
- Build: `go build ./app/cluster/...`
- Run one service: `go run ./app/cluster/cmd/cluster <service>`

Services: `agent`, `bus-gateway`, `bus-identity`, `console`, `event-router`,
`events-api`, `manifest`, `reaper`, `worker-directory`, `worker-runtime`.

Configuration comes from `NIQ_CLUSTER_*` environment variables (see
`pkg/config/config.go`); the chart under `helm/niq` sets them per service.

`app/cluster` sits beside `app/standalone`, the single-machine variant. The two
are separate builds: neither imports the other, and both are built on the
contracts under `core/itfs` (plus `core/runtime/mailbox`).
