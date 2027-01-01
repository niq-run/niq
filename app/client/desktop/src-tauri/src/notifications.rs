// The shell's own notification delivery and click bridge on macOS.
//
// tauri-plugin-notification's click-reporting path blocks one background
// thread per shown notification and, underneath, adds one repeating
// main-run-loop NSTimer per notification that polls
// `NSUserNotificationCenter.deliveredNotifications` every 0.5s. Since macOS
// keeps delivered notifications in Notification Center until cleared, both
// accumulate and each timer's synchronous XPC call contends on the main
// thread. Delivering asynchronously here plus one app-wide delegate keeps
// click callbacks without any per-notification thread or polling timer.
#![allow(deprecated)]

use objc2::ffi;
use objc2::msg_send;
use objc2::runtime::{AnyClass, AnyObject, Imp, NSObject, Sel};
use objc2::ClassType;
use objc2_foundation::{NSUserNotification, NSUserNotificationCenter, NSString};
use std::ptr;
use std::sync::OnceLock;
use std::sync::atomic::{AtomicPtr, Ordering};

const ID_PREFIX: &str = "niq-notification-";

/// Called with the page-level notification id after the user clicks one.
type ClickHandler = Box<dyn Fn(String) + Send + Sync>;
static CLICK_HANDLER: OnceLock<ClickHandler> = OnceLock::new();
static DELEGATE_CLASS: AtomicPtr<AnyClass> = AtomicPtr::new(ptr::null_mut());
static DELEGATE: AtomicPtr<AnyObject> = AtomicPtr::new(ptr::null_mut());

/// Installs the process-wide handler invoked when a delivered notification is
/// clicked. Called once during app setup.
pub fn install(handler: impl Fn(String) + Send + Sync + 'static) {
    let _ = CLICK_HANDLER.set(Box::new(handler));
}

unsafe extern "C-unwind" fn did_activate(
    _this: *mut AnyObject,
    _cmd: Sel,
    center: *mut AnyObject,
    notification: *mut AnyObject,
) {
    if notification.is_null() {
        return;
    }
    let id = unsafe {
        let notif: &NSUserNotification = &*(notification as *const NSUserNotification);
        notif.identifier().map(|identifier| identifier.to_string())
    };
    if let Some(id) = id.as_deref().and_then(|s| s.strip_prefix(ID_PREFIX)) {
        if let Some(handler) = CLICK_HANDLER.get() {
            handler(id.to_string());
        }
    }
    if !center.is_null() {
        unsafe {
            let center: &NSUserNotificationCenter = &*(center as *const NSUserNotificationCenter);
            let notif: &NSUserNotification = &*(notification as *const NSUserNotification);
            center.removeDeliveredNotification(notif);
        }
    }
}

fn delegate_class() -> Option<&'static AnyClass> {
    let existing = DELEGATE_CLASS.load(Ordering::Acquire);
    if !existing.is_null() {
        return Some(unsafe { &*existing });
    }
    let cls = unsafe {
        ffi::objc_allocateClassPair(
            NSObject::class() as *const AnyClass,
            c"NiqNotificationDelegate".as_ptr(),
            0,
        )
    };
    if cls.is_null() {
        return None;
    }
    let added = unsafe {
        let sel = Sel::register(c"userNotificationCenter:didActivateNotification:");
        let imp = std::mem::transmute::<
            unsafe extern "C-unwind" fn(*mut AnyObject, Sel, *mut AnyObject, *mut AnyObject),
            Imp,
        >(did_activate);
        ffi::class_addMethod(cls, sel, imp, c"v@:@@".as_ptr())
    };
    if !added.as_bool() {
        unsafe { ffi::objc_disposeClassPair(cls) };
        return None;
    }
    unsafe { ffi::objc_registerClassPair(cls) };
    DELEGATE_CLASS.store(cls, Ordering::Release);
    Some(unsafe { &*cls })
}

fn ensure_delegate(center: &NSUserNotificationCenter) {
    let mut delegate = DELEGATE.load(Ordering::Acquire);
    if delegate.is_null() {
        let Some(cls) = delegate_class() else {
            return;
        };
        let created: *mut AnyObject = unsafe { msg_send![cls, new] };
        if created.is_null() {
            return;
        }
        DELEGATE.store(created, Ordering::Release);
        delegate = created;
    }
    let delegate: &AnyObject = unsafe { &*delegate };
    // The property is unsafe because it is unretained; DELEGATE keeps the
    // object alive for the process lifetime.
    let _: () = unsafe { msg_send![center, setDelegate: delegate] };
}

/// Delivers one notification on the current (main) thread. The center posts
/// asynchronously; clicking calls the installed handler via the app-wide
/// delegate and removes the notification from Notification Center.
pub fn deliver(id: &str, title: &str, body: &str) {
    let center = NSUserNotificationCenter::defaultUserNotificationCenter();
    ensure_delegate(&center);
    let notification = NSUserNotification::new();
    let title = NSString::from_str(title);
    notification.setTitle(Some(&title));
    if !body.is_empty() {
        let body = NSString::from_str(body);
        notification.setInformativeText(Some(&body));
    }
    let identifier = NSString::from_str(&format!("{ID_PREFIX}{id}"));
    notification.setIdentifier(Some(&identifier));
    center.deliverNotification(&notification);
}
