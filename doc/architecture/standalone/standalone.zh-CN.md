# Standalone 架构

[English](standalone.md) · **简体中文**

> 状态：as-built（2026-12-31）。对应 `app/standalone/`。
>
> 本文描述单机部署形态如何装配 core 契约与机制；core 共享部分见 [core.md](../core.zh-CN.md)，
> distributed 形态见 [distributed.md](../distributed.zh-CN.md)；gateway 内部架构见 [gateway.zh-CN.md](gateway.zh-CN.md)。

---

## 1. 定位

standalone 是 niq 的单机部署形态：

- 一个项目实例一个进程；
- 同一个进程里可以运行多个 in-process worker，也可以管理本地 OS 子进程或外部 worker；
- 本地 JSON / 磁盘文件保存 manifest、identity、worker 状态与事件；
- WebUI / CLI 通过本地 HTTP API 与项目实例交互；
- 所有 worker 仍只通过总线协议协作，部署形态只负责装配和生命周期。

---

## 2. 总体架构

下图按**模块职责与运行关系**展示，并明确区分 **装配层** 与 **Worker 运行层**：

- **装配层**（蓝色）：standalone 专属的入口、控制面、类型注册/构建、身份与进程监管，负责把 core 模块装成可运行的项目进程；
- **Worker 运行层**（绿色）：core 复用的总线、传输、收件箱、生命周期管理与 worker 执行体，只关心事件如何路由、投递和执行；
- **外围**：gateway（唯一 HTTP 入口：控制 API、认证/Token、UI 挂载与项目代理）、外部参与者与本地磁盘。

箭头表示运行时调用、事件流或数据流，而不是 Go 接口依赖关系。`project.runAssembly` 是组合根，启动时打开存储、创建并接线两层模块、注册内建类型并恢复 active worker。

```mermaid
flowchart TB
  classDef external fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef standalone fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef core fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef storage fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph EXT["外部参与者 / 宿主边界"]
    human["发起对话 / 操作并查看事件结果<br/>用户 · CLI · WebUI"]
    third["通过 HTTP 总线提供外部能力<br/>三方 / unmanaged worker"]
    child["在独立进程中运行外部 worker<br/>managed-process 子进程（npx / codex / pi ...）"]
    llm["提供模型推理能力<br/>LLM Provider"]
  end

  subgraph GW["gateway 进程（单机 HTTP 控制平面）"]
    gateway["提供唯一 HTTP 入口与控制面 API<br/>gateway：projects · templates · providers · vault · storage · onboarding<br/>客户端认证（Basic / token / session）· worker 凭据认证 · UI 挂载<br/>/p/{id}/api 代理 · /p/{id}/bus 代理 · gateway/inbound/auth（client.json / worker.json）"]
    launcher["管理项目实例进程与运行状态<br/>launcher：list / start / stop / restart（按 project.json 持久端口）"]
  end

  subgraph ASM["项目进程 · 装配层（standalone 专属）"]
    api["暴露项目 HTTP / SSE 数据端口<br/>project/api.Server"]

    subgraph CP["worker.ControlPlane（控制面 + CreateWorker 创建事务）"]
      manifest["管理 worker 声明：读写 / 校验 / 归档<br/>manifestController"]
      lifecycle["管理 worker 运行实例与控制动作<br/>lifecycleController：按 placement 分发启动 / 停止 / 挂起 / 恢复"]
      local["持有控制面共享依赖与并发锁<br/>localState：共享依赖 · per-id 锁 · builtin 名册"]
    end

    builtin["按类型构建 worker 并注入能力<br/>builtin.Registry + Builders（mailbox / 出站凭据解析 / hooks）"]
    identity["管理 worker 身份 / ACL 并投影运行时身份<br/>busidentity.Controller（仅身份 + ACL）"]
    process["监管本地 worker 子进程<br/>worker/process.Supervisor：spawn · supervise · restart"]
    credclient["通过 loopback HTTP 申请/吊销入站 worker 凭据<br/>project/credentials.go → gateway/auth.Client"]
  end

  subgraph RT["项目进程 · Worker 运行层（core 复用）"]
    eventbus["路由事件并执行订阅 / ACL 检查<br/>eventbus.Engine"]
    transport["连接 worker 并传输事件<br/>transport：in-process channel · HTTP / SSE 总线"]
    lifecycleMgr["管理本地 in-process 实例生命周期<br/>core/runtime/lifecycle：connect · build · start · snapshot"]
    inbox["按激活缓冲事件并控制投递确认<br/>mailbox + baseworker Inbox：有界 FIFO · 窗口 1 · Ack"]
    host["处理 worker 声明 / 生命周期协议请求<br/>host worker（core/workers/host）"]
    userw["把人类输入与审批接入总线<br/>user worker（core/workers/user）"]
    workers["提供内建领域能力<br/>其他 core/workers/*：directory · history · timer · program<br/>reason · workspace · mcp · niq · credential ..."]
  end

  subgraph STORE["本地磁盘"]
    hostDisk[("持久化 gateway 管理的主机配置<br/>niq home：templates · providers · vault · WebUI 存储 · gateway/inbound/auth（client.json · worker.json）")]
    disk[("持久化项目实例运行状态<br/>项目目录：project.json · workers.json · identities.json<br/>state/ · events.db")]
  end

  human -->|"HTTP / SSE · /login · /p/{id}/..."| gateway
  gateway -->|"项目操作：list / create / link / start / stop / restart"| launcher
  gateway -->|"/p/{id}/api/* 反向代理（逐请求解析端口 · SSE 不缓冲）"| api
  gateway -->|"host 资源：templates · providers · vault · WebUI 存储 · gateway/inbound/auth"| hostDisk
  launcher -->|"读写 project.json / 持久端口"| disk
  launcher -->|"exec / stop / restart 项目进程"| api

  api -->|"人类输入 / 事件 / 审批"| userw
  api -->|"worker 控制 / 声明请求"| host
  api -->|"ACL 修改"| identity
  api -->|"为 unmanaged worker 签发入站凭据"| credclient
  api -->|"读取事件 / 历史"| eventbus
  api -->|"读取 worker 声明 / 状态"| manifest
  eventbus -->|"SSE 实时事件"| api

  userw -->|"发布事件"| transport
  host -->|"声明操作（经 ControlPlane）"| manifest
  host -->|"生命周期操作（经 ControlPlane）"| lifecycle
  manifest -.->|"共享依赖 / 锁"| local
  lifecycle -.->|"共享依赖 / 锁"| local
  manifest -->|"持久化"| disk
  identity -->|"持久化"| disk
  identity -->|"身份 / ACL 投影"| eventbus

  lifecycle -->|"读取声明"| manifest
  lifecycle -->|"in-process：交给 lifecycle 管理器"| lifecycleMgr
  lifecycleMgr -->|"Builder：connect / build / start"| builtin
  lifecycle -->|"managed-process：交给 supervisor"| process
  lifecycle -->|"managed/unmanaged-process：确保身份"| identity
  lifecycle -->|"destroy 吊销入站凭据"| credclient
  credclient -->|"/internal/projects/{id}/worker-credentials"| gateway
  builtin -->|"构建 worker"| workers
  builtin -->|"注入 MailboxOpener"| inbox
  process -->|"spawn / supervise"| child

  eventbus <-->|"路由 / 投递"| transport
  transport -->|"事件送入激活收件箱"| inbox
  inbox -->|"Dispatch / Ack"| workers
  inbox -->|"Dispatch / Ack"| host
  inbox -->|"Dispatch / Ack"| userw
  workers -->|"Send / Broadcast"| transport
  workers -->|"LLM / 工具调用"| llm
  child <-->|"loopback HTTP / SSE 总线（可信）"| transport
  third <-->|"经 gateway worker 认证的 HTTP / SSE"| gateway
  gateway -->|"/p/{id}/bus/* 反向代理"| transport

  class human,third,child,llm external
  class gateway,launcher,api,manifest,lifecycle,local,builtin,identity,process,credclient standalone
  class eventbus,transport,lifecycleMgr,inbox,host,userw,workers core
  class hostDisk,disk storage
```

### 模块职责

| 模块 | 所属层 | 负责什么 |
|---|---|---|
| `project.runAssembly` | 装配层（组合根） | 打开项目存储、创建并接线两层模块、注册内建类型、恢复 active worker |
| `gateway` | 外围接入（唯一 HTTP 入口） | UI 静态资源挂载与 SPA 壳；控制 API（projects / templates / providers / vault / storage / onboarding / context）；客户端认证（Basic Auth / token / 登录会话，loopback 免认证）与 worker 凭据认证；入站 worker 凭据客户端/内部 loopback API；`/p/{id}/api/*` 与 `/p/{id}/bus/*` 代理（逐请求端口、SSE flush、可信上游 header）；启动时模板 seed/兼容迁移与端口冲突检测。详见 [gateway.zh-CN.md](gateway.zh-CN.md) |
| `gateway/auth` | Gateway 凭据模块 | 拥有 `client.json`（kind `basic` / `token`）与 `worker.json`（按项目绑定的 worker 凭据）：签发、校验、轮换、吊销、摘要存储、ephemeral 内存记录；供本机 project 进程使用的 loopback HTTP 客户端。gateway 的 `worker_credentials.go` 暴露客户端/内部 API，并在吊销时关闭匹配的 worker 会话 |
| `launcher` | 装配层（控制平面） | 项目实例 list / start / stop / restart；按 `project.json` 持久端口探测和切换，不维护父子关系表 |
| `project/api.Server` | 装配层（入口） | 项目 HTTP / SSE 数据端口：读事件与 worker 视图，写入输入、事件、审批、ACL 与 worker 控制请求 |
| `worker.ControlPlane` | 装配层 | worker 控制面：`manifestController` 管声明，`lifecycleController` 管运行实例，`localState` 提供共享依赖与锁 |
| `builtin.Registry + Builders` | 装配层 | 类型表与构造器：按类型构建 worker，注入 mailbox、出站凭据解析、活动/持久化回调等能力 |
| `busidentity.Controller` | 装配层 | 身份与权限：持久化身份/ACL，向 eventbus 投影运行时身份；不存凭据 |
| `worker/process.Supervisor` | 装配层 | 本地 OS 子进程生命周期：启动、监管、退避重启、停止 |
| `core/runtime/lifecycle` | Worker 运行层 | 本地 in-process 实例管理：connect、build、start、snapshot、restore |
| `eventbus.Engine` | Worker 运行层 | 总线数据面：路由、订阅匹配、ACL 检查、回复/未送达处理、事件记录 |
| `transport` | Worker 运行层 | worker 连接层：进程内 channel 与 HTTP/SSE 总线 |
| `mailbox + baseworker Inbox` | Worker 运行层 | 每次激活的收件箱：有界 FIFO、窗口 1、过期过滤、满队列拒绝、Ack 推进 |
| `host worker` / `user worker` | Worker 运行层（内建 / app-hosted） | 控制协议入口 / 人类声音句柄，本身都是总线上的 worker |
| 其他 `core/workers/*` | Worker 运行层 | 内建成品 worker：directory、history、timer、program、reason、workspace、mcp、niq、credential 等 |
| `niq home` | 持久化 | gateway 管理的模板、provider 配置、共享 vault、WebUI 存储与 `gateway/inbound/auth`（client.json / worker.json） |
| 项目目录 | 持久化 | 项目实例状态：`project.json`、声明、身份、状态快照、事件 |

### 主要运行链路

1. **人类输入**：用户 → gateway → 项目 API → user worker → transport / eventbus → 目标 worker 的 mailbox → handler。
2. **声明与生命周期控制**：项目 API → host worker → manifestController / lifecycleController；控制器持久化声明，
   或在 in-process 交给 `core/runtime/lifecycle` + builder，在 managed-process 交给 supervisor，在 unmanaged 登记身份。
3. **worker 收发**：worker 通过 transport 向 eventbus 发送事件；eventbus 路由后经 transport 送入目标激活的
   mailbox，由 Inbox 交付处理并在完成后 `Ack(seq)`。
4. **外部 worker**：managed-process 子进程由 supervisor 启动和监管，直接连接项目 loopback-only 可信 HTTP 总线，不需要 worker 凭据；
   三方/unmanaged worker 携带 gateway 签发的 worker 凭据，经 gateway `/p/{id}/bus/*` 拨入项目总线。
5. **启动与恢复**：`runAssembly` 打开存储、创建两层模块并注册内建类型，然后按 active manifest 恢复 worker。
6. **入站凭据下发**：创建 unmanaged/remote worker 时，项目凭据客户端调用 gateway 的 loopback 内部接口，一次性明文 secret 返回给调用方。Destroy 会吊销 worker 凭据，`worker.gone` 吊销 ephemeral 凭据，吊销会关闭匹配的活跃 SSE 流。

## 3. 装配层

### 3.1 进程入口与项目实例

- `app/publish/cmd` 是 CLI 薄入口，`cli.Main` 分发用户命令和私有子命令 `__project-run`。
- `launcher` 负责按项目 `project.json` 的持久端口启动/停止项目进程，不维护父子关系表；
  通过端口探测判断实例是否运行。
- 一个项目实例进程内运行 `runAssembly`（`app/standalone/project/run.go`）：
  1. 打开 identity store、manifest store、event store、state store；
  2. 创建本地 `busidentity.Controller` 并投影 durable identity；
  3. 创建 `eventbus.Engine` 与 transport（inprocess listener + 启用时创建仅 loopback 的可信 HTTP 总线）；
  4. 创建 `ControlPlane` 与本地 controller；
  5. 注册 builtin 类型与 direct builtins；
  6. 恢复 active manifest 的 worker、挂载 app-hosted user/credential worker；
  7. 按配置启动仅 loopback 的可信 HTTP 总线（`httptrans.NewTrustedServer`）与 WebUI API server。

### 3.2 ControlPlane 与本地控制器

```text
ControlPlane
 ├── localState（共享依赖与低层状态）
 ├── manifestCtl  *manifestController   → coreworker.ManifestController
 └── lifecycleCtl *lifecycleController  → coreworker.LifecycleController

ControlPlane.CreateWorker(ctx, manifest, opts) → coreworker.WorkerCreator（ControlPlane 上的方法，不是独立控制器）
```

- `localState`：持有 manager / supervisor / manifest store / identity table / bus control /
  gateway 凭据管理器 / engine / secrets / log，以及 per-worker 锁、protected 集合、
  builtin 名册、ephemeral 标记和底层 helper。
- `manifestController`：实现纯声明面 `Get/List/Create/Update/Archive/Delete/Protected`。
  - `Create` 只校验并写入声明，不碰总线身份、凭据或激活；
  - `Update` 做 metadata/params 校验，并校验 `Subscribe ⊆ SubscribeAllow`；
  - `Archive` 只改归档集合，并在归档时清理 live runtime 投影。
- `lifecycleController`：实现运行面 `EnsureActive/Deactivate/Suspend/Resume/Restart/Checkpoint/Destroy`，
  按 placement 分发到 instance manager、process supervisor 或外部 worker 语义。
- `ControlPlane.CreateWorker`（定义在 `controlplane.go`）是唯一创建事务：
  解析/校验 manifest → 经身份模块 `SeedIdentity` 初始化总线身份（类型/placement 默认值 + `CreateOptions.Identity`）→ 写 manifest → 激活 → 失败补偿（删 manifest / 注销身份）。`Ephemeral` 不写 manifest 与持久身份，只注册临时运行时身份；其 gateway 凭据由 project API 在创建后通过 gateway loopback 内部接口申请（控制面本身不签发凭据）。它是 `ControlPlane` 上的方法，不是独立控制器抽象。
- 各控制器只共享 `localState` 的依赖和低层状态，不存在统一 backend facade；host worker 调 `Creator.CreateWorker`（由 `ControlPlane` 实现），不再自己拼控制器。

### 3.3 Identity、ACL 与入站认证边界

- **边界**：入站认证属于唯一外部入口 `gateway`：
  - 客户端认证：Basic Auth、token（`kind=token`）、登录会话/cookie；
  - worker 接入认证：`worker.json` 中按项目绑定的 worker 凭据，在 `/p/{id}/bus/*` 校验；
  - 本机 project 进程通过 loopback 内部接口操作（无需 service 凭据）；
  - 项目总线只监听 loopback，且只接受 gateway 注入的可信 worker 身份 header。
- `identity`（`busidentity.Controller` + `identity.Store`）拥有 worker 身份、类型/remote 标记与发布/订阅/入站 ACL：
  - durable identity 与 ACL 落在 `identity.Store`（`identities.json`）；
  - 每次变更先持久化，再投影到运行时 `eventbus.IdentityTable`；
  - `lookup` 返回不含 credential 的公开 `Identity`。
- `IdentitySeed`（`PublishAllow` / `SubscribeAllow` / `AcceptFrom`）定义在 `core/itfs/bus`，作为 `CreateOptions` 的创建期输入。
- `busidentity.Controller.SeedIdentity` 负责总线 ACL 初始化：合并类型默认值 + 显式 seed，只填充 nil 授权字段，
  保留已存在的持久 ACL（含显式拒绝），并重新投影身份。创建与恢复走它；connect 闭包只调 `ProjectIdentity` 重投影已有持久授权。
- `gateway/auth`（`app/standalone/gateway/auth`）拥有两个凭据文件及其生命周期：
  - `client.json`：`kind=basic`（操作者）与 `kind=token`（全局 API token），token 只存摘要；
  - `worker.json`：每条记录绑定 `project_id + worker_id`，只存 SHA-256 摘要，支持签发/列表/吊销；ephemeral 记录只保存在内存；
  - gateway 暴露客户端凭据 API 与只允许 loopback 的内部 API（`/internal/projects/{id}/worker-credentials...`），供项目进程调用；
  - 吊销会关闭匹配的活跃 worker 流；`Destroy` 吊销 worker 凭据，本机 `worker.gone` 吊销 ephemeral 凭据。
- `busidentity.Controller` 不保存凭据；项目总线使用 `httptrans.NewTrustedServer` 监听 loopback，不校验 worker token。
- `TokenSigner` 仅保留给非 standalone transport/测试；standalone 项目进程不再签发或校验总线 token。
- `RefreshIdentity` 用于代码声明的 builtin（host/directory/user/credential 等），其 ACL 由代码拥有；
  普通声明 worker 在创建/恢复时走 `SeedIdentity`，保留用户在 identity store 中的 ACL 编辑。

---

## 4. Worker 类型与 placement

### 4.1 类型注册与构建

- `builtin.Registry` 是类型表：每个类型注册 builder、参数契约、校验函数，以及显式默认 `IdentitySeed`（由身份模块消费，不藏在 connect 闭包）。
- `BuildContext` 把装配依赖交给 builder：
  - `Bus corebus.IdentityController`
  - `Manifest coreworker.ManifestController`
  - `Lifecycle coreworker.LifecycleController`
  - `Creator coreworker.WorkerCreator`
  - `Manager *lifecycle.Controller`
  - provider binding、程序目录、event store、凭证与 secret store、状态快照读取等。
- `builtin.inject` 在构建后统一注入公共能力：credentials、activity hook、durable hook、
  以及 **MailboxOpener**（真实 `core/runtime/mailbox` 工厂）。
- `builtin.NewConfigPatcher` 把 worker 的 flat patch 映射为 `WorkerPatch`：
  - `label` / `tags` / `description` → 声明字段
  - `subscribe` → `WorkerPatch.Subscribe`（随后经 `ManifestController.Update` 做 ACL 校验）
  - 其他 key → `Params` merge

### 4.2 Placement

| Placement | 运行位置 | 生命周期 | 说明 |
|---|---|---|---|
| `in-process` | 当前项目进程 | `core/runtime/lifecycle.Controller` + mailbox | 由类型 builder 构建；可 snapshot/suspend/resume/restart |
| `managed-process` | 本地 OS 子进程 | `worker/process.Supervisor` | 由 `command/cwd/params` 启动；连接项目 loopback 总线，不需要 worker 凭据 |
| `unmanaged-process` | 外部进程/服务 | 声明 identity + gateway worker 凭据 | 第三方经 gateway `/p/{id}/bus/*` 拨入项目总线；ephemeral 为一次性临时 worker，凭据只在 gateway 内存 |

这三种 placement 由 standalone 的 `lifecycleController` 统一分发；
core worker 并不感知 placement。

### 4.3 启动与收件链路

1. `EnsureActive` 查 manifest，按 placement 启动：
   - in-process：`lifecycle.Manager` 调用 `Builder` 得到 `SpawnSpec`，connect 创建 channel，build 创建 worker，Start；
   - managed/unmanaged：确保身份，起子进程或等待外部连接。managed 子进程直接连接项目 loopback 可信总线，不需要 worker 凭据；unmanaged worker 在声明时经 project API/gateway 内部接口获得 gateway worker 凭据。
2. worker 的 `Start` 通过 `BaseWorker.OpenInbox(ctx)` 建立本次 activation 的 mailbox：
   - `builtin` 注入的 `MailboxOpener` 创建 `core/runtime/mailbox`；
   - mailbox 包装同一条 `WorkerSideChannel` 的接收侧；
   - worker 的 handler 完成后再 `Ack(seq)`，窗口为 1。
3. worker 发出的事件经 `WorkerSideChannel` → `eventbus.Engine` 路由/ACL 检查 →
   各目标 worker 的 mailbox。
4. `PatchConfig` / `Subscribe` 通过 `ConfigPatcher` 回到 `ManifestController.Update`，
   由控制面统一校验、持久化；失败不影响 worker 本地已成功状态。

### 4.4 Direct builtins 与 app-hosted worker

- direct builtins（host/directory/history/timer/program）由装配代码注入，不写 manifest、
  不暴露 spawn 参数；其 identity/ACL 在代码中声明，启动时刷新。
- app-hosted worker：
  - `credential`：直接加入总线，处理 secret/credential 事件；
  - `user`：代表 WebUI/CLI 的人类声音，接收 `worker.input` 等；
  - 生命周期由 assembly 直接管理，`ControlPlane` 只把它们登记为 read-only/protected builtin。

---

## 5. 本地存储与目录

项目实例的所有状态在项目目录（`~/.niq/projects/<id>/`）：

| 文件/目录 | 所有者 | 内容 |
|---|---|---|
| `project.json` | project/store | 项目 id、持久端口等 |
| `workers.json` / `workers.archived.json` | manifest store | 活跃/归档 worker 声明 |
| `identities.json` | identity store | durable identity + ACL（不存凭据；旧版 credential 字段直接丢弃，不做迁移） |
| `workers/<id>/...` | state store | worker 快照与状态记录 |
| `events.db`（可选） | event store | 事件历史；未配置时用内存 |
| `logs/` | logging | 项目运行日志 |

`store` 负责路径与布局，`migrate` 负责旧版 schema/字段迁移；core 不感知这些路径。

Gateway 凭据位于项目目录之外的 `<niq home>/gateway/inbound/auth/`：`client.json`（`kind=basic` / `kind=token`）与 `worker.json`（按项目绑定的 worker 凭据，只存 SHA-256 摘要；ephemeral 记录只在 gateway 内存）。gateway 的内部凭据 API 仅允许 loopback，项目进程通过 `project/credentials.go`（`gateway/auth.Client`）调用。旧版 `gateway/inbound/auth.json` + `tokens.json` 以及旧项目中的 worker credential 不做迁移，需要重新配置/签发。完整 HTTP/认证/代理架构见 [gateway.zh-CN.md](gateway.zh-CN.md)。

---

## 6. API、WebUI 与 gateway

- `api.Server`（`app/standalone/project/api`）提供本项目 WebUI/API：
  - `/api/input` 走 user worker 发布 `worker.input`；
  - `/api/workers` 读取 manifest/lifecycle 视图；
  - `/api/events/...` 读事件；
  - `/api/workers/{id}/...` 走 host worker/生命周期控制；
  - SSE `/api/stream` 推送实时事件。
- gateway（`app/standalone/gateway`）是唯一 HTTP 入口（完整细节见 [gateway.zh-CN.md](gateway.zh-CN.md)）：
  - UI 挂载：按 `UIMount` 最长前缀提供内嵌 SPA/静态资源，带 gzip/ETag 缓存和 SPA 壳回退；`/api/context` 返回 control 模式；
  - 控制 API：`/api/projects`（列表、目录选择、link、create/start、stop、restart）、`/api/templates`（增删改查、zip 导入、预览）、`/api/providers`（读写 provider 配置、实时模型发现）、`/api/vault`（共享出站 secret 元数据/增删改）、`/api/storage` 与 `/api/onboarding`（WebUI 自有状态）；
  - 认证与会话：一个客户端 realm（Basic Auth + loopback 免认证、`kind=token` Bearer/cookie、签名登录 session cookie；`/login` 与 HttpOnly cookie）和一个 worker realm（`worker.json`，按项目绑定的摘要，ephemeral 只在 gateway 内存）；两个 realm 不互相回退；
  - 入站凭据：客户端 API `/api/projects/{id}/worker-credentials`（列表/签发/按 credential 或 worker id 吊销；默认 TTL 180 天）与只允许 loopback 的内部 API `/internal/projects/{id}/worker-credentials`（供项目进程调用）；签发响应只返回一次明文 secret；
  - `/p/{id}/bus/*`：gateway 按路径项目校验 worker 凭据，剥离调用方伪造的身份/凭据，注入可信 `X-Niq-Worker-ID`，只代理 `/events` 与 `/publish` 到项目 loopback 可信总线；吊销会关闭匹配的活跃 SSE 流；
  - `/p/{id}/` 代理：只代理项目 `/api/*`（保留 query、`X-Forwarded-*`、SSE 不缓冲，逐请求解析端口）；其他路径即使项目停止也回落到内嵌项目 UI 壳；
  - 启动时 seed 内建模板、迁移模板/项目/secrets、打开凭据模块、对未认证的非 loopback 绑定发出警告、检测端口冲突；项目进程操作交给 `launcher`，不在 gateway 进程内运行项目。旧凭据文件不做迁移。
- CLI/TUI/WebUI 都通过 gateway 提供的 HTTP contract 连接，不直接依赖项目内部包。

---

## 7. 并发、恢复与失败边界

- **按 worker id 串行化**：manifest 和 lifecycle 操作共享 per-id 锁，避免 create/destroy/archive 竞态。
- **快照与恢复**：in-process worker 的 `Snapshot/Restore` 由 `core/runtime/lifecycle` 管理；
  `SnapshotAll` 在关闭时落盘；lazy-restore worker 首次需要时才加载快照。
- **进程恢复**：`managed-process` 由 supervisor 按 backoff 重启；
  `unmanaged-process` 断线由 `worker.gone` 清理 runtime 投影，ephemeral worker 的 gateway 凭据同时吊销。
- **凭据生命周期补偿**：创建 unmanaged/remote worker 时在身份建立后签发 gateway 凭据；若签发失败，创建 handler 调用 destroy 补偿回滚。`Destroy` 吊销该 worker 的全部凭据；`worker.gone` 异步吊销 ephemeral 凭据并清理临时身份。吊销凭据会取消匹配的活跃 SSE worker session。
- **失败隔离**：worker 离线/调用失败只体现为请求失败或 `worker.gone`，不影响其他 worker。
- **mailbox 背压**：每个 activation 独立的队列把慢 worker 与总线隔离；
  队列满时丢弃新事件，请求会收到 `request.rejected`，避免内存无限增长。

---

## 8. 扩展点

| 扩展点 | 实现位置 | 作用 |
|---|---|---|
| `ManifestStore` | `store`/测试内存实现 | 声明持久化 |
| `lifecycle.WorkerStore` | `store.State` | 运行状态/快照 |
| `corebus.IdentityController` | `busidentity.Controller` | 仅身份、ACL；worker 凭据认证归 `gateway/auth` |
| `WorkerCredentialManager` | `project/credentials.go` → `gateway/auth.Client` | 项目侧通过 loopback 调用 gateway 凭据 API 签发/吊销入站凭据 |
| `coreworker.ConfigPatcher` | `builtin.NewConfigPatcher` | worker 自改声明 |
| `baseworker.MailboxOpener` | `builtin.MailboxOpener` | 注入真实 mailbox |
| `coreworker.Directory` | standalone 直接用本地状态/名册；distributed 用 HTTP 目录 | 位置/激活 |
| `process.Supervisor` | `worker/process` | managed-process 生命周期 |

---

## 9. 与 distributed 的边界

standalone 与 distributed 共享 `core/`：契约、mailbox、baseworker、worker 实现、eventbus、transport。
不同之处只在装配：

- standalone 用本地 `manifestController` / `lifecycleController` / `busidentity.Controller` 与磁盘 store；
- distributed 用 manifest 服务、bus-identity 服务、worker-directory、worker-runtime，
  通过分布式 `LifecycleController` 适配器组合 owner lease 与远端 runtime 激活。

任何 core 机制的变化都应先确认不泄漏部署假设；任何 standalone 特有逻辑留在 `app/standalone`。
