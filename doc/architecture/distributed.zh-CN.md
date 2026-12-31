# distributed 架构

[English](distributed.md) · **简体中文**

> 面向理解与评审：说明集群形态**是什么、为什么这样分层、边界在哪**。
>
> 本文只描述架构本身：scope 契约、API 形状、存储 schema、落地顺序等实现细节不在本文范围。
>
> 状态：初版骨架（2026-12-30）。`app/distributed` 已搭起服务骨架；
> mailbox、worker-directory、worker-runtime 激活链路与分布式 LifecycleController 适配器已实现第一版，
> 其余服务与存储适配仍是骨架，差距见 §7。

---

## 0. 一句话

niq distributed 是 niq 的分布式部署形态：**一个集群一条逻辑总线，多个 scope 共享**；
worker 是逻辑实体，运行在宿主池中，可在任意节点恢复；一方服务通过标准 API 接入，
三方 worker 通过网关接入。

distributed 是一套示范部署：agent 层不绑定某个产品形态，webui / HIW 只是其中一种 agent 服务。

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
  user["终端用户"] -->|"HTTP / SSE"| agent["agent：应用层入站网关<br/>用户认证 / 会话 · webui / HIW 是一种形态"]
  firstparty["一方服务"] -->|"Publish / Subscribe"| bus["niq 集群总线"]
  agent -->|"用户认证后：Publish / Subscribe"| bus
  thirdparty["三方 worker"] -->|"SSE / WS"| gateway["bus-gateway：worker/总线入站网关<br/>外部 worker 认证 · SSE / WS 桥接"]
  gateway --> bus
  bus <--> workers["worker 宿主池<br/>worker-runtime + mailbox"]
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
| 4 | **控制面与数据面分离** | 期望态在 manifest，运行事实在 directory / runtime；部署请求驱动，不靠控制面 watch-loop |
| 5 | **一方与三方接入边界分离** | 内部服务不为外部协议买单；外部生态有稳定边缘 |
| 6 | **LiteTopic 只做传输** | 事件的持久化与查询在存储层，传输可替换，总线不被保留期绑死 |
| 7 | **core 契约复用，形态自有装配** | 一套 Worker/Event/Bus/Mailbox 契约，两种部署形态；集群不抄 standalone |

---

## 3. 逻辑架构

三条横带是逻辑边界，不是硬隔离。同一个 Helm release / namespace 内可以融合部署。

```mermaid
flowchart TB
  subgraph AGENT["agent 层"]
    agent["agent：应用层入站网关<br/>终端用户认证 / 会话 · webui / HIW 是一种形态"]
    domain["其他领域服务"]
  end

  subgraph MGMT["管理域（声明面）"]
    console["console<br/>抽象 scope + manifest"]
    manifestsvc["manifest 服务"]
  end

  subgraph INFRA["基础设施层（niq 底座）"]
    router["event-router"]
    eventsapi["events-api"]
    busgw["bus-gateway<br/>外部 worker 认证 + SSE/WS 桥接"]
    identsvc["bus-identity 服务<br/>身份 + ACL"]
    directory["worker-directory<br/>owner lease + runtime"]
    runtime["worker-runtime<br/>activation + mailbox × N"]
    reaper["reaper"]
  end

  subgraph MW["中间件"]
    mq[("RocketMQ LiteTopic")]
    redis[("Redis")]
    pg[("Postgres")]
    k8s[("Kubernetes")]
  end

  agent -->|"用户认证后：Publish / Subscribe"| router
  agent -->|"查询 / SSE"| eventsapi
  domain -->|"Publish / Subscribe"| router
  console -->|"写 manifest"| manifestsvc
  console -->|"EnsureActive<br/>(LifecycleController)"| directory
  console -->|"激活请求"| runtime
  manifestsvc -->|"声明"| pg
  identsvc -->|"身份 / ACL"| pg
  runtime -->|"注册 / 心跳"| directory
  runtime -->|"直连 / mailbox 投递"| mq
  router -->|"消费 / 发布"| mq
  router -->|"读身份"| identsvc
  eventsapi -->|"读事件"| pg
  eventsapi -->|"在线状态"| redis
  busgw -->|"SSE/WS ↔ LiteTopic"| mq
  busgw -->|"认证 worker / 读取 ACL"| identsvc
  reaper -->|"租约 / 心跳"| directory
  reaper -->|"重新 EnsureActive"| directory
```

### 每个服务只回答一个问题

| 服务 | 只回答 | 不做什么 |
|---|---|---|
| `agent` | 应用层入站网关：人从哪里进来、终端用户认证/会话、怎么把话送到总线 | 不做总线路由；不管 worker 总线凭据；不直连 broker |
| `console` | 期望的 scope / worker 是什么 | 不执行 worker；不碰数据面 |
| `manifest` | worker 的声明是什么、当前 generation 是什么 | 不启动 worker；不做存活检测 |
| `bus-identity` | 谁可以发什么、订阅什么（身份 + ACL） | 不做凭据认证；不做事件路由；不做生命周期 |
| `worker-directory` | 哪个 runtime 持有 worker 的 owner lease、runtime 的 endpoint 是什么 | 不执行 worker；不管理 worker 进程 |
| `worker-runtime` | worker 在这个宿主上怎么被激活、怎么收事件（mailbox） | 不做放置决策；不面向前端 |
| `reaper` | 哪个 worker 的 lease / 心跳失效了、该重新唤醒谁 | 不做常规 reconcile；不直接执行 worker |
| `event-router` | 事件怎么在 scope 内路由；一方怎么接入 | 不做业务查询；不面向前端 |
| `events-api` | 事件怎么查 | 不写入；不跨 scope |
| `bus-gateway` | 总线/worker 入站网关：三方 / unmanaged worker 怎么认证并接入（SSE/WS） | 不处理应用用户会话；不做业务查询；不承担一方流量 |

### 三条边界

1. **agent 层 → 基础设施层**：`agent` 是应用层入站网关（终端用户认证 / 会话与消息入口）；
   认证之后只经 `event-router`（Publish / Subscribe）与 `events-api`（读）进入总线。
2. **管理域 → 基础设施层**：console 写 manifest；激活走 `LifecycleController` 适配器，
   由 directory 选 owner runtime，再调 `worker-runtime` 的激活接口，没有 worker-control 这一层。
3. **一方 / 三方**：一方走标准 API，worker-runtime 内部直连总线；三方 / unmanaged worker 只走 `bus-gateway`，
   由 `bus-gateway` 负责 worker/总线接入认证（凭据校验/吊销）与 SSE/WS 桥接。
   凭据属于网关领域：`bus-gateway` 认证 worker 接入，`agent` 认证应用用户；`bus-identity` 只保留身份 + ACL。
   （当前 bus-identity 骨架仍暂存凭据端点，属于过渡状态。）

---

## 4. 运行时视图

### 4.1 数据面：事件怎么流

```mermaid
flowchart LR
  svc["一方服务"] -->|"Publish"| api["event-router API"]
  api --> in["scope ingress"]
  worker["宿主池 worker"] -->|"直连"| in
  third["三方 / unmanaged worker"] -->|"SSE/WS"| gw["bus-gateway"]
  gw --> in
  in --> rt["event-router 路由<br/>ACL / 订阅"]
  rt --> eg["worker egress"]
  eg --> rtHost["worker-runtime"]
  subgraph RTHOST["worker-runtime Pod"]
    act["activation"] --> mailbox["mailbox<br/>有界 FIFO · 窗口=1 · 过期过滤"]
    mailbox --> handler["worker handler<br/>处理完成 → Ack"]
  end
  rtHost --> act
  eg -.->|"Subscribe"| svc
```

三类参与者，三条明确的接入边界：

| 参与者 | 边界 | 说明 |
|---|---|---|
| 一方服务（webui 等） | `event-router` 的 Publish / Subscribe | 服务不碰 broker；收件箱（如审批）由 Subscribe 承载 |
| 一方 worker（宿主池） | 直连总线通道 → `worker-runtime` 的 mailbox | 基础设施内部可信域；少一跳，保持 worker 的收发简单 |
| 三方 / unmanaged worker | `bus-gateway` | worker/总线接入认证 + 外部协议适配；对 niq 内部透明 |

路由本身仍在 niq 的 Engine 语义里：定向、订阅匹配、ACL 都在 scope 内完成。
广播是对多个 egress 的多份投递，不是把路由责任交给 broker。

### 4.2 mailbox：一次激活的接收端点

每个 worker 每次激活拥有一个 mailbox，生命周期与激活绑定：

- **有界 FIFO**：容量默认 64，**计入在途投递**；满时丢新事件。
- **窗口 = 1**：一次只交付一个 `Delivery`，worker 处理并 `Ack(seq)` 后才释放下一条。
- **过期过滤**：`ExpiresAt` 已过期的事件直接丢弃。
- **请求保护**：被丢弃的事件如果是请求，runtime 代 worker 回 `request.rejected`。
- **订阅修改**：`Subscribe` 经 `ConfigPatcher.PatchConfig({"subscribe": patterns})` 持久化，
  由控制面校验 `Subscribe ⊆ SubscribeAllow`；失败不改本地快照。
- mailbox 不做路由、ACL 或订阅过滤——那些发生在事件进入 mailbox 之前。

### 4.3 控制面：部署请求怎么变成运行中的 worker

```mermaid
flowchart LR
  console["console / reaper"] -->|"EnsureActive"| lc["distributed<br/>LifecycleController 适配器"]
  lc -->|"1. EnsureOwner / Lookup"| dir["worker-directory<br/>owner lease + RuntimeInfo"]
  dir -->|"2. RuntimeInfo.Endpoint"| lc
  lc -->|"3. Activate(worker, spec, epoch)"| runtime["worker-runtime × N"]
  runtime -->|"4. 建激活 + mailbox"| mailbox["mailbox"]
  runtime -->|"RegisterRuntime / Heartbeat"| dir
  runtime -.->|"读声明"| manifest["manifest 服务"]
  reaper["reaper"] -.->|"过期 lease / 心跳"| dir
```

两个回路，职责不重叠：

- **部署回路**：`console` 写 manifest 后调用 `LifecycleController.EnsureActive`。适配器先向
  `worker-directory` 申请（或复用）唯一的 owner lease，解析 owner runtime 的 `Endpoint`，
  再调该 `worker-runtime` 的激活接口；runtime 建立 activation 与 mailbox。
- **失败修复回路**：`reaper` 观察 owner lease / runtime 心跳，失效时重新调用 `EnsureActive`。

分布式控制面的几个边界：

- **`worker-directory` 是位置与唯一激活的事实源**：`Owner` 只带 `RuntimeID/Epoch/ExpiresAt`，
  可拨号地址只在 `RuntimeInfo.Endpoint`。`EnsureOwner` 保证单 owner，`RenewOwner/ReleaseOwner` 校验 epoch。
- **`worker-runtime` 是执行事实源**：不做放置决策，只按 owner 请求托管 activation；
  同一 worker 的激活在 runtime 内幂等。
- **没有 `worker-control`**：部署由请求驱动的 `LifecycleController` 适配器组合完成，
  不需要独立调度服务或 watch-loop 收敛。
- **placement 收敛**：分布式形态没有 `managed-process`；in-process 由 worker-runtime 承载，
  unmanaged / 三方 worker 统一由 `bus-gateway` 接入。

---

## 5. 部署视图

```mermaid
flowchart TB
  subgraph K["Kubernetes"]
    agent["agent"]
    eventsapi["events-api"]
    busgw["bus-gateway<br/>外部 worker 认证 + SSE/WS 桥接"]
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

- 一套镜像，多个子命令；不同 Deployment 用 args 区分。代码按 Go 服务惯例组织：服务在 `service/`，跨服务共享的库在 `pkg/`。
- 中间件（RocketMQ / Redis / Postgres）生产环境建议外部托管，chart 可提供 dev 用 subchart。
- `worker-runtime` 是宿主池：一个 Deployment、N 个 Pod，每个 Pod 承载任意 scope 的多个 worker activation，每个 activation 一个 mailbox。

| 服务 | 扩缩依据 |
|---|---|
| `event-router` | ingress 堆积 / CPU |
| `bus-gateway` | 连接数 |
| `events-api` / `agent` | QPS |
| `worker-runtime` | 分配容量 / 宿主负载 |
| `worker-directory` | QPS / lease 数 |
| `manifest` / `bus-identity` | QPS |
| `console` | QPS（无状态） |
| `reaper` | N 副本，按 scope 分片检测 |

---

## 6. 质量属性

| 属性 | 架构如何保证 |
|---|---|
| **隔离** | scope 契约；所有公开 API scope-bound；总线通道命名带 scope |
| **可扩展** | `event-router` 无状态池；`worker-runtime` 宿主池；各服务独立 HPA |
| **可用性** | `reaper` 复活；owner lease 单激活；worker 身份持久；mailbox 背压/拒绝保护 |
| **可演进** | core 契约稳定；LiteTopic 只是 transport；未来可换专用 actor 运行时 |
| **可运维** | 每个服务单一职责；中间件外部托管；期望态声明式 |
| **安全** | 入站认证在 `agent`（终端用户）与 `bus-gateway`（外部 worker）；token 带 scope claim；一方 / 三方边界；`Subscribe ⊆ SubscribeAllow` 由 identity 权威校验 |

---

## 7. 当前状态与差距

已实现第一版（`app/distributed`）：

- `core/runtime/mailbox`：有界 FIFO、窗口 1、Ack、过期过滤、满队列 request.rejected、Subscribe 经 ConfigPatcher。
- `worker-directory`：内存版 `coreworker.Directory` + HTTP 服务 + 客户端（owner lease / epoch / runtime 注册与心跳）。
- `worker-runtime`：activation + mailbox 投递泵（`pkg/runtimehost`）；`/activate`、`/deactivate`、`/deliver` 等端点。
- distributed `LifecycleController` 适配器（`pkg/lifecycle`）：组合 directory owner 与 runtime 激活 / 停用。
- `manifest`、`bus-identity`、`console` 已接上骨架端点；`worker-control` 已移除。
- standalone 侧完成本地 `ManifestController` / `LifecycleController` 拆分、`ConfigPatcher` 接线与 mailbox 接入。

仍是骨架 / 待落地：

- Postgres / Redis / RocketMQ provider 适配尚未实现（目前服务默认 memory provider，跨进程不共享状态）。
- 凭据认证尚未迁移：`bus-identity` 骨架仍暴露 token 签发/吊销端点；目标归属是 `bus-gateway`（worker/总线接入认证）与 `agent`（应用层入站认证），包括签名、吊销持久化与运行时投影。
- `reaper` 尚未实现自动检测与重唤醒；`event-router` 的 ACL/broker 适配仍是 TODO。
- 分布式 runtime 的 `Suspend` / `Checkpoint` 等有状态生命周期语义待定义；
  `bus-gateway` 的 worker 认证、SSE/WS 双向桥接与 unmanaged 身份接入仍待实现；`agent` 的终端用户认证/会话也待实现。
- scope 契约进入 `core/itfs` 尚未完成；目标集群需要 RocketMQ 5.5+ LiteTopic。

---

## 8. 术语

| 术语 | 含义 |
|---|---|
| **scope** | 租户 / 项目级的隔离与寻址单位 |
| **ingress** | scope 级复用的事件入口 |
| **egress** | 每个 worker 的精确投递通道 |
| **一方 / 三方** | 内部服务 / 外部扩展 worker |
| **宿主池** | `worker-runtime` 的 Pod 集合，可承载任意 scope 的 worker |
| **声明面** | `console` + `manifest`，描述期望态 |
| **控制面** | `LifecycleController` 适配器 + `worker-directory`（owner / runtime 位置） |
| **执行面** | `worker-runtime` + mailbox + `reaper`，把 worker 激活并维持存活 |
