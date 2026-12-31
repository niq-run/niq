# core 架构（部署无关）

[English](core.md) · **简体中文**

> 状态：as-built（2026-12-30）。对应 `core/` 目录。
>
> 本文只描述**不依赖部署形态**的契约、零件、机制和 worker 实现；standalone 如何装配见
> [standalone.md](standalone/standalone.zh-CN.md)，distributed 如何装配见 [distributed.md](distributed.zh-CN.md)。

---

## 1. 范围与原则

`core/` 只放两种部署形态都能复用的东西：

1. **契约**：worker、总线身份、事件、目录、mailbox 等的接口与值类型。
2. **通用机制与 worker 实现**：event bus、mailbox、baseworker、内建 worker 类型。

它不知道：

- 项目文件布局、`~/.niq`、manifest 存在哪里；
- 是本地进程、Kubernetes Pod 还是别的运行时；
- 使用哪种数据库、broker 或 HTTP 框架；
- 具体部署形态的 placement 分发、进程 supervisor、UI/API 产品入口。

这些属于 `app/standalone` 或 `app/distributed` 的装配层。

### 分层规则

```text
core/itfs      契约：只有接口/值类型
   ↑
core/kit       零件：BaseWorker、helper、secret…
   ↑
core/runtime   机制：eventbus、mailbox、lifecycle、transport…
   ↑
core/workers   成品 worker：host、reason、workspace、directory…
```

允许同层或向下依赖，禁止向上依赖；`core/archtest/TestCoreLayering` 自动检查。
例如 `core/kit/baseworker` 只依赖 `core/itfs/worker` 的 Mailbox 接口，
真实 mailbox 实现由上层 runtime 注入，满足 kit 不依赖 runtime 的规则。

---

## 2. core 契约（core/itfs）

### 2.1 Worker 实体模型

worker 是总线上的逻辑参与者（actor），不是一个进程或 goroutine。一个 worker 实体由五个面共同定义，且各面可以独立变化：

| 面 | 契约 | 回答的问题 |
|---|---|---|
| **身份** | `core/itfs/bus.IdentityController` / `Identity` | 总线上是谁、能发布/订阅什么（ACL）；凭据认证属于入站网关领域 |
| **声明** | `worker.ManifestController` / `WorkerManifest` / `WorkerPatch` / `WorkerInfo` | 期望的 worker 是什么：类型、参数、placement、显示信息 |
| **运行** | `worker.LifecycleController` / `Activation` / `Directory` / `WakeReason` | 此刻是否活着、由哪个 runtime/owner 承载 |
| **执行与收件** | `worker.Worker` / `ManagedWorker` / `SpawnSpec` / `Mailbox` | 实例如何启动、停止、快照，事件如何送达与确认 |
| **自配置** | `worker.ConfigPatcher` | worker 如何受控修改自己的声明 |

核心不变量：

- **身份持久，实例短暂**：总线身份（id、type、ACL）持久，进程、Pod、activation 只是承载。
  实例失败或迁移不改变 worker 身份，`EnsureActive` 可以幂等地重新建立 activation。
- **凭据认证属于入站网关**：worker 凭据/连接认证与客户端认证都是网关职责
  （standalone 为 `gateway`；distributed 为 `bus-gateway` + `agent` 应用层网关），不属于身份领域。
- **声明与运行分离**：manifest 保存期望态（可以存在但未运行）；`ManifestController` 不改运行状态，
  启动/唤醒必须走 `LifecycleController.EnsureActive`。
- **一次激活一个 mailbox**：每个激活拥有独立 `Mailbox`，窗口为 1，activation 结束即关闭；
  休眠 worker 没有 mailbox，再次唤醒时按 worker 声明创建新的 mailbox。
- **运行时注意力 ≠ 总线 ACL**：`WorkerManifest.Subscribe` 只是运行时注意力，只能收窄，不能扩权；
  有效广播订阅 = `Subscribe ∩ SubscribeAllow`，而 `SubscribeAllow/PublishAllow` 由身份层权威持有。
- **worker 只通过事件协作**：执行体不直接调用其他 worker；定向/广播事件由 `eventbus` 路由，
  收件箱只负责投递、过期过滤、背压和 Ack。

声明/运行状态关系：

```text
声明存在（active）──EnsureActive──▶ running（Activation + Mailbox）
       │                                  │ │
       │                                  │ ├─ Deactivate ─▶ stopped（保留声明）
       │                                  │ ├─ Suspend ───▶ suspended（快照并关闭 Mailbox）
       │                                  │ │                   │
       │                                  │ │◀── Resume ───────┘
       │                                  │ └─ Checkpoint ─▶ 持久化快照（仍 running）
       │                                  └──── Destroy ───▶ 清理实例与运行时状态（保留声明/身份）
       └─ Archive(true) ─▶ archived（应先停止/清理 live activation）
```

### 2.2 Worker 声明与运行契约

#### 声明面：ManifestController

```go
type ManifestController interface {
    Get(id string) (WorkerInfo, bool, error)
    List(archived bool) []WorkerInfo
    Create(ctx context.Context, manifest WorkerManifest) (WorkerInfo, error)
    Update(ctx context.Context, id string, patch WorkerPatch) (WorkerInfo, error)
    Archive(ctx context.Context, id string, archived bool) error
    Delete(ctx context.Context, id string) error
    Protected(id string) bool
}
```

- `Create` 只校验并写入声明，不碰总线身份、凭据或运行时；跨领域创建事务由 `WorkerCreator` 统一编排。
- `Archive` 只切换归档集合；调用方应在归档前停止 live worker。
- `Delete` 只删除声明；停止实例由 `LifecycleController.Destroy`、注销身份由 `IdentityController.Unregister` 分别组合。
- `Protected` 标记由装配层拥有的特殊 worker（host、界面 worker 等）：不可挂起、重启、归档、编辑或销毁。

`WorkerManifest` 是唯一的可序列化 worker 声明，也是重建实例的唯一持久输入：

| 字段 | 语义 |
|---|---|
| `ID` | worker 唯一标识，也是总线身份 |
| `Type` | 类型标签（reason、workspace 等），决定 builder 与参数契约 |
| `Params` | 类型专属构造参数 |
| `Placement` | `in-process`、`managed-process`、`unmanaged-process`（空默认 `in-process`） |
| `Command` / `Cwd` | 仅 `managed-process` 有效；其他 placement 携带会被拒绝 |
| `Tags` / `Description` / `Label` | 仅显示元数据；不参与构造、路由或身份 |
| `Subscribe` | 运行时订阅/注意力；空表示不额外收窄（有效 = `Subscribe ∩ SubscribeAllow`）；不是 ACL 授权 |

身份数据故意不放在 manifest 中，由总线身份模块拥有：

```go
// core/itfs/bus
type IdentitySeed struct {
    PublishAllow   []PublishPattern
    SubscribeAllow []EventPattern
    AcceptFrom     []string
}

// core/itfs/worker
type CreateOptions struct {
    Identity  corebus.IdentitySeed
    Ephemeral bool
}

type WorkerCreator interface {
    CreateWorker(ctx context.Context, manifest WorkerManifest, opts CreateOptions) (WorkerInfo, error)
}
```

- `IdentitySeed` 是总线身份模块的创建期输入；空字段回落到类型注册时声明的默认 seed，已存在的持久 ACL 永不被覆盖。
- 类型默认 ACL 由类型表（`builtin.Registry`）显式声明，不藏在 connect 闭包里；process placement 使用远程默认值。
- `WorkerCreator` 负责创建事务：解析/校验声明 → 调 identity 模块的 `SeedIdentity` 初始化 ACL → 写 manifest → 激活 → 失败补偿。host worker 只调用这一个操作，不再自己拼控制器。
- `Ephemeral` 仅用于 `unmanaged-process` worker：不写 manifest、不写持久身份；运行时登记临时身份，凭据只存在 gateway 内存中。

`WorkerPatch` 是对声明面的部分更新：

- `Label` / `Description` 为指针，nil 表示不变；`Tags` 非 nil 时替换。
- `Params` 按 key 合并：只写给出的 key，某个 key 的值为 nil 表示删除该 key；空 map 是 no-op。
- `Subscribe` 非 nil 时替换运行时订阅（空 slice 清除收窄，回到不额外限制）。
- **故意不包含 ACL 字段**：发布/订阅授权属于总线身份，不由 worker 声明面修改。

`WorkerInfo` 是唯一读视图（没有第二份 declaration 视图）：

- `ID` / `Type` / `Placement`；`State` 为 `running`、`suspended` 或 `stopped`（已声明未实例化）；
- `Archived` 表示所属集合（active 视图返回 false，`List(true)` 返回 true）；
- `Builtin` 表示装配注入、没有声明的只读 worker；`Protected` 表示装配层拥有生命周期；
- `Label` / `Tags` / `Description` / `Params` / `Subscribe` 为声明元数据。

#### 运行面：LifecycleController 与唤醒

```go
type LifecycleController interface {
    EnsureActive(ctx context.Context, workerID string, reason WakeReason) (Activation, error)
    Deactivate(ctx context.Context, workerID string) error
    Suspend(ctx context.Context, workerID string) error
    Resume(ctx context.Context, workerID string) error
    Restart(ctx context.Context, workerID string) error
    Checkpoint(ctx context.Context, workerID string) error
    Destroy(ctx context.Context, workerID string) error
}
```

- `EnsureActive`：幂等的“确保活着”，对同一 worker 的并发调用安全；归档 worker 会被拒绝。
  返回的 `Activation` 包含 `WorkerID / RuntimeID / Endpoint / Epoch`，standalone 中 RuntimeID/Endpoint 为空。
- `Deactivate`：停止运行实例但保留声明；未运行时是 no-op。
- `Suspend` / `Resume`：快照并停止 / 从持久状态恢复；`Restart`：保留持久状态重启；
  `Checkpoint`：持久化当前运行状态而不停止。
- `Destroy`：清理运行实例与运行时状态，不删除声明，也不注销总线身份。

`WakeKind` / `WakeReason` / `WakeResolver`：

- `WakeKind`：`event.directed`、`event.subscribed`、`resume`、`restore`、`control`；
  故意没有 timer 类型——timer 是普通 worker，它的事件唤醒目标的方式与其他事件相同。
- `WakeReason` 携带 kind、触发事件（可选）与诊断 note；触发事件可（best effort）作为新 mailbox 的第一条投递。
- `WakeResolver.MatchSubscribed(ctx, evt)` 找出有效订阅匹配该广播的休眠 worker；
  有效订阅必须由 `IdentityController` 的 `SubscribeAllow` 计算（`Subscribe ∩ SubscribeAllow`），并排除归档 worker。

`Directory` / `Owner` / `RuntimeInfo`：

- `Owner` 只带 `WorkerID / RuntimeID / Epoch / ExpiresAt`；可拨号地址只在 `RuntimeInfo.Endpoint`。
- `EnsureOwner` 表示“确保只有一个有效 owner”（必要时由 directory 选 runtime 并分配新 epoch），不是单纯 acquire；
  `RenewOwner` / `ReleaseOwner` 校验 epoch。
- `Directory` 是分布式形态中位置、唯一激活与 runtime 成员关系的契约；standalone 用进程内锁加映射实现同等语义。

#### 执行体：Worker / ManagedWorker / SpawnSpec

内建 Go worker 的接口是：

```go
type Worker interface {
    ID() string
    Start(ctx context.Context) error
}

type ManagedWorker interface {
    Worker
    Stop() error
    Snapshot() ([]byte, error)
    Restore(state []byte) error
}
```

- `Worker` 是运行在生命周期管理器内的内建 Go worker；进程外/远程 worker 只受总线协议约束，不实现此接口。
- `ManagedWorker` 提供停止、快照与恢复，用于 suspend/resume 与崩溃恢复；`Restore` 在构造后、`Start` 前调用。
- `WorkerState`：`running`（已启动并监听总线）、`suspended`（goroutine 停止、连接释放、不监听）。

`SpawnSpec` 把实例与总线连接解耦：

- `Manifest WorkerManifest`：持久化声明、构造参数与启动字段；重建实例的唯一真相。
- `LazyRestore bool`：worker 首次使用时自行加载持久快照，而非在 `Start` 前注入。
- `Connect func() (corebus.WorkerSideChannel, error)`：每次返回新的独立连接，支持 suspend 后重连。
- `Build func(ch corebus.WorkerSideChannel) ManagedWorker`：用连接构造 worker 实例。

`Connect` / `Build` 由装配层提供且不持久化；恢复时按 `Manifest` 重新物化。

#### 自配置：ConfigPatcher

`ConfigPatcher.PatchConfig(ctx, patch)` 是 worker 修改自身声明的受控入口，
负责把 flat patch 转成校验后的声明更新；Subscribe 的 ACL 校验由实现方掌握。
mailbox 的 `Subscribe` 也走这条路径：先持久化到 worker 配置，再热应用到当前 mailbox；
失败时不得修改本地已成功的订阅快照。

### 2.3 bus：身份与 ACL

`core/itfs/bus` 只保留身份控制契约：

```go
type IdentityController interface {
    Register(id Identity) error
    Unregister(workerID string) error
    SeedIdentity(id Identity, defaults, seed IdentitySeed) (created bool, error)
    UpdateACL(workerID string, publish []PublishPattern, subscribe []EventPattern) error
    Lookup(workerID string) (Identity, bool)
    List() []Identity
}
```

- `Identity` 是公开视图，**不含凭据**；worker 凭据由 gateway 认证模块（`gateway/auth`）按项目持有。
- `SeedIdentity` 负责首次总线 ACL 初始化，并对已存在身份幂等：它合并默认值与显式 seed、只填充 nil 授权字段，并把持久身份重新投影到运行时表；已存在的持久 ACL（含显式拒绝）保持权威。
- 运行时路由用的在线/临时投影由内部的 `eventbus.IdentityTable` 表达，
  不属于公共 `IdentityController` 契约。
- `PublishAllow` / `SubscribeAllow` 是总线 ACL；
  `WorkerManifest.Subscribe` 是 worker 的运行时注意力，不是 ACL。
  有效广播订阅 = `Subscribe ∩ SubscribeAllow`，且 `Subscribe` 只能收窄，不能扩大。
- 凭据不属于身份领域：standalone 由 `gateway` 统一校验入站客户端与 worker 连接；distributed 由 `bus-gateway` 校验总线/worker 接入、`agent` 处理应用层入站；`bus-identity` 只保留身份与 ACL。凭据的签发/校验/吊销/存储归 `app/standalone/gateway/auth`（`client.json` / `worker.json`）。

### 2.4 event：统一事件信封

`core/itfs/event` 定义：

- `Event`：`ID / Type / WorkerId / RequestId / TraceID / DelegatorID / Payload / Timestamp`
  以及 `ExpiresAt`（Unix ms，0=永不过期）、`Attempt`（1-based 重试轮次）等。
- `EventPattern` / `PublishPattern`：支持 exact、`*`、`Prefix.*` 与 source/target 约束。
- pattern 匹配与包含关系（`EventPatternCovers`）放在 `core/kit/helper`，
  供 bus、mailbox、ACL 校验共用同一套语义。

### 2.5 WorkerSideChannel

`core/itfs/bus.WorkerSideChannel` 是 worker 与总线之间的传输抽象：

```go
type WorkerSideChannel interface {
    ID() string
    Send(ctx context.Context, evt event.Event, targets ...string) error
    Broadcast(ctx context.Context, evt event.Event) error
    Receive(ctx context.Context) (<-chan event.Event, error)
    Close() error
}
```

worker 不关心底层是 in-process channel、HTTP/SSE 还是其他 transport。

---

## 3. 运行时机制（core/runtime + core/kit）

### 3.1 Mailbox：每次 activation 的收件箱

`core/runtime/mailbox` 实现 `worker.Mailbox`：

- 每个激活创建独立 mailbox；激活结束 `Close` 关闭它并关闭注入的 channel。
- 有界 FIFO：默认容量 64，**计入当前 in-flight 投递**。
- 窗口 = 1：只有前一条 `Ack(seq)` 后才交付下一条。
- 过期过滤：`ExpiresAt` 已过的事件直接丢弃，不回复失败。
- 满队列丢新事件；如果被丢的事件带 `RequestId`，runtime 代 worker
  向来源回 `request.rejected`（`RejectTimeout` 限制发送时间）。
- `Subscribe` 调用注入的 `ConfigPatcher.PatchConfig({"subscribe": patterns})`：
  - patcher 为 nil 返回 `ErrConfigUnavailable`；
  - patch 失败不改本地订阅快照；
  - 成功后本地快照才更新（后续热应用由上层组合）。
- mailbox **不做**路由、ACL 或订阅匹配：它收到的已经是经过总线路由的事件。
- worker 侧 SDK（`sdk/go/worker`、`sdk/ts` 的 `Mailbox`）在自己的 `WorkerSideChannel` 上本地提供同样的 mailbox 语义；服务端不管理远程 worker 的 mailbox。

### 3.2 BaseWorker 与 Inbox

`core/kit/baseworker` 是 Go 内建 worker 的公共基座：

- `BaseWorker` 管理 identity、presence、扩展注册表、request/reply、durable 信号、
  lazy restore gate、activity 时间戳与配置 patch 回调。
- 收件侧通过 `Inbox` 抽象：
  - 上层注入 `MailboxOpener`（真实部署注入 `core/runtime/mailbox`）；
  - 嵌入/测试场景没有 opener 时使用 passthrough inbox；
  - `ServeInbox` / `serveSteps` 在 handler 返回后调用 `Ack(seq)`，实现窗口 1。
- `core/kit/baseworker` 只依赖 `core/itfs/*`，不直接 import `core/runtime/mailbox`；
  这保持了分层规则，同时让不同部署形态注入自己的 mailbox 配置。

### 3.3 eventbus

`core/runtime/eventbus` 提供：

- `Engine`：定向 send、广播路由、ACL 检查、回复/未送达处理、事件持久化钩子。
- `IdentityTable`：运行时身份投影接口（类型、publish/subscribe ACL、remote 标记等）。
- `LayeredRegistry`：持久层 + 临时层（例如受管进程的临时身份）。
- `TokenSigner`：远程 worker token 的签发、校验、吊销。

具体身份存储由部署实现（standalone 的 `busidentity.Controller`、distributed 的 bus-identity 服务）。

### 3.4 lifecycle（通用本地实例机制）

`core/runtime/lifecycle` 管理本地 in-process 实例的构造、连接、启动、快照、
挂起/恢复、重启和销毁。它不感知事件类型、placement 或具体存储；
由部署层注入 `Builder` 与 `WorkerStore`。

standalone 使用它管理本地 in-process worker；distributed 的 worker-runtime
则直接围绕 mailbox 管理 activation。

### 3.5 transport

`core/runtime/transport` 提供两种可替换的 `WorkerSideChannel` 实现：

- `inprocess`：同进程 channel；
- `httptrans`：HTTP/SSE 传输，供进程外/远程 worker 使用。

transport 只负责连接和事件传输，不决定 worker 的声明、放置或身份归属。

---

## 4. 内建 worker（core/workers）

worker 是总线上的参与者，自己保有状态与生命周期，通过事件协作：

| 包 | 职责 |
|---|---|
| `host` | 生命周期控制面协议：spawn/suspend/resume/restart/destroy/update/archive；只依赖 `ManifestController + LifecycleController` |
| `directory` | 维护在线 worker 名册与能力发现；消费 `worker.ready/gone`，发 `worker.health` |
| `history` | 读取事件历史 |
| `timer` | 定时唤醒与一次性/周期定时器 |
| `program` | 脚本存储与执行，工具调用代理 |
| `reason` | 推理 family（reason 等类型）：消息输入、工具调用、LLM 交互、状态快照 |
| `workspace` | 文件系统/终端环境 |
| `mcp` | MCP server 代理 |
| `niq` | 远侧 niq 总线桥接 worker |
| `credential` | 凭据/secret broker |
| `user` | 人类/界面 worker |

共同约定：

- 只依赖 core 契约，通过 bus 通信；
- 不直接写部署状态或项目文件；
- 需要改自己的声明时走 `PatchConfig`/`ConfigPatcher`；
- 需要检查点/恢复时通过注入的 callback/State 机制；
- 进程退出/节点迁移只表现为一次失败调用，不影响其他 worker。

---

## 5. Core 架构图

下图按**模块职责与运行关系**展示形态无关的 core：部署形态负责装配与注入，core 提供可复用的
worker 基座、运行时机制和成品 worker；`core/itfs` 是共享语义底座，本身不参与运行调度。

```mermaid
flowchart TB
  classDef boundary fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef contract fill:#f3e8ff,stroke:#7e22ce,color:#581c87
  classDef kit fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef runtime fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef worker fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph BOUNDARY["外部边界：部署形态与参与者"]
    forms["装配并驱动 core<br/>standalone / distributed：注入存储、身份、builder、ConfigPatcher；触发生命周期"]
    outside["提供交互、模型与外部能力<br/>用户界面 · LLM Provider · 文件系统 / 工具 · 外部 worker"]
  end

  subgraph WORKERS["成品 worker（core/workers）"]
    host["处理 worker 声明 / 生命周期协议<br/>host"]
    human["代表人 / 凭据参与总线<br/>user · credential"]
    domain["提供领域能力并驱动协作<br/>reason · workspace · program · mcp · timer<br/>directory · history · niq"]
  end

  subgraph KIT["通用零件（core/kit）"]
    baseworker["提供 Go worker 运行基座<br/>BaseWorker：Inbox · presence · request/reply · durable signals"]
    helpers["提供可复用适配与纯函数<br/>helper · provider · secret · wsbackend"]
  end

  subgraph MECH["通用运行时机制（core/runtime）"]
    eventbus["负责事件路由、订阅匹配与 ACL<br/>eventbus.Engine · IdentityTable · TokenSigner"]
    transport["负责 worker 连接与事件传输<br/>transport：in-process · HTTP / SSE"]
    mailbox["负责每次激活的收件与背压<br/>mailbox：bounded FIFO · window=1 · expiry · Ack · rejection"]
    lifecycle["负责本地 in-process 实例生命周期<br/>lifecycle：connect · build · start · snapshot/restore"]
  end

  subgraph FOUNDATION["共享契约与类型（core/itfs）"]
    contracts["约定 worker / bus / event / llm / program / elicitation 的共享边界<br/>只定义值类型与契约，不参与运行"]
  end

  outside <-->|"HTTP / SSE · 总线协议"| transport
  domain -->|"模型 / 工具 / 外部服务调用"| outside
  forms -.->|"构建 / 启动 worker，注入能力"| baseworker
  forms -.->|"注入身份 / 持久化 / 约束实现"| eventbus
  forms -.->|"管理本地实例"| lifecycle
  host -->|"调用声明 / 生命周期控制面"| forms

  host -->|"运行于基座"| baseworker
  human -->|"运行于基座"| baseworker
  domain -->|"运行于基座"| baseworker
  baseworker -->|"发送 / 接收事件"| transport
  transport <-->|"路由 / 投递事件"| eventbus
  transport -->|"送入激活收件箱"| mailbox
  mailbox -->|"Delivery / Ack"| baseworker
  lifecycle -->|"connect / build / start"| baseworker
  baseworker -->|"使用可复用零件"| helpers
  domain -->|"使用模型 / 凭据 / 工具适配"| helpers
  eventbus -->|"使用模式匹配与工具"| helpers

  class forms,outside boundary
  class contracts contract
  class baseworker,helpers kit
  class eventbus,transport,mailbox,lifecycle runtime
  class host,human,domain worker
```

读图要点：

- **worker 运行主链路**：worker 运行在 BaseWorker 基座上，经 `transport` 连接总线；`eventbus` 负责路由，
  `mailbox` 按激活缓存并交给 Inbox，处理完成后 `Ack`，实现窗口 1。
- **部署形态只做装配**：存储、身份、构建器、配置适配与生命周期由 standalone / distributed 注入；
  core 不感知项目目录、数据库、broker 或 HTTP server 的具体实现。
- **内建 worker 只通过事件协作**：host 把控制协议转给部署形态注入的控制面，reason/workspace 等领域 worker
  通过总线与外部模型、工具和其他 worker 交互。
- **`core/itfs` 是语义底座**：为各模块提供共享类型和边界约定，不承担运行调度。

---

## 6. 不变的边界

- **core 不感知部署形态**：没有项目目录、数据库、broker 或 HTTP server 的假设。
- **声明与运行分离**：`ManifestController` 改期望声明，`LifecycleController` 管当前实例。
- **身份与凭据私有**：公开 `Identity` 不含 credential；ACL 只能由 identity 层修改。
- **运行时订阅只能收窄**：`Subscribe ⊆ SubscribeAllow`，由 ConfigPatcher/Manifest 实现校验。
- **收件箱按 activation 隔离**：窗口 1、有界队列、过期过滤、满时拒绝请求。
- **worker 之间只通过总线协作**：失败调用不会拖垮其他 worker。
