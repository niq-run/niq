# niq cluster 架构

> 面向理解与评审：说明集群形态**是什么、为什么这样分层、边界在哪**。
>
> 本文只描述架构本身：scope 契约、API 形状、存储 schema、落地顺序等实现细节不在本文范围。
>
> 状态：target（2026-11-28）。`app/cluster` 目前只有占位 README，架构尚未落地；
> 未落地的差距集中在 §7。

---

## 0. 一句话

niq cluster 是 niq 的分布式部署形态：**一个集群一条逻辑总线，多个 scope 共享**；
worker 是逻辑实体，运行在宿主池中，可在任意节点恢复；一方服务通过标准 API 接入，
三方 worker 通过网关接入。

cluster 是一套示范部署：agent 层不绑定某个产品形态，webui / HIW 只是其中一种 agent 服务。

---

## 1. 系统上下文

| 角色 | 与集群的关系 |
|---|---|
| 终端用户 | 通过 `agent` 服务（webui / HIW 是一种形态）对话、看流、审批 |
| 一方服务开发者 | 在集群里部署"一个 worker + 它的领域面"的服务，通过标准 API 接入 |
| 三方 worker 开发者 | 通过 `bus-gateway` 的 SSE / WS 接入，不改 niq 内部 |
| 平台运维 | 用 Helm / kubectl 部署、扩缩容、观测 |

外部依赖：Kubernetes、RocketMQ、Redis、Postgres、LLM Provider。

```mermaid
flowchart LR
  user["终端用户"] -->|"HTTP / SSE"| agent["agent<br/>webui / HIW 是一种形态"]
  firstparty["一方服务"] -->|"Publish / Subscribe"| bus["niq 集群总线"]
  agent -->|"Publish / Subscribe"| bus
  thirdparty["三方 worker"] -->|"SSE / WS"| gateway["bus-gateway"]
  gateway --> bus
  bus <--> workers["worker 宿主池"]
  workers --> llm["LLM Provider"]
  bus --> data[("Postgres / Redis")]
  ops["平台运维"] -->|"Helm / kubectl"| k8s["Kubernetes"]
```

---

## 2. 架构原则

七条不变量，后面的分层与服务都由它们推出。

| # | 原则 | 为什么 |
|---|---|---|
| 1 | **一条集群总线，scope 逻辑隔离** | 不是每节点一条总线，也不是每项目一套物理总线；隔离靠逻辑，不靠复制基础设施 |
| 2 | **对外契约不穿透 scope** | 每个公开 API 只属于一个 scope；跨 scope 是内部实现，不是契约能力 |
| 3 | **worker 与宿主解耦** | worker 是逻辑实体，Pod 只是宿主；换节点不换身份，才能弹性与恢复 |
| 4 | **控制面与数据面分离** | 期望态可审计、可重放；部署走请求驱动，控制面不做 watch-loop 收敛；数据面保持简单、快、无状态 |
| 5 | **一方与三方接入边界分离** | 内部服务不为外部协议买单；外部生态有稳定边缘 |
| 6 | **LiteTopic 只做传输** | 事件的持久化与查询在存储层，传输可替换，总线不被保留期绑死 |
| 7 | **core 契约复用，形态自有装配** | 一套 Worker/Event/Bus 契约，两种部署形态；集群不抄 standalone |

---

## 3. 逻辑架构

三条横带是逻辑边界，不是硬隔离。同一个 Helm release / namespace 内可以融合部署。

```mermaid
flowchart TB
  subgraph AGENT["agent 层"]
    agent["agent<br/>webui / HIW 是一种形态"]
    domain["其他领域服务"]
  end

  subgraph MGMT["管理域（声明面）"]
    console["console<br/>抽象 scope + manifest"]
  end

  subgraph INFRA["基础设施层（niq 底座）"]
    router["event-router"]
    eventsapi["events-api"]
    busgw["bus-gateway"]
    control["worker-control"]
    reaper["reaper"]
    runtime["worker-runtime"]
    directory["directory（后续）"]
  end

  subgraph MW["中间件"]
    mq[("RocketMQ LiteTopic")]
    redis[("Redis")]
    pg[("Postgres")]
    k8s[("Kubernetes")]
  end

  agent -->|"Publish / Subscribe"| router
  agent -->|"查询 / SSE"| eventsapi
  domain -->|"Publish / Subscribe"| router
  console -->|"写 manifest"| pg
  console -->|"部署请求"| control
  control -->|"读 manifest"| pg
  control -->|"启动 worker 请求"| runtime
  reaper -->|"租约 / 心跳"| redis
  reaper -->|"复活"| control
  runtime -->|"直连"| mq
  router -->|"消费 / 发布"| mq
  eventsapi -->|"读事件"| pg
  eventsapi -->|"在线状态"| redis
  busgw -->|"SSE/WS ↔ LiteTopic"| mq
  directory -->|"读 presence"| redis
```

### 每个服务只回答一个问题

| 服务 | 只回答 | 不做什么 |
|---|---|---|
| `agent` | 人从哪里进来、怎么把话送到总线 | 不做总线路由；不直连 broker |
| `console` | 期望的 scope / worker 是什么 | 不执行 worker；不碰数据面 |
| `worker-control` | 一个部署请求怎么变成一个运行中的 worker | 不 watch；不做存活检测；不处理用户请求 |
| `reaper` | 哪个 worker 死了、怎么复活 | 不做常规 reconcile |
| `worker-runtime` | worker 在哪执行 | 不做放置决策；不面向前端 |
| `event-router` | 事件怎么在 scope 内路由；一方怎么接入 | 不做业务查询；不面向前端 |
| `events-api` | 事件怎么查 | 不写入；不跨 scope |
| `bus-gateway` | 三方怎么接入 | 不做业务查询；不承担一方流量 |
| `directory` | 集群里有哪些 worker | 不参与生命周期；不暴露业务语义 |

### 三条边界

1. **agent 层 → 基础设施层**：只经 `event-router`（Publish / Subscribe）与 `events-api`（读）。
2. **管理域 → 基础设施层**：console 写 manifest 并发出部署请求；worker-control 处理请求并调 worker-runtime，没有 watch-loop 收敛。
3. **一方 / 三方**：一方走标准 API，worker-runtime 内部直连总线；三方只走 `bus-gateway`。

---

## 4. 运行时视图

### 4.1 数据面：事件怎么流

```mermaid
flowchart LR
  svc["一方服务"] -->|"Publish"| api["event-router API"]
  api --> in["scope ingress"]
  worker["宿主池 worker"] -->|"直连"| in
  third["三方 worker"] -->|"SSE/WS"| gw["bus-gateway"]
  gw --> in
  in --> rt["event-router 路由"]
  rt -->|"ACL / 订阅"| eg["worker egress"]
  eg --> target["目标 worker"]
  eg -.->|"Subscribe"| svc
```

三类参与者，三条明确的接入边界：

| 参与者 | 边界 | 说明 |
|---|---|---|
| 一方服务（webui 等） | `event-router` 的 Publish / Subscribe | 服务不碰 broker；收件箱（如审批）由 Subscribe 承载 |
| 一方 worker（宿主池） | 直连总线通道 | 基础设施内部可信域；少一跳，保持 worker 的收发简单 |
| 三方 worker | `bus-gateway` | 外部协议适配；对 niq 内部透明 |

路由本身仍在 niq 的 Engine 语义里：定向、订阅匹配、ACL 都在 scope 内完成。
广播是对多个 egress 的多份投递，不是把路由责任交给 broker。

### 4.2 控制面：部署请求怎么变成运行中的 worker

```mermaid
flowchart LR
  console["console"] -->|"写 manifest"| store[("状态存储")]
  console -->|"部署请求"| control["worker-control"]
  control -->|"读 manifest"| store
  control -->|"启动 worker"| runtime["worker-runtime"]
  runtime -->|"心跳"| store
  reaper["reaper"] -->|"检测"| store
  reaper -->|"重启请求"| control
```

两个回路，职责不重叠：

- **部署回路**：`console` 改 manifest 时发出部署请求；`worker-control` 读 manifest、选宿主、调 `worker-runtime` 的启动接口。
- **失败修复回路**：`reaper` 检测租约 / 心跳 / 消费者消失，发出重启请求。

`worker-control` 是**请求驱动**的无状态服务：不 watch 全局状态、不做存活检测、不做"期望态 vs 实际态"的后台收敛。每次请求只落到一个实例，因此不需要 leader election 或 CAS；重试的幂等靠 `(scope, workerID, generation)` 保证。`reaper` 的检测可按 scope 分片，多个实例各管一批，也不需要单活跃。

类比：k8s 里 API Server 接请求、scheduler 选节点、kubelet 在节点上起容器，但 kubelet 是 watch API Server 自己 pull；这里 `worker-control` 直接调 `worker-runtime` 的启动接口（push），更接近 Nomad / Swarm 的 scheduler → agent。

---

## 5. 部署视图

```mermaid
flowchart TB
  subgraph K["Kubernetes"]
    agent["agent"]
    eventsapi["events-api"]
    busgw["bus-gateway"]
    router["event-router × N"]
    runtime["worker-runtime × N"]
    control["worker-control"]
    reaper["reaper"]
    console["console"]
  end

  ing["Ingress"] -->|"/"| agent
  ing -->|"/events"| eventsapi
  ing -->|"/bus"| busgw

  router --> mq[("RocketMQ")]
  runtime --> mq
  router --> pg[("Postgres")]
  control --> pg
  reaper --> redis[("Redis")]
  agent --> router
  eventsapi --> pg
```

- 一套镜像，多个子命令；不同 Deployment 用 args 区分。代码按 Go 服务惯例组织：服务在 `service/`，跨服务共享的库在 `pkg/`。
- 中间件（RocketMQ / Redis / Postgres）生产环境建议外部托管，chart 可提供 dev 用 subchart。
- `worker-runtime` 是宿主池：一个 Deployment、N 个 Pod，每个 Pod 承载任意 scope 的多个 worker。

| 服务 | 扩缩依据 |
|---|---|
| `event-router` | ingress 堆积 / CPU |
| `bus-gateway` | 连接数 |
| `events-api` / `agent` | QPS |
| `worker-runtime` | 分配容量 / 宿主负载 |
| `console` | QPS（无状态） |
| `worker-control` | QPS（无状态，请求驱动） |
| `reaper` | N 副本，按 scope 分片检测 |

---

## 6. 质量属性

| 属性 | 架构如何保证 |
|---|---|
| **隔离** | scope 契约；所有公开 API scope-bound；总线通道命名带 scope |
| **可扩展** | `event-router` 无状态池；`worker-runtime` 宿主池；各服务独立 HPA |
| **可用性** | `reaper` 复活；egress 排他消费 + offset 续传；worker 身份持久 |
| **可演进** | core 契约稳定；LiteTopic 只是 transport；未来可换专用 actor 运行时 |
| **可运维** | 每个服务单一职责；中间件外部托管；期望态声明式 |
| **安全** | token 带 scope claim；一方 / 三方边界；broker 凭证只在底座 |

---

## 7. 当前状态与差距

- `app/cluster` 只有占位 README；本文是 target 架构。
- 两个前置：scope 契约进入 `core/itfs`；目标集群具备 RocketMQ 5.5+ LiteTopic 能力。
- 已知待定（不改变本文结论）：Subscribe 的实现机制、离线语义、
  有状态 worker 的亲和性、egress topic 数量优化。

---

## 8. 术语

| 术语 | 含义 |
|---|---|
| **scope** | 租户 / 项目级的隔离与寻址单位 |
| **ingress** | scope 级复用的事件入口 |
| **egress** | 每个 worker 的精确投递通道 |
| **一方 / 三方** | 内部服务 / 外部扩展 worker |
| **宿主池** | `worker-runtime` 的 Pod 集合，可承载任意 scope 的 worker |
| **声明面** | `console` + manifest，描述期望态 |
| **执行面** | `worker-control` / `reaper` / `worker-runtime`，按请求把 worker 拉起并维持存活 |
