# Gateway 架构

[English](gateway.md) · **简体中文**

> 状态：as-built（2026-12-31）。覆盖 `app/standalone/gateway/` 与 `app/standalone/gateway/auth/`。
>
> standalone 整体装配与项目进程见 [standalone.md](standalone.zh-CN.md)；共享 core 契约见 [core.md](../core.zh-CN.md)。

---

## 1. 定位与非目标

`gateway` 是 standalone niq 安装的**唯一 HTTP 入口**。所有交互式和程序化客户端都经过同一个端口：内嵌 WebUI、终端 UI、CLI/ACP 客户端、外部 worker 的项目总线连接，以及 gateway 自己的登录页。

它是一个**控制面**，不是 worker 运行时：

- 负责 HTTP 入口、客户端认证、UI 静态资源挂载、控制面 API、项目 API/总线反向代理，以及凭据模块；
- 通过 `launcher` 管理项目实例（列出 / 启动 / 停止 / 重启），但绝不在 gateway 进程内运行项目；
- 负责 host 级配置与共享资源（模板、provider 配置、共享 vault、WebUI 存储、gateway 凭据文件）；项目运行状态、manifest、总线 identity 与事件留在项目进程和项目目录中；
- 不实现事件总线、worker 生命周期、mailbox 激活或 worker 业务能力；这些属于项目进程。

项目实例由 `project.json` 中持久化的端口标识，而不是由进程父子关系标识。gateway 启动的、CLI 启动的、手工启动的项目，只要 WebUI 和 bus 端口绑定起来就是同一种实例。

---

## 2. 总体架构

```mermaid
flowchart TB
  classDef external fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef gateway fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef project fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef storage fill:#fff7e6,stroke:#b45309,color:#78350f

  browser["通过 HTTP / SSE 驱动产品<br/>WebUI · CLI · TUI · ACP"]
  extworker["携带 worker 凭据接入项目总线<br/>外部 / unmanaged worker"]

  subgraph GW["Gateway 进程 · 单机 HTTP 控制面"]
    gate["统一 HTTP 门面：CORS · 客户端认证 · 豁免路径<br/>gateway: BasicAuthExempt / authGate / cors"]
    control["提供控制面 API 与 host 资源管理<br/>gateway: projects · templates · providers · vault · storage · onboarding"]
    credadmin["管理按项目绑定的入站 worker 凭据<br/>gateway: worker_credentials.go"]
    ui["挂载并提供静态 UI bundle（ETag/gzip 缓存）<br/>gateway: ui.go · ui_asset.go"]
    apiProxy["按项目持久端口代理项目 API / SSE<br/>gateway: proxy.go newProjectProxy"]
    busProxy["校验 worker 凭据并代理项目总线<br/>gateway: proxy.go handleBusProxy"]
    credmod["拥有客户端/worker 凭据文件，签发/校验/吊销<br/>gateway/auth: store.go · client.go"]
    hoststate["解析 host 路径并访问共享 host 资源<br/>store · migrate · template · credentials"]
  end

  subgraph PP["项目进程 · 每项目独立运行时"]
    papi["在 loopback 提供项目 WebUI/API 与 SSE<br/>project/api.Server"]
    pbus["提供仅 loopback 的事件总线与 SSE 端点<br/>httptrans.NewTrustedServer · eventbus.Engine"]
    pcred["向本地 gateway 申请/吊销 worker 凭据<br/>project/credentials.go → gateway/auth.Client"]
  end

  launcher["启动/停止/重启/列出项目实例<br/>app/standalone/launcher"]
  disk[("持久化 host 与项目文件<br/>niq home: gateway/inbound/auth · common · projects/<id>/...")]

  browser -->|"HTTP / SSE · /login · /p/{id}/..."| gate
  extworker -->|"/p/{id}/bus/{events,publish}"| gate
  gate --> control
  gate --> credadmin
  gate --> ui
  gate --> apiProxy
  gate --> busProxy
  gate --> credmod
  credadmin --> credmod
  busProxy --> credmod
  apiProxy -->|"loopback HTTP / SSE"| papi
  busProxy -->|"可信 loopback HTTP / SSE + X-Niq-Worker-ID"| pbus
  pcred -->|"loopback 内部凭据 API"| credadmin
  control --> launcher
  control --> hoststate
  credmod --> disk
  hoststate --> disk
  launcher -->|"按持久端口 spawn / signal 项目进程"| PP
  papi --> disk
  pbus --> disk

  class browser,extworker,launcher external
  class gate,control,credadmin,ui,apiProxy,busProxy,credmod,hoststate gateway
  class papi,pbus,pcred project
  class disk storage
```

关键边界：

- **Gateway 进程**暴露一个端口，按契约代理；不导入项目运行时包来执行 worker。
- **项目进程**拥有总线、identity、manifest、worker mailbox/生命周期与项目 API；host 提供的服务（凭据签发/吊销）通过 loopback HTTP 向 gateway 请求。
- **磁盘**由明确的路径所有者访问（`store`、`template`、`project`、`gateway/auth`）；各模块只读写自己负责的文件。

---

## 3. 模块映射

| 模块 | 职责 |
|---|---|
| `gateway`（`app/standalone/gateway`） | 进程外壳、`Options`/`Run`、路由 mux、CORS/客户端认证中间件、监听绑定与关闭、反向代理、控制面 handler、UI 挂载、凭据模块装配。 |
| `gateway/auth`（`app/standalone/gateway/auth`） | 纯凭据模块：`client.json`（`basic`/`token` 记录）与 `worker.json`（按项目绑定的 worker 凭据）；摘要存储、签发/校验/轮换/吊销、ephemeral 内存表、原子 0600 写入；供项目进程使用的 loopback HTTP 客户端。 |
| `store`（`app/standalone/store`） | host 路径的唯一来源（`ClientCredentialsPath`、`WorkerCredentialsPath`、templates/providers/vault/WebUI 状态、项目路径）与旧 home 布局搬移。 |
| `migrate`（`app/standalone/store/migrate`） | 模板、项目、共享 vault 的一次性兼容迁移；**不迁移** gateway 凭据文件或旧 worker credential。 |
| `template`（`app/standalone/template`） | 模板 seed、读取与写入；gateway 暴露模板 CRUD、预览、导入导出。 |
| `credentials`（`app/standalone/credentials`） | 共享出站 vault，支撑 `/api/vault` 和 provider 模型发现；值由 worker/运行时解析，列表 API 不返回明文。 |
| `launcher`（`app/standalone/launcher`） | 基于持久端口的项目进程生命周期（list/start/stop/restart）以及项目视图组装。 |
| `project`（`app/standalone/project`） | 项目元数据与项目 API/bus 进程实现；同时提供 `project/credentials.go`，作为项目进程调用 gateway 凭据模块的客户端。 |

`gateway` 内部按文件拆分 HTTP 关注点：`gateway.go`（外壳/路由）、`auth.go`（客户端认证门）、`tokens.go`（token 视图）、`session.go`/`login.go`（浏览器登录）、`proxy.go`（项目与 bus 代理）、`worker_credentials.go`（入站凭据控制面）、`projects.go`、`templates.go`、`providers*.go`、`vault.go`、`storage.go`、`themes.go`、`onboarding.go`、`ui.go`、`ui_asset.go`、`context.go`。

---

## 4. 启动与关闭

`Run(opts)` 在开始服务前按固定顺序执行：

1. `store.EnsureHomeLayout()` 将旧 gateway 之前的 host 文件搬入当前 `gateway/` 布局。
2. `template.Seed` 确保内置模板存在；`migrate.EnsureTemplates`、`EnsureProjects`、`EnsureSecrets` 执行兼容迁移。失败只记录日志并跳过，不让单目录问题阻塞控制面启动。
3. `New(opts.Addr)` 构造 gateway 及项目/bus 反向代理；`Mount` 注册发行版提供的静态 UI。
4. `auth.Open(ClientCredentialsPath, WorkerCredentialsPath)` 打开共享凭据模块；安装 `SetAuthStore` 和 `TokenStore` 兼容视图。
5. `StartupAuth(addr, opts.Auth, ClientCredentialsPath)` 加载或持久化操作者 Basic Auth，决定认证是否启用。非 loopback 绑定且没有凭据时只警告而不阻止启动；仅配置了 token 的部署会报告 token 保护状态。
6. `Bind()` 解析监听地址（支持 `:0`）；`OnReady(resolved)` 在开始服务前回调，供 daemon 记录实际绑定地址。
7. `Start(ctx)` 注册路由并开始服务，收到 context 取消时调用 `http.Server.Shutdown`（5 秒超时）。

默认监听 `127.0.0.1:9527`。显式绑定非 loopback 地址才是向外部暴露 HTTP 入口。`Bind` 将 `EADDRINUSE` 包装成 `PortInUseError`；是否停止占用进程或换端口由 CLI/daemon 层决定，gateway 只报告事实。

---

## 5. HTTP 入口与请求管线

中间件顺序：

```
request → cors(...) → BasicAuthExempt(...) → mux.Handler
```

- `cors` 设置宽松的 CORS 头并对 `OPTIONS` 返回 204；它是浏览器兼容包装，不是来源访问策略。
- `BasicAuthExempt` 对两类路径跳过**客户端 realm** 认证门：
  - `/login`、`/logout`（登录 UI 自身）；
  - `/p/{id}/bus/*`（**worker realm** 在 `handleBusProxy` 内校验自己的凭据；再要求客户端凭据会破坏 worker 接入）。
- 其余所有路径（包括全部控制面 API 和 `/p/{id}/api/*`）都必须经过 `authGate`。

主要路由分组：

| 入口 | 路由 | Handler 职责 |
|---|---|---|
| Context/引导 | `GET /api/context`、`GET/PUT /api/onboarding` | 模式标记（`control`）与首次启动引导状态。 |
| WebUI 存储/主题 | `/api/storage...`、`/api/themes...` | 供前端保存状态的通用 path+content 存储；旧 themes 路由是同一存储上的兼容壳。 |
| 模板 | `/api/templates...` | 模板列表/详情/创建/更新/删除/导入/预览；通过 `template` 写模板目录。 |
| 项目 | `/api/projects...`、`/api/projects/dirs`、`/api/projects/link`、`/api/projects/{id}/start|stop|restart` | 列表视图、服务端目录选择器、创建并启动、链接项目、通过 `launcher` 做生命周期操作；绝不代管项目运行时。 |
| Provider/vault | `/api/providers...`、`/api/vault...` | provider 配置读取/替换与实时模型发现；共享出站 vault 的列表/写入/删除。 |
| 客户端凭据 | `/api/client-credentials...` | 列出客户端凭据、签发/轮换/吊销命名 API token、设置/删除操作者 Basic Auth（实时更新认证门）；明文只在签发时返回一次。 |
| 入站 worker 凭据 | `/api/projects/{id}/worker-credentials...`（客户端）、`/internal/projects/{id}/worker-credentials...`（loopback 内部） | 凭据列表/签发/吊销；内部接口只允许 loopback 对端。 |
| 项目 API 代理 | `/p/{id}/api/*` | 转发到项目 loopback WebUI/API 端口；SSE 立即 flush。 |
| 项目 bus 代理 | `/p/{id}/bus/{events,publish}` | worker 凭据校验、项目绑定、注入可信身份头、SSE session 跟踪。 |
| 项目 UI 壳 | `/p/{id}/*`（非 API） | 即使项目已停止也从内嵌根 SPA 提供页面壳；只有项目 API 请求走代理。 |
| 登录 | `GET/POST /login`、`GET /logout` | 表单式浏览器登录并设置 HttpOnly cookie；避免内嵌 WebView 不弹原生 Basic 对话框的问题。 |
| 根 UI | `/` | 挂载发行版提供的 UI（`UIMount`），按最长前缀匹配，客户端路由回退 `index.html`。 |

### 项目代理和 bus 代理行为

- `handleProjectProxy` 每次请求从 `project.LoadProject(id).Ports.WebUI` 解析目标（`127.0.0.1:<port>`）；项目换端口重启后立刻生效，不缓存旧地址。未知项目返回 404；未运行/端口未分配时 `/api/*` 返回 502，而浏览器页面导航会得到内嵌 SPA 壳，让 UI 自己能显示停止状态。
- `handleBusProxy` 只接受 `/p/{id}/bus/events` 与 `/p/{id}/bus/publish`。它读取项目持久化的 bus 端口，先完成 worker 凭据校验，再用 `httputil.ReverseProxy` 转发到 `127.0.0.1:<port>`（`FlushInterval: -1` 保持 SSE 实时）。凭据在 gateway 消耗并从上游请求中移除，上游只收到 gateway 注入的身份头；`X-Forwarded-*` 由代理设置。

---

## 6. 凭据架构

Gateway 拥有两个彼此隔离的凭据 realm，都由单一凭据模块 `app/standalone/gateway/auth` 支撑；项目总线、`busidentity`、项目 `identities.json` 不存储也不校验凭据。

### 6.1 存储模型

位于 `<niq home>/gateway/inbound/auth/`：

- `client.json` — gateway 调用方凭据，按 `kind` 区分：
  - `kind="basic"`：操作者 Basic Auth 用户名/密码，修改时替换；
  - `kind="token"`：命名 API token；只保存 SHA-256 摘要（`subject` 为 token 名，`hash` 为摘要）。同名 token 再次签发即轮换/替换，吊销则移除。
- `worker.json` — 入站 worker 凭据，每条对应一次签发：
  - 字段包括 `id`、`project_id`、`worker_id`、`hash`、`status`（`active`/`revoked`）、`issued_by`、`created_at`、可选 `expires_at`、`revoked_at`、`last_used_at`；
  - 每条记录强制绑定 `project_id + worker_id`；没有 managed/unmanaged kind，也没有项目级 service 凭据；
  - ephemeral worker 凭据只存在 gateway 进程内存（`Store.ephemeral`），永不写 `worker.json`；
  - 明文 secret 只在签发时返回一次。

两个文件都使用原子临时文件 + rename 写入，权限 `0600`。读写操作会重新读取文件，因此 CLI 的外部修改可立即感知；写操作由互斥锁串行化。不自动迁移旧 `gateway/inbound/auth.json`/`tokens.json`，也不迁移旧项目 `identities.json` 中的 credential 字段。

### 6.2 客户端 realm（谁可以调用 gateway）

`authGate` 对每个非豁免请求按以下顺序判断：

1. **loopback 对端**（`127.0.0.0/8`、`::1`）直接放行；本机操作者被视为可信。
2. 未配置 Basic Auth 且没有任何 API token 时，认证按 opt-in 关闭，请求放行（非 loopback 绑定时 gateway 会警告）。
3. `Authorization: Bearer <token>` 只按 token store 判断；坏 Bearer 不会回退到 Basic Auth。
4. 浏览器 cookie：有效的 token cookie（`niq_token`）或 HMAC 签名的 session cookie（`niq_session`）。session cookie 以当前 Basic Auth 对派生密钥，修改密码后所有旧 session 失效；token cookie 保存 token 明文是因为 store 只存摘要。
5. HTTP Basic Auth 使用常量时间比较（`secureEqual`）。
6. 未认证的浏览器页面导航跳转到 `/login?next=...`；其他请求返回 `401`（启用 Basic 时带 Basic challenge）。`safeNext` 将登录后的跳转限制为同源路径。

登录页和登出接口本身豁免认证门，以保证未登录浏览器能到达表单。`GET /login` 根据配置展示 token 或用户名/密码表单；`POST /login` 校验并设置 cookie；`GET /logout` 清除两种 cookie。

### 6.3 Worker realm（外部 worker 如何接入项目总线）

外部/unmanaged worker 通过 `/p/{id}/bus/*` 接入：

1. `handleBusProxy` 从 `Authorization: Bearer ...`、旧 `?credential=` query（events）或 JSON `credential` 字段（publish）提取凭据。
2. `auth.VerifyWorker(projectID, secret)` 校验项目绑定、`active` 状态、过期时间与常量时间摘要匹配。项目 A 的凭据永远不能认证项目 B 的路径，即使是 loopback 也不行。
3. Gateway 删除调用方伪造的 `X-Niq-Worker-ID` 和旧 credential 参数，然后注入校验得到的 `X-Niq-Worker-ID`，再转发到项目 loopback 总线。

项目总线是仅 loopback 的**可信**服务（`httptrans.NewTrustedServer`）：拒绝非 loopback 对端，要求 `X-Niq-Worker-ID` 或声明的 `worker_id`，要求对应 identity `Remote=true`，并信任 gateway 注入的身份。本地 managed worker 直接连接项目 loopback 总线，不需要 worker 凭据，也不经过 gateway。总线不再校验签名 token，也不再用 `root_secret` 做认证。

### 6.4 签发、吊销与活跃流

凭据生命周期有两个控制入口：

- **客户端凭据控制 API**（全局，受客户端 realm 认证门保护）：
  - `GET /api/client-credentials` — 返回客户端凭据元数据（basic 与 token 记录；不含密码、摘要或明文）；
  - `POST /api/client-credentials` — 签发/轮换命名 token（`{"name":"..."}`）；一次性明文通过 `credential` 返回；
  - `DELETE /api/client-credentials/{name}` — 吊销命名 token；
  - `PUT /api/client-credentials/basic` — 替换操作者 Basic Auth（`{user, pass}`），并立即应用到实时认证门（旧 Basic session 失效）；
  - `DELETE /api/client-credentials/basic` — 清空操作者 Basic Auth 并关闭 Basic 认证门。
- **项目 worker 凭据控制 API**（按项目绑定，受客户端 realm 认证门保护）：
  - `GET /api/projects/{id}/worker-credentials` — 返回凭据元数据（不含 secret）；
  - `POST /api/projects/{id}/worker-credentials` — 签发 `{worker_id, ttl_seconds?, ephemeral?, issued_by?}`；持久凭据默认 TTL 180 天；`ephemeral=true` 强制仅内存生命周期；响应含一次性 `credential`；
  - `DELETE /api/projects/{id}/worker-credentials/{credentialID}` — 吊销单条凭据；
  - `DELETE /api/projects/{id}/worker-credentials?worker_id=...` — 吊销某 worker 的全部活跃凭据。
- **内部 loopback API**（不要求客户端凭据，只允许 loopback 对端）：
  - `POST /internal/projects/{id}/worker-credentials`（签发）；
  - `POST /internal/projects/{id}/worker-credentials/revoke`（按 `worker_id` 或 `credential_id` 吊销）。

项目进程通过 `project/credentials.go` 中的 `gateway/auth.Client` 调用内部接口。Gateway 地址解析顺序为：`NIQ_GATEWAY_URL` > `gateway/inbound/runtime.json` 的 bound 地址 > 默认 `http://127.0.0.1:9527`。`project/api` 创建 unmanaged/remote worker 时在声明 identity 后向 gateway 申请一次性凭据；签发失败则调用 destroy 补偿回滚。Worker destroy 会吊销凭据，`worker.gone` 会异步吊销 ephemeral worker 的凭据。

对 `/events` SSE 流，gateway 记录 `workerSession`（project、credential_id、worker_id、cancel 函数）。按 credential id 或 worker id 吊销时会取消匹配的 session，从而切断上游流；被吊销凭据不能重新建立流。`/publish` 请求每次独立认证。

**出站**共享 vault（`/api/vault`、`credentials.Store`）是独立资源：它保存 worker/provider 引用的用户 secret（例如 `vault://name`），不是 gateway 调用凭据，也不是 worker 连接凭据。

---

## 7. 项目管理与 host 资源

- **项目**：`projects.go` 通过 `launcher` 协调 list/start/stop/restart，通过 `project.CreateProject`/`LinkProject` 创建/链接项目，`project.LoadProject` 仅用于解析持久端口或确认存在。启动/停止区分项目不存在、未运行和端口/生命周期失败。
- **项目 UI/API**：只有 `/p/{id}/api/*` 代理到项目 WebUI/API；`/p/{id}/` 下其余路径由内嵌根 SPA bundle 提供，项目停止时仍能渲染页面壳；静态资源使用内存 gzip + ETag 缓存（`ui_asset.go`）。
- **模板**：gateway 通过 `template` 目录提供列表/详情/创建/更新/删除/导入/预览；模板创建可按需复制项目 `programs`。
- **Provider**：`GET/PUT /api/providers` 读写 `common/providers/provider.json`；`POST /api/providers/models` 做实时模型发现，并像 worker 一样通过 vault 解析 secret 引用。
- **Vault**：列表只返回元数据；put/delete 管理共享 secret；值由 worker 运行时解析。
- **WebUI 状态**：`/api/storage` 是前端自管理的通用 path+content 存储（只允许安全相对路径）；onboarding 与 themes 接口位于 gateway 自有文件/存储之上。
- **UI 挂载**：发行版注入 `UIMount`（prefix + `fs.FS`）；`mountFor` 按最长前缀选择，`serveFrom` 对浏览器导航回退 `index.html`，缺失资源/API 返回 404。Gateway 不编译依赖任何 WebUI 实现。

---

## 8. 失败边界与不变量

- 单一 HTTP 入口与单一客户端认证门：所有 UI/API 路径都经过 gateway 端口；唯一免认证的情况是本机 loopback 信任、登录/登出表单，以及由 worker 自己认证的 bus 代理。
- 客户端 realm 与 worker realm 不互相回退：worker 凭据不是客户端 token/session，客户端 token/basic 也不能打开 `/p/{id}/bus/*`。
- 外部 worker secret 停在 gateway：上游项目总线只通过 loopback 收到已校验的 `X-Niq-Worker-ID`，不存储也看不到 worker 凭据。
- Gateway 不运行项目业务逻辑：项目 API 和 bus 是独立进程，通过 loopback HTTP 访问；项目未启动时返回代理/端口错误，不做进程内回退。
- 凭据文件权限为 `0600`、原子写入，不保存 worker/token 明文；吊销幂等，并会关闭匹配的活跃 SSE 流。
- 不做凭据迁移：旧 gateway auth 文件和旧项目 credential 字段有意不导入，用户需要重新配置/签发。
- 当前浏览器防护保持轻量：CORS 为宽松 `*`，暂时没有 `Origin`/`Sec-Fetch-Site` 写请求校验；本机 loopback 被信任，非 loopback 访问依赖客户端认证门。

---

## 9. 源码索引

| 路径 | 内容 |
|---|---|
| `app/standalone/gateway/gateway.go` | `Options`、`Run`、`Gateway`、监听生命周期、路由注册、中间件链、CORS。 |
| `app/standalone/gateway/auth.go` | `AuthConfig`、`StartupAuth`、`ParseAuthSpec`、客户端认证门、loopback 识别、常量时间比较。 |
| `app/standalone/gateway/tokens.go` | 基于 `gateway/auth` 中 token 记录的 `TokenStore` 视图。 |
| `app/standalone/gateway/session.go`、`login.go` | 浏览器 session cookie 签名、登录/登出、token cookie、安全跳转。 |
| `app/standalone/gateway/proxy.go` | 项目 API 代理、bus 代理、worker 认证、身份头注入、SPA 回退、SSE flush。 |
| `app/standalone/gateway/client_credentials.go` | 客户端凭据控制 API：操作者 Basic Auth 与命名 API token 的列表/签发/吊销。 |
| `app/standalone/gateway/worker_credentials.go` | 入站 worker 凭据客户端/内部 API、活跃 session 跟踪与吊销关闭。 |
| `app/standalone/gateway/auth/store.go` | `client.json` / `worker.json` 存储、签发/校验/吊销、ephemeral 内存记录。 |
| `app/standalone/gateway/auth/client.go` | 项目进程使用的 loopback HTTP 客户端。 |
| `app/standalone/gateway/projects.go`、`templates.go`、`providers.go`、`providers_models.go`、`vault.go`、`storage.go`、`themes.go`、`onboarding.go` | 控制面资源 handler。 |
| `app/standalone/gateway/ui.go`、`ui_asset.go` | UI 挂载路由、SPA 回退、带 gzip/ETag 缓存的静态 bundle 服务。 |
| `app/standalone/gateway/*_test.go`、`auth/*_test.go` | 路由、认证、代理、凭据模块、session、UI 资源与 loopback/worker realm 测试。 |
