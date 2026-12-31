//! Finding, starting and probing the niq gateway.
//!
//! A client never implements the protocol: it launches the `niq` CLI (which owns
//! the control plane) and then talks to the gateway over HTTP. The bundled
//! `niq` is spawned as a Tauri **sidecar** (see `main.rs`); this module only
//! needs to answer "where is the gateway, and is it up?" — with nothing but the
//! standard library.

use std::io::{Read, Write};
use std::net::{TcpStream, ToSocketAddrs};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, Instant};

/// The gateway's remembered default address (`~/.niq/gateway/inbound/config.json`).
pub const DEFAULT_URL: &str = "http://127.0.0.1:9527";

/// The local Vite dev server the shell's 开发模式 switches to.
pub const DEV_WEBUI_URL: &str = "http://localhost:5173";

pub fn log(message: &str) {
    eprintln!("[niq-desktop] {message}");
}

/// The user-level niq root (`NIQ_HOME`, else `~/.niq`).
fn niq_root() -> Option<PathBuf> {
    match std::env::var("NIQ_HOME") {
        Ok(home) if !home.trim().is_empty() => Some(PathBuf::from(home)),
        _ => Some(PathBuf::from(std::env::var("HOME").ok()?).join(".niq")),
    }
}

/// The shared gateway list (`<root>/gateway/outbound/gateways.json`).
fn gateways_path() -> Option<PathBuf> {
    Some(niq_root()?.join("gateway").join("outbound").join("gateways.json"))
}

// MARK: - The CLI on this machine

fn is_executable(path: &Path) -> bool {
    let Ok(meta) = std::fs::metadata(path) else {
        return false;
    };
    if !meta.is_file() {
        return false;
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        meta.permissions().mode() & 0o111 != 0
    }
    #[cfg(not(unix))]
    {
        true
    }
}

/// A `niq` CLI installed on this machine (not the bundled sidecar):
/// `NIQ_BIN`, then `PATH`, then the usual install prefixes.
///
/// The sidecar is the normal path; this exists so a developer build works
/// against a CLI that is already installed, and so `niq stop` can be issued
/// when the sidecar never started.
pub fn installed_binary() -> Option<PathBuf> {
    if let Ok(value) = std::env::var("NIQ_BIN") {
        let path = PathBuf::from(value);
        if is_executable(&path) {
            return Some(path);
        }
        log(&format!("NIQ_BIN={} is not executable", path.display()));
    }

    if let Some(paths) = std::env::var_os("PATH") {
        for dir in std::env::split_paths(&paths) {
            for name in ["niq", "niq.exe"] {
                let candidate = dir.join(name);
                if is_executable(&candidate) {
                    return Some(candidate);
                }
            }
        }
    }

    for fallback in [
        "/opt/homebrew/bin/niq",
        "/usr/local/bin/niq",
        "/usr/bin/niq",
    ] {
        let candidate = PathBuf::from(fallback);
        if is_executable(&candidate) {
            return Some(candidate);
        }
    }
    None
}

// MARK: - Probing

fn parse_authority(url: &str) -> Option<(String, u16)> {
    let rest = url.strip_prefix("http://")?;
    let authority = rest.split('/').next()?;
    if authority.is_empty() {
        return None;
    }
    match authority.rsplit_once(':') {
        Some((host, port)) => Some((host.to_string(), port.parse().ok()?)),
        None => Some((authority.to_string(), 80)),
    }
}

/// A minimal HTTP GET: is `path` answering 200 at `url`? Reads only the status
/// line, so it is cheap enough to poll twice a second while the gateway boots.
pub fn request_ok(url: &str, path: &str) -> bool {
    matches!(request_status(url, path, None), Some(200))
}

/// GET `path` and return the status code, optionally presenting an
/// `Authorization` header value. Only plain HTTP is attempted: a `https://`
/// gateway is checked by connecting its TCP port instead (the webview owns TLS,
/// this module has no TLS client).
fn request_status(url: &str, path: &str, auth: Option<&str>) -> Option<u16> {
    let (host, port) = parse_authority(url)?;
    let mut addrs = (host.as_str(), port).to_socket_addrs().ok()?;
    let addr = addrs.next()?;
    let mut stream = TcpStream::connect_timeout(&addr, Duration::from_millis(500)).ok()?;
    let _ = stream.set_read_timeout(Some(Duration::from_millis(1200)));
    let mut request = format!(
        "GET {path} HTTP/1.1\r\nHost: {host}:{port}\r\nConnection: close\r\nAccept: */*\r\n"
    );
    if let Some(auth) = auth {
        request.push_str(&format!("Authorization: {auth}\r\n"));
    }
    request.push_str("\r\n");
    if stream.write_all(request.as_bytes()).is_err() {
        return None;
    }
    let mut buffer = [0u8; 32];
    let n = stream.read(&mut buffer).ok()?;
    if n == 0 {
        return None;
    }
    let head = String::from_utf8_lossy(&buffer[..n]);
    let mut parts = head.split_whitespace();
    let _version = parts.next()?;
    parts.next()?.parse().ok()
}

/// Can a webview reach `url`? Loopback gateways are probed over HTTP (and must
/// answer the API); a TLS gateway is only checked at the TCP level, because a
/// successful HTTPS response cannot be verified with the standard library.
fn reachable(url: &str, auth: Option<&str>) -> Option<u16> {
    if url.starts_with("https://") {
        let (host, port) = parse_authority_with(url, "https://")?;
        let mut addrs = (host.as_str(), port).to_socket_addrs().ok()?;
        let addr = addrs.next()?;
        TcpStream::connect_timeout(&addr, Duration::from_millis(800)).ok()?;
        return Some(200);
    }
    request_status(url, "/api/projects", auth)
}

/// Unpadded standard base64, for the probe's Basic-auth header. Avoids pulling
/// a whole encoding crate into a module that is otherwise std-only.
fn base64(input: &[u8]) -> String {
    const TABLE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::with_capacity(input.len().div_ceil(3) * 4);
    for chunk in input.chunks(3) {
        let b = [
            chunk[0],
            *chunk.get(1).unwrap_or(&0),
            *chunk.get(2).unwrap_or(&0),
        ];
        let n = ((b[0] as u32) << 16) | ((b[1] as u32) << 8) | b[2] as u32;
        out.push(TABLE[(n >> 18) as usize & 63] as char);
        out.push(TABLE[(n >> 12) as usize & 63] as char);
        if chunk.len() > 1 {
            out.push(TABLE[(n >> 6) as usize & 63] as char);
        }
        if chunk.len() > 2 {
            out.push(TABLE[n as usize & 63] as char);
        }
    }
    out
}

fn parse_authority_with(url: &str, prefix: &str) -> Option<(String, u16)> {
    let rest = url.strip_prefix(prefix)?;
    let authority = rest.split('/').next()?;
    if authority.is_empty() {
        return None;
    }
    match authority.rsplit_once(':') {
        Some((host, port)) => Some((
            host.trim_matches(['[', ']']).to_string(),
            port.parse().ok()?,
        )),
        None => Some((
            authority.to_string(),
            if prefix == "https://" { 443 } else { 80 },
        )),
    }
}

/// The address the CLI recorded in `<niq root>/gateway/inbound/runtime.json`
/// (`{"pid","addr","bound","started"}`), without needing a binary to run.
pub fn shell_record_url() -> Option<String> {
    let root = niq_root()?;
    let text = std::fs::read_to_string(
        root.join("gateway").join("inbound").join("runtime.json"),
    )
    .ok()?;
    let value: serde_json::Value = serde_json::from_str(&text).ok()?;
    let bound = value.get("bound")?.as_str()?;
    // "127.0.0.1:9527" | "[::]:9527" | ":9527" → the port (loopback only).
    let port = bound.rsplit_once(':')?.1;
    if port.is_empty() {
        return None;
    }
    Some(format!("http://127.0.0.1:{port}"))
}

/// `niq status --json` → `gateway.url`.
pub fn status_url(bin: &Path) -> Option<String> {
    let output = Command::new(bin).args(["status", "--json"]).output().ok()?;
    if !output.status.success() {
        return None;
    }
    let value: serde_json::Value = serde_json::from_slice(&output.stdout).ok()?;
    let url = value.get("gateway")?.get("url")?.as_str()?;
    Some(url.trim_end_matches('/').to_string())
}

/// The active gateway id (empty = built-in local), for the menu's checkmark.
pub fn active_gateway_id() -> String {
    gateways_file()
        .and_then(|file| {
            file.get("active")
                .and_then(|v| v.as_str())
                .map(str::to_string)
        })
        .unwrap_or_default()
}

/// A cheap signature of the gateway file: its raw contents. The native menu is
/// rebuilt when this changes, so entries added in another client show up here
/// without restarting the shell.
pub fn gateway_signature() -> String {
    gateways_path()
        .and_then(|path| std::fs::read_to_string(path).ok())
        .unwrap_or_default()
}

/// The parsed gateway list, or None when it is missing or unreadable.
fn gateways_file() -> Option<serde_json::Value> {
    gateways_file_at(&gateways_path()?)
}

fn gateways_file_at(path: &Path) -> Option<serde_json::Value> {
    let text = std::fs::read_to_string(path).ok()?;
    serde_json::from_str(&text).ok()
}

/// Read the list for a write; a missing file is an empty list, a malformed one
/// is an error (do not clobber credentials silently).
fn gateways_for_write() -> Result<serde_json::Value, String> {
    let path = gateways_path().ok_or_else(|| "HOME is not set".to_string())?;
    match std::fs::read_to_string(&path) {
        Ok(text) => serde_json::from_str(&text).map_err(|e| format!("parse gateways.json: {e}")),
        Err(_) => Ok(serde_json::json!({ "entries": [] })),
    }
}

/// One listed gateway, for the management page. `auth` is the method only —
/// never the secret.
#[derive(serde::Serialize)]
pub struct GatewayRow {
    pub id: String,
    pub url: String,
    pub auth: String,
}

/// The user-level gateways (the built-in local one is not an entry). Existing
/// order is preserved: it is the order the menu and the manager show.
pub fn gateway_rows() -> Vec<GatewayRow> {
    let Some(entries) = gateways_file().and_then(|file| file.get("entries").cloned()) else {
        return Vec::new();
    };
    entries
        .as_array()
        .map(|entries| {
            entries
                .iter()
                .filter_map(|e| {
                    let id = e.get("id")?.as_str()?.to_string();
                    let url = e
                        .get("url")
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string();
                    let auth = e.get("auth").cloned().unwrap_or(serde_json::json!({}));
                    let method = if !auth
                        .get("token")
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .is_empty()
                    {
                        "token"
                    } else if !auth
                        .get("user")
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .is_empty()
                        || !auth
                            .get("pass")
                            .and_then(|v| v.as_str())
                            .unwrap_or("")
                            .is_empty()
                    {
                        "basic"
                    } else {
                        "none"
                    };
                    Some(GatewayRow {
                        id,
                        url,
                        auth: method.to_string(),
                    })
                })
                .collect()
        })
        .unwrap_or_default()
}

/// Credentials of one entry, as found in gateways.json. Only used to probe and,
/// for a token, to hand the webview its cookie; secrets never leave this module
/// otherwise.
#[derive(Default, Clone)]
struct EntryAuth {
    token: Option<String>,
    user: Option<String>,
    pass: Option<String>,
}

impl EntryAuth {
    fn header(&self) -> Option<String> {
        if let Some(token) = &self.token {
            return Some(format!("Bearer {token}"));
        }
        match (&self.user, &self.pass) {
            (Some(user), Some(pass)) if !user.is_empty() && !pass.is_empty() => Some(format!(
                "Basic {}",
                base64(format!("{user}:{pass}").as_bytes())
            )),
            _ => None,
        }
    }
}

fn string_field(value: &serde_json::Value, key: &str) -> Option<String> {
    value
        .get(key)
        .and_then(|v| v.as_str())
        .map(str::to_string)
        .filter(|s| !s.is_empty())
}

/// The active remote entry: (url, credentials). None when no remote entry is
/// active.
fn active_remote_entry() -> Option<(String, EntryAuth)> {
    active_remote_entry_from(&gateways_path()?)
}

fn active_remote_entry_from(path: &Path) -> Option<(String, EntryAuth)> {
    let file = gateways_file_at(path)?;
    let active = file.get("active")?.as_str()?;
    let entries = file.get("entries")?.as_array()?;
    let entry = entries
        .iter()
        .find(|e| e.get("id").and_then(|v| v.as_str()) == Some(active))?;
    let url = entry
        .get("url")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .trim_end_matches('/')
        .to_string();
    if url.is_empty() || is_loopback_url(&url) {
        return None;
    }
    let auth = entry.get("auth").cloned().unwrap_or(serde_json::json!({}));
    let auth = EntryAuth {
        token: string_field(&auth, "token"),
        user: string_field(&auth, "user"),
        pass: string_field(&auth, "pass"),
    };
    Some((url, auth))
}

/// The choices shown in the native Gateway menu: (id, label). An empty id is
/// the built-in local gateway.
pub fn gateway_choices() -> Vec<(String, String)> {
    let mut out = vec![(String::new(), "本机网关 (local)".to_string())];
    for row in gateway_rows() {
        let url = if row.url.is_empty() {
            "local"
        } else {
            row.url.as_str()
        };
        out.push((row.id.clone(), format!("{} — {url}", row.id)));
    }
    out
}

/// Add or replace a gateway from the desktop's own form. Mirrors `niq gateway
/// add`: the id uses safe-name characters, the URL must be http(s). `kind` is
/// `token`, `basic` or `none`. On an edit, leaving the credential blank keeps
/// the one already stored, so the manager never needs to display a secret.
pub fn add_gateway(
    id: &str,
    url: &str,
    kind: &str,
    token: &str,
    user: &str,
    pass: &str,
) -> Result<(), String> {
    let id = id.trim();
    if id.is_empty()
        || !id
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
    {
        return Err("网关名称只能包含字母、数字、-、_ 或 .".to_string());
    }
    let url = url.trim().trim_end_matches('/').to_string();
    if url.is_empty() {
        return Err("请填写网关地址，例如 http://192.168.1.10:9527".to_string());
    }
    if url.chars().any(|c| c.is_control() || c.is_whitespace()) {
        return Err("网关地址不能包含空格或控制字符".to_string());
    }
    if !(url.starts_with("http://") || url.starts_with("https://"))
        || parse_authority_with(
            &url,
            if url.starts_with("https://") {
                "https://"
            } else {
                "http://"
            },
        )
        .is_none()
    {
        return Err("网关地址必须是 http:// 或 https:// 地址".to_string());
    }
    let (mut token, mut user, mut pass) = (
        token.trim().to_string(),
        user.trim().to_string(),
        pass.trim().to_string(),
    );
    if [&token, &user, &pass]
        .iter()
        .any(|value| value.chars().any(|c| c.is_control()))
    {
        return Err("凭据不能包含控制字符".to_string());
    }

    let mut file = gateways_for_write()?;
    let previous = file
        .get("entries")
        .and_then(|v| v.as_array())
        .and_then(|entries| {
            entries
                .iter()
                .find(|e| e.get("id").and_then(|v| v.as_str()) == Some(id))
        })
        .and_then(|e| e.get("auth"))
        .cloned()
        .unwrap_or(serde_json::json!({}));
    let previous_auth = |key: &str| {
        previous
            .get(key)
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .to_string()
    };

    let mut auth = serde_json::Map::new();
    match kind {
        "token" => {
            if token.is_empty() && previous_auth("token").is_empty() {
                return Err("请填写 API 令牌".to_string());
            }
            if token.is_empty() {
                token = previous_auth("token");
            }
            auth.insert("token".to_string(), serde_json::Value::String(token));
        }
        "basic" => {
            if user.is_empty() && pass.is_empty() {
                user = previous_auth("user");
                pass = previous_auth("pass");
            }
            if user.is_empty() || pass.is_empty() {
                return Err("用户名和密码需要同时填写".to_string());
            }
            auth.insert("user".to_string(), serde_json::Value::String(user));
            auth.insert("pass".to_string(), serde_json::Value::String(pass));
        }
        "none" => {}
        _ => return Err(format!("未知的认证方式 {kind}")),
    }

    let obj = file
        .as_object_mut()
        .ok_or_else(|| "gateways.json 不是一个对象".to_string())?;
    let entries = obj
        .entry("entries")
        .or_insert_with(|| serde_json::Value::Array(Vec::new()));
    let entries = entries
        .as_array_mut()
        .ok_or_else(|| "gateways.json 的 entries 不是数组".to_string())?;

    let entry = serde_json::json!({ "id": id, "url": url, "auth": auth });
    match entries
        .iter_mut()
        .find(|e| e.get("id").and_then(|v| v.as_str()) == Some(id))
    {
        Some(existing) => *existing = entry,
        None => entries.push(entry),
    }
    write_gateways(&file)
}

/// Remove a gateway. Removing the active one falls back to the built-in local
/// gateway so the shell never points at an entry that no longer exists.
pub fn remove_gateway(id: &str) -> Result<(), String> {
    let mut file = gateways_for_write()?;
    let obj = file
        .as_object_mut()
        .ok_or_else(|| "gateways.json 不是一个对象".to_string())?;
    let entries = obj
        .get_mut("entries")
        .and_then(|v| v.as_array_mut())
        .ok_or_else(|| "gateways.json 的 entries 不是数组".to_string())?;
    let before = entries.len();
    entries.retain(|e| e.get("id").and_then(|v| v.as_str()) != Some(id));
    if entries.len() == before {
        return Err(format!("网关 {id} 不在列表中"));
    }
    if obj.get("active").and_then(|v| v.as_str()) == Some(id) {
        obj.remove("active");
    }
    write_gateways(&file)
}

/// Persist the selected gateway as active (empty id = built-in local).
pub fn set_active(id: &str) -> Result<(), String> {
    let mut file = gateways_for_write()?;
    if !id.is_empty() {
        let exists = file
            .get("entries")
            .and_then(|v| v.as_array())
            .map(|entries| {
                entries
                    .iter()
                    .any(|e| e.get("id").and_then(|v| v.as_str()) == Some(id))
            })
            .unwrap_or(false);
        if !exists {
            return Err(format!("gateway {id} is not in the list"));
        }
    }
    let obj = file
        .as_object_mut()
        .ok_or_else(|| "gateways.json is not an object".to_string())?;
    if id.is_empty() {
        obj.remove("active");
    } else {
        obj.insert(
            "active".to_string(),
            serde_json::Value::String(id.to_string()),
        );
    }
    write_gateways(&file)
}

/// Sequence for sibling temp files, so two writes in one process cannot pick
/// the same name.
static GATEWAYS_TEMP_SEQ: AtomicU64 = AtomicU64::new(0);

/// Write the gateway file with owner-only permissions: it holds live tokens and
/// basic-auth passwords. A sibling temp file is renamed into place so the menu
/// watcher never reads half a JSON object (which made `active` blink to empty
/// when a truncate-in-place write was caught mid-flight).
fn write_gateways(file: &serde_json::Value) -> Result<(), String> {
    let path = gateways_path().ok_or_else(|| "HOME is not set".to_string())?;
    let text = serde_json::to_string_pretty(file).map_err(|e| e.to_string())?;
    let parent = path
        .parent()
        .ok_or_else(|| "gateways.json has no parent".to_string())?;
    std::fs::create_dir_all(parent).map_err(|e| e.to_string())?;

    let name = path
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or("gateways.json");
    let seq = GATEWAYS_TEMP_SEQ.fetch_add(1, Ordering::Relaxed);
    let tmp = parent.join(format!(".{name}.{}.{seq}.tmp", std::process::id()));

    let write = || -> std::io::Result<()> {
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            let mut file = std::fs::OpenOptions::new()
                .write(true)
                .create(true)
                .truncate(true)
                .mode(0o600)
                .open(&tmp)?;
            file.write_all(text.as_bytes())?;
            file.sync_all()?;
        }
        #[cfg(not(unix))]
        {
            std::fs::write(&tmp, text.as_bytes())?;
        }
        Ok(())
    };
    if let Err(error) = write() {
        let _ = std::fs::remove_file(&tmp);
        return Err(error.to_string());
    }
    if let Err(error) = std::fs::rename(&tmp, &path) {
        let _ = std::fs::remove_file(&tmp);
        return Err(error.to_string());
    }
    Ok(())
}

fn is_loopback_url(url: &str) -> bool {
    ["http://127.0.0.1", "http://localhost", "http://[::1]"]
        .iter()
        .any(|prefix| url.starts_with(prefix))
}

/// Any live gateway we can find, cheapest check first.
fn live_url() -> Option<String> {
    if let Some(url) = shell_record_url() {
        if request_ok(&url, "/api/projects") {
            return Some(url);
        }
    }
    if let Some(bin) = installed_binary() {
        if let Some(url) = status_url(&bin) {
            if request_ok(&url, "/api/projects") {
                return Some(url);
            }
        }
    }
    if request_ok(DEFAULT_URL, "/api/projects") {
        return Some(DEFAULT_URL.to_string());
    }
    None
}

// MARK: - Ensure running

/// Where the shell should load the WebUI, plus the token the webview has to
/// carry (as a cookie) when the gateway protects remote access with API tokens.
pub struct Live {
    pub url: String,
    pub token: Option<String>,
}

/// Resolve a live gateway, starting the control plane if nothing answers.
///
/// `spawn_cli` starts the CLI — in the app it spawns the bundled sidecar; if it
/// fails (no sidecar in a dev build) we fall back to an installed `niq`.
///
/// Returns the base URL to load (`http://host:port`, no trailing slash) and the
/// token, when the active gateway uses one.
pub fn ensure_running(spawn_cli: impl FnOnce() -> Result<(), String>) -> Result<Live, String> {
    // 1. An explicit override always wins (and never starts a process). A token
    //    can be supplied alongside it for a token-protected remote gateway.
    if let Ok(explicit) = std::env::var("NIQ_GATEWAY_URL") {
        let url = explicit.trim_end_matches('/').to_string();
        let token = std::env::var("NIQ_GATEWAY_TOKEN")
            .ok()
            .filter(|t| !t.trim().is_empty());
        let header = token.as_ref().map(|t| format!("Bearer {t}"));
        match reachable(&url, header.as_deref()) {
            Some(200) => {
                log(&format!("using NIQ_GATEWAY_URL={url}"));
                return Ok(Live { url, token });
            }
            Some(401) => {
                return Err(format!("NIQ_GATEWAY_URL={url} 拒绝了访问：令牌无效或缺失"));
            }
            _ => return Err(format!("NIQ_GATEWAY_URL={url} 没有响应")),
        }
    }

    // 2. The active entry in the shared gateway list. A local entry (or an
    //    empty URL = the built-in local gateway) keeps the discovery path
    //    below; a remote entry navigates directly without a sidecar.
    if let Some((url, auth)) = active_remote_entry() {
        let header = auth.header();
        match reachable(&url, header.as_deref()) {
            Some(200) => {
                log(&format!("using active gateway {url}"));
                return Ok(Live {
                    url,
                    token: auth.token,
                });
            }
            Some(401) => {
                let hint = if auth.token.is_some() {
                    "令牌无效或已被撤销"
                } else if auth.user.is_some() {
                    "用户名或密码被拒绝"
                } else {
                    "该网关要求认证，但这条记录没有令牌或密码"
                };
                return Err(format!(
                    "网关 {url} 拒绝了访问：{hint}。请在「网关」菜单里重新填写。"
                ));
            }
            Some(code) => return Err(format!("网关 {url} 返回了 HTTP {code}")),
            None => return Err(format!("active gateway {url} 没有响应")),
        }
    }

    // 3. Someone is already serving (another client, `niq w`, or a terminal).
    if let Some(url) = live_url() {
        log(&format!("gateway already running at {url}"));
        return Ok(Live { url, token: None });
    }

    // 4. Start it. The sidecar is the product; a PATH binary keeps dev builds
    //    working. `--local` pins the listen address to loopback for this run.
    log("starting the control plane…");
    if let Err(error) = spawn_cli() {
        log(&format!(
            "sidecar unavailable ({error}); trying an installed niq"
        ));
        let bin = installed_binary().ok_or_else(|| {
            "找不到 niq：安装包里的 sidecar 未能启动，本机也没有安装 niq。".to_string()
        })?;
        Command::new(&bin)
            .arg("--local")
            .spawn()
            .map_err(|error| format!("启动 {} 失败：{error}", bin.display()))?;
    }

    let deadline = Instant::now() + Duration::from_secs(40);
    loop {
        if let Some(url) = live_url() {
            log(&format!("gateway ready at {url}"));
            return Ok(Live { url, token: None });
        }
        if Instant::now() > deadline {
            break;
        }
        std::thread::sleep(Duration::from_millis(300));
    }
    Err("niq 网关在 40 秒内没有就绪。请检查 `niq status`，或查看 ~/.niq 下的日志。".to_string())
}

/// The Vite dev server URL to load, after checking that the gateway is local
/// and that the dev server's API proxy actually reaches it.
///
/// This is the menu's 开发模式 switch: the shell keeps the gateway it already
/// has, and only the page origin changes.
pub fn dev_webui_url(gateway_url: &str) -> Result<String, String> {
    dev_webui_url_at(gateway_url, DEV_WEBUI_URL, |url| {
        matches!(reachable(url, None), Some(200))
    })
}

fn dev_webui_url_at(
    gateway_url: &str,
    dev_url: &str,
    probe: impl FnOnce(&str) -> bool,
) -> Result<String, String> {
    if !is_loopback_url(gateway_url) {
        return Err(format!(
            "开发模式只支持本机网关（当前为 {gateway_url}）。请先切回本机网关。"
        ));
    }
    if !probe(dev_url) {
        return Err(format!(
            "开发模式需要 Vite 开发服务器 {dev_url}，但它没有响应。请先在 app/client/webui/assets 运行 npm run dev。"
        ));
    }
    log(&format!(
        "dev mode: loading WebUI from {dev_url} (gateway {gateway_url})"
    ));
    Ok(dev_url.to_string())
}

/// `niq stop` for an installed CLI (used when no sidecar handle exists).
pub fn stop_installed() -> Result<(), String> {
    let bin = installed_binary().ok_or_else(|| "找不到 niq CLI".to_string())?;
    let status = Command::new(bin)
        .arg("stop")
        .status()
        .map_err(|error| format!("执行 niq stop 失败：{error}"))?;
    if status.success() {
        Ok(())
    } else {
        Err(format!("niq stop 退出码 {}", status.code().unwrap_or(-1)))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn active_entry_parses_url_and_token() {
        let root =
            std::env::temp_dir().join(format!("niq-desktop-gateways-{}", std::process::id()));
        std::fs::create_dir_all(root.join("gateway").join("outbound")).unwrap();
        let path = root.join("gateway").join("outbound").join("gateways.json");
        std::fs::write(
            &path,
            r#"{"active":"work","entries":[{"id":"home","url":"http://127.0.0.1:9527"},{"id":"work","url":"https://gw.example:9527/","auth":{"token":"niq_t"}}]}"#,
        )
        .unwrap();
        let (url, auth) = active_remote_entry_from(&path).unwrap();
        assert_eq!(url, "https://gw.example:9527");
        assert_eq!(auth.token.as_deref(), Some("niq_t"));
        assert!(is_loopback_url("http://127.0.0.1:9527"));
        assert!(!is_loopback_url(&url));
        assert_eq!(base64(b"alice:s3cret"), "YWxpY2U6czNjcmV0");
        assert_eq!(base64(b"a"), "YQ==".trim_end_matches('='));
        let _ = std::fs::remove_dir_all(root);
    }

    #[test]
    fn dev_mode_requires_a_local_gateway_and_a_live_vite_server() {
        assert_eq!(
            dev_webui_url_at(DEFAULT_URL, DEV_WEBUI_URL, |url| url == DEV_WEBUI_URL).unwrap(),
            DEV_WEBUI_URL
        );
        assert!(dev_webui_url_at(
            "https://gw.example:9527",
            DEV_WEBUI_URL,
            |_| true
        )
        .is_err());
        assert!(dev_webui_url_at(DEFAULT_URL, DEV_WEBUI_URL, |_| false).is_err());
    }

    #[test]
    fn probe_sends_authorization() {
        use std::io::Write;
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let (mut stream, _) = listener.accept().unwrap();
            let mut buf = [0u8; 1024];
            let n = std::io::Read::read(&mut stream, &mut buf).unwrap();
            stream
                .write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
                .unwrap();
            String::from_utf8_lossy(&buf[..n]).to_string()
        });
        let status = request_status(
            &format!("http://{addr}"),
            "/api/projects",
            Some("Bearer niq_x"),
        );
        assert_eq!(status, Some(200));
        let request = server.join().unwrap();
        assert!(request.contains("Authorization: Bearer niq_x"), "{request}");
    }
}

#[cfg(test)]
mod menu_tests {
    use super::*;

    #[test]
    fn set_active_persists_choice() {
        let home = std::env::temp_dir().join(format!("niq-desktop-active-{}", std::process::id()));
        std::fs::create_dir_all(home.join("gateway").join("outbound")).unwrap();
        std::env::set_var("NIQ_HOME", &home);
        std::env::set_var("NIQ_GATEWAYS_CONFIG", "");
        let path = home.join("gateway").join("outbound").join("gateways.json");
        std::fs::write(
            &path,
            r#"{"entries":[{"id":"a","url":"https://a"},{"id":"b","url":"https://b"}]}"#,
        )
        .unwrap();
        // No `active` key is a legal state: it means the built-in local
        // gateway, not a broken list.
        assert_eq!(active_gateway_id(), "");
        assert!(active_remote_entry().is_none());
        add_gateway("c", "https://c/", "token", "niq_tok", "", "").unwrap();
        let rows = gateway_rows();
        assert_eq!(rows.len(), 3);
        assert_eq!(rows[2].id, "c");
        assert_eq!(rows[2].url, "https://c");
        assert_eq!(rows[2].auth, "token");
        // Same id replaces, the CLI's edit path; a blank credential keeps the
        // stored one.
        add_gateway("a", "https://a2", "basic", "", "alice", "s3cret").unwrap();
        assert_eq!(gateway_rows()[0].url, "https://a2");
        assert_eq!(gateway_rows()[0].auth, "basic");
        add_gateway("c", "https://c", "token", "", "", "").unwrap();
        assert_eq!(gateway_rows()[2].auth, "token");
        assert!(add_gateway("t", "https://x", "token", "", "", "").is_err());
        assert!(add_gateway("bad/id", "https://x", "none", "", "", "").is_err());
        assert!(add_gateway("t", "ftp://x", "none", "", "", "").is_err());
        assert!(add_gateway("t", "http://", "none", "", "", "").is_err());
        assert!(add_gateway("t", "https://x", "bogus", "", "", "").is_err());
        set_active("b").unwrap();
        let (url, auth) = active_remote_entry().unwrap();
        assert_eq!(url, "https://b");
        assert!(auth.token.is_none());
        assert_eq!(active_gateway_id(), "b");
        assert!(gateway_signature().contains("\"b\""));
        set_active("").unwrap();
        assert!(active_remote_entry().is_none());
        assert_eq!(active_gateway_id(), "");
        let text = std::fs::read_to_string(&path).unwrap();
        let value: serde_json::Value = serde_json::from_str(&text).unwrap();
        assert!(
            value.get("active").is_none(),
            "local choice removes the key"
        );
        let leftovers: Vec<String> = std::fs::read_dir(home.join("gateway").join("outbound"))
            .unwrap()
            .filter_map(|entry| entry.ok())
            .map(|entry| entry.file_name().to_string_lossy().into_owned())
            .filter(|name| name.ends_with(".tmp"))
            .collect();
        assert!(leftovers.is_empty(), "temporary files left: {leftovers:?}");
        assert!(set_active("missing").is_err());
        // Removing the active entry clears the active choice.
        set_active("c").unwrap();
        remove_gateway("c").unwrap();
        assert_eq!(active_gateway_id(), "");
        assert!(remove_gateway("c").is_err());
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            assert_eq!(
                std::fs::metadata(&path).unwrap().permissions().mode() & 0o777,
                0o600
            );
        }
        let _ = std::fs::remove_dir_all(home);
    }
}
