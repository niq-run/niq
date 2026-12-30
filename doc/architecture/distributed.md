# distributed architecture

**English** · [简体中文](distributed.zh-CN.md)

> For understanding and review: what the distributed form **is, why it is layered this way, and where the boundaries are**.
>
> This document covers architecture only: scope contracts, API shapes, storage schemas, and rollout order are out of scope.
>
> Status: initial skeleton (2026-12-30). `app/distributed` has the service skeleton in place;
> mailbox, worker-directory, the worker-runtime activation path, and the distributed LifecycleController adapter
> have a first implementation, while the remaining services and storage adapters are still skeletons. Gaps are in §7.

---

## 0. In one sentence

niq distributed is niq's distributed deployment form: **one logical bus per cluster, shared by multiple scopes**;
workers are logical entities running in a host pool and can be recovered on any node; first-party services integrate
through standard APIs, and third-party workers integrate through gateways.

distributed is a reference deployment: the agent layer is not tied to a product shape; webui / HIW is just one kind of agent service.

---

## 1. System context

| Role | Relationship to the cluster |
|---|---|
| End user | Talks, watches streams, and approves through the `agent` service (webui / HIW is one form) |
| First-party service developer | Deploys "a worker plus its domain surface" as a service in the cluster and integrates through standard APIs |
| Third-party worker developer | Connects through `bus-gateway` over SSE / WS without changing niq internals |
| Platform operator | Deploys, scales, and observes with Helm / kubectl |

External dependencies: Kubernetes, RocketMQ, Redis, Postgres, LLM providers.

```mermaid
flowchart LR
  user["End user"] -->|"HTTP / SSE"| agent["agent: application ingress gateway<br/>user auth / session · webui / HIW is one form"]
  firstparty["First-party service"] -->|"Publish / Subscribe"| bus["niq cluster bus"]
  agent -->|"Publish / Subscribe"| bus
  thirdparty["Third-party worker"] -->|"SSE / WS"| gateway["bus-gateway: worker/bus ingress gateway<br/>external worker auth · SSE / WS bridge"]
  gateway --> bus
  bus <--> workers["worker host pool<br/>worker-runtime + mailbox"]
  workers --> llm["LLM provider"]
  bus --> data[("Postgres / Redis")]
  ops["Platform operator"] -->|"Helm / kubectl"| k8s["Kubernetes"]
```

---

## 2. Architecture principles

Seven invariants; the layers and services below follow from them.

| # | Principle | Why |
|---|---|---|
| 1 | **One cluster bus, logical scope isolation** | Not one bus per node and not a physical bus per project; isolation is logical, not infrastructure duplication |
| 2 | **Public contracts do not cross scopes** | Every public API belongs to exactly one scope; crossing scopes is an internal implementation detail, not a contract capability |
| 3 | **Workers decoupled from hosts** | A worker is a logical entity and a Pod is only a host; identity survives node changes, enabling elasticity and recovery |
| 4 | **Control plane separated from data plane** | Desired state lives in manifests; runtime facts live in directory/runtime; deployment is request-driven, not a control-plane watch loop |
| 5 | **First-party and third-party boundaries separated** | Internal services do not pay for external protocols; the external ecosystem has a stable edge |
| 6 | **LiteTopic is transport only** | Event persistence and query live in the storage layer; transport is replaceable and the bus is not bound to retention windows |
| 7 | **Reuse core contracts, assemble per form** | One set of Worker/Event/Bus/Mailbox contracts shared by two deployment forms; distributed does not copy standalone |

---

## 3. Logical architecture

The three horizontal bands are logical boundaries, not hard isolation. They can be co-deployed in one Helm release/namespace.

```mermaid
flowchart TB
  subgraph AGENT["agent layer"]
    agent["agent: application ingress gateway<br/>end-user auth / session · webui / HIW is one form"]
    domain["Other domain services"]
  end

  subgraph MGMT["Management domain (declaration plane)"]
    console["console<br/>abstract scope + manifest"]
    manifestsvc["manifest service"]
  end

  subgraph INFRA["Infrastructure layer (niq platform)"]
    router["event-router"]
    eventsapi["events-api"]
    busgw["bus-gateway<br/>external worker auth + SSE/WS bridge"]
    identsvc["bus-identity service<br/>identity + ACL"]
    directory["worker-directory<br/>owner lease + runtime"]
    runtime["worker-runtime<br/>activation + mailbox × N"]
    reaper["reaper"]
  end

  subgraph MW["Middleware"]
    mq[("RocketMQ LiteTopic")]
    redis[("Redis")]
    pg[("Postgres")]
    k8s[("Kubernetes")]
  end

  agent -->|"after user auth: publish / subscribe"| router
  agent -->|"query / SSE"| eventsapi
  domain -->|"Publish / Subscribe"| router
  console -->|"write manifests"| manifestsvc
  console -->|"EnsureActive<br/>(LifecycleController)"| directory
  console -->|"activation request"| runtime
  manifestsvc -->|"declarations"| pg
  identsvc -->|"identity / ACL"| pg
  runtime -->|"register / heartbeat"| directory
  runtime -->|"direct / mailbox delivery"| mq
  router -->|"consume / publish"| mq
  router -->|"read identity"| identsvc
  eventsapi -->|"read events"| pg
  eventsapi -->|"online state"| redis
  busgw -->|"SSE/WS ↔ LiteTopic"| mq
  busgw -->|"authenticate worker / read ACL"| identsvc
  reaper -->|"leases / heartbeats"| directory
  reaper -->|"re-EnsureActive"| directory
```

### Each service answers exactly one question

| Service | Only answers | Does not do |
|---|---|---|
| `agent` | Application-layer ingress gateway: where humans enter, end-user authentication/session, and how messages reach the bus | No bus routing; no worker bus credentials; no direct broker access |
| `console` | What the desired scopes/workers are | Does not run workers; does not touch the data plane |
| `manifest` | What a worker's declaration is and what generation it is at | Does not start workers; does not check liveness |
| `bus-identity` | Who may publish/subscribe to what (identity + ACL) | No credential authentication; no event routing; no lifecycle |
| `worker-directory` | Which runtime holds the worker's owner lease and what runtime endpoints are | Does not run workers; does not manage worker processes |
| `worker-runtime` | How a worker is activated on this host and receives events (mailbox) | No placement decisions; not frontend-facing |
| `reaper` | Which worker leases/heartbeats expired and who should be woken again | No regular reconciliation; does not run workers directly |
| `event-router` | How events route within a scope and how first parties connect | No business queries; not frontend-facing |
| `events-api` | How events are queried | No writes; no cross-scope queries |
| `bus-gateway` | Bus/worker ingress gateway: how third-party/unmanaged workers authenticate and connect (SSE/WS) | No application user sessions; no business queries; does not carry first-party traffic |

### Three boundaries

1. **agent layer → infrastructure layer**: `agent` is the application-layer ingress gateway (end-user auth / session and message intake);
   after authentication it reaches the bus only through `event-router` (Publish / Subscribe) and `events-api` (reads).
2. **management domain → infrastructure layer**: console writes manifests; activation goes through the `LifecycleController` adapter,
   where directory selects the owner runtime and then calls worker-runtime's activation API; there is no worker-control layer.
3. **first-party / third-party**: first-party services use standard APIs and worker-runtime connects to the bus internally;
   third-party/unmanaged workers only use `bus-gateway`, which owns worker/bus access authentication (credential verification/revocation)
   and SSE/WS bridging. Credentials are a gateway concern: `bus-gateway` authenticates worker access, `agent` authenticates application users;
   `bus-identity` owns identity + ACL only. (Current bus-identity skeleton still exposes credential endpoints as transitional state.)

---

## 4. Runtime view

### 4.1 Data plane: how events flow

```mermaid
flowchart LR
  svc["First-party service"] -->|"Publish"| api["event-router API"]
  api --> in["scope ingress"]
  worker["Host-pool worker"] -->|"direct"| in
  third["Third-party / unmanaged worker"] -->|"SSE/WS"| gw["bus-gateway"]
  gw --> in
  in --> rt["event-router routing<br/>ACL / subscriptions"]
  rt --> eg["worker egress"]
  eg --> rtHost["worker-runtime"]
  subgraph RTHOST["worker-runtime Pod"]
    act["activation"] --> mailbox["mailbox<br/>bounded FIFO · window=1 · expiry filtering"]
    mailbox --> handler["worker handler<br/>done → Ack"]
  end
  rtHost --> act
  eg -.->|"Subscribe"| svc
```

Three participant classes, three explicit entry boundaries:

| Participant | Boundary | Notes |
|---|---|---|
| First-party service (webui, etc.) | `event-router` Publish / Subscribe | The service never touches the broker; inbound boxes (such as approvals) are carried by Subscribe |
| First-party worker (host pool) | Direct bus channel → `worker-runtime` mailbox | Trusted infrastructure domain; one less hop keeps worker send/receive simple |
| Third-party / unmanaged worker | `bus-gateway` | Worker/bus access authentication + external protocol adaptation; transparent to niq internals |

Routing itself stays in niq's Engine semantics: targeting, subscription matching, and ACL all happen inside a scope.
Broadcast is multiple deliveries to multiple egresses, not handing routing responsibility to the broker.

### 4.2 mailbox: receive endpoint of one activation

Every worker has one mailbox per activation, with lifecycle bound to that activation:

- **Bounded FIFO**: default capacity 64, **including in-flight delivery**; new events are dropped when full.
- **Window = 1**: only one `Delivery` is delivered at a time; the next is released only after the worker processes it and calls `Ack(seq)`.
- **Expiry filtering**: events whose `ExpiresAt` has passed are dropped directly.
- **Request protection**: if a dropped event is a request, the runtime sends `request.rejected` on the worker's behalf.
- **Subscription changes**: `Subscribe` persists through `ConfigPatcher.PatchConfig({"subscribe": patterns})`,
  and the control plane validates `Subscribe ⊆ SubscribeAllow`; failure leaves the local snapshot unchanged.
- The mailbox does not perform routing, ACL, or subscription filtering — those happen before events enter the mailbox.

### 4.3 Control plane: how deployment requests become running workers

```mermaid
flowchart LR
  console["console / reaper"] -->|"EnsureActive"| lc["distributed<br/>LifecycleController adapter"]
  lc -->|"1. EnsureOwner / Lookup"| dir["worker-directory<br/>owner lease + RuntimeInfo"]
  dir -->|"2. RuntimeInfo.Endpoint"| lc
  lc -->|"3. Activate(worker, spec, epoch)"| runtime["worker-runtime × N"]
  runtime -->|"4. create activation + mailbox"| mailbox["mailbox"]
  runtime -->|"RegisterRuntime / Heartbeat"| dir
  runtime -.->|"read declaration"| manifest["manifest service"]
  reaper["reaper"] -.->|"expired lease / heartbeat"| dir
```

Two loops with non-overlapping responsibilities:

- **Deployment loop**: after writing a manifest, `console` calls `LifecycleController.EnsureActive`. The adapter first asks
  `worker-directory` for (or reuses) the single owner lease, resolves the owner runtime's `Endpoint`, then calls that
  `worker-runtime`'s activation API; the runtime creates the activation and mailbox.
- **Failure-repair loop**: `reaper` watches owner leases/runtime heartbeats and calls `EnsureActive` again when they expire.

Boundaries of the distributed control plane:

- **`worker-directory` is the source of truth for location and unique activation**: `Owner` carries only `RuntimeID/Epoch/ExpiresAt`,
  and dialable addresses exist only in `RuntimeInfo.Endpoint`. `EnsureOwner` guarantees a single owner; `RenewOwner/ReleaseOwner` check epoch.
- **`worker-runtime` is the source of truth for execution**: it makes no placement decisions and only hosts activations requested by the owner;
  activation of the same worker is idempotent within the runtime.
- **No `worker-control`**: deployment is composed by the request-driven `LifecycleController` adapter,
  with no separate scheduling service or watch-loop convergence.
- **Placement convergence**: the distributed form has no `managed-process`; in-process runs inside worker-runtime,
  and unmanaged / third-party workers all connect through `bus-gateway`.

---

## 5. Deployment view

```mermaid
flowchart TB
  subgraph K["Kubernetes"]
    agent["agent"]
    eventsapi["events-api"]
    busgw["bus-gateway"]
    router["event-router × N"]
    directory["worker-directory × N"]
    runtime["worker-runtime × N"]
    manifest["manifest"]
    busident["bus-identity"]
    reaper["reaper"]
    console["console"]
  end

  ing["Ingress"] -->|"/"| agent
  ing -->|"/events"| eventsapi
  ing -->|"/bus"| busgw

  router --> mq[("RocketMQ")]
  runtime --> mq
  router --> pg[("Postgres")]
  manifest --> pg
  busident --> pg
  directory --> redis[("Redis")]
  runtime --> directory
  reaper --> redis
  console --> manifest
  console --> directory
  agent --> router
  eventsapi --> pg
```

- One image, multiple subcommands; different Deployments choose args. Code follows Go service conventions: services in `service/`, shared libraries in `pkg/`.
- Middleware (RocketMQ / Redis / Postgres) is best externally managed in production; the chart may provide dev subcharts.
- `worker-runtime` is the host pool: one Deployment, N Pods, each hosting multiple worker activations for arbitrary scopes, one mailbox per activation.

| Service | Scaling signal |
|---|---|
| `event-router` | Ingress backlog / CPU |
| `bus-gateway` | Connections |
| `events-api` / `agent` | QPS |
| `worker-runtime` | Allocated capacity / host load |
| `worker-directory` | QPS / leases |
| `manifest` / `bus-identity` | QPS |
| `console` | QPS (stateless) |
| `reaper` | N replicas, checking sharded by scope |

---

## 6. Quality attributes

| Attribute | How the architecture provides it |
|---|---|
| **Isolation** | Scope contracts; every public API is scope-bound; bus channels are named with scope |
| **Elasticity** | Stateless `event-router` pools; `worker-runtime` host pools; independent HPA per service |
| **Availability** | `reaper` revival; owner-lease single activation; durable worker identities; mailbox backpressure/rejection protection |
| **Evolvability** | Stable core contracts; LiteTopic is only transport; a dedicated actor runtime can replace it later |
| **Operability** | One responsibility per service; externally managed middleware; declarative desired state |
| **Security** | Ingress auth at `agent` (end users) and `bus-gateway` (external workers); tokens carry scope claims; first-/third-party boundaries; `Subscribe ⊆ SubscribeAllow` authoritatively checked by identity |

---

## 7. Current status and gaps

Implemented in the first version (`app/distributed`):

- `core/runtime/mailbox`: bounded FIFO, window 1, Ack, expiry filtering, full-queue request.rejected, Subscribe via ConfigPatcher.
- `worker-directory`: in-memory `coreworker.Directory` + HTTP service + client (owner lease / epoch / runtime register and heartbeat).
- `worker-runtime`: activation + mailbox delivery pump (`pkg/runtimehost`); `/activate`, `/deactivate`, `/deliver`, etc.
- Distributed `LifecycleController` adapter (`pkg/lifecycle`): composes directory ownership with runtime activate/deactivate.
- `manifest`, `bus-identity`, and `console` have skeleton endpoints wired; `worker-control` has been removed.
- Standalone now has the local `ManifestController` / `LifecycleController` split, `ConfigPatcher` wiring, and mailbox integration.

Still skeleton / to be implemented:

- Postgres / Redis / RocketMQ provider adapters are not implemented yet (services currently default to in-memory providers; no cross-process state sharing).
- Credential authentication is not migrated yet: the `bus-identity` skeleton still exposes token issue/revoke endpoints; target ownership is the `bus-gateway` (worker/bus access auth) and `agent` (application ingress auth), including signing, revocation persistence, and runtime projection.
- `reaper` automatic detection and revival are not implemented; `event-router` ACL/broker adapters are still TODO.
- Stateful lifecycle semantics such as distributed runtime `Suspend` / `Checkpoint` remain to be defined;
  `bus-gateway` worker authentication, SSE/WS bidirectional bridging, and unmanaged identity onboarding remain to be implemented; `agent` end-user authentication/session remains to be implemented.
- Scope contracts moving into `core/itfs` are not complete; target clusters need RocketMQ 5.5+ LiteTopic.

---

## 8. Glossary

| Term | Meaning |
|---|---|
| **scope** | Tenant/project-level isolation and addressing unit |
| **ingress** | Scope-level shared event entry |
| **egress** | Per-worker exact delivery channel |
| **first-party / third-party** | Internal services / external extension workers |
| **host pool** | The set of `worker-runtime` Pods, able to host workers from any scope |
| **declaration plane** | `console` + `manifest`, describing desired state |
| **control plane** | `LifecycleController` adapter + `worker-directory` (owner / runtime location) |
| **execution plane** | `worker-runtime` + mailbox + `reaper`, activating workers and keeping them alive |
