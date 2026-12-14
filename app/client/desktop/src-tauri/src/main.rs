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

use std::sync::{Arc, Mutex};
use std::time::Duration;
use tauri::menu::{AboutMetadata, CheckMenuItem, Menu, MenuItem, PredefinedMenuItem, Submenu};
use tauri::{AppHandle, Manager};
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

/// Keeps the menu bar item alive: dropping a `TrayIcon` removes it.
struct Tray(#[allow(dead_code)] tauri::tray::TrayIcon);

/// Last gateway-file signature the native menu was built from. The menu is
/// rebuilt when it changes, so entries added by `niq gateway add` in a
/// terminal appear here without restarting the shell.
#[derive(Default)]
struct MenuSignature(Mutex<String>);

/// Handshake state between the splash page and the gateway boot.
///
/// The window is created before the gateway answers, so it shows a local splash
/// (`ui/index.html`). The splash calls `ui_ready`; the boot thread fills in
/// either the URL or an error; `flush` performs the navigation when both sides
/// are ready, whichever finishes last.
#[derive(Default)]
struct Shell {
    url: Mutex<Option<String>>,
    token: Mutex<Option<String>>,
    error: Mutex<Option<String>>,
    ui_ready: Mutex<bool>,
    /// Where the bundled splash lives (`tauri://localhost/index.html` or wry's
    /// http scheme). Remembered so the manager can come back to it.
    base: Mutex<Option<String>>,
    /// Remote gateway origins that already received a runtime capability. Tauri
    /// only lets a remote page use plugin APIs (the notification shim) when a
    /// capability names its origin. Shared with the window's navigation
    /// handler, which treats exactly these origins as "inside the app".
    granted: Arc<Mutex<Vec<String>>>,
}

/// Grant the gateway's own origin the notification capability. The WebUI's
/// approval bell goes through `window.Notification`, which the notification
/// plugin turns into an IPC call; a remote page has no capabilities unless one
/// names it, so without this a remote gateway would render but its
/// notifications would fail. Only `notification:default` is granted — app
/// commands stay unreachable from a remote origin.
fn allow_gateway_origin(app: &AppHandle, url: &str) {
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
        if granted.contains(&origin) {
            return;
        }
        granted.push(origin.clone());
    }
    let identifier = format!(
        "gateway-{}",
        origin.replace(|c: char| !c.is_ascii_alphanumeric(), "-")
    );
    let capability = tauri::ipc::CapabilityBuilder::new(identifier)
        .local(false)
        .window("main")
        .remote(origin.clone())
        .permission("notification:default");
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

fn flush(app: &AppHandle) {
    let state = app.state::<Shell>();
    if !*state.ui_ready.lock().unwrap() {
        return;
    }
    let Some(window) = app.get_webview_window("main") else {
        return;
    };
    // Take copies out of the guards first: keeping the guard alive inside the
    // `if let` would outlive `state` at the end of the function.
    let error = state.error.lock().unwrap().clone();
    if let Some(error) = error {
        // `window.niqFailed` is defined by the splash page.
        let _ = window.eval(&format!("window.niqFailed({error:?})"));
        return;
    }
    let url = state.url.lock().unwrap().clone();
    let token = state.token.lock().unwrap().clone();
    if let Some(url) = url {
        match token {
            Some(token) => set_gateway_cookie(&window, &url, &token),
            None => clear_gateway_cookie(&window, &url),
        }
        let _ = window.eval(&format!("window.location.replace({url:?})"));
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

fn boot(app: AppHandle) {
    {
        let state = app.state::<Shell>();
        *state.error.lock().unwrap() = None;
        *state.url.lock().unwrap() = None;
        *state.token.lock().unwrap() = None;
    }
    std::thread::spawn(move || {
        let sidecar_app = app.clone();
        let result = gateway::ensure_running(move || spawn_sidecar(&sidecar_app));
        {
            let state = app.state::<Shell>();
            match result {
                Ok(live) => {
                    allow_gateway_origin(&app, &live.url);
                    *state.url.lock().unwrap() = Some(live.url);
                    *state.token.lock().unwrap() = live.token;
                }
                Err(error) => *state.error.lock().unwrap() = Some(error),
            }
        }
        // Navigation and the cookie that carries the token both belong on the
        // main thread, in this order.
        let handle = app.clone();
        let _ = app.run_on_main_thread(move || flush(&handle));
    });
}

// MARK: - Commands used by the splash page

#[tauri::command]
fn ui_ready(app: AppHandle) {
    *app.state::<Shell>().ui_ready.lock().unwrap() = true;
    flush(&app);
}

#[tauri::command]
fn retry_gateway(app: AppHandle) {
    boot(app);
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
fn clipboard_paste() -> Result<ClipboardPaste, String> {
    use base64::Engine as _;
    let encode = |bytes: Vec<u8>| base64::engine::general_purpose::STANDARD.encode(bytes);

    let mut clipboard = arboard::Clipboard::new().map_err(|error| error.to_string())?;
    let mut files = Vec::new();

    // A copied file (Finder / Explorer / a file manager) comes first: it is what
    // the user meant, and its bytes are already in the file's own format.
    if let Ok(paths) = clipboard.get().file_list() {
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
    }

    // Otherwise a picture on the pasteboard (a screenshot) arrives as raw
    // pixels; PNG is what the composer inlines.
    if files.is_empty() {
        if let Ok(image) = clipboard.get().image() {
            if let Some(rgba) = image::RgbaImage::from_raw(
                image.width as u32,
                image.height as u32,
                image.bytes.into_owned(),
            ) {
                let mut png = std::io::Cursor::new(Vec::new());
                if rgba.write_to(&mut png, image::ImageFormat::Png).is_ok() {
                    files.push(ClipboardFile {
                        name: "pasted.png".to_string(),
                        mime: "image/png".to_string(),
                        data: encode(png.into_inner()),
                    });
                }
            }
        }
    }

    // Text only when there is nothing else: a paste that carries a file is not
    // also a text paste.
    let text = if files.is_empty() {
        clipboard.get().text().ok()
    } else {
        None
    };
    Ok(ClipboardPaste { text, files })
}

#[tauri::command]
async fn read_clipboard_paste() -> Result<ClipboardPaste, String> {
    // Decoding and re-encoding a full-screen screenshot takes hundreds of
    // milliseconds; keep it off the UI thread.
    tauri::async_runtime::spawn_blocking(clipboard_paste)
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
        *app.state::<Shell>().ui_ready.lock().unwrap() = true;
        refresh_menu(&app);
        boot(app);
    }
    Ok(())
}

#[tauri::command]
fn remove_gateway(app: AppHandle, id: String) -> Result<(), String> {
    let was_active = gateway::active_gateway_id() == id;
    gateway::remove_gateway(&id)?;
    refresh_menu(&app);
    // Removing the entry that was in use must not leave the window on it; the
    // removal cleared `active`, so boot returns to the built-in local gateway.
    if was_active {
        *app.state::<Shell>().ui_ready.lock().unwrap() = true;
        boot(app);
    }
    Ok(())
}

/// Switch to an entry from the manager without retyping it.
#[tauri::command]
fn use_gateway(app: AppHandle, id: String) -> Result<(), String> {
    gateway::set_active(&id)?;
    *app.state::<Shell>().ui_ready.lock().unwrap() = true;
    refresh_menu(&app);
    boot(app);
    Ok(())
}

/// Leave the manager and go back to the gateway the shell was showing.
#[tauri::command]
fn close_gateway_manager(app: AppHandle) {
    navigate_to_splash(&app);
}

// MARK: - Menu

fn build_menu(app: &impl tauri::Manager<tauri::Wry>) -> tauri::Result<Menu<tauri::Wry>> {
    let reload = MenuItem::with_id(app, "reload", "重新加载", true, Some("CmdOrCtrl+R"))?;
    let open = MenuItem::with_id(app, "open", "在浏览器中打开", true, None::<&str>)?;
    let manage = MenuItem::with_id(app, "gateways", "添加或管理网关…", true, None::<&str>)?;
    let stop = MenuItem::with_id(app, "stop", "停止网关", true, None::<&str>)?;
    let quit = PredefinedMenuItem::quit(app, Some("退出 niq"))?;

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
        Some("关于 niq"),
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
        vec![&about, &github, &about_sep];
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
    let undo = PredefinedMenuItem::undo(app, Some("撤销"))?;
    let redo = PredefinedMenuItem::redo(app, Some("重做"))?;
    let cut = PredefinedMenuItem::cut(app, Some("剪切"))?;
    let copy = PredefinedMenuItem::copy(app, Some("复制"))?;
    let paste = PredefinedMenuItem::paste(app, Some("粘贴"))?;
    let select_all = PredefinedMenuItem::select_all(app, Some("全选"))?;
    let edit_sep_a = PredefinedMenuItem::separator(app)?;
    let edit_sep_b = PredefinedMenuItem::separator(app)?;

    let edit = Submenu::with_items(
        app,
        "编辑",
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
    let view = Submenu::with_items(app, "视图", true, &[&reload, &open])?;
    let gateway_menu = Submenu::with_items(app, "网关", true, &gateway_rows)?;
    let app_menu = Submenu::with_items(app, "niq", true, &app_rows)?;
    Menu::with_items(app, &[&app_menu, &edit, &view, &gateway_menu])
}

fn install_menu(app: &tauri::App) -> tauri::Result<()> {
    app.manage(MenuSignature(Mutex::new(gateway::gateway_signature())));
    app.set_menu(build_menu(app)?)?;
    Ok(())
}

/// Rebuild the native menu if gateways.json changed since the last build.
fn refresh_menu(app: &AppHandle) {
    let signature = gateway::gateway_signature();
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
fn install_tray(app: &tauri::App) -> tauri::Result<()> {
    let show = MenuItem::with_id(app, "tray-show", "显示窗口", true, None::<&str>)?;
    let gateways = MenuItem::with_id(app, "tray-gateways", "网关…", true, None::<&str>)?;
    let reload = MenuItem::with_id(app, "tray-reload", "重新加载", true, None::<&str>)?;
    let open = MenuItem::with_id(app, "tray-open", "在浏览器中打开", true, None::<&str>)?;
    let stop = MenuItem::with_id(app, "tray-stop", "停止网关", true, None::<&str>)?;
    let quit = PredefinedMenuItem::quit(app, Some("退出 niq"))?;
    let menu = Menu::with_items(app, &[&show, &gateways, &reload, &open, &stop, &quit])?;

    let tray = tauri::tray::TrayIconBuilder::with_id("main")
        .icon_templated(
            tauri::image::Image::from_bytes(include_bytes!("../icons/tray.png"))
                .expect("bundled tray icon is a valid image"),
        )
        .tooltip("niq")
        .menu(&menu)
        .show_menu_on_left_click(true)
        .on_menu_event(|app, event| handle_menu(app, event.id().0.as_str()))
        .build(app)?;
    app.manage(Tray(tray));
    Ok(())
}

/// Menu actions live here once: the app menu and the menu bar item share them,
/// with a `tray-` prefix telling the two apart.
fn handle_menu(app: &AppHandle, id: &str) {
    match id {
        "show" | "tray-show" => show_main(app),
        "github" => open_external(GITHUB_URL),
        "gateways" => open_gateway_manager(app),
        "tray-gateways" => {
            show_main(app);
            open_gateway_manager(app);
        }
        "reload" | "tray-reload" => {
            if let Some(window) = app.get_webview_window("main") {
                let _ = window.eval("window.location.reload()");
            }
        }
        "open" | "tray-open" => {
            let url = app.state::<Shell>().url.lock().unwrap().clone();
            if let Some(url) = url {
                open_external(&url);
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
            *app.state::<Shell>().ui_ready.lock().unwrap() = true;
            refresh_menu(app);
            boot(app.clone());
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
fn open_gateway_manager(app: &AppHandle) {
    let base = app.state::<Shell>().base.lock().unwrap().clone();
    let Some(base) = base else { return };
    let Ok(url) = tauri::Url::parse(&format!("{base}#gateways")) else {
        return;
    };
    *app.state::<Shell>().ui_ready.lock().unwrap() = false;
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.navigate(url);
        let _ = window.show();
        let _ = window.set_focus();
    }
}

/// Go back to the splash without a fragment; the page calls `ui_ready`, which
/// flushes the remembered gateway URL back into the window.
fn navigate_to_splash(app: &AppHandle) {
    let base = app.state::<Shell>().base.lock().unwrap().clone();
    let Some(base) = base else { return };
    let Ok(url) = tauri::Url::parse(&base) else {
        return;
    };
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.navigate(url);
    }
}

/// Bring the window back. After a close it is hidden rather than destroyed, so
/// this reuses the same webview — and the WebUI keeps its state.
fn show_main(app: &AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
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

// ── Window size persistence ──
//
// The shell reopens at the size the user left it. The file lives in the app's
// config directory; a missing or unreadable file simply means "use the
// default", so a damaged state can never keep the app from starting.

fn window_state_path(app: &AppHandle) -> Option<std::path::PathBuf> {
    app.path()
        .app_config_dir()
        .ok()
        .map(|dir| dir.join("window.json"))
}

/// The size to open with: the last one saved, capped to the current display so
/// a window sized on a large monitor does not open off a smaller one.
fn load_window_size(app: &AppHandle) -> Option<(f64, f64)> {
    let text = std::fs::read_to_string(window_state_path(app)?).ok()?;
    let state: serde_json::Value = serde_json::from_str(&text).ok()?;
    let mut width = state.get("width")?.as_f64()?;
    let mut height = state.get("height")?.as_f64()?;
    if !(width.is_finite() && height.is_finite()) || width < 200.0 || height < 150.0 {
        return None;
    }
    if let Ok(Some(monitor)) = app.primary_monitor() {
        let scale = monitor.scale_factor();
        let max_width = monitor.size().width as f64 / scale * 0.95;
        let max_height = monitor.size().height as f64 / scale * 0.95;
        width = width.min(max_width);
        height = height.min(max_height);
    }
    Some((width.max(900.0), height.max(600.0)))
}

/// Persist the window's current logical size. Called when the window is put
/// away and on exit: those are the two moments the size is final.
fn save_window_size(app: &AppHandle) {
    let Some(window) = app.get_webview_window("main") else {
        return;
    };
    // A maximized or fullscreen window's size says nothing about the size the
    // reader chose; keep the last normal one.
    if window.is_maximized().unwrap_or(false) || window.is_fullscreen().unwrap_or(false) {
        return;
    }
    let Ok(size) = window.inner_size() else {
        return;
    };
    let scale = window.scale_factor().unwrap_or(1.0);
    let width = size.width as f64 / scale;
    let height = size.height as f64 / scale;
    if width < 200.0 || height < 150.0 {
        return;
    }
    let Some(path) = window_state_path(app) else {
        return;
    };
    if let Some(dir) = path.parent() {
        let _ = std::fs::create_dir_all(dir);
    }
    let state = serde_json::json!({ "width": width, "height": height });
    let _ = std::fs::write(path, state.to_string());
}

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
            list_gateways,
            save_gateway,
            remove_gateway,
            use_gateway,
            close_gateway_manager,
            read_clipboard_paste
        ])
        .setup(|app| {
            install_menu(app)?;
            let watch_app = app.handle().clone();
            std::thread::spawn(move || loop {
                std::thread::sleep(Duration::from_secs(2));
                refresh_menu(&watch_app);
            });
            // The window is built here, not in tauri.conf.json, so it can carry
            // the notification-click script (see NOTIFICATION_CLICKS) and reopen
            // at the size it was left at.
            let (width, height) = load_window_size(app.handle()).unwrap_or((1280.0, 820.0));
            // The origins the navigation handler treats as "inside the app":
            // the gateway's own origin, as recorded when it was granted its
            // capability (see allow_gateway_origin). The shell's local pages
            // are recognized by their tauri origin separately.
            let app_origins = app.state::<Shell>().granted.clone();
            let window = tauri::WebviewWindowBuilder::new(
                app,
                "main",
                tauri::WebviewUrl::App("index.html".into()),
            )
            .title("")
            .inner_size(width, height)
            .min_inner_size(900.0, 600.0)
            .center()
            // A link in a reply must not turn the client into a browser: any
            // navigation outside the app's own pages is handed to the system
            // browser and the webview stays where it is. Same-origin links (the
            // SPA's own routes) and the shell's splash/manager pages navigate
            // normally.
            .on_navigation(move |url| {
                if url.scheme() == "tauri" || url.host_str() == Some("tauri.localhost") {
                    return true;
                }
                let origin = url.origin().ascii_serialization();
                if app_origins.lock().unwrap().iter().any(|o| *o == origin) {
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
            // Links that ask for a new window (target=_blank, window.open)
            // take the same road: hand the URL to the system browser instead of
            // spawning a second webview.
            .on_new_window(|url, _features| {
                if matches!(url.scheme(), "http" | "https" | "mailto" | "tel") {
                    open_external(url.as_str());
                }
                tauri::webview::NewWindowResponse::Deny
            })
            // Let the webview own drag and drop: Tauri's own handler swallows
            // HTML5 drags (element reordering in the sidebar), and the WebUI
            // already implements file drop itself with DOM events, so nothing
            // is lost by turning the shell's handler off.
            .disable_drag_drop_handler()
            .initialization_script(NOTIFICATION_CLICKS)
            .initialization_script(HISTORY_SHORTCUTS)
            .build()?;
            // The manager page navigates back here later; remember the exact
            // app origin (tauri://localhost or wry's http variant).
            *app.state::<Shell>().base.lock().unwrap() =
                window.url().ok().map(|url| url.to_string());
            install_tray(app)?;
            boot(app.handle().clone());
            Ok(())
        })
        .on_menu_event(|app, event| handle_menu(app, event.id().0.as_str()))
        // Closing the window hides it instead of destroying it. This is a gateway
        // client that lives in the menu bar: putting the window away should leave
        // the shell — and the WebUI's state — intact. Quitting stays explicit:
        // ⌘Q, or 退出 in the menu bar item.
        .on_window_event(|window, event| {
            if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                save_window_size(window.app_handle());
                let _ = window.hide();
            }
        })
        .build(tauri::generate_context!())
        .expect("error while running niq");

    app.run(|_app, _event| {
        // The last chance to record the window size: ⌘Q and the menu's quit
        // both end here.
        if matches!(
            _event,
            tauri::RunEvent::ExitRequested { .. } | tauri::RunEvent::Exit
        ) {
            save_window_size(_app);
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
