# 系统整体架构

[English](overview.md) · **简体中文**

niq 是一个由 Worker 组成、通过事件总线协作的智能体运行时。整体上分为交互与扩展入口、部署形态、
共享 core、外部能力与持久化四个层次；standalone 和 distributed 两种部署形态互不依赖，共用同一套
core 契约与 worker 运行机制。

---

## 总体架构图

```mermaid
flowchart TB
  classDef actor fill:#f3f4f6,stroke:#6b7280,color:#374151
  classDef form fill:#e8f1fb,stroke:#1565c0,color:#0d47a1
  classDef core fill:#e6f4ea,stroke:#2e7d32,color:#14532d
  classDef external fill:#fff7e6,stroke:#b45309,color:#78350f

  subgraph USERS["交互与扩展入口"]
    clients["发起交互并查看协作结果<br/>WebUI · TUI · CLI · 桌面端"]
    extwork["以 worker 身份加入总线协作<br/>第三方 / 远端 worker · SDK · 其他 niq 总线"]
  end

  subgraph FORMS["部署形态（按场景二选一）"]
    subgraph SA["standalone · 单机形态"]
      gateway["提供单机唯一 HTTP 入口与控制面<br/>gateway：认证 · UI · 项目 / 模板 / provider · /p/{id}/ 代理"]
      project["运行一个项目实例并装配本地 worker<br/>project API · runAssembly · 本地进程与状态"]
    end
    subgraph DIST["distributed · 集群形态"]
      agent["提供人机入口与管理面<br/>agent（WebUI / HIW 形态） · console"]
      edge["提供集群接入、路由与查询边界<br/>event-router · events-api · bus-gateway"]
      services["承载分布式控制与 worker 执行<br/>manifest · bus-identity · worker-directory · worker-runtime · reaper"]
    end
  end

  subgraph CORE["共享 core（部署形态无关）"]
    workerRuntime["运行 worker、收件并管理激活<br/>baseworker · mailbox · lifecycle · transport"]
    bus["路由事件并执行订阅 / ACL 检查<br/>eventbus.Engine"]
    workers["提供内建能力与协作行为<br/>reason · workspace · program · mcp · host<br/>directory · user · credential ..."]
    contracts["定义共享契约与值类型<br/>worker · bus · event · llm · program"]
  end

  subgraph EXT["外部能力与持久化"]
    llm["提供模型推理与外部工具能力<br/>LLM Provider · MCP servers · 文件系统 / 终端 / 工具"]
    store["持久化声明 / 身份 / 事件 / 状态<br/>本地磁盘 或 Postgres · Redis · RocketMQ"]
  end

  clients -->|"HTTP / SSE / 终端"| gateway
  clients -->|"HTTP / SSE"| agent
  extwork <-->|"HTTP / SSE 总线"| project
  extwork <-->|"SSE / WS"| edge

  gateway -->|"/p/{id}/ 代理 · 项目控制"| project
  agent -->|"控制 / 查询 / 事件"| edge
  edge -->|"路由 / 部署 / 查询"| services

  project -.->|"装配并运行"| workerRuntime
  services -.->|"封装 / 驱动"| workerRuntime
  project -.->|"装配总线"| bus
  services -.->|"路由服务封装"| bus
  workers -->|"运行于运行时"| workerRuntime
  workerRuntime <-->|"事件路由 / 投递"| bus
  workers -->|"模型 / 工具调用"| llm

  project -->|"保存项目状态"| store
  services -->|"保存集群状态 / 租约"| store

  class clients,extwork actor
  class gateway,project,agent,edge,services form
  class workerRuntime,bus,workers,contracts core
  class llm,store external
```

---

## 怎么看这张图

- **交互与扩展入口**：人和客户端通过 WebUI / TUI / CLI / 桌面端接入；第三方或远端 worker 以标准总线协议
  接入，不进入 niq 内部实现。
- **两种部署形态**：
  - **standalone**：gateway 提供单机 HTTP 入口，每个项目是一个独立进程，项目内装配本项目 worker，
    状态落在本地磁盘。
  - **distributed**：agent / console 提供入口与管理面，event-router / events-api / bus-gateway 提供边界，
    manifest / bus-identity / worker-directory / worker-runtime / reaper 承担集群控制与执行。
- **共享 core**：两种形态都只复用同一套 worker 运行时、事件总线、内建 worker 和共享契约；
  形态负责装配、存储、身份、目录和进程/服务生命周期，core 不感知这些差异。
- **外部能力与持久化**：模型、MCP、文件系统与终端是外部能力；持久化可以是本地磁盘，
  也可以是 Postgres / Redis / RocketMQ，细节由部署形态决定。

更细的模块与运行链路见 [standalone](standalone/standalone.zh-CN.md)、[distributed](distributed.zh-CN.md) 与 [core](core.zh-CN.md)。
