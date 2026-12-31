# niq

[English](../../README.md) · **简体中文**

niq 是一个开源**智能体运行时**，核心理念只有一条：**协作即扩展**。

它是一个由一组 **Worker** 组成的智能体：推理 Worker、工具 Worker、围绕某个服务的
Worker，等等。每一个都围绕自己的关注点监听并处理事件，有两张面孔——一面朝向自己的领域
（项目里的文件、它对接的某个服务、别人交给它的一个目标），一面朝向总线，彼此通过总线
沟通。人加入协作、一个推理单元加入协作、一个工具单元加入协作，都是完全相同的事。niq 的
扩展，就是往总线上增加参与者，谁都不在中心。

- **任何事实，任何时刻。** 事实一发生就到，不按什么排期来：它可能来自人、定时器、另一个
  Worker，或一次工具结果。
- **没有会话，也没有 Agent Loop。** 没有谁在等轮次：事实一到就处理，互不阻塞，所以两条
  消息之间智能体照样在干活。它之所以能成为真正的全天候 Agent，正是因为这一点：它像一个
  真实的协作空间，靠不断发生的事往前推，而不是靠一个循环转下去。
- **同伴挂了只是一次失败调用。** 每个 Worker 都有自己的状态和生命周期；走了一个，只是少了
  一项能力，整个智能体不会因此崩掉。
- **也没有 human-in-the-loop。** 人和任何成员一样，通过 user worker 参与进来；
  同样借助这个入口，其他程序、乃至另一个 niq 总线也可以加入这场协作。

参与者只是总线上的一个身份，所以它可以待在智能体自己的进程里、第三方进程里，或你部署
在别处的服务里；用什么语言都行，只要能说总线协议。和插件 API 不同，扩展因此不受智能体
自身进程或语言的限制：把文件系统放到另一台机器上，或者推理在这边、“手”在那边，都不需要
任何额外机制——这本就是“协作即扩展”的自然结果。

文档：[安装与 CLI](install-and-cli.zh-CN.md) · [构建与测试](build-and-test.zh-CN.md) · [目录结构](directory-layout.zh-CN.md) · [架构说明](../architecture/README.zh-CN.md)

<!-- 用绝对 CDN 地址而不是相对路径：GitHub 会把相对路径的图片指向
     raw.githubusercontent.com，部分网络访问不到；绝对地址会经 camo 代理。 -->

<p align="center">
  <img src="https://cdn.jsdelivr.net/gh/niq-run/niq@main/doc/help/webui.png" width="49%" alt="niq WebUI：一个推理工作单元在总线上探索并把结果汇报给用户">
  <img src="https://cdn.jsdelivr.net/gh/niq-run/niq@main/doc/help/tui.jpg" width="49%" alt="niq TUI：在终端里查看同一场对话">
</p>

## 快速开始

### 安装

三种方式任选其一，都会把 `niq` 命令装进 PATH。

npm：

```sh
npm install -g @niq.run/niq
```

安装脚本：

```sh
curl -fsSL https://raw.githubusercontent.com/niq-run/niq/main/app/publish/cmd/install.sh | sh
```

从源码构建（需要 Go 1.26+ 与 Node 20+）：

```sh
git clone https://github.com/niq-run/niq
cd niq
make build && make install
```

桌面 APP 有独立的安装包（macOS、Windows、Linux），见
[Releases](https://github.com/niq-run/niq/releases)。

升级、PATH 行为、服务端部署，以及每条命令和参数，见
**[doc/help/install-and-cli.zh-CN.md](install-and-cli.zh-CN.md)**（[English](install-and-cli.md)）。

### 运行

打开桌面 APP，或者运行 `niq`，两者都会启动网关。

TUI 和 WebUI 都是连到这个网关的客户端。运行 `niq` 就在 TUI 里交互，也可以打开网关提供的
WebUI（默认 **http://localhost:9527**，桌面 APP 会在窗口里打开它）。

TUI 和桌面外壳也可以连远程的 niq gateway，见
**[doc/help/remote-gateway.zh-CN.md](remote-gateway.zh-CN.md)**。

## 扩展 niq：写一个 worker

要增加一项能力，就增加一个 worker：它是总线上的一个 actor，有自己的身份，声明自己响应
哪些事件。它可以跑在项目进程里，也可以跑在另一台机器上的独立进程里——总线是唯一的契约。

写 worker 可以用两种语言的 SDK，它们负责把 worker 连到总线：

- **TypeScript** —— [`@niq.run/worker-sdk`](https://www.npmjs.com/package/@niq.run/worker-sdk)
  负责把 worker 连到总线，是最快的起点。`hello` 是标准参考 worker，涵盖了持久化状态、
  声明式事件、`worker.readme`、配置修改、优雅退出和假总线测试。可以用
  `npx @niq.run/hello-worker --state-dir ~/.hello` 运行，也可以直接复制它、改掉事件名；
  它的 README 就是完整指南（[源码](https://github.com/niq-run/workers)）。
- **Go** —— [`sdk/go/worker`](../../sdk/go/worker/README.md) 面向通过 HTTP/SSE 拨入网关
  总线的 worker：它负责宣告 presence、跑分发循环，你的程序只需要注册自己的能力。

远程 worker 的总线身份（发布/订阅授权）是随凭据一起下发的，SDK 不管这件事。

## 项目结构

`core/` 放不依赖部署形态的契约和机制；`app/` 放各种形态和产品入口，其中 `app/client/` 是
界面，`app/publish/` 是分发。

[doc/help/directory-layout.zh-CN.md](directory-layout.zh-CN.md) 是完整版本：as-built 源码树、
背后的归属规则、新东西该放哪里，以及强制这些规则的依赖校验（[English](directory-layout.md)）。

## 构建与测试

只装 Go 就能构建、vet、测试后端——WebUI bundle 已提交进仓库并用 `go:embed` 嵌入，所以编译
CLI 不需要 Node：

```sh
go build ./... && go vet ./...
go test ./...            # 约 6 秒
make build               # ./bin/niq（桌面壳是 make desktop）
```

[doc/help/build-and-test.zh-CN.md](build-and-test.zh-CN.md) 里有 make 目标、怎么只跑一个包或
一个测试、WebUI 开发服务器、TypeScript SDK、本地发布试跑，以及目前覆盖了什么、还缺什么
（[English](build-and-test.md)）。

## 数据目录

niq 写出的一切都在 `~/.niq` 之下（`NIQ_HOME` 可以迁移根目录；`NIQ_AUTH_CONFIG` 和
`NIQ_PROVIDER_CONFIG` 可以整体覆盖对应的两个文件）。目录树、每个文件归谁所有、每个进程
读什么，
见 [doc/help/install-and-cli.zh-CN.md §6](install-and-cli.zh-CN.md#6-它往哪里写)
（[English](install-and-cli.md#6-where-it-writes)）。

## 许可证

MIT —— 见 [LICENSE](../../LICENSE)。
