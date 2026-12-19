//! The DRED app's shell: Tauri commands that hand the UI's requests to the
//! core and its answers back. Nothing here touches files itself.

use dred_core::api::{Client, Project, ProjectList, Release};
use dred_core::folders::{self, Candidate};
use dred_core::manager::{Folder, Manager, Update};
use dred_core::record::Keys;
use dred_core::state::{self, Installed};
use serde::Serialize;
use std::path::PathBuf;
use tauri::async_runtime::Mutex;
use tauri::State;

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
    version: &'static str,
}

#[tauri::command]
async fn overview(app: State<'_, App>) -> Answer<Overview> {
    let m = app.manager.lock().await;
    Ok(Overview {
        server: m.state.server.clone(),
        addons_dir: m.state.addons_dir.clone(),
        installed: m.state.installed.clone(),
        version: env!("CARGO_PKG_VERSION"),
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
async fn search(app: State<'_, App>, q: String, page: i64) -> Answer<ProjectList> {
    app.api.projects(&q, "", page).await.map_err(text)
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
        .manage(App { manager: Mutex::new(manager), api, keys })
        .invoke_handler(tauri::generate_handler![
            overview,
            find_folders,
            set_addons_dir,
            scan,
            search,
            details,
            install,
            updates,
            update_all,
            rollback,
            remove
        ])
        .run(tauri::generate_context!())
        .expect("the app failed to start");
}
