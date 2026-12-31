# `desktop/` — the installable shell (Tauri + `niq` sidecar)

A thin desktop wrapper that makes niq **installable**: it bundles the `niq` CLI
as a sidecar, starts the gateway, and loads the gateway's own WebUI.

There is deliberately **no product UI of its own**. The interface is the core
repository's WebUI, served by the gateway, so one UI is maintained once and every
platform gets the same one. This directory is the packaging + process
supervision, nothing else. (A client that wants its own screens belongs in the
`clients` repository instead.) The one local page is the boot splash, which
doubles as the gateway manager because the gateway cannot be chosen before it
answers.

## Why a shell instead of a native app

- **One UI.** Upgrading the CLI upgrades the interface; there is no second
  front-end to keep in sync.
- **One protocol.** The shell talks to `http://127.0.0.1:9527` exactly like a
  browser does.
- **Install once.** The user gets a working niq (CLI + gateway + UI) from a single
  download, with no separate CLI install step.

## Prerequisites

| Tool | Why |
|---|---|
| Go | to build the `niq` CLI that is bundled |
| Rust ≥ 1.77 (1.84+ for `rustc --print host-tuple`) | Tauri |
| the Tauri CLI (`cargo install tauri-cli --locked` or `npm i -D @tauri-apps/cli`) | to build the bundle |
| Linux only: `libwebkit2gtk-4.1-dev`, `libappindicator3-dev`, `librsvg2-dev`, `patchelf` | the WebKitGTK webview |

## Build

```sh
# from the repository root
make desktop          # builds ./bin/niq, stages the sidecar, runs `cargo tauri build`
make dist-desktop     # release artifacts (dmg + zipped app) under dist/

# or by hand
cd app/client/desktop
./scripts/prepare-sidecar.sh                  # → src-tauri/binaries/niq-<triple>
cargo tauri build                             # → src-tauri/target/release/bundle/
```

`prepare-sidecar.sh` names the binary with the host's target triple, which is
exactly what `bundle.externalBin` expects:

```
src-tauri/binaries/niq-aarch64-apple-darwin      (Apple Silicon)
src-tauri/binaries/niq-x86_64-apple-darwin       (Intel)
src-tauri/binaries/niq-x86_64-unknown-linux-gnu
src-tauri/binaries/niq-x86_64-pc-windows-msvc.exe
```

To bundle a prebuilt CLI instead of compiling one, point `NIQ_BIN` at it.

## How it boots

```
window created ──> ui/index.html (splash, bundle-local)
                        │  invoke ui_ready
Rust: ensure_running ───┴──> sidecar `niq --local`   (bundle)
                               │  poll /api/projects (max 40s)
                               ▼
                        window.location.replace("http://127.0.0.1:9527/")
                               │
                               ▼
                        the gateway's WebUI (same origin, same API)
```

- **Discovery** (`src-tauri/src/gateway.rs`): `NIQ_GATEWAY_URL` (with
  `NIQ_GATEWAY_TOKEN` when that gateway needs one) → the active entry in
  `~/.niq/gateway/outbound/gateways.json` → the CLI's `~/.niq/gateway/inbound/runtime.json` →
  `niq status --json` → `127.0.0.1:9527`. An already running gateway is reused,
  so the shell is safe to launch twice.
- **Remote gateways** are chosen from the 网关 menu. 添加或管理网关… opens the
  local 网关 view: every entry is a row whose primary action is 连接, with
  编辑 and 删除 beside it, and 连接新网关 opens a dialog (the same visual
  language as the WebUI's Modal / Form / ViewHeader). The header also carries
  the WebUI's 自动/深色/浅色 theme choice, stored in this page's localStorage;
  it themes the shell's own splash/manager, not the gateway-served WebUI. It
  writes the same `gateways.json` as `niq gateway add`, so the CLI, the TUI and
  the desktop share one list. A remote entry is probed with its token before
  the window navigates.
- **Tokens.** A webview cannot attach an `Authorization` header to a page load
  or to an `EventSource` stream, so a token-protected gateway is reached by
  handing the token to the webview as the HttpOnly `niq_token` cookie the
  gateway's login page uses. The pages, assets and SSE connections then
  authenticate normally; the WebUI is unchanged. Revoking the token in
  `niq token revoke` invalidates it at once.
- **Startup** prefers the bundled sidecar; a development build without one falls
  back to an installed `niq` (`NIQ_BIN`, then `PATH`).
- **Failure** is shown in the splash (`window.niqFailed`) with a 重试 button,
  which re-runs the whole boot through the `retry_gateway` command.
- **Menu**: 重新加载 / 在浏览器中打开 / 添加或管理网关… / 停止网关 / 退出.

Quitting the shell does **not** stop the gateway: it is the CLI's daemon and the
user's terminal (bare `niq`, `niq -p <project>`) shares it. 停止网关 is explicit.

## Development mode

In the installed shell, **视图 → 开发模式 (Vite :5173)** (View → Development
Mode) toggles the current window between the gateway-served WebUI and the local
Vite dev server without restarting the shell or the gateway. The gateway is
already running, and Vite proxies the WebUI's `/api` and `/p/<id>/api` traffic to
`:9527`, so edits under `app/client/webui/assets/src` hot-reload inside the Tauri
window. The menu item is a checkmark; switching back restores the same project
path from the gateway. Any window can toggle independently, and new windows
start in normal mode.

Start Vite first (`cd app/client/webui/assets && npm run dev`). If it is not
running when 开发模式 is enabled, the splash reports the error with a retry
button; the mode stays selected so retry picks it up once Vite is up.
Development mode requires the local gateway — with a remote gateway selected the
splash reports that instead of loading a Vite page whose proxy could not reach
it. 在浏览器中打开 follows the URL currently shown, and 重新加载 reloads it.

## Layout

```
app/client/desktop/
├── ui/index.html            the splash + gateway manager (no build step, no framework)
├── scripts/prepare-sidecar.sh
└── src-tauri/
    ├── Cargo.toml           tauri + shell + notification plugins
    ├── tauri.conf.json      externalBin and bundle metadata; the window is built in code
    ├── Info.plist           macOS ATS exception for user-supplied HTTP gateways
    ├── capabilities/        sidecar spawn and notification permissions
    ├── icons/               PNG/ICO/ICNS + tray.png/tray.svg; see the notes
    └── src/main.rs          window, menus, menu bar item, splash, sidecar spawn
        src/gateway.rs       find / start / probe the gateway
        src/notify.js        notification clicks back to the page
```

## Notes

- **Network.** The first build downloads crates from crates.io. On a network where
  that is blocked, point cargo at a mirror in `~/.cargo/config.toml` (never in
  this repo):

  ```toml
  [source.crates-io]
  replace-with = "mirror"
  [source.mirror]
  registry = "sparse+https://<your-mirror>/index/"
  ```

- The sidecar name in `capabilities/default.json` is `binaries/niq` — the
  `externalBin` string, **not** the file name with the triple.
- The splash is intentionally wordmark-free: a status line and a thin progress
  rule, then it becomes the gateway's WebUI. The manager page copies the
  WebUI's palette and the Modal / Form / ViewHeader metrics rather than
  importing React into the shell.
- **macOS ATS.** The shell loads HTTP gateways chosen at runtime, so
  `src-tauri/Info.plist` declares `NSAppTransportSecurity` with
  `NSAllowsArbitraryLoads`, `NSAllowsArbitraryLoadsInWebContent` and
  `NSAllowsLocalNetworking`; Tauri merges it into the `.app`'s Info.plist at
  build time. Without the WebContent key, WKWebView refuses a remote `http://`
  gateway with `-1022` even though the Rust probe succeeded; loopback is exempt,
  which is why only remote gateways fail. The exception is broad because the
  gateway host is user-supplied — use TLS or a private tunnel off the LAN.
- **Notifications.** A macOS webview has no `window.Notification`, so the WebUI's
  browser notification path reported "unsupported" inside the shell even though it
  works in a browser. `tauri-plugin-notification` installs a system-backed
  `window.Notification` at document start; `src/notify.js` runs after it (a
  webview's own initialization scripts are appended after the plugins') and wraps
  it so a click runs the page's own `onclick`. That is the whole adaptation — the
  WebUI is written against the standard API and is not modified.
- **Clipboard paste.** A system webview cannot hand a pasted picture or copied
  file to the page: macOS WKWebView fires the paste event with an empty
  `clipboardData`, and `navigator.clipboard.read()` is refused without a
  permission the webview never grants. The shell reads the pasteboard itself
  instead (`read_clipboard_paste` in `src-tauri/src/main.rs`, using `arboard`:
  file list, then image re-encoded to PNG, then text) and the WebUI's paste
  handler falls back to that command only when the event carried no bytes
  (`app/client/webui/assets/src/services/desktop.ts`). A browser keeps using the
  DOM paste event, so the one UI works in both.
- **Menus.** Both the menu at the top of the screen and the menu bar item are
  Tauri's own APIs (`tauri::menu`, `tauri::tray`), thin wrappers over NSMenu and
  NSStatusItem; there is no hand-written AppKit module. The menu bar icon is a
  template image (`icons/tray.png`, drawn from `icons/tray.svg`): the mark alone
  without its tile, so macOS tints it with the menu bar's own colour. `tray-icon`
  0.27 sizes the image from the PNG's pixels (scale factor 1) and caps it at
  22 pt — older versions pinned it to 18 pt — so the PNG keeps generous
  transparent padding (95 px of artwork on a 144 px canvas) to hold the mark at
  its original ~14.5 pt optical size. At that size the 3D mark's dark faces
  disappear, so the menu bar uses a flat one instead — three squares in the 品
  arrangement, which stays legible. The app icon keeps the shaded cubes.
  The first menu ("niq") carries macOS's standard app entries through Tauri's
  predefined items — Hide (⌘H), Hide Others (⌘⌥H), Show All and Services — so
  those shortcuts behave like any other native app.
- **Closing the window does not quit.** The close is intercepted
  (`WindowEvent::CloseRequested` → `prevent_close` + `hide`), so the shell keeps
  running with the window put away, and the WebUI keeps its state. Quitting is
  explicit: ⌘Q or 退出 in the menu bar item. The window comes back from 显示窗口
  or by clicking the Dock icon (`RunEvent::Reopen`, macOS only).
- **Dock menu (macOS).** Right-clicking the Dock icon carries a 新建窗口 / New
  Window item. Tauri 2 / Tao does not expose `applicationDockMenu:`, so the
  shell adds that method (and its action) to Tao's application delegate class at
  runtime with `objc2`, and builds the `NSMenu` directly; the action goes through
  the same `handle_menu("new-window")` path as the menu bar and tray. The item
  follows the shell's language when 设置 → 语言 changes. The menu contains only
  this item: AppKit prepends the app's open windows (with the active one
  checked) and appends Options / Show All Windows / Hide / Quit on its own.
- **Last project after quit.** The main window writes `window.json` in the app
  config directory on close and on exit: its size plus the current project page
  (`/p/<id>/...`, including query and fragment) and the gateway URL that served
  it. On launch the main window restores that page only when the same gateway is
  active; choosing another gateway in the same session starts at that gateway's
  root. The gateway manager/splash and an unreadable file never block startup,
  and extra windows always start at the root.
- A release build needs code signing + notarisation on macOS and signing on
  Windows; the config here is unsigned for local use.
- **Size.** The release profile optimises the shell for size (`lto`, one codegen
  unit, `opt-level = "z"`, `strip`), which puts it at ~4 MB, and the CLI sidecar
  is built with `-s -w` like the released binary (~21 MB). A macOS bundle is
  therefore ~25 MB and the DMG ~10 MB — nearly all of it the CLI, which is the
  product.
- **Icons.** `icons/icon.icns` is a full-bleed squircle: the tile touches all
  four edges and only the corners are transparent (radius ≈ 22% of the canvas).
  A flat *opaque* square makes macOS 26+ composite the art onto its own light
  plate and shrink it, which reads as an icon that does not fill its tile. The
  PNGs and the `.ico` stay square and opaque for Windows and Linux.
