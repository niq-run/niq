# niq 目录划分

> 状态：as-built（2026-11-30）。简体中文 · [English](directory-layout.md)。
>
> 这份文档只描述**代码目录的归属规则**；`~/.niq` 的运行时数据布局见 `install-and-cli.md` §6。
> 分层原则与目标形态见设计文档仓库 `design/app/`（`architecture` 讲为什么，`application-architecture` 讲怎么落）；本文会在其落地后同步。

## 0. 一句话

`core/` 放**契约**与**与部署形态无关的实现**（零件 / 机制 / 成品三层）；`app/` 放**部署形态**（含各自的 shell）和**产品入口**。依赖只能从 `app` 指向 `core`，形态之间平级。

## 1. 源码树

```
niq/
├── core/
│   ├── itfs/                     # 契约层：只有接口与值类型，没有实现、没有 IO
│   │   ├── worker/               #   Lifecycle / Manifest / Backend / WorkerInfo / Placement
│   │   ├── bus/                  #   Identity / Control / Store / Channel
│   │   ├── event/                #   事件、匹配模式、回复约定、事件存储契约
│   │   ├── program/              #   program 的读写契约
│   │   └── llm/                  #   模型调用契约
│   ├── kit/                      # 零件层：能塞进别人写的 worker 里；自己不成为总线身份，也不自己启动
│   │   ├── baseworker/           #   工具 / presence / extension / 总线循环（request + onEvent + approvals）的公共实现
│   │   ├── wsbackend/            #   文件系统与 bash 后端（原 embedws，按包名改名）
│   │   └── provider/             #   LLM 供应商实现（anthropic / openai / openairesponses）
│   ├── runtime/                  # 机制层：自己不干活，但让 worker 能存在、连通、恢复
│   │   ├── eventbus/             #   engine + registry；api/ 与 registryapi/ 是它的 HTTP 面
│   │   ├── transport/            #   httptrans（远程 SSE）与 inprocess（同进程通道）
│   │   ├── mailbox/              #   每次激活的收件箱：有界 FIFO、窗口 1、过期过滤、拒绝保护
│   │   └── lifecycle/            #   活实例：build/spawn/snapshot/suspend/resume/restart/destroy
│   ├── workers/                  # 成品层：自己就是一个会干活的工人
│   │   ├── reason/               #   推理引擎 + reason worker（transcript/、requesttracker/ 子包）
│   │   ├── workspace/            #   文件 / 命令 / 读图
│   │   ├── program/              #   脚本 program（quickjsexec/、pgbackend/）
│   │   ├── directory/            #   名册观察者（只听总线）
│   │   ├── history/ host/ user/ mcp/ niq/ timer/
│   │   └── …
│   └── archtest/                 # 仅测试：core 的分层规则（无生产代码）
│
├── app/
│   ├── standalone/               # 部署形态：本地单机 niq
│   │   ├── cli/                  #   `niq` 命令树：路由、网关守护（含端口冲突选择）、update/completion、Spec
│   │   ├── contract/             #   项目 API 的线上形状（View/Instance）+ HTTP client；仅 stdlib
│   │   ├── helper/               #   仅 stdlib 的原语：端口占用者、拨号/探测、loopback/ephemeral 绑定、端口解析
│   │   ├── gateway/              #   唯一 HTTP 端点：auth、/api/*、/p/{id} 代理、UIMount 挂载
│   │   ├── launcher/             #   实例：List/Start/Stop/Restart + 私有子进程入口
│   │   ├── project/              #   项目定义 + 单 project 运行时
│   │   │   ├── run.go            #     启动编排（持有信号 ctx）
│   │   │   ├── api/              #     项目 HTTP API（JSON/SSE、审批、上传、program）+ 它的总线半边（BusHandle）
│   │   │   ├── project.go        #     创建/列出/链接（读写经 store）
│   │   │   ├── export.go         #     项目 → 模板导出
│   │   │   └── types.go          #     包文档 + 项目自己的词汇别名
│   │   ├── template/             #   模板与 preset（共享领域）
│   │   ├── store/                #   落盘与路径的唯一主人
│   │   │   ├── root.go           #     NIQ_HOME / 项目目录 / 文件名 / auth 与 provider 路径 / 地址渲染
│   │   │   ├── project.go        #     project.json（落盘的项目形状）
│   │   │   ├── manifest.go       #     workers.json + worker.ManifestStore
│   │   │   ├── state.go          #     state.json + lifecycle.WorkerStore
│   │   │   ├── provider.go       #     provider.json 的读写
│   │   │   ├── migrate/          #     旧格式 → 当前 schema（唯一读旧格式的地方）
│   │   │   ├── identity/         #     identities.json 的 bus.Store
│   │   │   └── event/            #     事件存储（SQLite 实现）
│   │   ├── provider/             #   共享配置领域：provider 定义、模型解析、LLM 构造
│   │   └── worker/               #   worker 控制面（自闭环）
│   │       ├── controlplane.go   #     New / Recover / Stop / ManifestController / LifecycleController
│   │       ├── local_state.go    #     共享依赖、按 id 锁、protected 集合、builtin 名册
│   │       ├── manifest_controller.go # 声明面：Get / List / Create / Update / Archive / Delete
│   │       ├── lifecycle_controller.go # 运行面：placement 分发 + 生命周期动作
│   │       ├── manifest.go       #     Manifest 别名、placement 辅助、校验、ManifestStore 契约
│   │       ├── builtin/          #     类型表的框架：registry、装配上下文、契约机制、身份
│   │       │   └── workers/      #       每个内建类型一个文件：契约 + builder + 注册
│   │       └── process/          #     OS 子进程：provision + supervisor
│   │
│   ├── client/                   # 界面：全部是 gateway 的客户端
│   │   ├── webui/                #   浏览器界面：assets/ + Assets()（没有服务器）
│   │   ├── tui/                  #   终端界面：picker、状态表、对话视图
│   │   └── mac/                  #   macOS 界面（今天是菜单栏）：Swift + Info.plist + 图标
│   │
│   ├── distributed/              # 部署形态：分布式（与 standalone 平级）
│   │   ├── cmd/distributed/      #   分布式服务入口
│   │   ├── pkg/                  #   directory / runtimehost / lifecycle / client 等
│   │   ├── service/              #   各分布式服务（agent、worker-runtime 等）
│   │   └── helm/niq/             #   Kubernetes 参考部署
│   │
│   └── publish/                  # 分发：决定带哪些 UI、是否打包二进制
│       ├── cmd/                  #   niq CLI：薄 main + install.sh + .goreleaser.yaml
│       ├── npm/                  #   npm 包与发布脚本
│       ├── desktop/              #   桌面分发通道：release.sh（戳版本、sidecar、签名、dist/）+ 说明
│       └── releases/             #   每版本归档 + LATEST.md（当前草稿）
│
├── sdk/ts/                       # 进程外 TypeScript SDK（HTTP 客户端 + 带 serve/request/onEvent 的 BaseWorker）
├── e2e/                          # 黑盒套件：harness + suites/{cli,bus,worker}，由 `e2e` 标签保护
├── doc/                          # 仓库内文档
│   ├── help/                     #   帮助/使用文档：安装、构建、客户端、目录结构（中英各一份）
│   └── architecture/             #   架构说明：core、standalone、distributed
└── Makefile / go.mod / README.md
```

构建产物只有两个目录，都不入库，也不属于目录划分：

- `bin/`：本地可执行（`make build` 的 `niq`），`make install` 从这里链接；
- `dist/`：可分发的产物（goreleaser 归档、`niq.app`、zip、npm 树）。`goreleaser --clean` 会清空它，所以可执行文件不放这里。

中间文件不进源码树：通用构建的两个架构切片放在 `dist/.build`，lipo 后立刻删除。

## 2. 核心三层 + 两类归属

| 类别 | 判据 | 放哪 |
|---|---|---|
| **契约** | 只有接口/值类型；被多方实现 | `core/itfs/*` |
| **零件** | 能塞进别人写的 worker；自己不成为总线身份，也不自己启动 | `core/kit/*` |
| **机制** | 自己不干活，但让 worker 能存在、连通、恢复 | `core/runtime/*` |
| **成品** | 自己就是一个会干活的工人 | `core/workers/*` |
| **部署形态** | 知道 placement、项目文件布局、进程模型、存储适配 | `app/<form>/`（`standalone`、`distributed`） |
| **产品入口** | 负责把某个形态装起来（`publish`） | `app/` 顶层 |

`core` 内部是一条单调的轴：`itfs` ← `kit` ← `runtime` ← `workers`。允许同层或向下依赖，反向禁止；`core/archtest` 的 `TestCoreLayering` 就是这条规则的执行者。

`app/standalone/store/root.go` 是形态内的路径知识（`NIQ_HOME`、`~/.niq`、项目目录、auth 与 provider 路径、地址渲染）。别的包只调 `store.*`，不自己拼路径；`gateway` 的 auth 文件路径也由调用方传入。

地址解析与探测还要再低一层：`app/standalone/helper` 仅依赖 stdlib，拥有端口解析、拨号/存活探测、loopback 与 ephemeral 绑定整形、端口占用者发现与停止。`store.PortOf` 委托给它；CLI 既用它判断存活，也用它处理 gateway 端口被占。

`app/client/*` 是界面实现，本身不含形态知识：`webui` 只有资产，`tui` 只有终端渲染与 `contract.Client`。它们除 `app/standalone/contract` 外不 import `app/standalone` 的任何包。distributed 的界面单独实现；等它出现后，再从 `app/client/webui/assets` 抽公共前端组件。

形态内部**有意保留两个项目形状**：`store.Project` 是 `project.json` 里的东西，`contract.View` 是 `/api/projects` 返回的东西。`launcher.ViewOf` 是二者唯一的转换点——它解析目录、探测端口得到运行状态，只发布客户端需要的字段，因此往文件里加字段不会自动出现在线上。

分发层要声明的不是一个环境，而是一个值：`publish/cmd` 构造 `cli.Spec{Version, BuildTime, UI}` 交给 `cli.Main`，UI 挂载表只从这里进形态。

## 3. 为什么 `core/runtime` 里的机制是共享的

它们都是**与形态无关**的：

- `eventbus` / `mailbox` / `transport` 只认共享的事件、身份投影与 channel 接口；具体身份存储与部署装配由形态注入。
- `lifecycle.Controller` 只认 `WorkerManifest` / `SpawnSpec` / `ManagedWorker`，不管 placement、总线语义、类型注册。

worker 的**控制面**不在这里，因为 placement 集合、builder 表、进程托管是形态知识，所以它在 `app/standalone/worker`（`localState` + manifest/lifecycle 控制器）。distributed 也有自己的控制面（`pkg/lifecycle`、`pkg/runtimehost`、`directory`），并复用这两个与形态无关的库。

## 4. 依赖方向（硬规则）

```
app/publish ──▶ app/standalone ──▶ core
     │                │
     └──▶ app/client ──▶ app/standalone/contract
app/distributed ──▶ core

core/workers ──▶ core/runtime ──▶ core/kit ──▶ core/itfs
```

core 的分层不是约定，是测试：`core/archtest` 的 `TestCoreLayering` 读 `go list` 的依赖边，禁止反向边（`kit → runtime`、`runtime → workers`）。worker → worker 默认应走总线；确实需要直接依赖时，必须在 `core/archtest/layering_test.go` 里申报并写明理由，今天只申报了 reason 族（`coding → reason`）。

- `app/standalone/*` 与 `app/distributed/*` **互不 import**；
- `app/client/*` 只 import `app/standalone/contract`，不 import standalone 的其他任何包；
- `app/standalone/contract` 只 import stdlib，所以任何界面（包括未来的远程客户端）都能安全使用；
- `app/standalone/helper` 同样只 import stdlib，所以 `store` 可以用它的地址原语而不必反向依赖；
- `app/standalone/gateway` 不认识具体 UI，只认 `UIMount`；
- `app/publish` 是分发层，可以依赖形态与界面；**形态不反向 import 它**。

可执行校验：

```sh
go list -deps ./app/client/... | grep 'app/standalone' | grep -v '/contract$'  # 应为空
go list -f '{{join .Imports " "}}' ./app/standalone/contract | grep 'niq-run/niq'  # 应为空
go list -f '{{join .Imports " "}}' ./app/standalone/helper | grep 'niq-run/niq'    # 应为空
go list -deps ./app/standalone/... | grep 'app/distributed'               # 应为空
go list -deps ./app/distributed/...    | grep 'app/standalone'            # 应为空
go test ./core/archtest/                                                     # 分层规则
```

## 5. 新增东西放哪里

| 想做的事 | 放哪 |
|---|---|
| 新增 worker 类型 | `app/standalone/worker/builtin/workers`：一个文件放它的参数契约、构造器与注册 |
| 新增 placement | `core/itfs/worker` 常量 + 形态自己的控制面（standalone：`app/standalone/worker`） |
| 多个包共用的 host/port 原语 | `app/standalone/helper`（仅 stdlib；不含领域知识） |
| 新增总线身份规则 | `core/itfs/bus` 契约；实现放在形态里（standalone `app/standalone/busidentity`，distributed `bus-identity`） |
| 新增实例生命周期能力 | `core/runtime/lifecycle` |
| 新增部署形态 | `app/<form>/`，实现自己的控制面与存储/placement |
| 新的形态内存储 | 该形态的 `store/` 子包（例如 `store/identity`） |
| 新的上层界面 | 写一个基于 `BaseWorker` 的 worker（`core/workers/*`），由形态装配（不需要 manifest） |
| 新的 CLI 命令 / 发行配置 | `app/publish` |
| 浏览器界面与前端 | `app/client/webui`（含 `assets/`）；distributed 自带 UI，公共组件等它出现后再从 assets 抽 |

## 6. 容易放错的三个位置

1. **把 `webui` 需要的路径/布局直接 import 进 webui**：应该由调用方传入（auth 路径就是这样解耦的）。
2. **把某个形态的文件格式放进 core**：core 只认 `Store`/`ManifestStore`/`WorkerStore` 接口，JSON 文件属于形态。
3. **把 CLI 放进形态目录**：`publish` 是产品二进制与发行物，未来 distributed 命令也要挂在同一个二进制上。
