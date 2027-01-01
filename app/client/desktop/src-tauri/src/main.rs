// A desktop shell around niq.
//
// The shell owns no product UI of its own: it starts the bundled `niq` CLI (a
// Tauri sidecar), waits for the gateway, and then loads the gateway's own
// WebUI. That way there is exactly one build of the interface — the core
// repository's — and this app is only the installable wrapper that makes it
// double-clickable. The local splash doubles as the gateway manager (add,
// edit, remove, switch); everything about projects lives in the WebUI.

#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod gateway;

use std::collections::{HashMap, HashSet};
use std::sync::{Arc, Mutex};
use std::time::Duration;
use serde::{Deserialize, Serialize};
use tauri::menu::{AboutMetadata, CheckMenuItem, Menu, MenuItem, PredefinedMenuItem, Submenu};
use tauri::{AppHandle, Manager, WebviewWindow};
use tauri_plugin_shell::process::CommandEvent;
use tauri_plugin_shell::ShellExt;

/// Runs after the notification plugin's own shim, which is why the window is
/// built in code rather than in `tauri.conf.json`: a webview's own
/// initialization scripts are appended after the plugins', and only that order
/// lets this one wrap `window.Notification` instead of being overwritten.
const NOTIFICATION_CLICKS: &str = include_str!("notify.js");

/// ⌘[ / ⌘] walk the webview's history.
///
/// A browser's own chrome owns those shortcuts; inside the desktop shell
/// nothing does, so the in-app history (project ↔ gateway manager ↔ the SPA's
/// view switches) was only reachable with the mouse. The listener runs in the
/// capture phase so a page handler cannot swallow it first. Plain `[` / `]`
/// stay untouched: the modifier is required.
const HISTORY_SHORTCUTS: &str = r#"
addEventListener('keydown', (e) => {
  if (!e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) return
  const back = e.key === '[' || e.code === 'BracketLeft'
  const forward = e.key === ']' || e.code === 'BracketRight'
  if (!back && !forward) return
  e.preventDefault()
  if (back) history.back()
  else history.forward()
}, true)
"#;

/// Shown in the About panel and opened by the GitHub menu item.
const GITHUB_URL: &str = "https://github.com/niq-run/niq";

/// The shell's own language. The menu bar is native, so it cannot follow the
/// page's DOM; the manager page tells us which language it resolved (system
/// default, or the reader's choice) through `set_language`, and the menu is
/// rebuilt when it changes.
#[derive(Clone, Copy, PartialEq, Eq, Default, Debug)]
enum Lang {
    #[default]
    En,
    Zh,
}

impl Lang {
    fn from_code(code: &str) -> Lang {
        if code.to_ascii_lowercase().starts_with("zh") { Lang::Zh } else { Lang::En }
    }

    /// The best guess before the page reports: the POSIX locale, if the shell
    /// was launched from one. A Finder launch has none, and English is the
    /// neutral default.
    fn system() -> Lang {
        for key in ["LC_ALL", "LC_MESSAGES", "LANG"] {
            if let Ok(value) = std::env::var(key) {
                if !value.is_empty() {
                    return Lang::from_code(&value);
                }
            }
        }
        Lang::En
    }
}

/// Every label the shell writes itself (the OS provides the standard ones).
struct Strings {
    about: &'static str,
    quit: &'static str,
    new_window: &'static str,
    reload: &'static str,
    open_browser: &'static str,
    dev_mode: &'static str,
    gateways: &'static str,
    stop_gateway: &'static str,
    edit: &'static str,
    view: &'static str,
    gateway_menu: &'static str,
    undo: &'static str,
    redo: &'static str,
    cut: &'static str,
    copy: &'static str,
    paste: &'static str,
    select_all: &'static str,
    tray_show: &'static str,
    tray_new: &'static str,
    tray_gateways: &'static str,
    tray_reload: &'static str,
    tray_open: &'static str,
    tray_stop: &'static str,
    tray_quit: &'static str,
}

fn strings(lang: Lang) -> Strings {
    match lang {
        Lang::Zh => Strings {
            about: "关于 niq",
            quit: "退出 niq",
            new_window: "新建窗口",
            reload: "重新加载",
            open_browser: "在浏览器中打开",
            dev_mode: "开发模式 (Vite :5173)",
            gateways: "添加或管理网关…",
            stop_gateway: "停止网关",
            edit: "编辑",
            view: "视图",
            gateway_menu: "网关",
            undo: "撤销",
            redo: "重做",
            cut: "剪切",
            copy: "复制",
            paste: "粘贴",
            select_all: "全选",
            tray_show: "显示窗口",
            tray_new: "新建窗口",
            tray_gateways: "网关…",
            tray_reload: "重新加载",
            tray_open: "在浏览器中打开",
            tray_stop: "停止网关",
            tray_quit: "退出 niq",
        },
        Lang::En => Strings {
            about: "About niq",
            quit: "Quit niq",
            new_window: "New Window",
            reload: "Reload",
            open_browser: "Open in Browser",
            dev_mode: "Development Mode (Vite :5173)",
            gateways: "Add or Manage Gateways…",
            stop_gateway: "Stop Gateway",
            edit: "Edit",
            view: "View",
            gateway_menu: "Gateway",
            undo: "Undo",
            redo: "Redo",
            cut: "Cut",
            copy: "Copy",
            paste: "Paste",
            select_all: "Select All",
            tray_show: "Show Window",
            tray_new: "New Window",
            tray_gateways: "Gateways…",
            tray_reload: "Reload",
            tray_open: "Open in Browser",
            tray_stop: "Stop Gateway",
            tray_quit: "Quit niq",
        },
    }
}

/// Keeps the menu bar item alive: dropping a `TrayIcon` removes it.
struct Tray(#[allow(dead_code)] tauri::tray::TrayIcon);

/// Last gateway-file signature the native menu was built from. The menu is
/// rebuilt when it changes, so entries added by `niq gateway add` in a
/// terminal appear here without restarting the shell.
#[derive(Default)]
struct MenuSignature(Mutex<String>);

/// Handshake state between one window's splash page and its gateway boot.
///
/// The window is created before the gateway answers, so it shows a local splash
/// (`ui/index.html`). The splash calls `ui_ready`; the boot thread fills in
/// either the URL or an error; `flush` performs the navigation when both sides
/// are ready, whichever finishes last.
///
/// One entry per window: every window is its own instance, attached to its own
/// gateway (or to another page of the same one).
#[derive(Default)]
struct WindowState {
    url: Option<String>,
    /// The gateway the window resolved to, kept while 开发模式 points `url` at
    /// the local Vite server so toggling back needs no new gateway probe.
    gateway_url: Option<String>,
    /// Whether this window currently loads its WebUI from the Vite dev server.
    dev_mode: bool,
    token: Option<String>,
    error: Option<String>,
    ui_ready: bool,
    /// Where the bundled splash lives for this window (`tauri://localhost/index.html`
    /// or wry's http scheme). Remembered so the manager can come back to it.
    base: Option<String>,
    /// The project page this window should restore the first time its gateway
    /// answers (set from the saved per-window entry at launch). Cleared when
    /// the reader picks another gateway or after the restore has been applied.
    restore_project: Option<SavedProject>,
}

#[derive(Default)]
struct Shell {
    /// The handshake state of every open window, by label.
    windows: Mutex<HashMap<String, WindowState>>,
    /// Remote gateway origins that already received a runtime capability, as
    /// (window label, origin). Tauri only lets a remote page use plugin APIs
    /// (the notification shim) when a capability names its origin, so each
    /// window that connects to a gateway gets its own grant.
    granted: Arc<Mutex<Vec<(String, String)>>>,
    /// Labels handed out so far, so a new window never reuses a name.
    next_window: Mutex<usize>,
    /// Last window that reported keyboard focus. Menus and tray actions use it
    /// when AppKit reports no focused window while the menu is open.
    focused: Mutex<Option<String>>,
    /// The shell's own UI language (the native menu bar).
    language: Mutex<Lang>,
}

/// Run `f` on one window's handshake state, creating it on first use.
fn with_window<R>(app: &AppHandle, label: &str, f: impl FnOnce(&mut WindowState) -> R) -> R {
    let shell = app.state::<Shell>();
    let mut windows = shell.windows.lock().unwrap();
    f(windows.entry(label.to_string()).or_default())
}

/// Forget a window that was closed for good.
fn forget_window(app: &AppHandle, label: &str) {
    app.state::<Shell>().windows.lock().unwrap().remove(label);
}

/// Grant the gateway's own origin the notification capability. The WebUI's
/// approval bell goes through `window.Notification`, which the notification
/// plugin turns into an IPC call; a remote page has no capabilities unless one
/// names it, so without this a remote gateway would render but its
/// notifications would fail. Only `notification:default` is granted — app
/// commands stay unreachable from a remote origin.
fn allow_gateway_origin(app: &AppHandle, label: &str, url: &str) {
    let Ok(url) = tauri::Url::parse(url) else {
        return;
    };
    if url.scheme() != "http" && url.scheme() != "https" {
        return;
    }
    let origin = url.origin().ascii_serialization();
    {
        let state = app.state::<Shell>();
        let mut granted = state.granted.lock().unwrap();
        if granted.iter().any(|(l, o)| l == label && *o == origin) {
            return;
        }
        granted.push((label.to_string(), origin.clone()));
    }
    let identifier = format!(
        "gateway-{}-{}",
        label,
        origin.replace(|c: char| !c.is_ascii_alphanumeric(), "-")
    );
    let capability = tauri::ipc::CapabilityBuilder::new(identifier)
        .local(false)
        .window(label)
        .remote(origin.clone())
        .permission("notification:default")
        // Custom commands granted by the app manifest (ARIA): clipboard paste
        // and native notification sound for the gateway-hosted WebUI.
        .permission("allow-read-clipboard-paste")
        .permission("allow-read-local-file")
        .permission("allow-play-notification-sound")
        // The WebUI header is the window's drag region; in the macOS desktop
        // shell it also sits under the native traffic lights.
        .permission("core:window:allow-start-dragging")
        .permission("core:window:allow-internal-toggle-maximize");
    if let Err(error) = app.add_capability(capability) {
        gateway::log(&format!("grant gateway origin {origin}: {error}"));
    }
}

/// Hand the gateway's token to the webview as a cookie.
///
/// A webview cannot attach `Authorization: Bearer` to a page navigation or to
/// the WebUI's EventSource streams; the gateway accepts the same token as an
/// HttpOnly cookie (see app/standalone/gateway/auth.go). Setting it here means
/// the pages, assets and SSE connections all authenticate without the WebUI
/// knowing this is a desktop shell.
fn set_gateway_cookie(window: &tauri::WebviewWindow, url: &str, token: &str) {
    use tauri::webview::{cookie::SameSite, Cookie};
    let Ok(url) = tauri::Url::parse(url) else {
        return;
    };
    let Some(host) = url.host_str() else { return };
    let host = host
        .trim_start_matches('[')
        .trim_end_matches(']')
        .to_string();
    let mut builder = Cookie::build(("niq_token", token.to_string()))
        .path("/")
        .domain(host)
        .http_only(true)
        .same_site(SameSite::Lax);
    if url.scheme() == "https" {
        builder = builder.secure(true);
    }
    if let Err(error) = window.set_cookie(builder.build()) {
        gateway::log(&format!("set gateway cookie: {error}"));
    }
}

/// Drop a token cookie left over from a previous token-protected gateway — a
/// remote entry without a token must not inherit one.
fn clear_gateway_cookie(window: &tauri::WebviewWindow, url: &str) {
    use tauri::webview::Cookie;
    let Ok(url) = tauri::Url::parse(url) else {
        return;
    };
    let Some(host) = url.host_str() else { return };
    let host = host
        .trim_start_matches('[')
        .trim_end_matches(']')
        .to_string();
    let mut builder = Cookie::build(("niq_token", "")).path("/").domain(host);
    if url.scheme() == "https" {
        builder = builder.secure(true);
    }
    let _ = window.delete_cookie(builder.build());
}

fn same_origin(a: &tauri::Url, b: &tauri::Url) -> bool {
    a.scheme() == b.scheme()
        && a.host_str() == b.host_str()
        && a.port_or_known_default() == b.port_or_known_default()
}

/// The splash (`ui/index.html`, with or without `#gateways`) has its own
/// origin, different from every gateway and from Vite.
fn on_shell_page(window: &WebviewWindow, base: &str) -> bool {
    let (Ok(current), Ok(base)) = (window.url(), tauri::Url::parse(base)) else {
        return false;
    };
    same_origin(&current, &base)
}

fn flush(app: &AppHandle, label: &str) {
    let (ready, error, url, token) = with_window(app, label, |st| {
        (st.ui_ready, st.error.clone(), st.url.clone(), st.token.clone())
    });
    if !ready {
        return;
    }
    let Some(window) = app.get_webview_window(label) else {
        return;
    };
    if let Some(error) = error {
        // `window.niqFailed` is defined by the splash page. A failure caught
        // while the window is showing a WebUI (e.g. a menu action) returns to
        // the splash first; its `ui_ready` re-enters here and paints the error.
        let base = with_window(app, label, |st| st.base.clone());
        if let Some(base) = base {
            if !on_shell_page(&window, &base) {
                with_window(app, label, |st| st.ui_ready = false);
                if let Ok(url) = tauri::Url::parse(&base) {
                    let _ = window.navigate(url);
                }
                return;
            }
        }
        let _ = window.eval(&format!("window.niqFailed({error:?})"));
        return;
    }
    if let Some(url) = url {
        match token {
            Some(token) => set_gateway_cookie(&window, &url, &token),
            None => clear_gateway_cookie(&window, &url),
        }
        let _ = window.eval(&format!("window.location.replace({url:?})"));
    }
}

/// Re-express the current WebUI page on another base URL: switching between
/// the gateway and Vite keeps the project path (and query/hash) the reader was
/// on. A splash or any other origin starts at the new base's root.
fn switched_webui_url(
    current: Option<&tauri::Url>,
    from_base: &str,
    to_base: &str,
) -> String {
    let Ok(from) = tauri::Url::parse(from_base) else {
        return to_base.to_string();
    };
    let Ok(mut target) = tauri::Url::parse(to_base) else {
        return to_base.to_string();
    };
    if let Some(current) = current {
        if same_origin(current, &from) {
            target.set_path(current.path());
            target.set_query(current.query());
            target.set_fragment(current.fragment());
        }
    }
    target.to_string()
}

/// Navigate a booted window to a WebUI page right now (the 开发模式 toggle).
fn show_webui(app: &AppHandle, label: &str, url: String) {
    let token = with_window(app, label, |st| {
        st.error = None;
        st.url = Some(url.clone());
        st.ui_ready = true;
        st.token.clone()
    });
    allow_gateway_origin(app, label, &url);
    let Some(window) = app.get_webview_window(label) else {
        return;
    };
    match token {
        Some(token) => set_gateway_cookie(&window, &url, &token),
        None => clear_gateway_cookie(&window, &url),
    }
    if let Err(error) = window.eval(&format!("window.location.replace({url:?})")) {
        gateway::log(&format!("show webui {url}: {error}"));
    }
}

/// Spawn the bundled CLI as a sidecar (`bundle.externalBin` → `binaries/niq`).
fn spawn_sidecar(app: &AppHandle) -> Result<(), String> {
    let command = app
        .shell()
        .sidecar("niq")
        .map_err(|error| format!("sidecar 不可用：{error}"))?
        .args(["--local"]);
    let (mut rx, child) = command
        .spawn()
        .map_err(|error| format!("sidecar 启动失败：{error}"))?;

    // Drain the child's output so its pipes never block. The CLI daemonises and
    // exits; keeping both ends alive here lets us log a failure if it does not.
    tauri::async_runtime::spawn(async move {
        let _child = child;
        while let Some(event) = rx.recv().await {
            match event {
                CommandEvent::Stdout(line) | CommandEvent::Stderr(line) => {
                    let text = String::from_utf8_lossy(&line);
                    let text = text.trim_end();
                    if !text.is_empty() {
                        gateway::log(text);
                    }
                }
                CommandEvent::Terminated(payload) => {
                    gateway::log(&format!("cli exited with {:?}", payload.code));
                }
                _ => {}
            }
        }
    });
    Ok(())
}

fn boot(app: AppHandle, label: String) {
    with_window(&app, &label, |st| {
        st.error = None;
        st.url = None;
        st.gateway_url = None;
        st.token = None;
    });
    std::thread::spawn(move || {
        let sidecar_app = app.clone();
        // One gateway process serves the whole app; a second window simply
        // attaches to it (ensure_running is idempotent).
        let result = gateway::ensure_running(move || spawn_sidecar(&sidecar_app));
        match result {
            Ok(live) => {
                let gateway_url = live.url;
                let dev_mode = with_window(&app, &label, |st| st.dev_mode);
                let destination = if dev_mode {
                    gateway::dev_webui_url(&gateway_url)
                } else {
                    Ok(gateway_url.clone())
                };
                match destination {
                    Ok(base_url) => {
                        let saved = with_window(&app, &label, |st| {
                            st.restore_project.take()
                        });
                        let url = match saved {
                            Some(saved) => restored_project_url(
                                &base_url,
                                &gateway_url,
                                Some(&saved),
                            ),
                            None => base_url,
                        };
                        allow_gateway_origin(&app, &label, &url);
                        with_window(&app, &label, |st| {
                            st.gateway_url = Some(gateway_url);
                            st.url = Some(url);
                            st.token = live.token;
                        });
                    }
                    Err(error) => with_window(&app, &label, |st| {
                        st.gateway_url = Some(gateway_url);
                        st.token = live.token;
                        st.error = Some(error);
                    }),
                }
            }
            Err(error) => with_window(&app, &label, |st| st.error = Some(error)),
        }
        // Navigation and the cookie that carries the token both belong on the
        // main thread, in this order.
        let handle = app.clone();
        let target = label.clone();
        let _ = app.run_on_main_thread(move || flush(&handle, &target));
    });
}

// MARK: - Commands used by the splash page

/// Play a notification tone rendered by the WebUI. The page synthesizes the
/// selected chime offline and sends it as a base64 WAV; the shell plays it
/// with the system audio player so the sound bypasses WKWebView's Web Audio
/// session, which can stay wedged (context "running", nodes rendered, no
/// audible output) after a sleep or audio-route change until the app restarts.
/// Read a UTF-8 text file on the local machine for the WebUI's file preview
/// (`file://` protocol). The WebUI is served from HTTP on loopback, so the
/// webview cannot fetch file:// itself; the shell resolves the local path.
#[tauri::command]
fn read_local_file(path: String) -> Result<String, String> {
    let expanded = if let Some(rest) = path.strip_prefix("~/") {
        match std::env::var("HOME") {
            Ok(home) => format!("{home}/{rest}"),
            Err(_) => path.clone(),
        }
    } else if path == "~" {
        std::env::var("HOME").unwrap_or(path.clone())
    } else {
        path.clone()
    };
    std::fs::read_to_string(&expanded).map_err(|error| format!("{expanded}: {error}"))
}

#[tauri::command]
fn play_notification_sound(data: String) -> Result<(), String> {
    use base64::Engine as _;
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(data.as_bytes())
        .map_err(|error| error.to_string())?;
    #[cfg(target_os = "macos")]
    {
        use std::process::{Command, Stdio};
        let dir = std::env::temp_dir().join("niq-desktop-sounds");
        std::fs::create_dir_all(&dir).map_err(|error| error.to_string())?;
        // FNV-1a: a stable file name per rendered tone, so afplay can replay
        // the cached WAV without rewriting it on every chime.
        let mut hash: u64 = 0xcbf2_9ce4_8422_2325;
        for byte in &bytes {
            hash ^= u64::from(*byte);
            hash = hash.wrapping_mul(0x0000_0100_0000_01b3);
        }
        let path = dir.join(format!("tone-{hash:016x}.wav"));
        if !path.exists() {
            let tmp = dir.join(format!("tone-{hash:016x}-{}.tmp", std::process::id()));
            std::fs::write(&tmp, &bytes).map_err(|error| error.to_string())?;
            std::fs::rename(&tmp, &path).map_err(|error| error.to_string())?;
        }
        Command::new("/usr/bin/afplay")
            .arg(&path)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|error| error.to_string())?;
        Ok(())
    }
    #[cfg(not(target_os = "macos"))]
    {
        let _ = bytes;
        Err("native notification sound is only supported on macOS".into())
    }
}

#[tauri::command]
fn notify_show(app: AppHandle, id: String, title: String, body: String) -> Result<(), String> {
    #[cfg(target_os = "macos")]
    {
        app.run_on_main_thread(move || {
            notifications::deliver(&id, &title, &body);
        })
        .map_err(|error| error.to_string())
    }
    #[cfg(not(target_os = "macos"))]
    {
        use tauri_plugin_notification::NotificationExt;
        let mut builder = app.notification().builder().title(title);
        if !body.is_empty() {
            builder = builder.body(body);
        }
        builder.show().map_err(|error| error.to_string())
    }
}

#[tauri::command]
fn ui_ready(app: AppHandle, window: WebviewWindow) {
    with_window(&app, window.label(), |st| st.ui_ready = true);
    flush(&app, window.label());
}

/// The manager page resolved a language (the system default, or the reader's
/// choice) and tells the native side, which redraws its menu.
#[tauri::command]
fn set_language(app: AppHandle, lang: String) {
    let lang = Lang::from_code(&lang);
    {
        let state = app.state::<Shell>();
        let mut current = state.language.lock().unwrap();
        if *current == lang {
            return;
        }
        *current = lang;
    }
    refresh_menu(&app);
    if let Some(tray) = app.tray_by_id("main") {
        if let Ok(menu) = build_tray_menu(&app) {
            let _ = tray.set_menu(Some(menu));
        }
    }
    #[cfg(target_os = "macos")]
    dock_menu::refresh(&app);
}

#[tauri::command]
fn retry_gateway(app: AppHandle, window: WebviewWindow) {
    boot(app, window.label().to_string());
}

// MARK: - Clipboard paste

/// One file taken off the pasteboard, as the WebUI's attachment pipeline wants
/// it: a name, a MIME type and the raw bytes.
#[derive(serde::Serialize)]
struct ClipboardFile {
    name: String,
    mime: String,
    /// base64 of the file's bytes.
    data: String,
}

#[derive(serde::Serialize)]
struct ClipboardPaste {
    text: Option<String>,
    files: Vec<ClipboardFile>,
}

/// Best-effort MIME for a file taken off the pasteboard. Only the image types
/// matter to the composer (they are inlined); everything else is uploaded and
/// referenced by path, so a generic type is harmless.
fn mime_for(path: &std::path::Path) -> &'static str {
    match path
        .extension()
        .and_then(|e| e.to_str())
        .map(|e| e.to_ascii_lowercase())
        .as_deref()
    {
        Some("png") => "image/png",
        Some("jpg") | Some("jpeg") => "image/jpeg",
        Some("gif") => "image/gif",
        Some("webp") => "image/webp",
        Some("bmp") => "image/bmp",
        Some("svg") => "image/svg+xml",
        Some("pdf") => "application/pdf",
        Some("txt") | Some("md") | Some("log") => "text/plain",
        Some("json") => "application/json",
        Some("zip") => "application/zip",
        _ => "application/octet-stream",
    }
}

/// The clipboard as the shell sees it. A system webview (macOS WKWebView in
/// particular) hands a pasted picture or copied file to the page with an empty
/// `clipboardData`, so the page cannot read what the user copied; the host can.
/// This is the shape the WebUI's paste handler falls back to (see
/// app/client/webui/assets/src/services/desktop.ts).
///
/// Everything that touches the OS pasteboard (`arboard` / `NSPasteboard` /
/// AppKit) MUST run on the main thread: calling it from a tokio worker thread
/// crashes intermittently inside AppKit (`objc_msgSend` / `objc_retain`). The
/// snapshot below therefore captures only cheap pasteboard handles/bytes on
/// the main thread; file reads, PNG encoding and base64 happen later on a
/// blocking worker.
enum ClipboardSnapshot {
    Text(Option<String>),
    Files(Vec<std::path::PathBuf>),
    Image { width: usize, height: usize, bytes: Vec<u8> },
}

fn clipboard_snapshot(text_only: bool) -> Result<ClipboardSnapshot, String> {
    let mut clipboard = arboard::Clipboard::new().map_err(|error| error.to_string())?;

    // The focus check only wants text (worker JSON on the clipboard). Do not
    // read files or images there: a copied screenshot would be pulled off the
    // pasteboard and encoded on every window focus.
    if text_only {
        return Ok(ClipboardSnapshot::Text(clipboard.get().text().ok()));
    }

    // A copied file (Finder / Explorer / a file manager) comes first: it is what
    // the user meant, and its bytes are already in the file's own format.
    if let Ok(paths) = clipboard.get().file_list() {
        if !paths.is_empty() {
            return Ok(ClipboardSnapshot::Files(paths));
        }
    }

    // Otherwise a picture on the pasteboard (a screenshot) arrives as raw
    // pixels; PNG is what the composer inlines.
    if let Ok(image) = clipboard.get().image() {
        if image.width.checked_mul(image.height).and_then(|n| n.checked_mul(4)) == Some(image.bytes.len()) {
            return Ok(ClipboardSnapshot::Image {
                width: image.width,
                height: image.height,
                bytes: image.bytes.into_owned(),
            });
        }
    }

    // Text only when there is nothing else: a paste that carries a file is not
    // also a text paste.
    Ok(ClipboardSnapshot::Text(clipboard.get().text().ok()))
}

fn encode_clipboard(snapshot: ClipboardSnapshot) -> Result<ClipboardPaste, String> {
    use base64::Engine as _;
    let encode = |bytes: Vec<u8>| base64::engine::general_purpose::STANDARD.encode(bytes);
    match snapshot {
        ClipboardSnapshot::Text(text) => Ok(ClipboardPaste { text, files: Vec::new() }),
        ClipboardSnapshot::Files(paths) => {
            let mut files = Vec::new();
            for path in paths {
                let Ok(bytes) = std::fs::read(&path) else {
                    continue;
                };
                let name = path
                    .file_name()
                    .map(|name| name.to_string_lossy().into_owned())
                    .unwrap_or_else(|| "file".to_string());
                files.push(ClipboardFile {
                    name,
                    mime: mime_for(&path).to_string(),
                    data: encode(bytes),
                });
            }
            Ok(ClipboardPaste { text: None, files })
        }
        ClipboardSnapshot::Image { width, height, bytes } => {
            let mut files = Vec::new();
            if let Some(rgba) = image::RgbaImage::from_raw(width as u32, height as u32, bytes) {
                let mut png = std::io::Cursor::new(Vec::new());
                if rgba.write_to(&mut png, image::ImageFormat::Png).is_ok() {
                    files.push(ClipboardFile {
                        name: "pasted.png".to_string(),
                        mime: "image/png".to_string(),
                        data: encode(png.into_inner()),
                    });
                }
            }
            Ok(ClipboardPaste { text: None, files })
        }
    }
}

#[tauri::command]
async fn read_clipboard_paste(app: AppHandle, text_only: Option<bool>) -> Result<ClipboardPaste, String> {
    let text_only = text_only.unwrap_or(false);
    let (tx, rx) = std::sync::mpsc::channel();
    // AppKit pasteboard access must stay on the main thread.
    app.run_on_main_thread(move || {
        let _ = tx.send(clipboard_snapshot(text_only));
    })
    .map_err(|error| error.to_string())?;
    // Decoding and re-encoding a full-screen screenshot takes hundreds of
    // milliseconds; wait for the main-thread snapshot and do that work on a
    // blocking worker instead of the UI thread.
    tauri::async_runtime::spawn_blocking(move || {
        let snapshot = rx.recv().map_err(|error| error.to_string())??;
        encode_clipboard(snapshot)
    })
    .await
    .map_err(|error| error.to_string())?
}

// MARK: - Commands used by the gateway manager page

#[derive(serde::Serialize)]
struct GatewayList {
    active: String,
    gateways: Vec<gateway::GatewayRow>,
}

#[tauri::command]
fn list_gateways() -> GatewayList {
    GatewayList {
        active: gateway::active_gateway_id(),
        gateways: gateway::gateway_rows(),
    }
}

/// Add or replace a gateway from the desktop's own form, then optionally switch
/// to it. This is the local counterpart of `niq gateway add`.
#[tauri::command]
fn save_gateway(
    app: AppHandle,
    window: WebviewWindow,
    id: String,
    url: String,
    kind: String,
    token: String,
    user: String,
    pass: String,
    activate: bool,
) -> Result<(), String> {
    gateway::add_gateway(&id, &url, &kind, &token, &user, &pass)?;
    refresh_menu(&app);
    if activate {
        gateway::set_active(id.trim())?;
        // The manager page never called `ui_ready`; boot must be allowed to
        // navigate once the selected gateway answers.
        with_window(&app, window.label(), |st| {
            st.ui_ready = true;
            st.restore_project = None;
        });
        refresh_menu(&app);
        boot(app, window.label().to_string());
    }
    Ok(())
}

#[tauri::command]
fn remove_gateway(app: AppHandle, window: WebviewWindow, id: String) -> Result<(), String> {
    let was_active = gateway::active_gateway_id() == id;
    gateway::remove_gateway(&id)?;
    refresh_menu(&app);
    // Removing the entry that was in use must not leave the window on it; the
    // removal cleared `active`, so boot returns to the built-in local gateway.
    if was_active {
        with_window(&app, window.label(), |st| {
            st.ui_ready = true;
            st.restore_project = None;
        });
        boot(app, window.label().to_string());
    }
    Ok(())
}

/// Switch to an entry from the manager without retyping it.
#[tauri::command]
fn use_gateway(app: AppHandle, window: WebviewWindow, id: String) -> Result<(), String> {
    gateway::set_active(&id)?;
    with_window(&app, window.label(), |st| {
        st.ui_ready = true;
        st.restore_project = None;
    });
    refresh_menu(&app);
    boot(app, window.label().to_string());
    Ok(())
}

/// Leave the manager and go back to the gateway the shell was showing.
#[tauri::command]
fn close_gateway_manager(app: AppHandle, window: WebviewWindow) {
    navigate_to_splash(&app, window.label());
}

// MARK: - Menu

fn build_menu(app: &impl tauri::Manager<tauri::Wry>) -> tauri::Result<Menu<tauri::Wry>> {
    let lang = *app.state::<Shell>().language.lock().unwrap();
    let text = strings(lang);
    let new_window = MenuItem::with_id(app, "new-window", text.new_window, true, Some("CmdOrCtrl+N"))?;
    let reload = MenuItem::with_id(app, "reload", text.reload, true, Some("CmdOrCtrl+R"))?;
    let open = MenuItem::with_id(app, "open", text.open_browser, true, None::<&str>)?;
    let manage = MenuItem::with_id(app, "gateways", text.gateways, true, None::<&str>)?;
    let stop = MenuItem::with_id(app, "stop", text.stop_gateway, true, None::<&str>)?;
    let quit = PredefinedMenuItem::quit(app, Some(text.quit))?;

    // The gateway is the shell's whole UI, so switching it lives in the
    // native menu: every configured gateway is one click away, checked when
    // active.
    let active = gateway::active_gateway_id();
    let choices: Vec<CheckMenuItem<tauri::Wry>> = gateway::gateway_choices()
        .into_iter()
        .map(|(id, label)| {
            CheckMenuItem::with_id(
                app,
                format!("gw:{id}"),
                label,
                true,
                id == active,
                None::<&str>,
            )
        })
        .collect::<tauri::Result<_>>()?;
    let gateway_items: Vec<&dyn tauri::menu::IsMenuItem<tauri::Wry>> = choices
        .iter()
        .map(|item| item as &dyn tauri::menu::IsMenuItem<tauri::Wry>)
        .collect();
    let separator = tauri::menu::PredefinedMenuItem::separator(app)?;
    let mut gateway_rows: Vec<&dyn tauri::menu::IsMenuItem<tauri::Wry>> = gateway_items;
    gateway_rows.push(&separator);
    gateway_rows.push(&manage);
    gateway_rows.push(&stop);
    // The product version is stamped into both tauri.conf.json and Cargo.toml
    // by publish/desktop/release.sh before a build, so the manifest version is
    // the release version, not the placeholder in the committed files.
    let about = PredefinedMenuItem::about(
        app,
        Some(text.about),
        Some(AboutMetadata {
            name: Some("niq".into()),
            version: Some(env!("CARGO_PKG_VERSION").into()),
            // macOS only renders `credits`; Windows/Linux render `website`.
            credits: Some(GITHUB_URL.into()),
            website: Some(GITHUB_URL.into()),
            ..Default::default()
        }),
    )?;
    let github = MenuItem::with_id(app, "github", "GitHub", true, None::<&str>)?;
    let about_sep = PredefinedMenuItem::separator(app)?;

    // macOS's standard app-menu entries. Tauri's predefined items map to the
    // native AppKit selectors, so ⌘H / ⌘⌥H and Services work as system-wide
    // shortcuts instead of just looking like menu labels. Unsupported on the
    // other platforms, so compiled in on macOS only.
    #[cfg(target_os = "macos")]
    let hide = PredefinedMenuItem::hide(app, None)?;
    #[cfg(target_os = "macos")]
    let hide_others = PredefinedMenuItem::hide_others(app, None)?;
    #[cfg(target_os = "macos")]
    let show_all = PredefinedMenuItem::show_all(app, None)?;
    #[cfg(target_os = "macos")]
    let services = PredefinedMenuItem::services(app, None)?;
    #[cfg(target_os = "macos")]
    let sep_a = PredefinedMenuItem::separator(app)?;
    #[cfg(target_os = "macos")]
    let sep_b = PredefinedMenuItem::separator(app)?;

    let mut app_rows: Vec<&dyn tauri::menu::IsMenuItem<tauri::Wry>> =
        vec![&about, &github, &about_sep, &new_window];
    #[cfg(target_os = "macos")]
    {
        app_rows.push(&hide);
        app_rows.push(&hide_others);
        app_rows.push(&show_all);
        app_rows.push(&sep_a);
        app_rows.push(&services);
        app_rows.push(&sep_b);
    }
    app_rows.push(&quit);

    // WebView editing shortcuts only reach the focused view when the app menu
    // carries the standard Edit actions: without these native selectors macOS
    // never routes ⌘C/⌘V/⌘X/⌘A/⌘Z to the WKWebView, even though its own
    // context menu can still paste.
    let undo = PredefinedMenuItem::undo(app, Some(text.undo))?;
    let redo = PredefinedMenuItem::redo(app, Some(text.redo))?;
    let cut = PredefinedMenuItem::cut(app, Some(text.cut))?;
    let copy = PredefinedMenuItem::copy(app, Some(text.copy))?;
    let paste = PredefinedMenuItem::paste(app, Some(text.paste))?;
    let select_all = PredefinedMenuItem::select_all(app, Some(text.select_all))?;
    let edit_sep_a = PredefinedMenuItem::separator(app)?;
    let edit_sep_b = PredefinedMenuItem::separator(app)?;

    let edit = Submenu::with_items(
        app,
        text.edit,
        true,
        &[
            &undo,
            &redo,
            &edit_sep_a,
            &cut,
            &copy,
            &paste,
            &edit_sep_b,
            &select_all,
        ],
    )?;
    let view_sep = PredefinedMenuItem::separator(app)?;
    let dev_mode = CheckMenuItem::with_id(
        app,
        "dev-mode",
        text.dev_mode,
        true,
        dev_mode_for(app),
        None::<&str>,
    )?;
    let view = Submenu::with_items(
        app,
        text.view,
        true,
        &[&reload, &open, &view_sep, &dev_mode],
    )?;
    let gateway_menu = Submenu::with_items(app, text.gateway_menu, true, &gateway_rows)?;
    let app_menu = Submenu::with_items(app, "niq", true, &app_rows)?;
    Menu::with_items(app, &[&app_menu, &edit, &view, &gateway_menu])
}

/// Label of the window native menu/tray actions should target. AppKit can
/// report no focused webview while a menu is open, so fall back to the last
/// window that reported focus rather than always picking "main".
fn focused_window_label(app: &impl tauri::Manager<tauri::Wry>) -> Option<String> {
    // Prefer the window that most recently reported focus. AppKit can report
    // stale / multiple is_focused() values while a native menu is open, which
    // made the dev-mode checkmark and toggle target a different window than
    // the one the reader was looking at.
    let tracked = app.state::<Shell>().focused.lock().unwrap().clone();
    if let Some(label) = tracked {
        if app.get_webview_window(&label).is_some() {
            return Some(label);
        }
    }
    app.webview_windows()
        .into_values()
        .find(|w| w.is_focused().unwrap_or(false))
        .map(|w| w.label().to_string())
}

/// Whether the window the menu currently acts on is showing the Vite dev
/// server. The checkmark follows the focused window; each window keeps its own
/// choice.
fn dev_mode_for(app: &impl tauri::Manager<tauri::Wry>) -> bool {
    let label = focused_window_label(app);
    let window = label
        .as_deref()
        .and_then(|l| app.get_webview_window(l))
        .or_else(|| app.get_webview_window("main"));
    let Some(window) = window else {
        return false;
    };
    app.state::<Shell>()
        .windows
        .lock()
        .unwrap()
        .get(window.label())
        .map(|state| state.dev_mode)
        .unwrap_or(false)
}

/// Find a check item anywhere in the menu tree. `Menu::get` only looks at the
/// top-level items, and the dev-mode check lives inside the View submenu, so
/// using it here silently found nothing and left the checkmark stale (it
/// looked inverted relative to the mode the window was actually showing).
fn find_check_menu_item(menu: &Menu<tauri::Wry>, id: &str) -> Option<CheckMenuItem<tauri::Wry>> {
    fn walk(
        items: Vec<tauri::menu::MenuItemKind<tauri::Wry>>,
        id: &str,
    ) -> Option<CheckMenuItem<tauri::Wry>> {
        for item in items {
            match item {
                tauri::menu::MenuItemKind::Check(check) if check.id().0.as_str() == id => {
                    return Some(check);
                }
                tauri::menu::MenuItemKind::Submenu(sub) => {
                    if let Ok(children) = sub.items() {
                        if let Some(found) = walk(children, id) {
                            return Some(found);
                        }
                    }
                }
                _ => {}
            }
        }
        None
    }
    walk(menu.items().ok()?, id)
}

/// Update the View menu's checkmark after a toggle or a focus change, without
/// rebuilding the whole menu.
fn sync_dev_menu(app: &AppHandle) {
    let Some(menu) = app.menu() else { return };
    let Some(check) = find_check_menu_item(&menu, "dev-mode") else {
        return;
    };
    if let Err(error) = check.set_checked(dev_mode_for(app)) {
        gateway::log(&format!("sync dev menu: {error}"));
    }
}

/// Flip every open window between the gateway-served WebUI and the local Vite
/// dev server without restarting anything. Development mode is a single
/// app-wide switch: toggling it from any focused window updates all windows
/// together (including ones still booting), so the menu checkmark is unambiguous.
fn toggle_dev_mode(app: &AppHandle, label: &str) {
    let (enabled, gateway_url) = with_window(app, label, |st| {
        st.dev_mode = !st.dev_mode;
        (st.dev_mode, st.gateway_url.clone())
    });
    let labels: Vec<String> = app.webview_windows().keys().cloned().collect();
    for each in &labels {
        with_window(app, each, |st| st.dev_mode = enabled);
    }
    if gateway_url.is_none() {
        // Still booting: boot() reads the updated dev_mode when the gateway
        // answers, and every other window has already had its flag updated.
        sync_dev_menu(app);
        return;
    }
    for each in labels {
        let Some(gw) = with_window(app, &each, |st| st.gateway_url.clone()) else {
            continue;
        };
        let current = app.get_webview_window(&each).and_then(|w| w.url().ok());
        if enabled {
            match gateway::dev_webui_url(&gw) {
                Ok(dev_url) => {
                    let url = switched_webui_url(current.as_ref(), &gw, &dev_url);
                    show_webui(app, &each, url);
                }
                Err(error) => {
                    // Keep the mode selected so 重试 (and the menu toggle) can
                    // pick it up once the Vite server is running; show the
                    // error on each window's splash instead of leaving an old
                    // page behind.
                    with_window(app, &each, |st| st.error = Some(error.clone()));
                    flush(app, &each);
                }
            }
        } else {
            let url = switched_webui_url(current.as_ref(), gateway::DEV_WEBUI_URL, &gw);
            show_webui(app, &each, url);
        }
    }
    sync_dev_menu(app);
}

fn install_menu(app: &tauri::App) -> tauri::Result<()> {
    app.manage(MenuSignature(Mutex::new(format!("{}|{:?}", gateway::gateway_signature(), current_lang(app)))));
    app.set_menu(build_menu(app)?)?;
    Ok(())
}

/// The language the menu is drawn in right now.
fn current_lang(app: &impl Manager<tauri::Wry>) -> Lang {
    *app.state::<Shell>().language.lock().unwrap()
}

/// Rebuild the native menu if gateways.json changed since the last build.
fn refresh_menu(app: &AppHandle) {
    // The language is part of the identity: a language switch rebuilds too.
    let signature = format!("{}|{:?}", gateway::gateway_signature(), current_lang(app));
    {
        let state = app.state::<MenuSignature>();
        let mut last = state.0.lock().unwrap();
        if *last == signature {
            return;
        }
        *last = signature;
    }
    match build_menu(app) {
        Ok(menu) => {
            if let Err(error) = app.set_menu(menu) {
                gateway::log(&format!("refresh menu: {error}"));
            }
        }
        Err(error) => gateway::log(&format!("build menu: {error}")),
    }
}

/// The menu bar item: the mark alone, without its tile — a template image, so
/// macOS tints it with the menu bar's own colour.
///
/// `tray-icon` 0.27 derives the image size from the PNG's pixel dimensions
/// (scale factor 1) and caps it at 22 pt, where 0.25 pinned it to 18 pt. The
/// transparent padding in `tray.png` is tuned to that cap: 95 px of artwork on
/// a 144 px canvas keeps the mark at its old ~14.5 pt optical size. Do not
/// "tighten" the padding without redoing the math.
fn build_tray_menu(app: &impl tauri::Manager<tauri::Wry>) -> tauri::Result<Menu<tauri::Wry>> {
    let text = strings(*app.state::<Shell>().language.lock().unwrap());
    let show = MenuItem::with_id(app, "tray-show", text.tray_show, true, None::<&str>)?;
    let new_window = MenuItem::with_id(app, "tray-new", text.tray_new, true, None::<&str>)?;
    let gateways = MenuItem::with_id(app, "tray-gateways", text.tray_gateways, true, None::<&str>)?;
    let reload = MenuItem::with_id(app, "tray-reload", text.tray_reload, true, None::<&str>)?;
    let open = MenuItem::with_id(app, "tray-open", text.tray_open, true, None::<&str>)?;
    let stop = MenuItem::with_id(app, "tray-stop", text.tray_stop, true, None::<&str>)?;
    let quit = PredefinedMenuItem::quit(app, Some(text.tray_quit))?;
    Menu::with_items(app, &[&show, &new_window, &gateways, &reload, &open, &stop, &quit])
}

fn install_tray(app: &tauri::App) -> tauri::Result<()> {
    let menu = build_tray_menu(app.handle())?;

    // Menu events for the tray (like every menu in the app) are delivered to
    // the app-level `on_menu_event`; adding one here too would run each action
    // twice — a toggle would cancel itself out.
    let tray = tauri::tray::TrayIconBuilder::with_id("main")
        .icon_templated(
            tauri::image::Image::from_bytes(include_bytes!("../icons/tray.png"))
                .expect("bundled tray icon is a valid image"),
        )
        .tooltip("niq")
        .menu(&menu)
        .show_menu_on_left_click(true)
        .build(app)?;
    app.manage(Tray(tray));
    Ok(())
}

/// The window a menu or tray action applies to: the focused one, else the main
/// window.
fn target_window(app: &AppHandle) -> Option<WebviewWindow> {
    focused_window_label(app)
        .and_then(|label| app.get_webview_window(&label))
        .or_else(|| app.get_webview_window("main"))
}

/// Menu actions live here once: the app menu and the menu bar item share them,
/// with a `tray-` prefix telling the two apart.
fn handle_menu(app: &AppHandle, id: &str) {
    match id {
        "show" | "tray-show" => show_main(app),
        "new-window" | "tray-new" => {
            let handle = app.clone();
            let _ = app.run_on_main_thread(move || open_new_window(&handle));
        }
        "github" => open_external(GITHUB_URL),
        "gateways" => {
            if let Some(window) = target_window(app) {
                open_gateway_manager(app, window.label());
            }
        }
        "tray-gateways" => {
            show_main(app);
            if let Some(window) = target_window(app) {
                open_gateway_manager(app, window.label());
            }
        }
        "reload" | "tray-reload" => {
            if let Some(window) = target_window(app) {
                if let Err(error) = window.reload() {
                    gateway::log(&format!("reload: {error}"));
                }
            }
        }
        "open" | "tray-open" => {
            if let Some(window) = target_window(app) {
                let url = with_window(app, window.label(), |st| st.url.clone());
                if let Some(url) = url {
                    open_external(&url);
                }
            }
        }
        "dev-mode" => {
            if let Some(window) = target_window(app) {
                toggle_dev_mode(app, window.label());
            }
        }
        id if id.starts_with("gw:") => {
            let choice = &id[3..];
            if let Err(error) = gateway::set_active(choice) {
                gateway::log(&format!("select gateway: {error}"));
                return;
            }
            gateway::log(&format!(
                "gateway selected: {}",
                if choice.is_empty() { "local" } else { choice }
            ));
            // A pick from the native menu leaves the manager (if it was open),
            // and boot is allowed to navigate as soon as the gateway answers.
            refresh_menu(app);
            if let Some(window) = target_window(app) {
                with_window(app, window.label(), |st| {
                    st.ui_ready = true;
                    st.restore_project = None;
                });
                boot(app.clone(), window.label().to_string());
            }
        }
        "stop" | "tray-stop" => {
            if let Err(error) = gateway::stop_installed() {
                gateway::log(&error);
            }
        }
        _ => {}
    }
}

/// Show the shell's own manager page. The page is the bundled splash with a
/// `#gateways` fragment; `ui_ready` is held back so a concurrent boot cannot
/// navigate away from it.
fn open_gateway_manager(app: &AppHandle, label: &str) {
    let base = with_window(app, label, |st| st.base.clone());
    let Some(base) = base else { return };
    let Ok(url) = tauri::Url::parse(&format!("{base}#gateways")) else {
        return;
    };
    with_window(app, label, |st| st.ui_ready = false);
    if let Some(window) = app.get_webview_window(label) {
        let _ = window.navigate(url);
        let _ = window.show();
        let _ = window.set_focus();
    }
}

/// Go back to the splash without a fragment; the page calls `ui_ready`, which
/// flushes the remembered gateway URL back into the window.
fn navigate_to_splash(app: &AppHandle, label: &str) {
    let base = with_window(app, label, |st| st.base.clone());
    let Some(base) = base else { return };
    let Ok(url) = tauri::Url::parse(&base) else {
        return;
    };
    if let Some(window) = app.get_webview_window(label) {
        let _ = window.navigate(url);
    }
}

/// Bring the window back. After a close it is hidden rather than destroyed, so
/// this reuses the same webview — and the WebUI keeps its state.
fn show_main(app: &AppHandle) {
    if let Some(window) = target_window(app) {
        let _ = window.show();
        let _ = window.set_focus();
    }
}

#[cfg(target_os = "macos")]
fn open_external(url: &str) {
    let _ = std::process::Command::new("open").arg(url).spawn();
}

#[cfg(target_os = "windows")]
fn open_external(url: &str) {
    let _ = std::process::Command::new("rundll32")
        .args(["url.dll,FileProtocolHandler", url])
        .spawn();
}

#[cfg(all(unix, not(target_os = "macos")))]
fn open_external(url: &str) {
    let _ = std::process::Command::new("xdg-open").arg(url).spawn();
}

// ── Windows ──

/// Build one top-level window: the same shell UI, its own handshake state and
/// its own navigation guard. Every window is an instance -- a different
/// gateway, or the same one on another page.
/// The native window title mirrors the WebUI page title. Older WebUI bundles
/// prefix a project name with "niq · "; the app name is already on the window
/// (and in the Dock), so the prefix is dropped here too.
fn page_window_title(title: &str) -> &str {
    let title = title.trim();
    let title = title
        .strip_prefix("niq · ")
        .or_else(|| title.strip_prefix("niq ·"))
        .unwrap_or(title)
        .trim();
    if title.is_empty() {
        "niq"
    } else {
        title
    }
}

fn build_shell_window(app: &AppHandle, label: &str) -> tauri::Result<WebviewWindow> {
    build_shell_window_with_saved(app, label, None)
}

fn build_shell_window_with_saved(
    app: &AppHandle,
    label: &str,
    saved: Option<&SavedWindow>,
) -> tauri::Result<WebviewWindow> {
    // The window is built here, not in tauri.conf.json, so it can carry the
    // notification-click script (see NOTIFICATION_CLICKS) and reopen at the
    // size/position it was left at.
    let (width, height, position) = match saved {
        Some(entry) => {
            let (width, height) =
                normalize_window_size(app, entry.width, entry.height).unwrap_or((1280.0, 820.0));
            let position = entry
                .x
                .zip(entry.y)
                .and_then(|(x, y)| visible_saved_position(app, x, y, width, height));
            (width, height, position)
        }
        None => {
            let (width, height) = load_window_size(app).unwrap_or((1280.0, 820.0));
            (width, height, None)
        }
    };
    // The origins the navigation handler treats as "inside the app": the
    // gateway origins granted to this window (see allow_gateway_origin). The
    // shell's local pages are recognized by their tauri origin separately.
    let origin_state = app.state::<Shell>().granted.clone();
    let own_label = label.to_string();
    // Build from the non-creating `shell` template window in tauri.conf.json:
    // it carries the macOS Overlay title bar, hidden title and native
    // trafficLightPosition, which Tauri applies through Tao's own title-bar
    // inset (kept in sync by the framework instead of patching AppKit views).
    let template = app.config().app.windows.iter().find(|w| w.label == "shell").cloned();
    let window_builder = match template {
        Some(mut config) => {
            config.label = label.to_string();
            tauri::WebviewWindowBuilder::from_config(app, &config)?
        }
        None => tauri::WebviewWindowBuilder::new(app, label, tauri::WebviewUrl::App("index.html".into())),
    };
    let window_builder = window_builder
        .title("niq")
        // Keep the native window title in sync with the page's document.title
        // (the WebUI sets it to the project name while a project is open and
        // "niq" on the gateway/control page).
        .on_document_title_changed(|window, title| {
            let _ = window.set_title(page_window_title(&title));
        })
        .inner_size(width, height)
        .min_inner_size(900.0, 600.0);
    let window_builder = if let Some((x, y)) = position {
        window_builder.position(x, y)
    } else {
        window_builder.center()
    };
    let mut window_builder = window_builder
        // A link in a reply must not turn the client into a browser: any
        // navigation outside the app's own pages is handed to the system
        // browser and the webview stays where it is. Same-origin links (the
        // SPA's own routes) and the shell's splash/manager pages navigate
        // normally.
        .on_navigation(move |url| {
            if url.scheme() == "tauri" || url.host_str() == Some("tauri.localhost") {
                return true;
            }
            // Inline HTML previews render in a sandboxed `srcdoc` iframe. WebKit
            // asks the navigation handler about its local document URL before
            // committing it; cancelling about:srcdoc/about:blank leaves the
            // preview blank. Neither can replace the app page.
            if url.as_str() == "about:blank" || url.as_str().starts_with("about:srcdoc") {
                return true;
            }
            let origin = url.origin().ascii_serialization();
            if origin_state.lock().unwrap().iter().any(|(l, o)| l == &own_label && *o == origin) {
                return true;
            }
            match url.scheme() {
                // What a link can legitimately ask the OS to open.
                "http" | "https" | "mailto" | "tel" => open_external(url.as_str()),
                // Executable in-page URLs never navigate.
                "javascript" => {}
                // Everything else has no business replacing the app either.
                _ => {}
            }
            false
        })
        // Links that ask for a new window (target=_blank, window.open) take the
        // same road: hand the URL to the system browser instead of spawning a
        // second webview.
        .on_new_window(|url, _features| {
            if matches!(url.scheme(), "http" | "https" | "mailto" | "tel") {
                open_external(url.as_str());
            }
            tauri::webview::NewWindowResponse::Deny
        })
        // Let the webview own drag and drop: Tauri's own handler swallows
        // HTML5 drags (element reordering in the sidebar), and the WebUI
        // already implements file drop itself with DOM events, so nothing is
        // lost by turning the shell's handler off.
        .disable_drag_drop_handler()
        .initialization_script(NOTIFICATION_CLICKS)
        .initialization_script(HISTORY_SHORTCUTS);
    // macOS: draw the WebUI's compact 45px header under the titlebar and let the
    // native traffic lights sit in its left gutter. The WebUI supplies the drag
    // region (data-tauri-drag-region) wherever the compact chrome is shown.
    #[cfg(target_os = "macos")]
    {
        window_builder = window_builder
            .title_bar_style(tauri::TitleBarStyle::Overlay)
            .hidden_title(true);
    }
    let window = window_builder.build()?;
    // The manager page navigates back here later; remember the exact app origin
    // (tauri://localhost or wry's http variant).
    let base = window.url().ok().map(|url| url.to_string());
    with_window(app, label, |st| st.base = base);
    Ok(window)
}

/// A second window: same shell, its own instance. It starts on the splash and
/// boots against the gateway the shell is pointed at; the manager lets it move
/// to another one.
fn open_new_window(app: &AppHandle) {
    // A new window inherits the focused window's dev-mode choice: with the
    // Vite server on, every window opened for development should load it too.
    let inherit_dev = focused_window_label(app)
        .or_else(|| Some("main".to_string()))
        .map(|label| with_window(app, &label, |st| st.dev_mode))
        .unwrap_or(false);
    let n = {
        let state = app.state::<Shell>();
        let mut next = state.next_window.lock().unwrap();
        *next += 1;
        *next
    };
    let label = format!("main-{n}");
    match build_shell_window(app, &label) {
        Ok(window) => {
            with_window(app, &label, |st| st.dev_mode = inherit_dev);
            *app.state::<Shell>().focused.lock().unwrap() = Some(label.clone());
            let _ = window.set_focus();
            sync_dev_menu(app);
            boot(app.clone(), label);
        }
        Err(error) => gateway::log(&format!("new window: {error}")),
    }
}

// ── Window size and last-project persistence ──
//
// The shell reopens at the size the user left it, and after a quit it tries to
// return the main window to the project that was open. The file lives in the
// app's config directory; a missing or unreadable file simply means "use the
// default", so a damaged state can never keep the app from starting.

fn window_state_path(app: &AppHandle) -> Option<std::path::PathBuf> {
    app.path()
        .app_config_dir()
        .ok()
        .map(|dir| dir.join("window.json"))
}

/// The size to open with: the last one saved, capped to the current display so
/// a window sized on a large monitor does not open off a smaller one.
fn normalize_window_size(app: &AppHandle, width: f64, height: f64) -> Option<(f64, f64)> {
    if !(width.is_finite() && height.is_finite()) || width < 200.0 || height < 150.0 {
        return None;
    }
    let (mut width, mut height) = (width, height);
    if let Ok(Some(monitor)) = app.primary_monitor() {
        let scale = monitor.scale_factor();
        let max_width = monitor.size().width as f64 / scale * 0.95;
        let max_height = monitor.size().height as f64 / scale * 0.95;
        width = width.min(max_width);
        height = height.min(max_height);
    }
    Some((width.max(900.0), height.max(600.0)))
}

fn load_window_size(app: &AppHandle) -> Option<(f64, f64)> {
    let text = std::fs::read_to_string(window_state_path(app)?).ok()?;
    let state: serde_json::Value = serde_json::from_str(&text).ok()?;
    normalize_window_size(
        app,
        state.get("width")?.as_f64()?,
        state.get("height")?.as_f64()?,
    )
}

/// One window to reopen after a quit. Geometry is logical (CSS pixels), so
/// it survives Retina/scaling changes; positions let multiple restored
/// windows reopen where they were instead of stacking at the screen centre.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
struct SavedWindow {
    #[serde(default = "default_window_label")]
    label: String,
    #[serde(default = "default_saved_width")]
    width: f64,
    #[serde(default = "default_saved_height")]
    height: f64,
    #[serde(default)]
    x: Option<f64>,
    #[serde(default)]
    y: Option<f64>,
    #[serde(default)]
    gateway_url: Option<String>,
    #[serde(default)]
    project_path: Option<String>,
    #[serde(default)]
    dev_mode: bool,
    #[serde(default)]
    focused: bool,
}

fn default_window_label() -> String {
    "main".to_string()
}

fn default_saved_width() -> f64 {
    1280.0
}

fn default_saved_height() -> f64 {
    820.0
}

impl SavedWindow {
    fn fallback_main() -> Self {
        Self {
            label: "main".to_string(),
            width: default_saved_width(),
            height: default_saved_height(),
            x: None,
            y: None,
            gateway_url: None,
            project_path: None,
            dev_mode: false,
            focused: true,
        }
    }
}

fn normalize_saved_windows(mut windows: Vec<SavedWindow>) -> Vec<SavedWindow> {
    let mut seen = HashSet::new();
    for window in &mut windows {
        window.label = window.label.trim().to_string();
    }
    windows.retain(|w| !w.label.is_empty() && seen.insert(w.label.clone()));
    if !windows.iter().any(|w| w.label == "main") {
        windows.push(SavedWindow::fallback_main());
    }
    windows.sort_by_key(|w| {
        if w.label == "main" {
            (0usize, 0usize)
        } else if let Some(n) = w.label.strip_prefix("main-").and_then(|s| s.parse::<usize>().ok()) {
            (1, n)
        } else {
            (2, 0)
        }
    });
    windows
}

fn load_saved_windows(app: &AppHandle) -> Vec<SavedWindow> {
    let Some(path) = window_state_path(app) else {
        return Vec::new();
    };
    let Ok(text) = std::fs::read_to_string(path) else {
        return Vec::new();
    };
    let Ok(state) = serde_json::from_str::<serde_json::Value>(&text) else {
        return Vec::new();
    };
    if let Some(list) = state.get("windows").and_then(serde_json::Value::as_array) {
        let parsed: Vec<SavedWindow> = list
            .iter()
            .filter_map(|value| serde_json::from_value::<SavedWindow>(value.clone()).ok())
            .filter(|w| w.width.is_finite() && w.height.is_finite() && w.width > 0.0 && w.height > 0.0)
            .collect();
        if !parsed.is_empty() {
            return normalize_saved_windows(parsed);
        }
    }
    // Older state files only had the single main window's size/project.
    let width = state.get("width").and_then(serde_json::Value::as_f64);
    let height = state.get("height").and_then(serde_json::Value::as_f64);
    let gateway_url = state.get("gateway_url").and_then(serde_json::Value::as_str).map(str::to_string);
    let project_path = state.get("project_path").and_then(serde_json::Value::as_str).map(str::to_string);
    if width.is_none() && height.is_none() && gateway_url.is_none() && project_path.is_none() {
        return Vec::new();
    }
    vec![SavedWindow {
        label: "main".to_string(),
        width: width.unwrap_or(default_saved_width()),
        height: height.unwrap_or(default_saved_height()),
        x: None,
        y: None,
        gateway_url,
        project_path,
        dev_mode: false,
        focused: true,
    }]
}

/// Only restore a remembered position if a meaningful part of the window is
/// still on an attached monitor (e.g. not on a display that was unplugged).
fn visible_saved_position(
    app: &AppHandle,
    x: f64,
    y: f64,
    width: f64,
    height: f64,
) -> Option<(f64, f64)> {
    if !(x.is_finite() && y.is_finite()) || x.abs() > 50_000.0 || y.abs() > 50_000.0 {
        return None;
    }
    let Ok(monitors) = app.available_monitors() else {
        return Some((x, y));
    };
    if monitors.is_empty() {
        return Some((x, y));
    }
    for monitor in monitors {
        let scale = monitor.scale_factor();
        let mx = monitor.position().x as f64 / scale;
        let my = monitor.position().y as f64 / scale;
        let mw = monitor.size().width as f64 / scale;
        let mh = monitor.size().height as f64 / scale;
        let visible_w = (x + width).min(mx + mw) - x.max(mx);
        let visible_h = (y + height).min(my + mh) - y.max(my);
        if visible_w >= 120.0 && visible_h >= 60.0 {
            return Some((x, y));
        }
    }
    None
}

/// The project to reopen after a quit, scoped to the gateway that served it.
#[derive(Clone, Debug, PartialEq, Eq)]
struct SavedProject {
    gateway_url: String,
    path: String,
}

/// A project page is `/p/<id>/...`; query and fragment are kept so the exact
/// view (`?view=events`, split talk, ...) comes back too.
fn is_project_path(path: &str) -> bool {
    let path_only = path.split(['?', '#']).next().unwrap_or(path);
    let Some(rest) = path_only.strip_prefix("/p/") else {
        return false;
    };
    let mut parts = rest.split('/');
    let Some(id) = parts.next() else {
        return false;
    };
    if id.is_empty() || id == "." || id == ".." {
        return false;
    }
    if parts.any(|segment| segment == "." || segment == "..") {
        return false;
    }
    !path.chars().any(|c| c.is_control() || c == '\\')
}

fn project_path_from_url(url: &tauri::Url) -> Option<String> {
    let mut path = url.path().to_string();
    if let Some(query) = url.query() {
        path.push('?');
        path.push_str(query);
    }
    if let Some(fragment) = url.fragment() {
        path.push('#');
        path.push_str(fragment);
    }
    is_project_path(&path).then_some(path)
}

fn normalize_base(url: &str) -> &str {
    url.trim_end_matches('/')
}

/// The URL a fresh main window should open on after relaunch: the saved
/// project path when the gateway matches and the path is still a project
/// page, otherwise the base URL itself.
fn restored_project_url(
    base: &str,
    gateway_url: &str,
    saved: Option<&SavedProject>,
) -> String {
    let Some(saved) = saved else {
        return base.to_string();
    };
    if normalize_base(&saved.gateway_url) != normalize_base(gateway_url) {
        return base.to_string();
    }
    if !is_project_path(&saved.path) {
        return base.to_string();
    }
    let Ok(relative) = tauri::Url::parse(&format!("http://niq.invalid{}", saved.path)) else {
        return base.to_string();
    };
    if !is_project_path(relative.path()) {
        return base.to_string();
    }
    let Ok(mut target) = tauri::Url::parse(base) else {
        return base.to_string();
    };
    target.set_path(relative.path());
    target.set_query(relative.query());
    target.set_fragment(relative.fragment());
    target.to_string()
}

fn same_origin_str(url: &tauri::Url, base: &str) -> bool {
    tauri::Url::parse(base)
        .map(|base| same_origin(url, &base))
        .unwrap_or(false)
}

/// What the main window's current page says about the project to remember.
enum ProjectSnapshot {
    /// On a project page: remember it for the gateway serving it.
    Project { gateway_url: String, path: String },
    /// On the WebUI's root/control page: no project is open, so clear it.
    None,
    /// On the splash/manager or an unknown page: leave the saved value alone.
    Unknown,
}

fn project_snapshot(
    window: &WebviewWindow,
    gateway_url: Option<&str>,
    dev_mode: bool,
    base: Option<&str>,
) -> ProjectSnapshot {
    let Ok(current) = window.url() else {
        return ProjectSnapshot::Unknown;
    };
    if let Some(base) = base {
        if on_shell_page(window, base) {
            return ProjectSnapshot::Unknown;
        }
    }
    let Some(gateway_url) = gateway_url else {
        return ProjectSnapshot::Unknown;
    };
    let on_gateway = same_origin_str(&current, gateway_url);
    let on_dev = dev_mode && same_origin_str(&current, gateway::DEV_WEBUI_URL);
    if !on_gateway && !on_dev {
        return ProjectSnapshot::Unknown;
    }
    match project_path_from_url(&current) {
        Some(path) => ProjectSnapshot::Project {
            gateway_url: normalize_base(gateway_url).to_string(),
            path,
        },
        None => ProjectSnapshot::None,
    }
}

/// Persist every open window's logical geometry, project page and dev-mode at
/// quit (and when the main window is put away), so a relaunch reopens all of
/// them in their own places. Legacy top-level width/height/project fields for
/// the main window are kept for compatibility with older state readers.
fn save_window_state(app: &AppHandle) {
    let previous = load_saved_windows(app);
    let previous_by_label: HashMap<String, SavedWindow> = previous
        .into_iter()
        .map(|w| (w.label.clone(), w))
        .collect();

    let mut labels: Vec<String> = app.webview_windows().keys().cloned().collect();
    labels.sort_by_key(|label| {
        if label == "main" {
            (0usize, 0usize)
        } else if let Some(n) = label.strip_prefix("main-").and_then(|s| s.parse::<usize>().ok()) {
            (1, n)
        } else {
            (2, 0)
        }
    });

    let mut entries: Vec<SavedWindow> = Vec::new();
    for label in labels {
        let Some(window) = app.get_webview_window(&label) else {
            continue;
        };
        let prev = previous_by_label.get(&label);
        let special = window.is_maximized().unwrap_or(false) || window.is_fullscreen().unwrap_or(false);
        let size = if special {
            prev.map(|w| (w.width, w.height))
                .or(Some((default_saved_width(), default_saved_height())))
        } else {
            window
                .inner_size()
                .ok()
                .and_then(|size| {
                    let scale = window.scale_factor().unwrap_or(1.0);
                    let width = size.width as f64 / scale;
                    let height = size.height as f64 / scale;
                    (width >= 200.0 && height >= 150.0).then_some((width, height))
                })
                .or_else(|| prev.map(|w| (w.width, w.height)))
                .or(Some((default_saved_width(), default_saved_height())))
        };
        let (width, height) = size.unwrap_or((default_saved_width(), default_saved_height()));
        let position = if special {
            prev.and_then(|w| w.x.zip(w.y))
        } else {
            window.outer_position().ok().and_then(|pos| {
                let scale = window.scale_factor().unwrap_or(1.0);
                let x = pos.x as f64 / scale;
                let y = pos.y as f64 / scale;
                (x.is_finite() && y.is_finite()).then_some((x, y))
            }).or_else(|| prev.and_then(|w| w.x.zip(w.y)))
        };
        let (gateway_url, dev_mode, base) = with_window(app, &label, |st| {
            (st.gateway_url.clone(), st.dev_mode, st.base.clone())
        });
        let project = project_snapshot(&window, gateway_url.as_deref(), dev_mode, base.as_deref());
        let (saved_gateway, project_path) = match project {
            ProjectSnapshot::Project { gateway_url, path } => (Some(gateway_url), Some(path)),
            ProjectSnapshot::None => (None, None),
            ProjectSnapshot::Unknown => prev
                .map(|w| (w.gateway_url.clone(), w.project_path.clone()))
                .unwrap_or((None, None)),
        };
        entries.push(SavedWindow {
            label,
            width,
            height,
            x: position.map(|p| p.0),
            y: position.map(|p| p.1),
            gateway_url: saved_gateway,
            project_path,
            dev_mode,
            focused: window.is_focused().unwrap_or(false),
        });
    }
    // On the final Exit notification the webview map can already be empty;
    // never overwrite the last good state with an empty list.
    if entries.is_empty() {
        return;
    }
    let Some(path) = window_state_path(app) else {
        return;
    };
    let mut state = std::fs::read_to_string(&path)
        .ok()
        .and_then(|text| serde_json::from_str::<serde_json::Value>(&text).ok())
        .and_then(|value| value.as_object().cloned())
        .unwrap_or_default();
    let main = entries.iter().find(|w| w.label == "main").unwrap_or(&entries[0]);
    state.insert("width".into(), serde_json::json!(main.width));
    state.insert("height".into(), serde_json::json!(main.height));
    match (&main.gateway_url, &main.project_path) {
        (Some(gateway_url), Some(project_path)) => {
            state.insert("gateway_url".into(), serde_json::json!(gateway_url));
            state.insert("project_path".into(), serde_json::json!(project_path));
        }
        _ => {
            state.remove("gateway_url");
            state.remove("project_path");
        }
    }
    if let Ok(windows) = serde_json::to_value(&entries) {
        state.insert("windows".into(), windows);
    }
    if let Some(dir) = path.parent() {
        let _ = std::fs::create_dir_all(dir);
    }
    let _ = std::fs::write(path, serde_json::Value::Object(state).to_string());
}

// MARK: - macOS Dock menu

/// The Dock's right-click menu is an `NSApplicationDelegate` method
/// (`applicationDockMenu:`), which Tauri 2 / Tao does not expose. The app's
/// delegate is already installed by Tao, so the methods are added to that class
/// at runtime. The menu holds only "New Window": AppKit itself prepends the
/// app's open windows (with a checkmark on the active one) and appends the
/// standard Dock items, so adding another window list here would duplicate it.
#[cfg(target_os = "macos")]
mod dock_menu {
    use super::*;
    use objc2::ffi;
    use objc2::rc::Retained;
    use objc2::runtime::{AnyClass, AnyObject, Imp, Sel};
    use objc2::{MainThreadMarker, MainThreadOnly};
    use objc2_app_kit::{NSApplication, NSMenu, NSMenuItem};
    use objc2_foundation::NSString;
    use std::ffi::{c_void, CStr};
    use std::ptr;
    use std::sync::atomic::{AtomicPtr, Ordering};
    use std::sync::OnceLock;

    /// The menu returned by `applicationDockMenu:`, kept alive for the app's
    /// lifetime. Its items are cleared and rebuilt on every Dock menu request,
    /// so a language switch is reflected the next time the Dock asks.
    static DOCK_MENU: AtomicPtr<c_void> = AtomicPtr::new(ptr::null_mut());
    static APP_HANDLE: OnceLock<AppHandle> = OnceLock::new();

    const DOCK_MENU_SEL: &CStr = c"applicationDockMenu:";
    const NEW_WINDOW_SEL: &CStr = c"niqNewWindowFromDock:";

    fn ensure_menu(mtm: MainThreadMarker) -> *mut c_void {
        let existing = DOCK_MENU.load(Ordering::SeqCst);
        if !existing.is_null() {
            return existing;
        }
        let menu = NSMenu::initWithTitle(NSMenu::alloc(mtm), &NSString::from_str(""));
        menu.setAutoenablesItems(false);
        let raw = Retained::into_raw(menu) as *mut c_void;
        DOCK_MENU.store(raw, Ordering::SeqCst);
        raw
    }

    fn rebuild_menu(menu: &NSMenu, app: &AppHandle, mtm: MainThreadMarker, delegate: *mut AnyObject) {
        let lang = *app.state::<Shell>().language.lock().unwrap();
        let text = strings(lang);
        menu.removeAllItems();
        let Some(target): Option<&AnyObject> = (unsafe { delegate.as_ref() }) else {
            return;
        };
        let new_item = unsafe {
            NSMenuItem::initWithTitle_action_keyEquivalent(
                NSMenuItem::alloc(mtm),
                &NSString::from_str(text.new_window),
                Some(Sel::register(NEW_WINDOW_SEL)),
                &NSString::from_str(""),
            )
        };
        new_item.setEnabled(true);
        unsafe { new_item.setTarget(Some(target)) };
        menu.addItem(&new_item);
    }

    unsafe extern "C-unwind" fn application_dock_menu(
        this: *mut AnyObject,
        _cmd: Sel,
        _sender: *mut AnyObject,
    ) -> *mut c_void {
        let Some(mtm) = MainThreadMarker::new() else {
            return ptr::null_mut();
        };
        let raw = ensure_menu(mtm);
        if raw.is_null() || this.is_null() {
            return raw;
        }
        if let Some(app) = APP_HANDLE.get() {
            let menu: &NSMenu = unsafe { &*(raw as *const NSMenu) };
            rebuild_menu(menu, app, mtm, this);
        }
        raw
    }

    unsafe extern "C-unwind" fn new_window_from_dock(
        _this: *mut AnyObject,
        _cmd: Sel,
        _sender: *mut AnyObject,
    ) {
        if let Some(app) = APP_HANDLE.get() {
            handle_menu(app, "new-window");
        }
    }

    fn add_method(cls: &'static AnyClass, sel: Sel, func: Imp, types: &CStr) {
        if cls.instance_method(sel).is_some() {
            return;
        }
        let ok = unsafe {
            ffi::class_addMethod(
                cls as *const AnyClass as *mut AnyClass,
                sel,
                func,
                types.as_ptr(),
            )
        };
        if !ok.as_bool() {
            gateway::log(&format!("dock menu: could not add method {sel}"));
        }
    }

    fn delegate_ptr(mtm: MainThreadMarker) -> Option<*mut AnyObject> {
        let app = NSApplication::sharedApplication(mtm);
        let delegate = app.delegate()?;
        let obj: &AnyObject = delegate.as_ref();
        // NSApplication retains its delegate for the life of the process.
        Some(obj as *const AnyObject as *mut AnyObject)
    }

    pub fn install(app: &AppHandle) {
        let _ = APP_HANDLE.set(app.clone());
        let Some(mtm) = MainThreadMarker::new() else {
            gateway::log("dock menu: not on the main thread");
            return;
        };
        let Some(delegate) = delegate_ptr(mtm) else {
            gateway::log("dock menu: application has no delegate");
            return;
        };
        let cls = unsafe { &*delegate }.class();
        add_method(
            cls,
            Sel::register(DOCK_MENU_SEL),
            unsafe {
                std::mem::transmute::<
                    unsafe extern "C-unwind" fn(
                        *mut AnyObject,
                        Sel,
                        *mut AnyObject,
                    ) -> *mut c_void,
                    Imp,
                >(application_dock_menu)
            },
            c"@@:@",
        );
        add_method(
            cls,
            Sel::register(NEW_WINDOW_SEL),
            unsafe {
                std::mem::transmute::<
                    unsafe extern "C-unwind" fn(*mut AnyObject, Sel, *mut AnyObject),
                    Imp,
                >(new_window_from_dock)
            },
            c"v@:@",
        );
        refresh(app);
    }

    pub fn refresh(app: &AppHandle) {
        let Some(mtm) = MainThreadMarker::new() else {
            let handle = app.clone();
            let _ = app.run_on_main_thread(move || refresh(&handle));
            return;
        };
        let _ = ensure_menu(mtm);
    }
}

#[cfg(target_os = "macos")]
mod notifications;

fn main() {
    let app = tauri::Builder::default()
        // Replaces `window.Notification` with a system-backed shim at document
        // start (see the plugin's init script), which is how the WebUI's
        // browser-notification code path works unchanged inside the shell.
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_shell::init())
        .manage(Shell::default())
        .invoke_handler(tauri::generate_handler![
            ui_ready,
            retry_gateway,
            set_language,
            list_gateways,
            save_gateway,
            remove_gateway,
            use_gateway,
            close_gateway_manager,
            read_clipboard_paste,
            read_local_file,
            play_notification_sound,
            notify_show
        ])
        .setup(|app| {
            *app.state::<Shell>().language.lock().unwrap() = Lang::system();
            #[cfg(target_os = "macos")]
            {
                let handle = app.handle().clone();
                notifications::install(move |id| {
                    let script = format!(
                        "window.__niqDesktopNotificationClick && window.__niqDesktopNotificationClick({id:?})"
                    );
                    for window in handle.webview_windows().values() {
                        let _ = window.eval(&script);
                    }
                });
            }
            install_menu(app)?;
            #[cfg(target_os = "macos")]
            dock_menu::install(app.handle());
            let watch_app = app.handle().clone();
            std::thread::spawn(move || loop {
                std::thread::sleep(Duration::from_secs(2));
                refresh_menu(&watch_app);
            });
            // Reopen every window that was open at the last quit, each with
            // its own size, position, dev mode and project page. A missing or
            // older single-window state file falls back to a fresh main window.
            let saved = normalize_saved_windows(load_saved_windows(app.handle()));
            let mut restored: Vec<String> = Vec::new();
            let mut max_window_n = 0usize;
            for entry in &saved {
                match build_shell_window_with_saved(app.handle(), &entry.label, Some(entry)) {
                    Ok(_) => {
                        if let Some(n) = entry
                            .label
                            .strip_prefix("main-")
                            .and_then(|s| s.parse::<usize>().ok())
                        {
                            max_window_n = max_window_n.max(n);
                        }
                        with_window(app.handle(), &entry.label, |st| {
                            st.dev_mode = entry.dev_mode;
                            st.restore_project = match (&entry.gateway_url, &entry.project_path) {
                                (Some(gateway_url), Some(path))
                                    if !gateway_url.is_empty() && is_project_path(path) =>
                                {
                                    Some(SavedProject {
                                        gateway_url: gateway_url.clone(),
                                        path: path.clone(),
                                    })
                                }
                                _ => None,
                            };
                        });
                        restored.push(entry.label.clone());
                    }
                    Err(error) => gateway::log(&format!("restore window {}: {error}", entry.label)),
                }
            }
            if !restored.iter().any(|label| label == "main") {
                build_shell_window(app.handle(), "main")?;
                restored.insert(0, "main".to_string());
            }
            *app.state::<Shell>().next_window.lock().unwrap() = max_window_n;
            let focus_label = saved
                .iter()
                .find(|entry| entry.focused && restored.contains(&entry.label))
                .map(|entry| entry.label.clone())
                .or_else(|| restored.first().cloned());
            if let Some(label) = focus_label {
                // Dev mode is app-wide: normalize restored windows to the
                // focused window's saved choice before any of them boots.
                let dev = with_window(app.handle(), &label, |st| st.dev_mode);
                for restored_label in &restored {
                    with_window(app.handle(), restored_label, |st| st.dev_mode = dev);
                }
                *app.state::<Shell>().focused.lock().unwrap() = Some(label.clone());
                if let Some(window) = app.get_webview_window(&label) {
                    let _ = window.set_focus();
                }
                sync_dev_menu(app.handle());
            }
            install_tray(app)?;
            for label in restored {
                boot(app.handle().clone(), label);
            }
            Ok(())
        })
        .on_menu_event(|app, event| handle_menu(app, event.id().0.as_str()))
        // Closing the window hides it instead of destroying it. This is a gateway
        // client that lives in the menu bar: putting the window away should leave
        // the shell — and the WebUI's state — intact. Quitting stays explicit:
        // ⌘Q, or 退出 in the menu bar item.
        .on_window_event(|window, event| {
            match event {
                // The main window is put away, not destroyed: this is a gateway
                // client that lives in the menu bar, and hiding keeps the shell
                // (and the WebUI's state) intact. Extra windows are instances
                // the reader opened; closing one closes it.
                tauri::WindowEvent::CloseRequested { api, .. } if window.label() == "main" => {
                    api.prevent_close();
                    save_window_state(window.app_handle());
                    let _ = window.hide();
                }
                tauri::WindowEvent::CloseRequested { .. } => {}
                tauri::WindowEvent::Focused(true) => {
                    let app = window.app_handle();
                    *app.state::<Shell>().focused.lock().unwrap() = Some(window.label().to_string());
                    sync_dev_menu(app);
                }
                // AppKit resets the standard window buttons to their default
                // corner during a live move/resize; Tao only re-applies its
                // configured traffic-light inset on redraw/title/fullscreen
                // changes. Re-setting the (hidden) title calls Tao's set_title,
                // which re-applies the inset, keeping Tauri's own positioning
                // in sync throughout the drag without touching AppKit frames
                // ourselves.
                #[cfg(target_os = "macos")]
                tauri::WindowEvent::Moved(_) | tauri::WindowEvent::Resized(_) => {
                    if let Ok(title) = window.title() {
                        let _ = window.set_title(&title);
                    }
                }
                tauri::WindowEvent::Destroyed => forget_window(window.app_handle(), window.label()),
                _ => {}
            }
        })
        .build(tauri::generate_context!())
        .expect("error while running niq");

    app.run(|_app, _event| {
        // The last chance to record the window state: ⌘Q and the menu's quit
        // both end here.
        if matches!(
            _event,
            tauri::RunEvent::ExitRequested { .. } | tauri::RunEvent::Exit
        ) {
            save_window_state(_app);
        }
        // Clicking the Dock icon (or otherwise re-opening the app) with nothing
        // on screen brings the hidden window back. macOS only.
        #[cfg(target_os = "macos")]
        if let tauri::RunEvent::Reopen {
            has_visible_windows,
            ..
        } = _event
        {
            if !has_visible_windows {
                show_main(_app);
            }
        }
    });
}

#[cfg(test)]
mod plist_tests {
    // The macOS bundle's ATS exception lives in src-tauri/Info.plist, which
    // Tauri merges at build time. Guard the two keys the WebView actually needs:
    // deleting the file or dropping the WebContent key silently breaks every
    // remote HTTP gateway.
    #[test]
    fn remote_http_is_allowed_in_web_content() {
        let plist = include_str!("../Info.plist");
        assert!(plist.contains("<key>NSAppTransportSecurity</key>"));
        assert!(plist.contains("<key>NSAllowsArbitraryLoadsInWebContent</key>"));
    }
}

#[cfg(test)]
mod webui_tests {
    use super::*;

    #[test]
    fn switching_origin_keeps_the_project_page() {
        let current =
            tauri::Url::parse("http://127.0.0.1:9527/p/demo/?x=1#chat").unwrap();
        assert_eq!(
            switched_webui_url(Some(&current), gateway::DEFAULT_URL, gateway::DEV_WEBUI_URL),
            "http://localhost:5173/p/demo/?x=1#chat"
        );
        let on_dev = tauri::Url::parse("http://localhost:5173/p/demo/?x=1#chat").unwrap();
        assert_eq!(
            switched_webui_url(Some(&on_dev), gateway::DEV_WEBUI_URL, gateway::DEFAULT_URL),
            "http://127.0.0.1:9527/p/demo/?x=1#chat"
        );
    }

    #[test]
    fn switching_from_the_splash_starts_at_the_new_root() {
        let splash = tauri::Url::parse("tauri://localhost/index.html").unwrap();
        assert_eq!(
            switched_webui_url(Some(&splash), gateway::DEFAULT_URL, gateway::DEV_WEBUI_URL),
            "http://localhost:5173/"
        );
    }

    #[test]
    fn window_title_has_no_app_name_prefix() {
        assert_eq!(page_window_title("niq · test"), "test");
        assert_eq!(page_window_title("test"), "test");
        assert_eq!(page_window_title("niq"), "niq");
        assert_eq!(page_window_title("niq · "), "niq");
        assert_eq!(page_window_title("  "), "niq");
        // Only the exact prefix is removed, not a project named "niq".
        assert_eq!(page_window_title("niq · niq-dev"), "niq-dev");
    }

    #[test]
    fn project_paths_only_match_project_pages() {
        let url = tauri::Url::parse("http://127.0.0.1:9527/p/demo/?view=events#x").unwrap();
        assert_eq!(
            project_path_from_url(&url).as_deref(),
            Some("/p/demo/?view=events#x")
        );
        let root = tauri::Url::parse("http://127.0.0.1:9527/").unwrap();
        assert_eq!(project_path_from_url(&root), None);
        assert!(!is_project_path("/p/"));
        assert!(!is_project_path("/p/../x"));
        assert!(!is_project_path("/p/demo/../x"));
        assert!(!is_project_path("/projects/x"));
        assert!(is_project_path("/p/demo/"));
    }

    #[test]
    fn restoring_a_project_requires_the_same_gateway() {
        let saved = SavedProject {
            gateway_url: "http://127.0.0.1:9527/".into(),
            path: "/p/demo/?view=events".into(),
        };
        assert_eq!(
            restored_project_url(
                "http://127.0.0.1:9527",
                "http://127.0.0.1:9527",
                Some(&saved)
            ),
            "http://127.0.0.1:9527/p/demo/?view=events"
        );
        // Development mode changes the page origin but not the gateway the
        // project belongs to.
        assert_eq!(
            restored_project_url(
                "http://localhost:5173",
                "http://127.0.0.1:9527",
                Some(&saved)
            ),
            "http://localhost:5173/p/demo/?view=events"
        );
        // A different active gateway starts at its own root.
        assert_eq!(
            restored_project_url(
                "http://127.0.0.1:9999",
                "http://127.0.0.1:9999",
                Some(&saved)
            ),
            "http://127.0.0.1:9999"
        );
        assert_eq!(
            restored_project_url("http://127.0.0.1:9527", "http://127.0.0.1:9527", None),
            "http://127.0.0.1:9527"
        );
        // Project ids are already percent-encoded in the URL; keep them that
        // way instead of encoding the percent signs a second time.
        let encoded = SavedProject {
            gateway_url: "http://127.0.0.1:9527".into(),
            path: "/p/%E4%B8%AD/?view=events".into(),
        };
        assert_eq!(
            restored_project_url(
                "http://127.0.0.1:9527",
                "http://127.0.0.1:9527",
                Some(&encoded)
            ),
            "http://127.0.0.1:9527/p/%E4%B8%AD/?view=events"
        );
    }
}
