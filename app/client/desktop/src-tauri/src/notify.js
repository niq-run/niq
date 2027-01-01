// Makes a click on a system notification come back to the page.
//
// tauri-plugin-notification replaces `window.Notification` with a shim that
// posts system notifications. Its click-reporting path keeps one blocking
// thread per notification (plus a main-run-loop polling timer in
// mac-notification-sys), which piles up with every notification left in
// Notification Center. This script instead posts through the shell's own
// `notify_show` command and receives clicks from its single native delegate,
// so no per-notification thread or timer is created. The plugin shim stays in
// place for permission queries; only the display + click path is ours.
(() => {
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.notification) return;

  const Raw = window.Notification;
  if (!Raw) return;

  /** id -> the object the page got back, so its onclick can be read on click */
  const pending = new Map();
  let sequence = 1000;

  // The page identifies a notification by `tag` (stable per request). Hash the
  // tag so a re-posted notification uses the same handle id; add a prefix so
  // tagged and untagged notifications can never collide.
  function idForTag(tag) {
    let hash = 0;
    for (let i = 0; i < tag.length; i += 1) hash = (hash * 31 + tag.charCodeAt(i)) | 0;
    return 'tag-' + ((hash >>> 0) || 1);
  }

  function Notification(title, options) {
    const settings = Object.assign({}, options || {});
    const tag = settings.tag == null ? '' : String(settings.tag);
    const id = tag ? idForTag(tag) : 'seq-' + (sequence += 1);

    const handle = {
      id,
      onclick: null,
      close() {
        pending.delete(id);
      },
    };
    pending.set(id, handle);

    const invoke = tauri.core && tauri.core.invoke;
    if (typeof invoke === 'function') {
      try {
        Promise.resolve(invoke('notify_show', {
          id,
          title: String(title),
          body: typeof settings.body === 'string' ? settings.body : '',
        })).catch((error) => {
          pending.delete(id);
          console.error(error);
        });
      } catch (error) {
        // The shell refuses when the OS has notifications turned off for us;
        // the page still gets its handle so its own bookkeeping stays intact.
        pending.delete(id);
        throw error;
      }
      return handle;
    }

    // Fallback for environments without the shell command bridge.
    new Raw(title, settings);
    return handle;
  }

  Notification.requestPermission = Raw.requestPermission.bind(Raw);
  Object.defineProperty(Notification, 'permission', {
    get: () => Raw.permission,
    set: (value) => {
      Raw.permission = value;
    },
  });

  // The Rust notification delegate invokes this in every webview; only the
  // page that created the notification keeps its id in `pending`.
  window.__niqDesktopNotificationClick = (id) => {
    const key = String(id);
    const handle = pending.get(key);
    if (!handle) return;
    pending.delete(key);
    if (typeof handle.onclick !== 'function') return;
    try {
      handle.onclick();
    } catch (error) {
      console.error(error);
    }
  };

  window.Notification = Notification;
})();
