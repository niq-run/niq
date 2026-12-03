# niq v0.21.0

这一版主要在打磨「人和 worker 对话」这件事：worker 列表终于知道你刚用过谁，WebUI 的对话时间线、输入区和布局重做了一遍，TUI 与桌面端也跟上了。底层把 `core/impl` 拆成了三层并加了架构约束，另外修了两个会影响 thinking 模型的问题。

自 v0.20.0 起共 32 个提交。

## 亮点

- **worker 列表按最后活跃排序。** 收到事件的 worker 会留下一个时间戳，`GET /api/workers` 按它倒序返回，最近被使用的 worker 排在最前面。时间戳存在 worker 自己的 `activity.json` 里，不混进运行时状态，也不写进声明式的 `workers.json`。
- **WebUI 对话视图重做。** 折叠的运行与消息行统一成一个 timeline block 模型；输入区换成 Markdown 编辑器；回复显示落点时间和本次事件的 LLM 消耗；新增居中布局、侧栏上下块互换、浏览器网关登录页。
- **TUI 的卡片头与输入。** 消息和工具卡片带事件时间，参数可折叠，输入支持 Markdown；worker 之间的 `worker.input` 会显示真正的发送者，而不是一律写成「你」。
- **桌面端补齐标准菜单。** Edit、About、GitHub、Hide/Services 等原生菜单项可用，状态栏图标尺寸回到原来的观感。
- **thinking 模型修复。** 跨轮保留消息签名与 reasoning items；DeepSeek 思考模式回显空的 `reasoning_content`。
- **core 重新分层。** `core/impl` 拆成 `kit` / `runtime` / `workers`，并新增 `archtest` 用 `go list` 依赖边强制执行方向；reason 引擎与 reason worker 合并为一个包。

## 1. worker 活跃度排序

`baseworker` 现在提供打点能力（`TouchActive` / `TouchActiveAt` + `SetOnActive` 持久化 sink），任何 worker 都能用；是否计入「活跃」的策略由 worker 自己决定。reason family 在分发事件前打点，并刻意跳过 `worker.ready` / `worker.gone` / `worker.health`——总线在场信息不等于「这个 worker 被用了」。reason 和 coding 两个 builder 已接好 sink。

戳只前进不后退，存放在 `<workers>/<id>/activity.json`（几字节的 sidecar，直接读文件，不做内存缓存，因此新建的 worker 下一次轮询就能被看到）。它既不在 `state.json`（那是恢复状态用的），也不在 `workers.json`（那是整份重写的配置）；`State.Delete` 会随目录一起清掉。`last_active_at` 作为 RFC3339 UTC 字段出现在 worker 列表 API，前端保持服务端返回的顺序，没有戳的 worker（从未被使用，或状态在别的进程里的三方 worker）排在最后。

代码里留了 TODO：以后 `workers.json` 改成 SQLite 按行存储时，这个字段会变成 worker 表的一列 `active_at`，sidecar 整个消失。

## 2. WebUI

- **时间线统一**：折叠组与消息行共用一个 `TimelineBlock` 模型，渲染、历史分页和滚动锚点不再各自打补丁；块的 key 取自下一个可见行，翻页时保持身份，展开状态跟着块而不是事件 id。
- **输入与排版**：CodeMirror 6 Markdown 编辑器（Shift+Enter 续列表、草稿高亮、随内容增高）；居中布局把两侧放进同一列宽；侧栏底部区块与输入框顶边对齐，项目导航与 worker 选择器可用分隔条上的抓手互换位置；项目行显示目录、精简端口信息，logo 点击播放翻转动画。
- **时间与消耗**：回复显示落点时间，行内时间按当天/跨天/跨年分级；一次触发引发的 LLM 花费按 worker 聚合显示在该回复上，并可展开逐次查看。触发事件早于已加载窗口时会后台回翻补齐统计（上限 1000 条），不干扰现有时间线。
- **网关登录**：未登录的页面导航跳转到自带的 `/login` 并写入签名 session cookie，解决部分内嵌 WebView 不弹 HTTP Basic 对话框的问题；API 与静态资源仍返回 401，CLI/ACP 的 Bearer 与 basic auth 不受影响。

## 3. TUI 与桌面端

TUI 的消息/消息工具块改成 `A → B` 时间头，工具与请求卡片有 `$ name → target` 头、可展开的参数与回复；Markdown 消息走同一渲染器。桌面端补上 macOS 标准的 Edit / Hide / Services 菜单、About（显示构建版本）与 GitHub 菜单项，并修正了 Tauri 升级后状态栏图标被放大的问题。

## 4. Provider 与 reason

- 跨轮保留 thinking signature 与 reasoning items，避免多轮工具调用后模型拒绝历史消息。
- DeepSeek 思考模式下回显空的 `reasoning_content`，与上游协议保持一致。
- 新的 round 开始时取消上一轮的超时计时器。
- 系统提示词补充：何时主动挂载 program、instruction 与 playbook 的区别，以及 `request` 与 `run` 的适用场合。

## 5. core 分层（会影响直接 import `core/impl` 的代码）

`core/impl` 不再存在：基础机制进 `core/kit`，运行时机制进 `core/runtime`，十种 worker 进 `core/workers`；`core/archtest` 读取 `go list` 的依赖边，跨层向上 import 直接失败，worker 之间的 import 必须显式声明理由。reason 引擎与 reason worker 合并，`coding` 不再 import `workspace`、`program` 不再 import `directory`（相应内容改由装配层注入）。每个 core 包都补了 README。外部代码若直接引用 `core/impl/...` 需要改导入路径。

## 6. 其他修复

- npm-acp 的 `bin/niq-acp.js` 曾被 `.gitignore` 的 `bin/` 规则吞掉，导致 v0.20.0 的 `@niq.run/niq-acp` 包没有发布；现已重新纳入版本控制。
- 修订了按名称吊销 gateway token 的文档，与 `niq token revoke <name>` 一致。
- 修正了若干与实现不符的 readme / 注释（host 的 acl.update、registry list、pgbackend 文件名优先级等）。

## 验证

`go build ./...`、`go vet ./...`、`go test ./...`、`make e2e`（四个套件）、SDK 的 100 个测试全部通过；WebUI 重新构建后 `dist/` 与提交内容一致。
