//! The webview selects a catalogue release or a typed action, never an executable.
use crate::{text, Answer, App};
use dred_core::local::{Action, Runtime, Server, Status};
use dred_core::plugins::{Change, Host, Manifest};
use std::{collections::HashMap, sync::Arc};
use tauri::async_runtime::Mutex;
use tauri::{State, WebviewWindow};
use tauri_plugin_dialog::DialogExt;
use tauri_plugin_opener::OpenerExt;

type Handle = Arc<std::sync::Mutex<Runtime>>;
pub struct Plugins {
    pub host: Mutex<Host>,
    running: std::sync::Mutex<HashMap<String, (Server, Handle)>>,
}
impl Plugins {
    pub fn new(host: Host) -> Self {
        Self { host: Mutex::new(host), running: Default::default() }
    }
    fn handle(&self, id: &str, server: &Server) -> Answer<Handle> {
        let mut running = self.running.lock().map_err(text)?;
        let (current, handle) = running
            .entry(id.to_owned())
            .or_insert_with(|| (server.clone(), Arc::new(std::sync::Mutex::new(Runtime::new(server.clone())))));
        if current != server {
            return Err("Server configuration changed. Restart DRED.".into());
        }
        Ok(handle.clone())
    }
    fn disconnect(&self, id: &str) -> Answer<()> {
        let mut running = self.running.lock().map_err(text)?;
        if let Some((_, handle)) = running.get(id) {
            handle.try_lock().map_err(|_| "Wait for the server to finish.")?.disconnect().map_err(text)?;
            running.remove(id);
        }
        Ok(())
    }
    fn snapshot(&self) -> Answer<Vec<(Server, Handle)>> {
        Ok(self.running.lock().map_err(text)?.values().cloned().collect())
    }
    pub async fn withdraw(&self, id: &str, version: &str) -> Answer<()> {
        let mut host = self.host.lock().await;
        if !host.list().iter().any(|p| p.manifest.project == id && p.manifest.version == version && !p.withdrawn) {
            return Ok(());
        }
        host.withdraw(id, version).map_err(text)?;
        if let Some(server) = host.server(id) {
            let runtime = self.handle(id, &server)?;
            tauri::async_runtime::spawn_blocking(move || {
                let mut service = runtime.lock().map_err(|_| "Could not stop Local Server.".to_string())?;
                let result = service.shutdown(&server.root()).map_err(text);
                *service = Runtime::new(server);
                result
            })
            .await
            .map_err(text)??;
        }
        Ok(())
    }
    pub fn idle(&self) -> Answer<()> {
        for (_, handle) in self.snapshot()? {
            handle.try_lock().map_err(|_| "Wait for the server to finish.")?.disconnect().map_err(text)?;
        }
        Ok(())
    }
}

#[tauri::command]
pub async fn review_plugin(app: State<'_, App>, id: String, version: String) -> Answer<Manifest> {
    app.plugins.host.lock().await.review(&app.api, &id, &version).await.map_err(text)
}
#[tauri::command]
pub async fn activate_plugin(app: State<'_, App>, manifest: Manifest) -> Answer<()> {
    let mut host = app.plugins.host.lock().await;
    app.plugins.disconnect(&manifest.project)?;
    host.activate(manifest).map_err(text)
}
#[tauri::command]
pub async fn change_plugin(app: State<'_, App>, id: String, action: Change) -> Answer<()> {
    let mut host = app.plugins.host.lock().await;
    app.plugins.disconnect(&id)?;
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
    let server = host
        .local(&project, serde_json::to_value(&action).map_err(text)?["op"].as_str().unwrap_or_default())
        .map_err(text)?;
    let selected = match action {
        Action::Play if server.client_on_play => Some(app.manager.lock().await.client().map_err(text)?),
        Action::Setup | Action::CreateTest => Some(app.manager.lock().await.client().map_err(text)?),
        Action::InspectBuild => {
            let selected = window
                .dialog()
                .file()
                .set_parent(&window)
                .set_title("Select a local server build")
                .blocking_pick_file();
            Some(selected.ok_or("No build selected.")?.into_path().map_err(text)?.canonicalize().map_err(text)?)
        }
        _ => None,
    };
    if let Some(client) = selected.as_deref().filter(|_| !matches!(action, Action::InspectBuild)) {
        if dred_core::client_data::status(client).map_err(text)? == dred_core::client_data::Status::Interrupted {
            return Err("Restore original files in My Addons before using this WildStar installation.".into());
        }
    }
    let runtime = app.plugins.handle(&project, &server)?;
    tauri::async_runtime::spawn_blocking(move || {
        let mut service = runtime.try_lock().map_err(|_| "Wait for the current operation.")?;
        let export = matches!(action, Action::Report);
        let status = service.request(&server.root(), action, selected.as_deref()).map_err(text)?;
        let report = if export { Some(service.report().map_err(text)?.to_owned()) } else { None };
        Ok(Reply { status, report })
    })
    .await
    .map_err(text)?
}

#[tauri::command]
pub async fn export_report(window: WebviewWindow, project: String, app: State<'_, App>) -> Answer<()> {
    let host = app.plugins.host.lock().await;
    let server = host.local(&project, "export_report").map_err(text)?;
    let contents = app
        .plugins
        .handle(&project, &server)?
        .try_lock()
        .map_err(|_| "Wait for the current operation.")?
        .report()
        .map_err(text)?
        .to_owned();
    drop(host);
    let file = window
        .dialog()
        .file()
        .set_parent(&window)
        .set_title("Save test report")
        .set_file_name(format!("{project}-test.md"))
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
pub async fn show_account(handle: tauri::AppHandle, project: String, app: State<'_, App>) -> Answer<()> {
    let server = app.plugins.host.lock().await.local(&project, "show_account").map_err(text)?;
    let path = server.account_file().map_err(text)?;
    handle.opener().reveal_item_in_dir(path).map_err(text)
}

#[tauri::command]
pub async fn runtime_offer(project: String, app: State<'_, App>) -> Answer<dred_core::local::Distribution> {
    let server = app.plugins.host.lock().await.local(&project, "install_runtime").map_err(text)?;
    server.offer().await.map_err(text)
}
#[tauri::command]
pub async fn install_runtime(
    project: String,
    app: State<'_, App>,
    reviewed: dred_core::local::Distribution,
) -> Answer<()> {
    let host = app.plugins.host.lock().await;
    let server = host.local(&project, "install_runtime").map_err(text)?;
    app.plugins.disconnect(&project)?;
    server.install(&server.root(), reviewed).await.map_err(text)
}

#[tauri::command]
pub async fn check_server_update(project: String, app: State<'_, App>) -> Answer<Option<dred_core::local::Upgrade>> {
    let server = app.plugins.host.lock().await.local(&project, "check_updates").map_err(text)?;
    server.check_upgrade(&server.root()).await.map_err(text)
}

#[tauri::command]
pub async fn update_server(project: String, app: State<'_, App>, reviewed: dred_core::local::Upgrade) -> Answer<()> {
    let host = app.plugins.host.lock().await;
    let server = host.local(&project, "check_updates").map_err(text)?;
    app.plugins.disconnect(&project)?;
    server.upgrade(&server.root(), reviewed).await.map_err(text)
}

#[tauri::command]
pub async fn stop_and_quit(handle: tauri::AppHandle, app: State<'_, App>) -> Answer<()> {
    let _host = app.plugins.host.lock().await;
    for (server, runtime) in app.plugins.snapshot()? {
        tauri::async_runtime::spawn_blocking(move || {
            runtime
                .try_lock()
                .map_err(|_| "Wait for Local Server to finish.".to_string())?
                .shutdown(&server.root())
                .map_err(text)
        })
        .await
        .map_err(text)??;
    }
    handle.exit(0);
    Ok(())
}
