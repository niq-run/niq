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
use std::time::{Duration, Instant};

/// The gateway's remembered default address (`~/.niq/common/config.json`).
pub const DEFAULT_URL: &str = "http://127.0.0.1:9527";

pub fn log(message: &str) {
    eprintln!("[niq-desktop] {message}");
}

// MARK: - The CLI on this machine

fn is_executable(path: &Path) -> bool {
    let Ok(meta) = std::fs::metadata(path) else { return false };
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

    for fallback in ["/opt/homebrew/bin/niq", "/usr/local/bin/niq", "/usr/bin/niq"] {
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
    match authority.rsplit_once(':') {
        Some((host, port)) => Some((host.to_string(), port.parse().ok()?)),
        None => Some((authority.to_string(), 80)),
    }
}

/// A minimal HTTP GET: is `path` answering 200 at `url`? Reads only the status
/// line, so it is cheap enough to poll twice a second while the gateway boots.
pub fn request_ok(url: &str, path: &str) -> bool {
    let Some((host, port)) = parse_authority(url) else { return false };
    let Ok(mut addrs) = (host.as_str(), port).to_socket_addrs() else { return false };
    let Some(addr) = addrs.next() else { return false };
    let Ok(mut stream) = TcpStream::connect_timeout(&addr, Duration::from_millis(500)) else {
        return false;
    };
    let _ = stream.set_read_timeout(Some(Duration::from_millis(800)));
    let request = format!("GET {path} HTTP/1.1\r\nHost: {host}:{port}\r\nConnection: close\r\n\r\n");
    if stream.write_all(request.as_bytes()).is_err() {
        return false;
    }
    let mut buffer = [0u8; 32];
    match stream.read(&mut buffer) {
        Ok(n) if n > 0 => {
            let head = String::from_utf8_lossy(&buffer[..n]);
            head.starts_with("HTTP/1.1 200") || head.starts_with("HTTP/1.0 200")
        }
        _ => false,
    }
}

/// The address the CLI recorded in `<niq root>/shell.json`
/// (`{"pid","addr","bound","started"}`), without needing a binary to run.
pub fn shell_record_url() -> Option<String> {
    let root = match std::env::var("NIQ_HOME") {
        Ok(home) if !home.trim().is_empty() => PathBuf::from(home),
        _ => PathBuf::from(std::env::var("HOME").ok()?).join(".niq"),
    };
    let text = std::fs::read_to_string(root.join("shell.json")).ok()?;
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
    let root = match std::env::var("NIQ_HOME") {
        Ok(home) if !home.trim().is_empty() => PathBuf::from(home),
        _ => match std::env::var("HOME") {
            Ok(home) => PathBuf::from(home).join(".niq"),
            Err(_) => return String::new(),
        },
    };
    let Ok(text) = std::fs::read_to_string(root.join("common").join("gateways.json")) else {
        return String::new();
    };
    let Ok(file) = serde_json::from_str::<serde_json::Value>(&text) else {
        return String::new();
    };
    file.get("active").and_then(|v| v.as_str()).unwrap_or("").to_string()
}

/// A cheap signature of the gateway file: its raw contents. The native menu is
/// rebuilt when this changes, so entries added in another client show up here
/// without restarting the shell.
pub fn gateway_signature() -> String {
    let root = match std::env::var("NIQ_HOME") {
        Ok(home) if !home.trim().is_empty() => PathBuf::from(home),
        _ => match std::env::var("HOME") {
            Ok(home) => PathBuf::from(home).join(".niq"),
            Err(_) => return String::new(),
        },
    };
    std::fs::read_to_string(root.join("common").join("gateways.json")).unwrap_or_default()
}

/// The active entry from the shared gateway list (`~/.niq/common/gateways.json`),
/// or None when there is no list / no active choice. Returns (url, has_token).
fn active_gateway_entry() -> Option<(String, bool)> {
    let root = match std::env::var("NIQ_HOME") {
        Ok(home) if !home.trim().is_empty() => PathBuf::from(home),
        _ => PathBuf::from(std::env::var("HOME").ok()?).join(".niq"),
    };
    active_gateway_entry_from(&root)
}

fn active_gateway_entry_from(root: &Path) -> Option<(String, bool)> {
    let text = std::fs::read_to_string(root.join("common").join("gateways.json")).ok()?;
    let file: serde_json::Value = serde_json::from_str(&text).ok()?;
    let active = file.get("active")?.as_str()?;
    let entries = file.get("entries")?.as_array()?;
    let entry = entries.iter().find(|e| e.get("id").and_then(|v| v.as_str()) == Some(active))?;
    let url = entry.get("url").and_then(|v| v.as_str()).unwrap_or("").trim_end_matches('/').to_string();
    let has_token = entry
        .get("auth")
        .and_then(|a| a.get("token"))
        .and_then(|v| v.as_str())
        .map(|t| !t.is_empty())
        .unwrap_or(false);
    Some((url, has_token))
}

/// The choices shown in the native Gateway menu: (id, label). An empty id is
/// the built-in local gateway.
pub fn gateway_choices() -> Vec<(String, String)> {
    let mut out = vec![(String::new(), "本机网关 (local)".to_string())];
    let root = match std::env::var("NIQ_HOME") {
        Ok(home) if !home.trim().is_empty() => PathBuf::from(home),
        _ => match std::env::var("HOME") {
            Ok(home) => PathBuf::from(home).join(".niq"),
            Err(_) => return out,
        },
    };
    let Ok(text) = std::fs::read_to_string(root.join("common").join("gateways.json")) else {
        return out;
    };
    let Ok(file) = serde_json::from_str::<serde_json::Value>(&text) else {
        return out;
    };
    let Some(entries) = file.get("entries").and_then(|v| v.as_array()) else {
        return out;
    };
    for e in entries {
        let Some(id) = e.get("id").and_then(|v| v.as_str()) else { continue };
        let url = e.get("url").and_then(|v| v.as_str()).unwrap_or("local");
        out.push((id.to_string(), format!("{id} — {url}")));
    }
    out
}

/// Persist the selected gateway as active (empty id = built-in local).
pub fn set_active(id: &str) -> Result<(), String> {
    let root = match std::env::var("NIQ_HOME") {
        Ok(home) if !home.trim().is_empty() => PathBuf::from(home),
        _ => PathBuf::from(std::env::var("HOME").map_err(|_| "HOME is not set".to_string())?).join(".niq"),
    };
    let path = root.join("common").join("gateways.json");
    let mut file: serde_json::Value = match std::fs::read_to_string(&path) {
        Ok(text) => serde_json::from_str(&text).map_err(|e| format!("parse gateways.json: {e}"))?,
        Err(_) => serde_json::json!({"entries": []}),
    };
    if !id.is_empty() {
        let exists = file
            .get("entries")
            .and_then(|v| v.as_array())
            .map(|entries| entries.iter().any(|e| e.get("id").and_then(|v| v.as_str()) == Some(id)))
            .unwrap_or(false);
        if !exists {
            return Err(format!("gateway {id} is not in the list"));
        }
    }
    let obj = file.as_object_mut().ok_or_else(|| "gateways.json is not an object".to_string())?;
    if id.is_empty() {
        obj.remove("active");
    } else {
        obj.insert("active".to_string(), serde_json::Value::String(id.to_string()));
    }
    let text = serde_json::to_string_pretty(&file).map_err(|e| e.to_string())?;
    std::fs::create_dir_all(path.parent().unwrap()).map_err(|e| e.to_string())?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        let mut f = std::fs::OpenOptions::new()
            .write(true)
            .create(true)
            .truncate(true)
            .mode(0o600)
            .open(&path)
            .map_err(|e| e.to_string())?;
        f.write_all(text.as_bytes()).map_err(|e| e.to_string())?;
        // mode() only applies when creating; an existing file may be 0644.
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600))
            .map_err(|e| e.to_string())?;
    }
    #[cfg(not(unix))]
    std::fs::write(&path, text).map_err(|e| e.to_string())?;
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

/// Resolve a live gateway, starting the control plane if nothing answers.
///
/// `spawn_cli` starts the CLI — in the app it spawns the bundled sidecar; if it
/// fails (no sidecar in a dev build) we fall back to an installed `niq`.
///
/// Returns the base URL to load (`http://host:port`, no trailing slash).
pub fn ensure_running(spawn_cli: impl FnOnce() -> Result<(), String>) -> Result<String, String> {
    // 1. An explicit override always wins (and never starts a process).
    if let Ok(explicit) = std::env::var("NIQ_GATEWAY_URL") {
        let url = explicit.trim_end_matches('/').to_string();
        if request_ok(&url, "/api/projects") {
            log(&format!("using NIQ_GATEWAY_URL={url}"));
            return Ok(url);
        }
        return Err(format!("NIQ_GATEWAY_URL={url} 没有响应"));
    }

    // 2. The active entry in the shared gateway list. A local entry (or an
    //    empty URL = the built-in local gateway) keeps the discovery path
    //    below; a remote entry navigates directly without a sidecar.
    if let Some((url, has_token)) = active_gateway_entry() {
        if !url.is_empty() && !is_loopback_url(&url) {
            if has_token {
                return Err(format!(
                    "gateway {url} uses an API token; the desktop webview cannot send Bearer headers yet — use basic auth or the CLI (niq gateway add)"
                ));
            }
            if request_ok(&url, "/api/projects") {
                log(&format!("using active gateway {url}"));
                return Ok(url);
            }
            return Err(format!("active gateway {url} 没有响应"));
        }
    }

    // 3. Someone is already serving (another client, `niq w`, or a terminal).
    if let Some(url) = live_url() {
        log(&format!("gateway already running at {url}"));
        return Ok(url);
    }

    // 4. Start it. The sidecar is the product; a PATH binary keeps dev builds
    //    working. `--local` pins the listen address to loopback for this run.
    log("starting the control plane…");
    if let Err(error) = spawn_cli() {
        log(&format!("sidecar unavailable ({error}); trying an installed niq"));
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
            return Ok(url);
        }
        if Instant::now() > deadline {
            break;
        }
        std::thread::sleep(Duration::from_millis(300));
    }
    Err("niq 网关在 40 秒内没有就绪。请检查 `niq status`，或查看 ~/.niq 下的日志。".to_string())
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
        let root = std::env::temp_dir().join(format!("niq-desktop-gateways-{}", std::process::id()));
        std::fs::create_dir_all(root.join("common")).unwrap();
        std::fs::write(
            root.join("common").join("gateways.json"),
            r#"{"active":"work","entries":[{"id":"home","url":"http://127.0.0.1:9527"},{"id":"work","url":"https://gw.example:9527/","auth":{"token":"niq_t"}}]}"#,
        )
        .unwrap();
        let (url, token) = active_gateway_entry_from(&root).unwrap();
        assert_eq!(url, "https://gw.example:9527");
        assert!(token);
        assert!(is_loopback_url("http://127.0.0.1:9527"));
        assert!(!is_loopback_url(&url));
        let _ = std::fs::remove_dir_all(root);
    }
}

#[cfg(test)]
mod menu_tests {
    use super::*;

    #[test]
    fn set_active_persists_choice() {
        let home = std::env::temp_dir().join(format!("niq-desktop-active-{}", std::process::id()));
        std::fs::create_dir_all(home.join("common")).unwrap();
        std::env::set_var("NIQ_HOME", &home);
        std::env::set_var("NIQ_GATEWAYS_CONFIG", "");
        let path = home.join("common").join("gateways.json");
        std::fs::write(
            &path,
            r#"{"entries":[{"id":"a","url":"https://a"},{"id":"b","url":"https://b"}]}"#,
        )
        .unwrap();
        set_active("b").unwrap();
        let (url, _) = active_gateway_entry().unwrap();
        assert_eq!(url, "https://b");
        assert_eq!(active_gateway_id(), "b");
        assert!(gateway_signature().contains("\"b\""));
        set_active("").unwrap();
        assert!(active_gateway_entry().is_none());
        assert_eq!(active_gateway_id(), "");
        assert!(set_active("missing").is_err());
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            assert_eq!(std::fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o600);
        }
        let _ = std::fs::remove_dir_all(home);
    }
}
