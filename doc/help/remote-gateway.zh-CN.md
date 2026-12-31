# 远程连接网关

[English](remote-gateway.md) · **简体中文**

网关默认监听 `127.0.0.1:9527`。要从另一台机器使用它，需要暴露这一个端口、给每个
客户端各自发一份凭据，再把入口加到客户端的网关列表里。只需要网关这一个端口：WebUI、
项目 API 和每个项目的 `/p/<id>/` 界面都在它后面。

下面的流程用 API token，这是远程客户端的推荐方式。也可以用 Basic auth，见
[后文](#改用-basic-auth)。

## 1. 在网关所在机器上

### 给每个客户端生成 token

```sh
niq token new laptop
```

明文（`niq_…`）只显示一次；网关只在 `~/.niq/gateway/inbound/tokens.json` 里保存它的
SHA-256 摘要。按使用它的人或机器命名，方便单独撤销：

```sh
niq token list
niq token revoke laptop
```

再次执行 `niq token new laptop` 会轮换这个名字：旧值立刻失效，其他客户端的 token
不受影响。交互式的 `niq g` 下半部分会列出本网关已经签发的 token；选中其中一个可以
重新生成（写出新的 `niq-gateway-<客户端>.json`）或撤销它的访问。

### 暴露网关

```sh
niq stop          # 只有在已经跑着回环网关时才需要
niq --remote      # 监听所有网口，端口不变（默认 9527）
```

`--remote` 是单次开关，并且需要已有凭据：刚生成的 token 就算数，所以上面两条命令足够。
如果机器有固定地址，也可以只绑它：`niq --addr 192.168.1.10:9527`。

作为服务运行时，在 unit 里用前台形式：

```sh
niq w --foreground --remote
```

之后 `niq status` 会打印另一台机器应该使用的地址：

```text
webui    http://localhost:9527  all interfaces
remote   http://192.168.1.10:9527
```

如果没有 `remote` 这一行，说明网关仍然只监听回环（或者没能确定可达地址），先检查绑定。

### 一步生成客户端文件

在网关已经运行且已暴露时：

```sh
niq gateway generate --name laptop
```

它会生成 token，并写出一个单条目的 `niq-gateway.json`（0600），里面包含 URL、token
和 `active`，可以直接拿到另一台机器。条目使用网关所在机器的名称（主机名，去掉 macOS
的 `.local` 后缀并做安全字符处理），所以客户端列表里能看出它连的是哪台机器。token
名称仍然是你输入的客户端名称（上面的 `laptop`）；同一个客户端要配多个网关时，用
`niq gateway add <id>`。`niq gateway generate` 不会检查网关是否已经暴露，
所以先用 `--remote`（或非回环的 `--addr`）启动。如果机器有多个网口，生成的 URL 使用
第一个非回环 IPv4；拿它和 `niq status` 的 `remote` 行对一下，必要时改文件。

文件里是明文 token，用可信的方式传到客户端。

## 2. 在客户端上

### 桌面客户端

1. 打开 **网关 → 添加或管理网关…**
2. 点 **连接新网关**，填写：
   - **名称** —— 菜单和命令行里使用的 ID，例如 `laptop`
   - **地址** —— `niq status` 里的 `remote` 地址，例如 `http://192.168.1.10:9527`
   - **认证** —— `API 令牌`，粘贴 `niq_…`
3. 点 **连接**

桌面端会先带 token 探测 `/api/projects`，然后把 token 作为 HttpOnly 的
`niq_token` Cookie 交给 WebView，再加载 WebUI。页面、静态资源、实时更新（SSE）都会
自动带上凭据，不会出现第二次登录页。条目写进 `~/.niq/gateway/outbound/gateways.json`（0600），
之后网关菜单里就能直接选。**编辑** 改地址或 token，**删除** 移除条目，**连接**（或
**重新连接**）切换过去。

远端网关需要足够新的版本才会接受 token Cookie。如果那边还跑着旧版本，先升级；否则
WebUI 会退回登录页。

### CLI 和 TUI

导入生成的文件，或者直接添加：

```sh
niq gateway import niq-gateway.json

# 或不使用文件：
niq gateway add laptop --url http://192.168.1.10:9527 --token niq_… --use
```

`niq gateway import` 不会覆盖已存在的同名条目。如果生成的主机 ID 已经被占用，先删掉
旧条目，或换一个名字添加。导入文件的 `active` 指向该条目时也会顺便切换；否则：

```sh
niq gateway use laptop
niq gateway list       # 只显示 URL 和认证方式，不显示密钥
```

之后裸 `niq` 和 `niq i` 都会连到这台网关。要切回内置的本机网关，运行 `niq g`
并选 local，或者从 `gateways.json` 里删掉 `active` 键。

ACP 共用同一份列表：在 `~/.niq/gateway/outbound/acp.json` 里把 `"gateway"` 设成条目 ID
（例如 `"laptop"`），而不是直接写 URL。见
[doc/help/install-and-cli.zh-CN.md §6](install-and-cli.zh-CN.md#6-它往哪里写)。

### 直接改 `gateways.json`

如果更喜欢文件（或在排查文件本身），格式是：

```json
{
  "active": "laptop",
  "entries": [
    {
      "id": "laptop",
      "url": "http://192.168.1.10:9527",
      "auth": { "token": "niq_..." }
    }
  ]
}
```

文件保持 `0600`：里面有明文凭据。桌面端和 CLI 重写它时都会设置仅本人可读。

## 改用 Basic auth

Basic auth 是给人用的密码方式，保护的是同一个面：

```sh
niq --auth alice:s3cret --remote
```

`--auth` 会把用户名密码持久化到 `~/.niq/gateway/inbound/auth.json`，下次启动不用再带参数。
Basic auth 也可以和 token 同时存在。

在桌面端添加网关时选 **认证 → 用户名 / 密码**。WebUI 会显示一次 `/login`，登录后的
签名会话 Cookie 有效期为 7 天，改密码会立即让所有会话失效。脚本和桌面端建议优先用
token：可以按客户端单独撤销，不用把运维密码分发到每台机器。

Basic auth 每个请求都会发送密码，所以不要在可信网络之外用明文 HTTP 暴露它，见下一节。

## 网络与 TLS

niq 本身只讲明文 HTTP。token（或密码）是 bearer 凭据，因此：

macOS 桌面构建允许 WebView 加载明文 HTTP 网关（网关地址是用户自填的，ATS 无法用静态
域名例外覆盖）；这不代表 HTTP 在局域网外是安全的，TLS / VPN 的建议同样适用。

- **可信局域网** —— HTTP 通常可以接受。用主机防火墙把端口限制到客户端网段。
- **公网** —— 把网关放进 WireGuard、Tailscale 等私有网络，或者在前面做 TLS 终止。
  不要把 `:9527` 直接发布到公网。
- **SSH 隧道** —— 给客户端的 shell 或浏览器使用：

  ```sh
  ssh -L 9527:127.0.0.1:9527 me@gw-host
  # 然后本地打开 http://127.0.0.1:9527
  ```

  这里假设网关使用默认的回环绑定。如果它绑在固定地址上，隧道目标也要改成那个地址；
  这样网关可能看到非回环来源，token 仍然生效。

  指向默认回环绑定的隧道来源会被网关看作回环，因此跳过自身鉴权，不需要 token。桌面端
  会把回环 URL 当作内置本机网关，所以在桌面端请使用真实远程地址 + token，而不是隧道
  地址。

如果 TLS 反向代理跑在**网关所在机器**上，它到 `127.0.0.1:9527` 的连接同样看起来是
回环，会绕过 niq 自己的鉴权。这种情况下必须由代理负责认证。代理在另一台机器或容器里
时，网关看到的是非回环来源，token 鉴权仍然生效；记得转发 `Authorization` 和 `Cookie`
头。无论哪种方式，都要关闭 WebUI SSE 流的响应缓冲（nginx：`proxy_buffering off;`）。

用容器发布端口时，转发同一个端口即可；网关在容器内绑定，无法区分它和宿主机绑定。

## 排查

先在客户端机器上验证凭据，再怀疑界面：

```sh
curl -i -H "Authorization: Bearer niq_…" http://192.168.1.10:9527/api/projects
```

| 结果 | 含义 |
|---|---|
| `200` | URL 和 token 都正确 |
| `401` | token 错误、已撤销或已轮换；用 `niq token new <name>` 重新生成 |
| 连接被拒 / 超时 | 绑定地址、防火墙、NAT，或网关没有运行 |
| `/` 返回 `404` | 端口不对，或代理改写了路径 |

桌面端专项检查：

- **WebUI 显示登录页而不是应用。** token Cookie 没有被接受：远端网关版本太旧，或
  token 已失效。先升级网关，然后 **编辑** 条目并重新 **连接**。
- **“网关 … 拒绝了访问：令牌无效或已被撤销”。** 探测已经到达网关，但 token 校验失败。
  重新生成 token，在 **编辑** 里粘贴新值，再点 **重新连接**。
- **网关菜单里看不到新条目。** 菜单两秒内会自动刷新；重开 **添加或管理网关…**
  可以刷新列表。
- **`niq gateway list` 显示的当前网关不对。** 用 `niq gateway use <id>` 切换；桌面
  菜单和 CLI 共用同一个文件。

niq 的鉴权是 opt-in，有一个重要后果：如果撤销了**最后一个** token，又没有配置 Basic
auth，网关就没有任何凭据，会服务任何能连上它的人。至少保留一个凭据、配置 Basic auth，
或者重新绑回回环。用 `niq status` 和 `niq token list` 确认状态。

## 安全检查清单

- 每个客户端一个 token；机器丢失时用 `niq token revoke <name>` 撤销。
- 保持 `~/.niq/gateway/outbound/gateways.json` 和 `~/.niq/gateway/inbound/tokens.json` 为 `0600`。
- 公网优先走私有网络或 TLS。
- 不要把 token 粘进 shell 历史、截图或 issue。
- `niq gateway export` 的输出等同于 token 本身，按密钥对待。
