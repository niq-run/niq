# app/cluster

Distributed deployment form of niq. This is a skeleton: services, shared
packages and a Helm chart are in place; individual service logic is still TODO.

- Architecture: [doc/architecture.zh-CN.md](doc/architecture.zh-CN.md)
- Build: `go build ./app/cluster/...`
- Run one service: `go run ./app/cluster/cmd/cluster <service>`

Services: `agent`, `bus-gateway`, `console`, `event-router`, `events-api`,
`reaper`, `worker-control`, `worker-runtime`.

Configuration comes from `NIQ_CLUSTER_*` environment variables (see
`pkg/config/config.go`); the chart under `helm/niq` sets them per service.

`app/cluster` sits beside `app/standalone`, the single-machine variant. The two
are separate builds: neither imports the other, and both are built on the
contracts under `core/itfs`.
