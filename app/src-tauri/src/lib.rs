//! The DRED app's shell: Tauri commands that hand the UI's requests to the
//! core and its answers back. Nothing here touches files itself.

mod update;

use dred_core::api::{Client, Project, ProjectList, Release, Search};
use dred_core::folders::{self, Candidate};
use dred_core::manager::{Folder, Manager, Outdated, Update};
use dred_core::record::Keys;
use dred_core::state::{self, Installed};
use dred_core::toc::CLIENT_API;
use serde::Serialize;
use std::path::PathBuf;
use tauri::async_runtime::Mutex;
use tauri::{AppHandle, State};

/// The manager does one change at a time; browsing uses its own client and
/// never waits for one.
struct App {
    manager: Mutex<Manager>,
    api: Client,
    keys: Keys,
}

type Answer<T> = Result<T, String>;

fn text<E: std::fmt::Display>(e: E) -> String {
    e.to_string()
}

#[derive(Serialize)]
struct Overview {
    server: String,
    addons_dir: Option<PathBuf>,
    installed: Vec<Installed>,
    outdated: Vec<Outdated>,
    client_api: i64,
    version: &'static str,
    /// This build looks for new versions of itself.
    self_update: bool,
}

#[tauri::command]
async fn overview(app: State<'_, App>) -> Answer<Overview> {
    let m = app.manager.lock().await;
    Ok(Overview {
        server: m.state.server.clone(),
        addons_dir: m.state.addons_dir.clone(),
        installed: m.state.installed.clone(),
        outdated: m.outdated(),
        client_api: CLIENT_API,
        version: env!("CARGO_PKG_VERSION"),
        self_update: update::Source::built_in().is_some(),
    })
}

#[tauri::command]
fn find_folders() -> Vec<Candidate> {
    folders::candidates()
}

#[tauri::command]
async fn set_addons_dir(app: State<'_, App>, path: String) -> Answer<()> {
    app.manager.lock().await.set_addons_dir(PathBuf::from(path)).map_err(text)
}

#[tauri::command]
async fn scan(app: State<'_, App>) -> Answer<Vec<Folder>> {
    app.manager.lock().await.scan().await.map_err(text)
}

#[tauri::command]
async fn search(app: State<'_, App>, search: Search) -> Answer<ProjectList> {
    app.api.projects(&search).await.map_err(text)
}

/// What an addon's page shows.
#[derive(Serialize)]
struct Details {
    project: Project,
    releases: Vec<Listed>,
}

#[derive(Serialize)]
struct Listed {
    #[serde(flatten)]
    release: Release,
    /// Its signature checks against a key built into the app.
    trusted: bool,
}

#[tauri::command]
async fn details(app: State<'_, App>, id: String) -> Answer<Details> {
    let project = app.api.project(&id).await.map_err(text)?;
    let releases = app.api.releases(&id).await.map_err(text)?;
    let releases = releases.into_iter().map(|r| Listed { trusted: app.keys.check(&r).is_ok(), release: r }).collect();
    Ok(Details { project, releases })
}

#[tauri::command]
async fn install(app: State<'_, App>, id: String, channel: String) -> Answer<Vec<String>> {
    app.manager.lock().await.install(&id, &channel).await.map_err(text)
}

#[tauri::command]
async fn install_version(app: State<'_, App>, id: String, version: String) -> Answer<Vec<String>> {
    app.manager.lock().await.install_version(&id, &version).await.map_err(text)
}

#[tauri::command]
async fn set_held(app: State<'_, App>, id: String, held: bool) -> Answer<()> {
    app.manager.lock().await.set_held(&id, held).map_err(text)
}

#[tauri::command]
async fn set_channel(app: State<'_, App>, id: String, channel: String) -> Answer<()> {
    app.manager.lock().await.set_channel(&id, &channel).map_err(text)
}

#[tauri::command]
async fn updates(app: State<'_, App>) -> Answer<Vec<Update>> {
    app.manager.lock().await.updates().await.map_err(text)
}

#[tauri::command]
async fn update_all(app: State<'_, App>) -> Answer<Vec<String>> {
    let mut m = app.manager.lock().await;
    let mut done = Vec::new();
    for u in m.updates().await.map_err(text)? {
        match m.install(&u.project, &u.channel).await {
            Ok(names) => done.extend(names),
            Err(e) => done.push(format!("{}: {e}", u.name)),
        }
    }
    Ok(done)
}

#[tauri::command]
async fn rollback(app: State<'_, App>, id: String) -> Answer<String> {
    app.manager.lock().await.rollback(&id).map_err(text)
}

#[tauri::command]
async fn remove(app: State<'_, App>, id: String) -> Answer<()> {
    app.manager.lock().await.remove(&id).map_err(text)
}

/// A newer version of the app itself.
#[derive(Serialize)]
struct NewApp {
    version: String,
    notes: String,
}

#[tauri::command]
async fn app_update(handle: AppHandle) -> Answer<Option<NewApp>> {
    let found = update::find(&handle).await.map_err(text)?;
    Ok(found.map(|u| NewApp { version: u.version, notes: u.body.unwrap_or_default() }))
}

/// Installs the version the player was shown, and starts it.
#[tauri::command]
async fn install_app_update(handle: AppHandle, app: State<'_, App>, version: String) -> Answer<()> {
    let found = update::find(&handle).await.map_err(text)?.filter(|u| u.version == version);
    let u = found.ok_or("that version is no longer on offer; check again")?;
    let bytes = u.download(|_, _| {}, || {}).await.map_err(|e| format!("the app was not updated: {e}"))?;
    // Held until the app is gone, so that no addon is left half changed.
    let _busy = app.manager.lock().await;
    u.install(bytes).map_err(|e| format!("the app was not updated: {e}"))?;
    handle.restart()
}

pub fn run() {
    let manager = Manager::open(&state::data_dir()).unwrap_or_else(|e| {
        // A state file the app cannot read must not stop it: start clean and keep the old file.
        eprintln!("dred: starting with a fresh state: {e}");
        let data = state::data_dir();
        let _ = std::fs::rename(data.join("state.json"), data.join("state.json.unreadable"));
        Manager::open(&data).expect("a fresh state always opens")
    });
    let (api, keys) = (manager.api(), manager.keys());
    tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_updater::Builder::new().build())
        .manage(App { manager: Mutex::new(manager), api, keys })
        .invoke_handler(tauri::generate_handler![
            overview,
            find_folders,
            set_addons_dir,
            scan,
            search,
            details,
            install,
            install_version,
            set_held,
            set_channel,
            updates,
            update_all,
            rollback,
            remove,
            app_update,
            install_app_update
        ])
        .run(tauri::generate_context!())
        .expect("the app failed to start");
}
