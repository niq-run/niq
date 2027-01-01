fn main() {
    // Custom commands reachable from the gateway-hosted WebUI (a remote origin)
    // and from the bundled splash need explicit ACL permissions once an app
    // manifest exists. List the complete command surface here; capabilities
    // grant the relevant allow-* permissions per window/origin.
    let attributes = tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "ui_ready",
            "retry_gateway",
            "set_language",
            "list_gateways",
            "save_gateway",
            "remove_gateway",
            "use_gateway",
            "close_gateway_manager",
            "read_clipboard_paste",
            "read_local_file",
            "play_notification_sound",
            "notify_show",
        ]),
    );
    tauri_build::try_build(attributes).expect("failed to run tauri-build");
}
