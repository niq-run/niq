# Standalone 架构

[English](standalone.md) · **简体中文**

> 状态：as-built（2026-12-30）。对应 `app/standalone/`。
>
> 本文描述单机部署形态如何装配 core 契约与机制；core 共享部分见 [core.md](core.zh-CN.md)，
> distributed 形态见 [distributed.md](distributed.zh-CN.md)。

---

## 1. 定位

standalone 是 niq 的单机部署形态：

- 一个项目实例一个进程；
- 同一个进程里可以运行多个 in-process worker，也可以管理本地 OS 子进程或外部 worker；
- 本地 JSON / 磁盘文件保存 manifest、identity、worker 状态与事件；
- WebUI / CLI 通过本地 HTTP API 与项目实例交互；
- 所有 worker 仍只通过总线协议协作，部署形态只负责装配和生命周期。

---

## 2. 总体架构图

下图以当前 standalone 为中心。**绿色**是部署无关的 core 共享层；**蓝色**是 standalone 专用装配；
**灰色**是外部参与者/进程与本地存储。

```mermaid
flowchart TB
  classDef shared fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef standalone fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef external fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef storage fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph EXT["外部 / 宿主边界"]
    human["用户 · CLI · WebUI<br/>HTTP / SSE"]
    third["三方 / unmanaged worker"]
    child["managed-process 子进程<br/>npx / codex / pi ..."]
    llm["LLM Provider"]
  end

  subgraph SA["Standalone 装配与本地控制面"]
    api["api.Server<br/>/api/input · /api/workers · SSE"]
    assembly["project.runAssembly<br/>组合根"]
    cp["ControlPlane"]
    local["localState<br/>locks · protected · builtins · ephemeral"]
    mctl["manifestController<br/>ManifestController"]
    lctl["lifecycleController<br/>LifecycleController"]
    bid["busidentity.Controller<br/>IdentityController"]
    builtin["builtin.Registry + Builders<br/>BuildContext · inject"]
    process["worker/process<br/>Supervisor · Provision"]
    creds["credentials.Store"]
  end

  subgraph CORE["core 共享层（deployment-agnostic）"]
    contracts["core/itfs<br/>worker · bus · event 契约"]
    mailbox["core/runtime/mailbox<br/>有界 FIFO · 窗口=1 · Ack · 过期过滤"]
    baseworker["core/kit/baseworker<br/>BaseWorker · Inbox"]
    workers["core/workers/*<br/>host · directory · history · timer · program<br/>reason · workspace · mcp · niq · credential · user"]
    lifecycle["core/runtime/lifecycle<br/>通用本地实例管理"]
    eventbus["core/runtime/eventbus<br/>Engine · IdentityTable · TokenSigner"]
    transport["core/runtime/transport<br/>inprocess · httptrans"]
  end

  disk[("项目磁盘<br/>workers.json · identities.json<br/>state · events.db")]

  human -->|"HTTP / SSE"| api
  api -->|"publish worker.input<br/>(user worker)"| eventbus
  eventbus -->|"events / SSE"| api

  assembly --> api
  assembly --> cp
  assembly --> builtin
  assembly --> process
  assembly --> bid
  assembly --> creds

  cp --> local
  mctl --> local
  lctl --> local
  mctl --> disk
  bid --> disk
  bid -->|"runtime identity projection"| eventbus

  builtin -->|"EnsureIdentity / inject opener"| mctl
  builtin --> bid
  builtin --> workers

  lctl --> lifecycle
  lctl --> process
  lctl --> bid
  process --> child
  child --> transport
  third --> transport

  eventbus <-->|"路由 / 投递"| transport
  transport <-->|"WorkerSideChannel"| mailbox
  mailbox -->|"Delivery{Event,Seq}"| baseworker
  baseworker -->|"Ack(seq) + handler"| workers
  workers -->|"Send / Broadcast"| transport
  workers -->|"LLM / 工具调用"| llm

  mailbox -.->|"ConfigPatcher.PatchConfig<br/>{subscribe: ...}"| contracts
  contracts -.-> mctl
  contracts -.-> lctl
  contracts -.-> bid

  baseworker -.->|"lazy restore · checkpoint"| lctl

  class human,third,child,llm external
  class disk storage
  class api,assembly,cp,local,mctl,lctl,bid,builtin,process,creds standalone
  class contracts,mailbox,baseworker,workers,lifecycle,eventbus,transport shared
```

---

## 3. 装配层

### 3.1 进程入口与项目实例

- `app/publish/cmd` 是 CLI 薄入口，`cli.Main` 分发用户命令和私有子命令 `__project-run`。
- `launcher` 负责按项目 `project.json` 的持久端口启动/停止项目进程，不维护父子关系表；
  通过端口探测判断实例是否运行。
- 一个项目实例进程内运行 `runAssembly`（`app/standalone/project/run.go`）：
  1. 打开项目 secret、identity store、manifest store、event store、state store；
  2. 创建本地 `busidentity.Controller` 并投影 durable identity；
  3. 创建 `eventbus.Engine` 与 transport（inprocess listener + 可选 HTTP bus）；
  4. 创建 `ControlPlane` 与本地 controller；
  5. 注册 builtin 类型与 direct builtins；
  6. 恢复 active manifest 的 worker、挂载 app-hosted user/credential worker；
  7. 按配置启动 HTTP bus 与 WebUI API server。

### 3.2 ControlPlane 与本地控制器

```text
ControlPlane
 ├── localState（共享依赖与低层状态）
 ├── manifestCtl  *manifestController   → coreworker.ManifestController
 └── lifecycleCtl *lifecycleController  → coreworker.LifecycleController
```

- `localState`：持有 manager / supervisor / manifest store / identity table / bus control /
  token signer / engine / secrets / log，以及 per-worker 锁、protected 集合、
  builtin 名册、ephemeral 标记和底层 helper。
- `manifestController`：实现声明面 `Get/List/Create/Update/Archive/Delete/Protected`。
  - `Create` 只写 manifest（ephemeral 例外：不写 manifest，只注册临时身份/凭据）；
  - `Update` 做 metadata/params 校验，并校验 `Subscribe ⊆ SubscribeAllow`；
  - `Archive` 只改归档集合，并在归档时清理 live runtime 投影。
- `lifecycleController`：实现运行面 `EnsureActive/Deactivate/Suspend/Resume/Restart/Checkpoint/Destroy`，
  按 placement 分发到 instance manager、process supervisor 或外部 worker 语义。
- 两者只共享 `localState` 的依赖和低层状态，不存在 `workerHostBackend` 式的统一 facade。

### 3.3 Identity 与凭据

- `busidentity.Controller` 实现 `corebus.IdentityController`：
  - durable identity 与私有 credential 一起落在 `identity.Store`（`identities.json`）；
  - 每次变更先持久化，再投影到运行时 `eventbus.IdentityTable`；
  - `lookup` 返回不含 credential 的公开 `Identity`；
  - ephemeral worker 的 credential 只保存在内存中，`worker.gone` 时吊销清理。
- `TokenSigner` 使用项目 root secret 为 managed-process / unmanaged / ephemeral worker 签发 token。
- `RefreshIdentity` 用于代码声明的 builtin（host/directory/user/credential 等），
  普通声明 worker 走 `EnsureIdentity`，保留用户在 identity store 中的 ACL 编辑。

---

## 4. Worker 类型与 placement

### 4.1 类型注册与构建

- `builtin.Registry` 是类型表：每个类型注册 builder、参数契约与校验函数。
- `BuildContext` 把装配依赖交给 builder：
  - `Bus corebus.IdentityController`
  - `Manifest coreworker.ManifestController`
  - `Lifecycle coreworker.LifecycleController`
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
| `managed-process` | 本地 OS 子进程 | `worker/process.Supervisor` | 由 `command/cwd/params` 启动；token 每次启动临时签发，不持久化 |
| `unmanaged-process` | 外部进程/服务 | 仅声明 identity + 凭据 | 第三方自己拨入 HTTP bus；ephemeral 为一次性临时 worker |

这三种 placement 由 standalone 的 `lifecycleController` 统一分发；
core worker 并不感知 placement。

### 4.3 启动与收件链路

1. `EnsureActive` 查 manifest，按 placement 启动：
   - in-process：`lifecycle.Manager` 调用 `Builder` 得到 `SpawnSpec`，connect 创建 channel，build 创建 worker，Start；
   - managed/unmanaged：provision 身份与凭据，起子进程或等待外部连接。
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
| `identities.json` | identity store | durable identity + 私有 credential（含旧版迁移） |
| `workers/<id>/...` | state store | worker 快照与状态记录 |
| `events.db`（可选） | event store | 事件历史；未配置时用内存 |
| `root_secret` | signer | 本地 token 签名根密钥 |
| `logs/` | logging | 项目运行日志 |

`store` 负责路径与布局，`migrate` 负责旧版 schema/字段迁移；core 不感知这些路径。

---

## 6. API、WebUI 与 gateway

- `api.Server`（`app/standalone/project/api`）提供本项目 WebUI/API：
  - `/api/input` 走 user worker 发布 `worker.input`；
  - `/api/workers` 读取 manifest/lifecycle 视图；
  - `/api/events/...` 读事件；
  - `/api/workers/{id}/...` 走 host worker/生命周期控制；
  - SSE `/api/stream` 推送实时事件。
- gateway（`app/standalone/gateway`）是单机控制平面：管理项目列表、网关认证、代理到各项目端口的 WebUI/API、WebUI 静态资源。
- CLI/TUI/WebUI 都通过 gateway 提供的 HTTP contract 连接，不直接依赖项目内部包。

---

## 7. 并发、恢复与失败边界

- **按 worker id 串行化**：manifest 和 lifecycle 操作共享 per-id 锁，避免 create/destroy/archive 竞态。
- **快照与恢复**：in-process worker 的 `Snapshot/Restore` 由 `core/runtime/lifecycle` 管理；
  `SnapshotAll` 在关闭时落盘；lazy-restore worker 首次需要时才加载快照。
- **进程恢复**：`managed-process` 由 supervisor 按 backoff 重启；
  `unmanaged-process` 断线由 `worker.gone` 清理 runtime 投影，ephemeral 凭据同时吊销。
- **失败隔离**：worker 离线/调用失败只体现为请求失败或 `worker.gone`，不影响其他 worker。
- **mailbox 背压**：每个 activation 独立的队列把慢 worker 与总线隔离；
  队列满时丢弃新事件，请求会收到 `request.rejected`，避免内存无限增长。

---

## 8. 扩展点

| 扩展点 | 实现位置 | 作用 |
|---|---|---|
| `ManifestStore` | `store`/测试内存实现 | 声明持久化 |
| `lifecycle.WorkerStore` | `store.State` | 运行状态/快照 |
| `corebus.IdentityController` | `busidentity.Controller` | 身份、ACL、凭据 |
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
