# core 架构（部署无关）

[English](core.md) · **简体中文**

> 状态：as-built（2026-12-30）。对应 `core/` 目录。
>
> 本文只描述**不依赖部署形态**的契约、零件、机制和 worker 实现；standalone 如何装配见
> [standalone.md](standalone.zh-CN.md)，distributed 如何装配见 [distributed.md](distributed.zh-CN.md)。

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

## 2. 核心契约（core/itfs）

### 2.1 worker：声明面与运行面分离

`core/itfs/worker` 把 worker 的控制面拆成两组独立契约：

```go
// 声明面：worker 是什么
type ManifestController interface {
    Get(id string) (WorkerInfo, bool, error)
    List(archived bool) []WorkerInfo
    Create(ctx context.Context, spec WorkerSpec) (WorkerInfo, error)
    Update(ctx context.Context, id string, patch WorkerPatch) (WorkerInfo, error)
    Archive(ctx context.Context, id string, archived bool) error
    Delete(ctx context.Context, id string) error
    Protected(id string) bool
}

// 运行面：worker 此刻是否/如何活着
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

边界约定：

- `ManifestController.Create` 只写声明；激活由 `LifecycleController.EnsureActive` 完成。
- `Destroy` 只销毁运行实例与运行时状态；删除声明和注销总线身份由调用方组合。
- `Delete` 负责删除声明；是否同时清理身份由部署实现/调用编排决定。
- `ConfigPatcher.PatchConfig(ctx, patch)` 是 worker 修改自身声明的受控入口，
  负责把 patch 转成校验后的声明更新；Subscribe 的 ACL 校验由实现方掌握。
- `Placement` 只有三种：`in-process`、`managed-process`、`unmanaged-process`。
  不同形态可支持其中的子集（distributed 没有 managed-process）。

其他值/契约：

- `WakeReason` / `WakeKind` / `Activation`：一次唤醒或激活请求及其结果。
- `Directory` / `Owner` / `RuntimeInfo`：
  - `Owner` 只带 `WorkerID / RuntimeID / Epoch / ExpiresAt`；
  - 可拨号地址只在 `RuntimeInfo.Endpoint`；
  - `EnsureOwner` 表示“确保只有一个有效 owner”，不是单纯 acquire。
- `Mailbox` / `Delivery`：
  - 一次 activation 的接收端点；
  - 窗口 1，`Ack(seq)` 释放下一条；
  - 过期过滤、有界队列、满队列请求拒绝；
  - `Subscribe` 通过 `ConfigPatcher` 写声明，做 ACL 校验后再热应用。
- `WorkerSpec` / `WorkerPatch` / `WorkerInfo`：声明输入、增量 patch 与统一读视图。

### 2.2 bus：身份与 ACL

`core/itfs/bus` 只保留身份控制契约：

```go
type IdentityController interface {
    Register(id Identity) error
    Unregister(workerID string) error
    UpdateACL(workerID string, publish []PublishPattern, subscribe []EventPattern) error
    IssueCredential(workerID string) (string, error)
    RevokeCredential(workerID string) error
    Lookup(workerID string) (Identity, bool)
    List() []Identity
}
```

- `Identity` 是公开视图，**不含明文 credential**；credential 私有地由实现持有。
- 运行时路由用的在线/临时投影由内部的 `eventbus.IdentityTable` 表达，
  不属于公共 `IdentityController` 契约。
- `PublishAllow` / `SubscribeAllow` 是总线 ACL；
  `WorkerConfig.Subscribe` 是 worker 的运行时注意力，不是 ACL。
  有效广播订阅 = `Subscribe ∩ SubscribeAllow`，且 `Subscribe` 只能收窄，不能扩大。

### 2.3 event：统一事件信封

`core/itfs/event` 定义：

- `Event`：`ID / Type / WorkerId / RequestId / TraceID / DelegatorID / Payload / Timestamp`
  以及 `ExpiresAt`（Unix ms，0=永不过期）、`Attempt`（1-based 重试轮次）等。
- `EventPattern` / `PublishPattern`：支持 exact、`*`、`Prefix.*` 与 source/target 约束。
- pattern 匹配与包含关系（`EventPatternCovers`）放在 `core/kit/helper`，
  供 bus、mailbox、ACL 校验共用同一套语义。

### 2.4 WorkerSideChannel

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

## 5. 核心交互图

```mermaid
flowchart LR
  classDef contract fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef mech fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef worker fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph CONTRACTS["core/itfs（契约）"]
    wc["worker<br/>Manifest / Lifecycle / Directory / Mailbox / ConfigPatcher"]
    bc["bus<br/>IdentityController · WorkerSideChannel"]
    ec["event<br/>Event · EventPattern · PublishPattern"]
  end

  subgraph MECHS["core/runtime + core/kit（通用机制）"]
    mb["mailbox"]
    bw["baseworker<br/>Inbox · Request/Reply"]
    eb["eventbus<br/>Engine · IdentityTable · TokenSigner"]
    lc["lifecycle<br/>本地实例管理"]
    tr["transport<br/>inprocess · httptrans"]
  end

  subgraph WORKERS["core/workers（成品 worker）"]
    host["host"]
    workers["reason · workspace · mcp · niq<br/>directory · history · timer · program<br/>credential · user"]
  end

  host -->|"ManifestController + LifecycleController"| wc
  workers -->|"ConfigPatcher · Mailbox · Bus"| wc
  bw --> mb
  bw --> wc
  mb --> wc
  mb --> bc
  eb --> bc
  eb --> ec
  tr --> bc
  tr --> ec
  host --> bw
  workers --> bw
  bw --> tr
  bw --> lc

  class wc,bc,ec contract
  class mb,bw,eb,lc,tr mech
  class host,workers worker
```

---

## 6. 不变的边界

- **core 不感知部署形态**：没有项目目录、数据库、broker 或 HTTP server 的假设。
- **声明与运行分离**：`ManifestController` 改期望声明，`LifecycleController` 管当前实例。
- **身份与凭据私有**：公开 `Identity` 不含 credential；ACL 只能由 identity 层修改。
- **运行时订阅只能收窄**：`Subscribe ⊆ SubscribeAllow`，由 ConfigPatcher/Manifest 实现校验。
- **收件箱按 activation 隔离**：窗口 1、有界队列、过期过滤、满时拒绝请求。
- **worker 之间只通过总线协作**：失败调用不会拖垮其他 worker。
