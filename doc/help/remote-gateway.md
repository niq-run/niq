# Connect to a remote gateway

**English** · [简体中文](remote-gateway.zh-CN.md)

A gateway listens on `127.0.0.1:9527` by default. Using it from another machine
means exposing that one port, giving each client its own credential, and adding
the entry to the client's gateway list. The gateway is the only port you need:
the WebUI, the project APIs and every project's `/p/<id>/` UI all live behind
it.

This walkthrough uses an API token, which is the recommended credential for
remote clients. Basic auth is covered [below](#basic-auth-instead-of-a-token).

## 1. On the gateway host

### Mint a token per client

```sh
niq token new laptop
```

The plaintext (`niq_…`) is printed once; the gateway stores only its SHA-256
digest in `~/.niq/gateway/inbound/tokens.json`. Name it after the machine or person that
will use it, so it can be revoked independently:

```sh
niq token list
niq token revoke laptop
```

Re-running `niq token new laptop` rotates that name: the old value stops working
immediately and the other clients keep their tokens. The interactive `niq g`
server half lists the tokens this gateway has issued; select one to regenerate
it (a fresh `niq-gateway-<client>.json` is written) or revoke its access.

### Expose the gateway

```sh
niq stop          # only if a loopback gateway is already running
niq --remote      # all interfaces, same port (9527 by default)
```

`--remote` is a per-run switch and needs a credential: a freshly minted token
counts, so the two commands above are enough. If the machine already has a
specific address, `niq --addr 192.168.1.10:9527` binds just that interface.

For a service, run the foreground form from the unit file:

```sh
niq w --foreground --remote
```

`niq status` then prints the address another machine should use:

```text
webui    http://localhost:9527  all interfaces
remote   http://192.168.1.10:9527
```

If the `remote` line is missing, the gateway is only listening on loopback (or
no reachable address could be determined); check the bind first.

### Or generate the client file in one step

While the gateway is running and exposed:

```sh
niq gateway generate --name laptop
```

This mints the token and writes `niq-gateway.json` (0600) with one entry — URL,
token and `active` — ready for the other machine. The entry is named after the
gateway host (its sanitized hostname, with macOS's `.local` suffix removed), so
the client's list says which machine it reaches. The token name is the client
name you entered (`laptop` above); use `niq gateway add <id>` if a client needs
several gateways from the same host.
`niq gateway generate` does not check that the gateway is exposed, so start it
with `--remote` (or a non-loopback `--addr`) first. If the host has several
interfaces, the generated URL uses the first non-loopback IPv4; compare it with
the `remote` line from `niq status` and edit the file if needed.

Copy the file over a channel you trust; it contains the token in plaintext.

## 2. On the client

### Desktop app

1. Open **网关 → 添加或管理网关…**.
2. Choose **连接新网关**, then fill in:
   - **名称** — the id used in the menu and CLI, e.g. `laptop`
   - **地址** — the `remote` URL from `niq status`, e.g. `http://192.168.1.10:9527`
   - **认证** — `API 令牌`, then paste the `niq_…` value
3. Press **连接**.

The shell probes `/api/projects` with the token first, then hands the token to
the WebView as the HttpOnly `niq_token` cookie before loading the WebUI. Page
loads, assets and live updates (SSE) authenticate automatically; there is no
second login screen. The entry is written to `~/.niq/gateway/outbound/gateways.json`
(0600), and the 网关 menu lists it from then on. **编辑** replaces the URL or
token; **删除** removes the entry; **连接** (or **重新连接**) switches to it.

The remote gateway must be new enough to accept the token cookie. If an older
gateway is still running there, update it first — otherwise the WebUI falls back
to the login page.

### CLI and TUI

Import the generated file, or add the entry directly:

```sh
niq gateway import niq-gateway.json

# or, without a file:
niq gateway add laptop --url http://192.168.1.10:9527 --token niq_… --use
```

`niq gateway import` refuses to overwrite an existing id. If the generated host
id is already taken, remove that entry first or add a differently named one. An
imported file whose `active` names its entry also switches to it; otherwise:

```sh
niq gateway use laptop
niq gateway list       # url + auth method, never the secret
```

From then on bare `niq` and `niq i` talk to that gateway. To return to the
built-in local gateway, run `niq g` and choose local, or remove the `active` key
from `gateways.json`.

ACP uses the same list: set `"gateway": "laptop"` in `~/.niq/gateway/outbound/acp.json`
instead of a URL. See [doc/help/install-and-cli.md §6](install-and-cli.md#6-where-it-writes).

### Manual `gateways.json`

If you prefer a file (or are debugging one), the shape is:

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

Keep the file at mode `0600`: it holds plaintext credentials. The desktop and
the CLI both rewrite it with owner-only permissions.

## Basic auth instead of a token

Basic auth is the human-password alternative. It protects the same surface:

```sh
niq --auth alice:s3cret --remote
```

`--auth` persists the pair to `~/.niq/gateway/inbound/auth.json`; the next start can use
it without the flag. Basic auth also works alongside tokens.

On the desktop, add the gateway with **认证 → 用户名 / 密码**. The WebUI shows
`/login` once; a signed session cookie lasts seven days and is invalidated by
changing the password. Prefer tokens for scripts and for the desktop: they are
individually revocable and do not require the operator's password on every
client.

Basic auth sends the password on every request, so do not expose it over plain
HTTP beyond a trusted network — see the next section.

## Network and TLS

niq itself speaks plain HTTP. The token (or password) is a bearer secret, so:

The macOS desktop build permits plain-HTTP gateways inside its WebView (the
gateway host is user-supplied, so ATS cannot use static domain exceptions); that
does not make HTTP safe off the LAN, and the same TLS/VPN advice applies.

- **Trusted LAN** — HTTP is usually acceptable. Restrict the port with the
  host firewall to the client subnet.
- **Internet** — put the gateway on WireGuard, Tailscale or another private
  network, or terminate TLS in front of it. Do not publish `:9527` directly.
- **SSH tunnel** — for a shell or browser on the client:

  ```sh
  ssh -L 9527:127.0.0.1:9527 me@gw-host
  # then open http://127.0.0.1:9527 locally
  ```

  This assumes the gateway is on its default loopback bind. If it listens on a
  specific address, tunnel to that address instead; the gateway may then see a
  non-loopback peer and the token still applies.

  A tunnel to the default loopback bind arrives as a loopback peer, so the
  gateway skips its own auth and no token is needed. The desktop shell treats
  loopback URLs as its built-in local gateway, so use the real remote URL with
  a token there rather than a tunnel.

If a TLS proxy runs **on the gateway host**, its connection to `127.0.0.1:9527`
also looks like loopback and bypasses niq's auth. In that case the proxy must be
the authentication boundary. A proxy on a different host sees a non-loopback
peer, so forward `Authorization` and `Cookie` headers and the gateway's token
gate still applies. Either way, disable response buffering for the WebUI's SSE
streams (nginx: `proxy_buffering off;`).

If you publish the port from a container, forward the same port; the gateway
still binds inside the container and cannot tell it apart from a host bind.

## Troubleshooting

Test the credential from the client machine before blaming the UI:

```sh
curl -i -H "Authorization: Bearer niq_…" http://192.168.1.10:9527/api/projects
```

| Result | Meaning |
|---|---|
| `200` | the URL and token are good |
| `401` | token wrong, revoked or rotated; mint another with `niq token new <name>` |
| connection refused / timeout | bind address, firewall, NAT, or the gateway is not running |
| `404` on `/` | wrong port or a proxy rewriting the path |

Desktop-specific checks:

- **The WebUI shows the login page instead of the app.** The token cookie was
  not accepted: the remote gateway is older than this feature, or the token is
  stale. Update the gateway, then 编辑 the entry and 连接 again.
- **“网关 … 拒绝了访问：令牌无效或已被撤销”.** The probe reached the gateway but
  the token failed. Re-mint it, paste the new value in 编辑, then 重新连接.
- **The entry is missing from the 网关 menu.** The menu refreshes within a
  couple of seconds; reopen **添加或管理网关…** to refresh the list.
- **`niq gateway list` shows the wrong active gateway.** `niq gateway use
  <id>` fixes it; the desktop menu and the CLI share the same file.

One important consequence of niq's opt-in auth: if you revoke the **last**
token and no basic-auth pair is configured, the gateway has no credentials and
serves any reachable caller. Keep at least one credential, configure basic auth,
or bind loopback again. Check with `niq status` and `niq token list`.

## Security checklist

- One token per client; revoke a lost machine with `niq token revoke <name>`.
- Keep `~/.niq/gateway/outbound/gateways.json` and `~/.niq/gateway/inbound/tokens.json` at `0600`.
- Prefer a private network or TLS over the open internet.
- Do not paste tokens into shell history, screenshots or issue reports.
- Treat `niq gateway export` output like the token itself.
