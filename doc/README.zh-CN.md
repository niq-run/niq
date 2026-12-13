# niq

[English](../README.md) · **简体中文**

niq 是一个**事件驱动的智能体运行时**。它是一个由许多 **Worker** 组成的单一智能体，这些 Worker 通过事件总线协作 —— 每个 Worker 只负责自己的关注点，合起来构成完整的智能体。

> **协作即扩展。**

在 niq 里，一切都是 Worker 在事件总线上协作。niq 的成长不是靠增加新的抽象，而是靠增加更多在事件总线上协作的参与者。

<p align="center">
  <img src="webui.png" width="49%" alt="niq WebUI：一个推理工作单元在总线上探索并把结果汇报给用户">
  <img src="tui.jpg" width="49%" alt="niq TUI：在终端里查看同一场对话">
</p>

## 快速开始

### 安装

三种方式，任选其一；都会把 `niq` 命令放进 PATH。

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

升级、PATH 行为、服务端部署以及每条命令与参数见
**[doc/install-and-cli.zh-CN.md](install-and-cli.zh-CN.md)**（[English](install-and-cli.md)）。

### 运行

打开桌面 APP，或者运行 `niq`：两者都会启动网关。

TUI 和 WebUI 都是连接到这个网关的客户端。运行 `niq` 在 TUI 里交互，或者打开网关提供的
WebUI 地址（默认 **http://localhost:9527**；桌面 APP 会在窗口里打开它）。

TUI 和桌面壳也可以连接远程的 niq gateway，见
**[doc/remote-gateway.zh-CN.md](remote-gateway.zh-CN.md)**。

## 扩展 niq：写一个 worker

Worker 是 niq 的基本扩展单元：它是在总线上有自己的身份、声明自己处理哪些事件并作出
应答的 actor。一项新能力就是另一个加入总线的 worker，既可以跑在项目进程里，也可以跑在
另一台机器的独立进程中。

可以用两种语言的 SDK 编写 worker，并把它们连接到总线：

- **TypeScript** —— [`@niq.run/worker-sdk`](https://www.npmjs.com/package/@niq.run/worker-sdk)
  把 worker 连接到总线，是最快的起点。`hello` 是标准参考 worker：持久化状态、声明式
  事件、`worker.readme`、配置修改、优雅退出和假总线测试。用
  `npx @niq.run/hello-worker --state-dir ~/.hello` 运行，或者复制它、改掉事件名即可；
  它的 README 就是完整指南（[源码](https://github.com/niq-run/workers)）。
- **Go** —— [`sdk/go/worker`](sdk/go/worker/README.md) 面向通过 HTTP/SSE 拨入网关
  总线的 worker：它负责宣告 presence、运行分发循环，程序只需注册自己的能力。

远程 worker 的总线身份（发布/订阅授权）随凭据一起下发，而不是由 SDK 提供。

## 项目结构

`core/` 放不依赖部署形态的契约与机制；`app/` 放各形态与产品入口，其中 `app/client/` 是界面，
`app/publish/` 是分发。

[doc/directory-layout.zh-CN.md](directory-layout.zh-CN.md) 是完整版本：as-built 源码树、
背后的归属规则、新东西放哪里，以及强制这些规则的依赖校验（[English](directory-layout.md)）。

## 构建与测试

只装 Go 就能构建、vet 与测试后端 —— WebUI bundle 是提交进仓库并用 `go:embed` 嵌入的，
所以编译 CLI 不需要 Node：

```sh
go build ./... && go vet ./...
go test ./...            # 约 6 秒
make build               # ./bin/niq（桌面壳是 make desktop）
```

[doc/build-and-test.zh-CN.md](build-and-test.zh-CN.md) 里有 make 目标、怎么只跑一个包或
一个测试、WebUI 开发服务器、TypeScript SDK、本地发布试跑，以及现在覆盖了什么、还缺什么
（[English](build-and-test.md)）。

## 数据目录

niq 写的一切都在 `~/.niq` 之下（`NIQ_HOME` 可迁移根目录；`NIQ_AUTH_CONFIG` 与
`NIQ_PROVIDER_CONFIG` 可整体覆盖那两个文件）。目录树、每个文件归谁所有、每个进程读什么，
见 [doc/install-and-cli.zh-CN.md §6](install-and-cli.zh-CN.md#6-它往哪里写)
（[English](install-and-cli.md#6-where-it-writes)）。

## 许可证

MIT —— 见 [LICENSE](../LICENSE)。
