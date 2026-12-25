//! Only take the window off the taskbar once the tray icon is available.
//! Closing the window still exits, including when an installer asks it to close.

use crate::App;
use std::sync::atomic::Ordering;
use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIcon, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager, Window, WindowEvent};

const ID: &str = "dred";

pub fn restore(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        if w.show().is_err() || w.unminimize().is_err() {
            return;
        }
        let _ = w.set_focus();
        if let Some(tray) = app.tray_by_id(ID) {
            let _ = tray.set_visible(false);
        }
    }
}

fn icon(app: &AppHandle) -> tauri::Result<TrayIcon> {
    if let Some(tray) = app.tray_by_id(ID) {
        tray.set_visible(true)?;
        return Ok(tray);
    }
    let show = MenuItem::with_id(app, "tray-show", "Show DRED", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "tray-quit", "Quit", true, None::<&str>)?;
    let menu = Menu::with_items(app, &[&show, &quit])?;
    TrayIconBuilder::with_id(ID)
        .icon(tauri::include_image!("icons/icon.png"))
        .tooltip("DRED")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id().as_ref() {
            "tray-show" => restore(app),
            "tray-quit" => {
                if let Some(w) = app.get_webview_window("main") {
                    let _ = w.close();
                }
            }
            _ => {}
        })
        .on_tray_icon_event(|tray, event| {
            if matches!(
                event,
                TrayIconEvent::Click { button: MouseButton::Left, button_state: MouseButtonState::Up, .. }
            ) {
                restore(tray.app_handle());
            }
        })
        .build(app)
}

// On Linux the AppIndicator library can accept an icon even if no panel
// displays it. Without a registered tray host keep normal minimization.
#[cfg(target_os = "linux")]
fn has_host() -> bool {
    std::process::Command::new("gdbus")
        .args([
            "call",
            "--session",
            "--timeout",
            "1",
            "--dest",
            "org.kde.StatusNotifierWatcher",
            "--object-path",
            "/StatusNotifierWatcher",
            "--method",
            "org.freedesktop.DBus.Properties.Get",
            "org.kde.StatusNotifierWatcher",
            "IsStatusNotifierHostRegistered",
        ])
        .output()
        .is_ok_and(|o| o.status.success() && String::from_utf8_lossy(&o.stdout).contains("<true>"))
}

pub fn window_event(window: &Window, event: &WindowEvent) {
    if let WindowEvent::CloseRequested { api, .. } = event {
        if let Err(message) = window.state::<App>().plugins.idle() {
            use tauri::Emitter;
            api.prevent_close();
            restore(window.app_handle());
            let _ = window.emit("local-busy", message);
        }
    }
    if !matches!(event, WindowEvent::Resized(_))
        || window.label() != "main"
        || !window.state::<App>().minimize_to_tray.load(Ordering::Relaxed)
        || !window.is_minimized().unwrap_or(false)
        || !window.is_visible().unwrap_or(false)
    {
        return;
    }
    #[cfg(target_os = "linux")]
    if !has_host() {
        return;
    }
    if let Ok(tray) = icon(window.app_handle()) {
        if window.hide().is_err() {
            let _ = tray.set_visible(false);
        }
    }
}
