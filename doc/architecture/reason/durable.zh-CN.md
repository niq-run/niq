# Reason worker durable 状态架构

[English](durable.md) · **简体中文**

> 状态：as-built（2027-01-01）。覆盖 `core/workers/reason`、`core/kit/baseworker/durable.go`、`core/runtime/lifecycle` 与 standalone 装配。
>
> 相关代码：`core/workers/reason/base.go`、`core/workers/reason/state.go`、`core/workers/reason/provider.go`、`core/workers/reason/readme.go`、`core/kit/baseworker/durable.go`、`core/runtime/lifecycle/lifecycle.go`、`app/standalone/worker/builtin/inject.go`、`app/standalone/worker/builtin/workers/reason.go`、`app/standalone/store/state.go`。
> 运行期行为另见 [`core/workers/reason/README.md`](../../../core/workers/reason/README.md)；持久化机制另见 [`core/kit/baseworker/README.md`](../../../core/kit/baseworker/README.md) 与 [`core/runtime/lifecycle/README.md`](../../../core/runtime/lifecycle/README.md)。

---

## 1. 范围与目标

Reason worker 的 durable 设计回答两个问题：

1. **哪些运行期状态必须跨 activation / 进程重启保留？**
2. **worker 在持锁修改状态时，如何安全、异步、按顺序地把状态变成快照并落盘？**

设计目标：

- **内容与机制分离**：reason 决定快照里有什么、如何恢复；baseworker 提供通用的变更信号与异步循环；lifecycle 决定何时 Checkpoint / Suspend / Resume；store 负责原子落盘。
- **锁边界清晰**：状态抓取在 `w.mu` 下得到一致视图；持久化 I/O 绝不在 `w.mu` 下执行。
- **不阻塞事件循环**：handler 持锁改状态时只发一个非阻塞信号，快照与写盘延后到独立 goroutine。
- **合并与串行**：突发多次变化合并成少量检查点；同一个 worker 的 durable 回调串行执行，避免快照乱序覆盖。
- **不会用空状态覆盖磁盘**：懒恢复 worker 在未加载快照前，Snapshot 会先物化恢复；生命周期关机快照会跳过未恢复的懒 worker。
- **恢复后语义一致**：transcript、工具请求跟踪、工具调用编号、失败重试与限流事实恢复后保持自洽，并把不可能继续的在飞轮次规范化为可解释状态。

核心不变量：

- `NotifyDurableChange()` 只记录信号，不在调用方 goroutine 同步执行回调，可以在持有 `w.mu` 时调用。
- `Snapshot()` 自己获取 `w.mu`；durable 回调调用它时不能持有该锁。
- 快照内容只包含运行期状态；worker 声明/配置（provider、model、programs、workspaces、预算参数等）来自 manifest params，不复制进快照。
- transcript 与其 pending tool placeholder 必须与 `requestTracker` 在同一次快照中一起捕获。
- 恢复时不会重新派发已发出的工具调用；所有恢复的等待都按 restart 语义 park。

---

## 2. 持久化边界

Reason 进程周围有四类不同性质的数据，不能混为一谈：

| 数据 | 存储位置 / 所有者 | 内容 | 是否属于 reason snapshot |
|---|---|---|---|
| Worker 声明 | `workers.json` / manifest store | id、type、provider/model、context window、programs、workspaces、预算等配置 | 否 |
| Reason 运行期快照 | `state.json` 的 `snapshot` 字段 / `store.State` | transcript、请求跟踪、工具调用序号、上下文 usage、失败/限流事实、运行期覆盖项 | 是 |
| 事件历史 | eventbus 的持久化事件存储 | 非 `Transient` 的事件流，用于历史/审计/回放 | 否；与 worker 快照正交 |
| 活跃时间 | activity sidecar / `store.Activity` | last-active 排序用的派生时间戳 | 否；不触发快照写盘 |

边界原则：

- **配置是声明，运行结果是快照。** 例如 `provider.switch` 修改 provider/model/context window 时通过 `PatchConfig` 写入 manifest params；只有仍由快照拥有的 `reasoning_effort` 变化才触发 durable checkpoint。
- **频繁事件不逐条重写 transcript 快照。** reason 的 `OnActive` 只更新轻量 activity sidecar；显式 `NotifyDurableChange` 当前用于运行期 effort 变化与 readme 更新。transcript 的持久化由生命周期快照边界捕获。
- **定时器本体归 timer worker。** reason 快照只保存 rate-limit retry timer 的 id 与 provider ticket；恢复后等待/剩余次数由本地状态重新推导。

---

## 3. 总览架构图

```mermaid
flowchart LR
  subgraph R["Reason worker 运行层（core/workers/reason + core/kit/baseworker）"]
    STATE["持锁修改需持久化状态<br/>reason handler / provider / readme"]
    SIG["合并记录持久化变更信号<br/>BaseWorker.NotifyDurableChange"]
    DLOOP["脱离事件循环串行执行回调<br/>BaseWorker.StartDurableLoop"]
    SNAP["加锁抓取一致快照并序列化<br/>BaseReasonWorker.Snapshot"]
    RESTORE["恢复并规范化运行期状态<br/>BaseReasonWorker.Restore"]
  end

  subgraph A["Standalone 装配层（app/standalone/worker）"]
    SINK["把持久化信号接到生命周期管理器<br/>builtin.DurableSink"]
    TRIG["按需点读并触发恢复<br/>wireRestoreTrigger"]
  end

  subgraph L["生命周期与存储层（core/runtime/lifecycle + app/standalone/store）"]
    CHK["执行检查点并维护快照序号<br/>lifecycle.Controller.Checkpoint"]
    LIFE["挂起/重启/关机边界抓取快照<br/>lifecycle.Controller.Suspend / SnapshotAll"]
    STORE["原子写入 worker 状态文件<br/>store.State.SaveState"]
    LOAD["点读状态与快照<br/>store.State.LoadState / LoadStateStatus"]
  end

  STATE --> SIG
  SIG -. "容量 1 信号通道" .-> DLOOP
  DLOOP --> SINK
  SINK --> CHK
  CHK --> SNAP
  SNAP -->|"快照字节"| CHK
  CHK --> STORE
  LIFE --> SNAP
  LIFE --> STORE
  STORE --> LOAD
  LOAD --> TRIG
  TRIG --> RESTORE
```

职责边界：

- **Worker 运行层**：决定快照内容与恢复语义；持锁修改状态时只发信号。
- **Standalone 装配层**：构造 worker 时注入 `OnDurableChange` 与 restore trigger；把 core 的 worker 接到 lifecycle 与 store。
- **生命周期与存储层**：协调 snapshot 的时机、并发与原子落盘；不解释 reason 的快照 JSON。

---

## 4. Durable-change 信号与 durable loop

### 4.1 为什么需要独立 goroutine

事件 handler 通常在持有 `w.mu` 时修改状态：

```text
持有 w.mu
  → 修改 transcript / effort / readme
  → 需要保存快照
```

如果此时同步调用 `Snapshot()` 或写盘：

```text
持有 w.mu → Snapshot() 再取 w.mu → 死锁
持有 w.mu → store.SaveState() 做 I/O / 取 store 锁 → 阻塞事件循环与锁反转风险
```

因此机制拆成“发信号”和“稍后执行回调”两段：

```mermaid
sequenceDiagram
    participant H as 持有 worker 锁修改状态<br/>reason handler
    participant S as 合并持久化变更信号<br/>baseworker.NotifyDurableChange
    participant D as 串行执行持久化回调<br/>baseworker.StartDurableLoop
    participant C as 生命周期检查点编排<br/>lifecycle.Controller.Checkpoint
    participant W as 抓取一致快照<br/>BaseReasonWorker.Snapshot
    participant DB as 原子写入状态文件<br/>store.State.SaveState

    H->>H: w.mu.Lock(); 修改状态
    H->>S: NotifyDurableChange()
    Note over S: 容量 1 通道；已有待处理信号则合并丢弃
    H->>H: w.mu.Unlock()
    S-)D: 唤醒 durable goroutine
    D->>C: DurableSink → Checkpoint(id)
    C->>W: Snapshot()
    W->>W: EnsureRestored(); w.mu.Lock(); 序列化; Unlock
    W-->>C: 快照字节
    C->>C: 校验仍为 running；更新 entry.snapshot / snapSeq
    C->>DB: SaveState(id, running, snapshot)
    DB-->>C: 完成原子写入
```

### 4.2 信号合并

`NotifyDurableChange()` 向容量为 1 的 channel 做非阻塞发送：

- 已有待处理信号时，新信号被丢弃；
- 这是安全的：待处理回调尚未执行，它之后抓取的快照自然包含最新状态；
- 回调执行期间若又有状态变化，channel 为空，可以再挂一个待处理信号，回调结束后再保存一次最新状态。

因此一组突发变化通常只产生一次或两次写盘，而不是每个事件一次。

### 4.3 生命周期与启动

- `BaseReasonWorker.Start` 创建 activation 级 `runCtx` 后调用 `StartDurableLoop(runCtx)`。
- durable goroutine 与事件循环同生命周期：`Stop()` 当前通过取消 `runCtx` 使其退出。
- 没有注入 `OnDurableChange` 时不启动 goroutine；`NotifyDurableChange` 是 no-op。
- 回调由单个 goroutine 顺序执行；同一 worker 不会并发运行两个 durable 回调。

### 4.4 当前触发点

| 触发 | 位置 | 写入快照的字段 | 不写入快照的字段 |
|---|---|---|---|
| `provider.switch` 修改 thinking effort | `core/workers/reason/provider.go` | `reasoning_effort` | provider、model、context window 写入声明 params |
| `worker.readme.update` 修改 whoami/focus | `core/workers/reason/readme.go` | `whoami`、`focus` | display label 写入声明 params |
| 挂起 / 重启 / 干净关机 | lifecycle | 完整 `reasonState` | 仍由声明管理的配置 |

注意：transcript 每次追加不会触发 durable-change；它由 Suspend / Restart / SnapshotAll 等生命周期快照边界捕获。`OnActive` 只写轻量 activity sidecar，也明确不触发 durable-change。

---

## 5. 快照内容

`BaseReasonWorker.Snapshot()` 返回 `reasonState` JSON：

| 字段 | 内容 | 恢复语义 / 原因 |
|---|---|---|
| `transcript` | transcript 原始 blob | 恢复完整对话与系统提示结构；失败是致命恢复错误 |
| `requests` | `requestTracker` blob | 与 transcript 中的 pending placeholder 一同恢复；损坏时记录日志并继续 |
| `tool_call_seq` | 合成 tool-call id 的单调计数器 | 唯一性域是整个 transcript，重头计数会与历史 id 冲突 |
| `context_usage` | 最近完成 round 的上下文 accounting | 恢复后 `context.status` 仍可报告最近用量 |
| `last_attempt` / `last_attempt_retryable` | 最近一次尝试的结局与可重试性 | 保留 `worker.retry` 准入事实；`in_progress` 恢复为 `interrupted` |
| `rate_limit_retry_timer_id` / `rate_limit_retry_timer_provider` / `rate_limit_attempts` | 429 重试票据与已消耗次数 | 与 timer worker 的持久化定时器保持 ID 一致；waiting/remaining 重新推导 |
| `reasoning_effort` | 运行期选择的 thinking intensity | 规范解析成功则覆盖配置种子；非法值忽略并记录日志 |
| `whoami` / `focus` | worker 自描述 | 运行期修改优先于配置种子；空值也可以是刻意的清除 |

不进入 reason snapshot 的状态：

- provider / model / context window cap / programs / workspaces / 预算参数 / preload 目标等声明配置；
- 当前 round 的执行槽、cancel 函数、round cursor / anchor、工具超时等待；
- in-flight compaction flight 与失败计数；
- peers、presence、activity facts、preload 进度等运行时派生事实。

---

## 6. Snapshot 与 Restore

### 6.1 Snapshot

```text
Snapshot()
  1. EnsureRestored()     // 懒恢复 worker 先物化磁盘快照，避免空快照覆盖
  2. w.mu.Lock()
  3. transcript.State() + requestTracker.State()
  4. 复制 scalar 事实到 reasonState
  5. json.Marshal(reasonState)
  6. w.mu.Unlock()
  7. 返回快照字节（写盘由调用方在锁外完成）
```

要点：

- Snapshot 的公共契约是**自己加锁**，调用方不得持 `w.mu` 调用；
- 锁内只做内存状态抓取与序列化，不做磁盘 I/O 或生命周期回调；
- `EnsureRestored` 让懒恢复 worker 不会被一个未加载状态的新实例覆盖磁盘内容。

### 6.2 Restore

Restore 在构造之后、Start 之前调用，也用于懒恢复触发：

```text
Restore(blob)
  1. 解析 reasonState
  2. 恢复 transcript（失败则返回错误）
  3. 恢复 toolCallSeq、contextUsage、lastAttempt、rateLimit、effort、whoami/focus
  4. lastAttempt=in_progress → interrupted（重启后该 round 已不存在）
  5. 恢复 requestTracker；损坏则记录日志，不阻止启动
  6. 所有 restored pending 请求按 restart 语义 park，并重写 placeholder
  7. 之前 parked 的 async 调用重分类为 restart-interrupted
  8. transcript 非空则推导 promptSent=true
  9. MarkRestored()；若已 started 则重新 AnnounceReady
```

一致性保障：

- transcript 与 tracker 在同一次快照/恢复中成对处理，避免出现“有 pending placeholder 却没有 tracker entry”；
- 恢复后的工具调用不会被重新派发，防止副作用重复；
- 晚到的工具结果会按 late result 处理，而不是破坏 transcript 配对结构；
- `toolCallSeq` 保留单调性，避免新 tool-call id 与历史消息冲突。

---

## 7. 生命周期、持久化时机与懒恢复

### 7.1 快照时机

| 场景 | 入口 | 快照状态 | 行为 |
|---|---|---|---|
| 运行期显式 durable change | `DurableSink` → `lifecycle.Controller.Checkpoint` | `running` | 抓快照、更新内存缓存与 `snapSeq`、原子写盘；不持有 per-id 生命周期锁 |
| 手动/自动挂起 | `lifecycle.Controller.Suspend` → `suspendLocked` | `suspended` | 当前实现先 `Snapshot()`，再 `Stop()`，关闭 channel，清 live 引用，保存状态 |
| Restart | `lifecycle.Controller.Restart` | 先 `suspended` 再 `running` | 先 suspend 保存快照，再重建实例、Restore、Start；type 变化时丢弃旧 blob |
| 干净关机 | `ControlPlane.Stop` → `Controller.SnapshotAll` | `running` | 对已恢复的运行中 worker 抓快照并写盘，随后 StopAll；跳过未恢复的懒 worker |
| Destroy | `lifecycle.Controller.Destroy` | 删除 | Stop 成功后移除 entry 并删除持久化状态 |

Checkpoint 与 Suspend 的竞态：

- `Checkpoint` 不取 per-id 锁，因为它从 worker 的 durable goroutine 调用，可能和 Suspend 并发；
- 每个 entry 维护 `snapSeq`；Checkpoint 只有在 worker 仍 running 且仍是同一个 live instance 时才更新缓存并写 `running`；
- Suspend 保存时若发现 `snapSeq` 已变化，采用更新的 checkpoint 快照，避免旧快照覆盖新快照。

### 7.2 懒恢复（lazy restore）

Standalone 装配在拥有 `LoadStateSnapshot` 点读能力时：

- SpawnSpec 标记 `LazyRestore`；
- `wireRestoreTrigger` 给 worker 注入 restore trigger：点读 `LoadState(id)` 并调用 `Restore(snapshot)`；
- worker 启动时不载入大快照，`Restored()==false`；preload 延迟到恢复并启动之后；
- 第一条需要恢复状态的事件到达时，baseworker 的 `EnsureRestoredFor` 同步触发一次点读恢复，然后才 dispatch；
- `reasonNeedsRestore` 在通用规则外，额外要求 `context.status`、`provider.*`、`worker.readme` / `worker.readme.update` 这类依赖持久状态的瞬态查询先恢复；
- `worker.activity.status` 故意不强制恢复，因为 activity 是纯实时事实；
- `Snapshot()` 自己调用 `EnsureRestored`，所以即使外部误触发快照也不会用空状态覆盖磁盘；
- `SnapshotAll` 显式跳过 `Restored()==false` 的懒 worker，保持磁盘快照原样。

懒恢复的恢复入口同样依赖 point/status 读取：

- `LoadStateStatus(id)` 只解析 `state.json` 的 `state` 字段，判断 running/suspended，不先解码大快照；
- 真正需要快照时才走 `LoadState(id)` 或 restore trigger 点读。

---

## 8. 存储格式与并发保障

### 8.1 `state.json`

每个 worker 的状态文件形如：

```json
{
  "state": "running",
  "snapshot": { "transcript": {}, "tool_call_seq": 12 }
}
```

- `snapshot` 以原始 JSON 存储，不二次字符串转义；
- `SaveState` 校验快照是合法 JSON；
- 写入使用原子替换，避免恢复或迁移读到半写文件；
- 读取损坏或缺失按“无状态”容忍，避免单个坏状态文件阻止项目启动；
- `Delete` 删除整个 worker 目录（含 activity sidecar）。

### 8.2 并发与错误

- 状态字段由 `BaseReasonWorker.mu` 保护；Snapshot 在锁内获得一致视图。
- durable 回调不持 `w.mu`；Snapshot 再取锁，因此不会与 handler 持锁形成直接死锁。
- durable loop 串行回调；`Checkpoint` 的存储写入应视为潜在的慢操作，不在 worker 锁或 lifecycle registry 锁内进行。
- `Checkpoint` 发现 worker 已停止或实例已替换时返回错误，不会复活一个已挂起/销毁的 worker。
- durable 回调中的 Checkpoint 错误由装配层记录日志；worker 不因一次持久化失败停止运行；磁盘保留上一次成功快照。
- recovery 的 transcript 恢复失败会使该 worker 恢复失败；tracker 恢复失败只退化为“晚到工具结果无法匹配”。

---

## 9. 设计取舍与当前边界

### 9.1 为什么不用“handler 持锁调用 snapshotLocked 后直接保存”

- `snapshotLocked` 只能解决“快照读状态”的加锁问题，不能安全解决写盘：
  - 持 `w.mu` 做 I/O 会阻塞事件循环、Idle 判断和其他状态访问；
  - 会引入 `w.mu → store/controller 锁` 与生命周期路径的反向锁序风险；
  - 不同异步来源（LLM 完成、timer、配置修改、readme）并不都在单个 handler 返回点。
- durable loop 将“抓快照”和“写盘”放在锁外执行，同时用容量 1 信号做合并、单 goroutine 做顺序化。

### 9.2 当前实现的已知边界

以下属于当前 as-built 状态，后续演进需要显式设计：

1. **Stop 还不是完整的优雅关闭。** `BaseReasonWorker.Stop()` 目前只取消 `runCtx`、清 `started`，不等待事件循环、LLM/compaction 在飞任务、mailbox drain 或 durable goroutine 退出；当前 suspend 路径是“先 Snapshot 再 Stop”。后续需要 `Shutdown(ctx)` 编排停止 intake、取消在飞工作、等待 task 与当前 delivery Ack、drain/close mailbox，再对稳定状态做最终快照。
2. **调度计数尚未进入快照。** 当前 `reasonState` 不保存 `unhandledCount` / `urgentCount`；后续计划在 Snapshot 持久化并在 Restore 钳制恢复，preload 完成后若有未处理工作再触发 `tryReason`。
3. **lifecycle entry 仍缓存快照字节。** 挂起后 Resumed 目前依赖 entry 中的内存快照；后续计划写盘成功后清空缓存，Resume 时从磁盘点读，减少常驻内存。
4. **durable loop 没有单独的 flush 屏障。** 它随 `runCtx` 取消退出；最终一致性依赖生命周期快照边界（Suspend / SnapshotAll）。优雅关闭落地时应显式等待 durable loop 并串行化最终保存。
5. **transcript 变更不在每个事件上 checkpoint。** 这是成本取舍：避免每条消息重写大快照。挂起/重启/干净关机会捕获最新 transcript；运行期只有需要独立持久化的元数据变化显式发信号。

---

## 10. 代码地图

| 文件 | 职责 |
|---|---|
| `core/workers/reason/base.go` | `Config.OnDurableChange`、`Start` 中启动 durable loop、`Stop`、`Snapshot`、`Restore`、恢复规范化、lazy restore 过滤 |
| `core/workers/reason/state.go` | round / pending / preload / compaction / rate-limit 状态分组与所有权 |
| `core/workers/reason/provider.go` | provider/effort 切换；effort 变化触发 `NotifyDurableChange` |
| `core/workers/reason/readme.go` | readme 更新；whoami/focus 变化触发 `NotifyDurableChange` |
| `core/kit/baseworker/durable.go` | `SetOnDurableChange` / `NotifyDurableChange` / `StartDurableLoop` 的合并信号机制 |
| `core/kit/baseworker/serve.go` | 通用 serve 生命周期与 lazy restore gate（`EnsureRestored` / `PrepareEvent`） |
| `core/runtime/lifecycle/lifecycle.go` | `Checkpoint`、`Suspend`、`Resume`、`Restart`、`SnapshotAll`、`RestoreSuspended`、`snapSeq` |
| `core/runtime/lifecycle/store.go` | `WorkerStore` 与 `StateRecord` 契约 |
| `app/standalone/worker/builtin/inject.go` | `DurableSink` 注入：把 worker 信号接到 `Manager.Checkpoint` |
| `app/standalone/worker/builtin/workers/reason.go` | reason SpawnSpec、`LazyRestore` 标记与 `wireRestoreTrigger` |
| `app/standalone/worker/builtin/workers/reason_family.go` | restore trigger 注入实现 |
| `app/standalone/store/state.go` | `state.json` 原子读写、点读与状态点读 |
| `app/standalone/worker/controlplane.go` | `ControlPlane.Stop` 调用 `SnapshotAll` 后 `StopAll` |
| `core/runtime/eventbus/engine.go` | 独立的事件持久化边界（`Transient` 过滤与 store hook） |

---

## 11. 测试入口

- `core/kit/baseworker/durable_test.go`：信号合并、无回调时 no-op、并发摘要值；
- `core/workers/reason/base_test.go`：Snapshot/Restore、lazy restore on stateful event、Snapshot 触发 lazy restore、pending/async restart park、toolCallSeq 恢复；
- `core/workers/reason/worker_test.go`：Snapshot/Restore round-trip、坏 blob、空 messages；
- `core/workers/reason/effort_test.go` / `provider_test.go`：effort 持久化、切换触发 durable 回调、恢复覆盖配置种子；
- `core/workers/reason/readme_test.go`：readme 持久化与恢复；
- `core/runtime/lifecycle/manager_test.go`：Checkpoint、RestoreSuspended、Checkpoint/Suspend 竞态、SnapshotAll 跳过未恢复懒 worker；
- `app/standalone/store/state_test.go`：state 原子持久化、activity 独立持久化、损坏容忍；
- `app/standalone/worker/controllers_test.go`：recover、checkpoint 与生命周期状态恢复。
