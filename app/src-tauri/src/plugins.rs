//! The webview selects a catalogue release or a typed action, never an executable.
use crate::{text, Answer, App};
use dred_core::local::{Action, Runtime, Status};
use dred_core::plugins::{Change, Host, Manifest};
use dred_core::state::data_dir;
use std::sync::Arc;
use tauri::async_runtime::Mutex;
use tauri::{State, WebviewWindow};
use tauri_plugin_dialog::DialogExt;

pub struct Plugins {
    pub host: Mutex<Host>,
    runtime: Arc<std::sync::Mutex<Runtime>>,
}
impl Plugins {
    pub fn new(host: Host) -> Self {
        Self { host: Mutex::new(host), runtime: Default::default() }
    }
    pub async fn withdraw(&self, id: &str, version: &str) -> Answer<()> {
        let mut host = self.host.lock().await;
        if !host.list().iter().any(|p| p.manifest.project == id && p.manifest.version == version && !p.withdrawn) {
            return Ok(());
        }
        host.withdraw(id, version).map_err(text)?;
        if host.uses_local(id) {
            let runtime = self.runtime.clone();
            tauri::async_runtime::spawn_blocking(move || {
                let mut service = runtime.lock().map_err(|_| "Could not stop Local Server.".to_string())?;
                let result = service.shutdown(&data_dir().join("local-server")).map_err(text);
                *service = Runtime::default();
                result
            })
            .await
            .map_err(text)??;
        }
        Ok(())
    }
    pub fn idle(&self) -> Answer<()> {
        self.runtime.try_lock().map_err(|_| "Wait for Local Server to finish.")?.disconnect().map_err(text)
    }
}

#[tauri::command]
pub async fn open_launcher(app: State<'_, App>, project: String) -> Answer<()> {
    app.plugins.host.lock().await.open_launcher(&app.api, &project).await.map_err(text)
}
#[tauri::command]
pub async fn review_plugin(app: State<'_, App>, id: String, version: String) -> Answer<Manifest> {
    app.plugins.host.lock().await.review(&app.api, &id, &version).await.map_err(text)
}
#[tauri::command]
pub async fn activate_plugin(app: State<'_, App>, manifest: Manifest) -> Answer<()> {
    let mut host = app.plugins.host.lock().await;
    if manifest.service == dred_core::plugins::LOCAL || host.uses_local(&manifest.project) {
        app.plugins.idle()?
    }
    host.activate(manifest).map_err(text)
}
#[tauri::command]
pub async fn change_plugin(app: State<'_, App>, id: String, action: Change) -> Answer<()> {
    let mut host = app.plugins.host.lock().await;
    if host.uses_local(&id) {
        app.plugins.idle()?
    }
    host.change(&id, action).map_err(text)
}

#[derive(serde::Serialize)]
pub struct Reply {
    status: Status,
    report: Option<String>,
}

#[tauri::command]
pub async fn local_action(
    window: WebviewWindow,
    project: String,
    app: State<'_, App>,
    action: Action,
) -> Answer<Reply> {
    let host = app.plugins.host.lock().await;
    host.local(&project, serde_json::to_value(&action).map_err(text)?["op"].as_str().unwrap_or_default())
        .map_err(text)?;
    let selected = match action {
        Action::Setup | Action::CreateTest => Some(app.manager.lock().await.client().map_err(text)?),
        Action::InspectBuild => {
            let selected = window
                .dialog()
                .file()
                .set_parent(&window)
                .set_title("Select a local Bezgelor build")
                .blocking_pick_file();
            Some(selected.ok_or("No build selected.")?.into_path().map_err(text)?.canonicalize().map_err(text)?)
        }
        _ => None,
    };
    let runtime = app.plugins.runtime.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let mut service = runtime.try_lock().map_err(|_| "Wait for the current operation.")?;
        let export = matches!(action, Action::Report);
        let status = service.request(&data_dir().join("local-server"), action, selected.as_deref()).map_err(text)?;
        let report = if export { Some(service.report().map_err(text)?.to_owned()) } else { None };
        Ok(Reply { status, report })
    })
    .await
    .map_err(text)?
}

#[tauri::command]
pub async fn export_report(window: WebviewWindow, project: String, app: State<'_, App>) -> Answer<()> {
    app.plugins.host.lock().await.local(&project, "export_report").map_err(text)?;
    let contents = app
        .plugins
        .runtime
        .try_lock()
        .map_err(|_| "Wait for the current operation.")?
        .report()
        .map_err(text)?
        .to_owned();
    let file = window
        .dialog()
        .file()
        .set_parent(&window)
        .set_title("Save test report")
        .set_file_name("Bezgelor-test.md")
        .add_filter("Markdown", &["md"])
        .blocking_save_file();
    if let Some(file) = file {
        let path = file.into_path().map_err(text)?;
        if path.extension().and_then(|s| s.to_str()) != Some("md") {
            return Err("Save the report as a Markdown file.".into());
        }
        std::fs::write(path, contents).map_err(text)?;
    }
    Ok(())
}

#[tauri::command]
pub async fn runtime_offer(project: String, app: State<'_, App>) -> Answer<dred_core::local::Distribution> {
    app.plugins.host.lock().await.local(&project, "install_runtime").map_err(text)?;
    dred_core::local::offer().await.map_err(text)
}
#[tauri::command]
pub async fn install_runtime(
    project: String,
    app: State<'_, App>,
    reviewed: dred_core::local::Distribution,
) -> Answer<()> {
    let host = app.plugins.host.lock().await;
    host.local(&project, "install_runtime").map_err(text)?;
    app.plugins.idle()?;
    dred_core::local::install(&data_dir().join("local-server"), reviewed).await.map_err(text)
}

#[tauri::command]
pub async fn check_server_update(project: String, app: State<'_, App>) -> Answer<Option<dred_core::local::Upgrade>> {
    app.plugins.host.lock().await.local(&project, "check_updates").map_err(text)?;
    dred_core::local::check_upgrade(&data_dir().join("local-server")).await.map_err(text)
}

#[tauri::command]
pub async fn update_server(project: String, app: State<'_, App>, reviewed: dred_core::local::Upgrade) -> Answer<()> {
    let host = app.plugins.host.lock().await;
    host.local(&project, "check_updates").map_err(text)?;
    app.plugins.idle()?;
    dred_core::local::upgrade(&data_dir().join("local-server"), reviewed).await.map_err(text)
}

#[tauri::command]
pub async fn stop_and_quit(handle: tauri::AppHandle, app: State<'_, App>) -> Answer<()> {
    let _host = app.plugins.host.lock().await;
    let runtime = app.plugins.runtime.clone();
    tauri::async_runtime::spawn_blocking(move || {
        runtime
            .try_lock()
            .map_err(|_| "Wait for Local Server to finish.".to_string())?
            .shutdown(&data_dir().join("local-server"))
            .map_err(text)
    })
    .await
    .map_err(text)??;
    handle.exit(0);
    Ok(())
}
