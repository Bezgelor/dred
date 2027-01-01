//! The DRED app's shell: Tauri commands that hand the UI's requests to the
//! core and its answers back. Only the native save dialog chooses where to export Activity.

mod link;
mod plugins;
mod tray;
mod update;

use dred_core::api::{Client, Project, ProjectList, Release, Search};
use dred_core::client_data;
use dred_core::folders::{self, Candidate};
use dred_core::manager::{Checked, Folder, InstallResult, LocalMod, Manager, ModMatch, ModTrouble, Outdated, Takeover};
use dred_core::record::Keys;
use dred_core::state::{self, Installed, InstalledMod, Prefs};
use dred_core::toc::CLIENT_API;
use serde::Serialize;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use tauri::async_runtime::Mutex;
use tauri::{AppHandle, Emitter, Manager as _, State};
use tauri_plugin_deep_link::DeepLinkExt;
use tauri_plugin_dialog::DialogExt;
use tauri_plugin_opener::OpenerExt;

/// The manager does one change at a time; browsing uses its own client and
/// never waits for one.
struct App {
    plugins: plugins::Plugins,
    manager: Mutex<Manager>,
    // A window event must never wait for a download holding the manager.
    minimize_to_tray: AtomicBool,
    api: Client,
    keys: Keys,
    /// The addon a `dred://install/...` link named, until the window takes it.
    asked: std::sync::Mutex<Option<String>>,
}

type Answer<T> = Result<T, String>;

fn text<E: std::fmt::Display>(e: E) -> String {
    e.to_string()
}

#[derive(Serialize)]
struct RuntimeInfo {
    ready: bool,
    offered: bool,
}

#[derive(Serialize)]
struct Overview {
    sync_connected: bool,
    client_data: client_data::Info,
    runtimes: std::collections::HashMap<String, RuntimeInfo>,
    plugins: Vec<dred_core::plugins::Installed>,
    server: String,
    addons_dir: Option<PathBuf>,
    addons_warning: Option<String>,
    installed: Vec<Installed>,
    outdated: Vec<Outdated>,
    /// Where native mods go, the ones there, and those whose files are not as they were placed.
    client_dir: Option<PathBuf>,
    client_warning: Option<String>,
    wsmod_settings: bool,
    mods: Vec<InstalledMod>,
    mod_trouble: Vec<ModTrouble>,
    /// The game runs under Wine here, which loads a mod only when told to.
    wine: bool,
    mac: bool,
    /// The Wine command of the player's Bezgelor install, on macOS.
    bezgelor_wine: Option<PathBuf>,
    prefs: Prefs,
    client_api: i64,
    version: &'static str,
    /// This build looks for new versions of itself.
    self_update: bool,
}

#[tauri::command]
async fn overview(app: State<'_, App>) -> Answer<Overview> {
    let plugins = app.plugins.host.lock().await.list();
    let m = app.manager.lock().await;
    Ok(Overview {
        sync_connected: m.sync_connected(),
        client_data: client_data::info(m.state.client_dir.as_deref(), &app.keys),
        runtimes: plugins
            .iter()
            .filter_map(|p| {
                let server = p.manifest.server()?;
                Some((
                    p.manifest.project.clone(),
                    RuntimeInfo { ready: dred_core::local::installed(&server.root()), offered: server.offered() },
                ))
            })
            .collect(),
        plugins,
        server: m.state.server.clone(),
        addons_dir: m.state.addons_dir.clone(),
        addons_warning: m.addons_warning(),
        installed: m.state.installed.clone(),
        outdated: m.outdated(),
        client_dir: m.state.client_dir.clone(),
        client_warning: m.client_warning(),
        #[cfg(windows)]
        wsmod_settings: m.needs_wsmod_settings(),
        #[cfg(not(windows))]
        wsmod_settings: false,
        mods: m.state.mods.clone(),
        mod_trouble: m.mod_trouble(),
        wine: !cfg!(windows),
        mac: cfg!(target_os = "macos"),
        bezgelor_wine: m
            .state
            .addons_dir
            .as_deref()
            .filter(|_| cfg!(target_os = "macos"))
            .and_then(dred_core::folders::bezgelor_wine),
        prefs: m.state.prefs.clone(),
        client_api: CLIENT_API,
        version: env!("CARGO_PKG_VERSION"),
        self_update: update::supported(),
    })
}

/// No path supplied by the webview can choose which files are read.
#[tauri::command]
async fn verify_installation(app: State<'_, App>, expected_client: PathBuf) -> Answer<client_data::Verification> {
    let m = app.manager.lock().await;
    let client = m
        .state
        .client_dir
        .clone()
        .filter(|p| *p == expected_client)
        .ok_or("The WildStar folder changed. Check Settings and try again.")?;
    let keys = app.keys.clone();
    tauri::async_runtime::spawn_blocking(move || client_data::verify_installation(&client, &keys)).await.map_err(text)
}

/// Only the configured installation. The displayed path is a stale-dialog check.
#[tauri::command]
async fn change_client_data(
    app: State<'_, App>,
    action: client_data::Action,
    expected_client: PathBuf,
    id: String,
    version: String,
) -> Answer<()> {
    let m = app.manager.lock().await;
    let client = m.client().map_err(|_| "Check the Client64 folder in Settings. DRED needs WildStar64.exe.")?;
    if client != expected_client {
        return Err("The WildStar folder changed. Check Settings and try again.".into());
    }
    let keys = app.keys.clone();
    let package = if matches!(action, client_data::Action::Install | client_data::Action::Update) {
        Some(client_data::Package::download(&app.api, &keys, &id, &version).await.map_err(text)?)
    } else {
        None
    };
    tauri::async_runtime::spawn_blocking(move || client_data::change(&client, action, &id, &version, package, &keys))
        .await
        .map_err(text)?
        .map_err(text)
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
fn find_clients() -> Vec<Candidate> {
    folders::clients()
}

#[tauri::command]
async fn set_client_dir(app: State<'_, App>, path: String) -> Answer<()> {
    app.manager.lock().await.set_client_dir(&PathBuf::from(path)).map_err(text)
}

/// Only the installed WSMod's own settings folder. The UI cannot supply a path.
#[tauri::command]
async fn allow_wsmod_settings(app: State<'_, App>) -> Answer<()> {
    #[cfg(windows)]
    {
        app.manager.lock().await.allow_wsmod_settings().map_err(text)
    }
    #[cfg(not(windows))]
    {
        let _ = app;
        Err("This option is for Windows only.".into())
    }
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
    local: Option<LocalMod>,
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
    let mut project = app.api.project(&id).await.map_err(text)?;
    let os = std::env::consts::OS;
    project.components.retain(|offer| offer.rules.supports(os));
    if project.component.as_ref().is_some_and(|c| !c.supports(os)) {
        return Err("This component is unavailable on this system.".into());
    }
    let releases = app.api.releases(&id).await.map_err(text)?;
    if project.kind == "plugin" {
        for r in releases.iter().filter(|r| r.project == id && matches!(r.state.as_str(), "withdrawn" | "deleted")) {
            app.plugins.withdraw(&id, &r.version).await?;
        }
    }
    let local = if project.kind == "native" {
        app.manager.lock().await.local_mod(&project, &releases).unwrap_or_else(|e| Some(LocalMod::Unavailable(text(e))))
    } else {
        None
    };
    let releases = releases.into_iter().map(|r| Listed { trusted: app.keys.check(&r).is_ok(), release: r }).collect();
    Ok(Details { project, releases, local })
}

#[tauri::command]
async fn adopt_mod(app: State<'_, App>, id: String, offer: ModMatch) -> Answer<String> {
    app.manager.lock().await.adopt_mod(&id, &offer).await.map_err(text)
}

#[tauri::command]
async fn install(
    app: State<'_, App>,
    id: String,
    channel: String,
    version: Option<String>,
    agreed: Vec<Takeover>,
) -> Answer<InstallResult> {
    app.manager.lock().await.install_request(&id, &channel, version.as_deref(), &agreed).await.map_err(text)
}

/// Installs a native mod. `agreed` is the file list the player was shown and
/// accepted; the core refuses anything beyond it.
#[tauri::command]
async fn install_mod(
    app: State<'_, App>,
    id: String,
    channel: String,
    version: Option<String>,
    agreed: Option<Vec<String>>,
    parent: Option<String>,
) -> Answer<String> {
    let mut m = app.manager.lock().await;
    if let Some(parent) = parent {
        return m
            .install_component(
                &parent,
                &id,
                version.as_deref().ok_or("Missing component version")?,
                agreed.as_deref().ok_or("Confirm the component files")?,
            )
            .await
            .map_err(text);
    }
    m.install_mod(&id, &channel, version.as_deref(), agreed.as_deref()).await.map_err(text)
}

#[tauri::command]
async fn set_disabled(app: State<'_, App>, id: String, disabled: bool) -> Answer<()> {
    app.manager.lock().await.set_disabled(&id, disabled).map_err(text)
}

/// Removes a native mod, and names the files left because they were changed.
#[tauri::command]
async fn remove_mod(app: State<'_, App>, id: String) -> Answer<Vec<String>> {
    app.manager.lock().await.remove_mod(&id).map_err(text)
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
async fn connect_sync(app: State<'_, App>, code: String) -> Answer<()> {
    app.manager.lock().await.connect_sync(code.trim()).await.map_err(text)
}

#[tauri::command]
async fn disconnect_sync(app: State<'_, App>) -> Answer<()> {
    app.manager.lock().await.disconnect_sync().map_err(text)
}

#[tauri::command]
async fn sync_addons(app: State<'_, App>) -> Answer<Vec<String>> {
    app.manager.lock().await.sync_addons().await.map_err(text)
}

#[tauri::command]
async fn set_prefs(app: State<'_, App>, prefs: Prefs) -> Answer<()> {
    let enabled = prefs.minimize_to_tray;
    let mut manager = app.manager.lock().await;
    manager.set_prefs(prefs).map_err(text)?;
    app.minimize_to_tray.store(enabled, Ordering::Relaxed);
    Ok(())
}

#[derive(Default, Serialize)]
struct Updated {
    checked: Checked,
    done: Vec<String>,
    failed: Vec<String>,
    errors: Vec<String>,
    phases: std::collections::HashMap<String, &'static str>,
}

/// One catalogue pass for both startup and the Check button. All writes still go
/// through the manager in order, including dependency resolution and backups.
#[tauri::command]
async fn update_all(app: State<'_, App>, handle: AppHandle, auto: bool, run: Option<u32>) -> Answer<Updated> {
    let mut m = app.manager.lock().await;
    let mut out = Updated::default();
    let mut progress = |id: &str, phase: &'static str| {
        out.phases.insert(id.to_owned(), phase);
        if let Some(run) = run {
            let _ = handle.emit("addon-progress", (run, id, phase));
        }
    };
    let results = m
        .check_each(|id, result| {
            let phase = match result {
                Err(_) => "check-failed",
                Ok(c) if c.listings.is_empty() => "unlisted",
                Ok(c) if !c.withdrawn.is_empty() && c.updates.is_empty() => "withdrawn",
                Ok(c) => match c.updates.first() {
                    Some(u) if !auto || m.unasked(u) => "queued",
                    Some(_) => "available",
                    None => "current",
                },
            };
            progress(id, phase);
        })
        .await;
    for (id, result) in results {
        match result {
            Ok(c) => out.checked.extend(c),
            Err(e) => out.errors.push(format!("Could not check {id}: {e}")),
        }
    }
    for u in &out.checked.updates {
        if auto && !m.unasked(u) {
            continue;
        }
        progress(&u.project, "updating");
        match m.apply_update(u, auto).await {
            Ok(names) => {
                progress(&u.project, "updated");
                out.done.extend(names);
            }
            Err(e) => {
                progress(&u.project, "update-failed");
                out.failed.push(format!("{}: {e}", u.name));
            }
        }
    }
    Ok(out)
}

#[tauri::command]
async fn rollback(app: State<'_, App>, id: String) -> Answer<String> {
    app.manager.lock().await.rollback(&id).map_err(text)
}

#[tauri::command]
async fn remove(app: State<'_, App>, id: String) -> Answer<()> {
    app.manager.lock().await.remove(&id).map_err(text)
}

/// An addon's own page or source, in the system browser.
#[tauri::command]
fn open_link(handle: AppHandle, url: String) -> Answer<()> {
    let url = link::web_address(&url).ok_or("only web addresses can be opened")?;
    handle.opener().open_url(url, None::<&str>).map_err(text)
}

/// An installed addon's folder, in the system's file manager.
#[tauri::command]
async fn open_folder(handle: AppHandle, app: State<'_, App>, id: String) -> Answer<()> {
    let dir = app.manager.lock().await.folder_of(&id).map_err(text)?;
    handle.opener().open_path(dir.to_string_lossy(), None::<&str>).map_err(text)
}

#[tauri::command]
async fn open_unmanaged(handle: AppHandle, app: State<'_, App>, addons: PathBuf, name: String) -> Answer<()> {
    let dir = app.manager.lock().await.unmanaged_folder(&addons, &name).map_err(text)?;
    handle.opener().open_path(dir.to_string_lossy(), None::<&str>).map_err(text)
}

#[tauri::command]
async fn remove_unmanaged(app: State<'_, App>, addons: PathBuf, name: String) -> Answer<PathBuf> {
    app.manager.lock().await.remove_unmanaged(&addons, &name).map_err(text)
}

/// The UI can ask for a save dialog, but cannot supply a destination.
#[tauri::command]
async fn export_log(window: tauri::WebviewWindow, contents: String) -> Answer<bool> {
    let file = window
        .dialog()
        .file()
        .set_parent(&window)
        .set_title("Export the last 24 hours of DRED activity")
        .set_file_name("DRED-activity.txt")
        .add_filter("Text file", &["txt"])
        .blocking_save_file();
    let Some(file) = file else { return Ok(false) };
    let path = file.into_path().map_err(text)?;
    save_log(&path, &contents)?;
    Ok(true)
}

fn save_log(path: &std::path::Path, contents: &str) -> Answer<()> {
    if !path.extension().is_some_and(|ext| ext.eq_ignore_ascii_case("txt")) {
        return Err("Choose a filename ending in .txt for the activity log.".into());
    }
    let version = env!("CARGO_PKG_VERSION");
    let os = std::env::consts::OS;
    let log = format!("DRED {version} ({os}) — Activity\n{contents}");
    std::fs::write(path, log).map_err(|e| format!("Could not save the activity log ({e})."))
}

#[test]
fn activity_export_only_writes_text_files() {
    let dir = tempfile::tempdir().unwrap();
    let file = dir.path().join("activity.txt");
    save_log(&file, "Closed WildStar").unwrap();
    let saved = std::fs::read_to_string(file).unwrap();
    assert!(saved.starts_with("DRED ") && saved.ends_with("Closed WildStar"));
    let other = dir.path().join("state.json");
    std::fs::write(&other, "{}").unwrap();
    assert!(save_log(&other, "log").is_err());
    assert_eq!(std::fs::read_to_string(other).unwrap(), "{}");
}

/// The licences of the code the app is built from (notices.mjs writes them).
#[tauri::command]
fn licences() -> &'static str {
    include_str!("../licences.txt")
}

/// The addon the last link asked for, once.
#[tauri::command]
fn take_asked(app: State<'_, App>) -> Option<String> {
    app.asked.lock().ok()?.take()
}

/// Shows the addon a `dred://install/...` link names. It only opens the page:
/// installing stays a click.
fn asked_for(handle: &AppHandle, urls: impl IntoIterator<Item = String>) {
    let Some(id) = urls.into_iter().find_map(|u| link::project_of(&u)) else { return };
    tray::restore(handle);
    // Kept first, then told: the window asks for it when it hears, or when it is ready.
    if let Ok(mut asked) = handle.state::<App>().asked.lock() {
        *asked = Some(id);
    }
    let _ = handle.emit("open-project", ());
}

/// A newer version of the app itself.
#[derive(Serialize)]
struct NewApp {
    version: String,
    notes: String,
}

#[tauri::command]
async fn app_update() -> Answer<Option<NewApp>> {
    if state::PRIVATE_PREVIEW {
        return Ok(None);
    }
    tauri::async_runtime::spawn_blocking(update::find).await.map_err(text)?
}

/// Keep the manager locked until exit so no addon is left half changed.
#[tauri::command]
async fn install_app_update(handle: AppHandle, app: State<'_, App>, version: String) -> Answer<()> {
    if state::PRIVATE_PREVIEW {
        return Err("This private preview cannot update DRED.".into());
    }
    app.plugins.idle()?;
    let _busy = app.manager.lock().await;
    tauri::async_runtime::spawn_blocking(move || update::install(&version))
        .await
        .map_err(text)?
        .map_err(|e| format!("DRED was not updated. {e}"))?;
    #[cfg(windows)]
    handle.exit(0); // The NSIS installer relaunches DRED after replacing it.
    #[cfg(not(windows))]
    {
        handle.restart()
    }
    #[cfg(windows)]
    Ok(())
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
    let plugins = plugins::Plugins::new(dred_core::plugins::Host::new(
        &state::data_dir(),
        keys.clone(),
        std::env::args_os().any(|a| a == "--no-plugins"),
    ));
    let minimize_to_tray = AtomicBool::new(manager.state.prefs.minimize_to_tray);
    tauri::Builder::default()
        // First, so that a second start hands its link to the running app and exits.
        .plugin(tauri_plugin_single_instance::init(|app, _, _| tray::restore(app)))
        .plugin(tauri_plugin_deep_link::init())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_dialog::init())
        .manage(App { plugins, manager: Mutex::new(manager), minimize_to_tray, api, keys, asked: Default::default() })
        .on_window_event(tray::window_event)
        .setup(|app| {
            let handle = app.handle().clone();
            // The link that started the app, and the ones that arrive while it runs.
            if let Ok(Some(urls)) = app.deep_link().get_current() {
                asked_for(&handle, urls.iter().map(|u| u.to_string()));
            }
            app.deep_link().on_open_url(move |e| asked_for(&handle, e.urls().iter().map(|u| u.to_string())));
            if state::PRIVATE_PREVIEW {
                return Ok(());
            }
            // An AppImage or a bare executable has no installer to claim the scheme.
            #[cfg(any(target_os = "linux", windows))]
            if let Err(e) = app.deep_link().register("dred") {
                eprintln!("dred: the website's Install button will not open the app: {e}");
            }
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            overview,
            verify_installation,
            change_client_data,
            plugins::review_plugin,
            plugins::activate_plugin,
            plugins::change_plugin,
            plugins::local_action,
            plugins::show_account,
            plugins::export_report,
            plugins::stop_and_quit,
            plugins::runtime_offer,
            plugins::install_runtime,
            plugins::check_server_update,
            plugins::update_server,
            connect_sync,
            disconnect_sync,
            sync_addons,
            export_log,
            find_folders,
            open_link,
            open_folder,
            open_unmanaged,
            remove_unmanaged,
            take_asked,
            licences,
            set_addons_dir,
            scan,
            search,
            details,
            install,
            find_clients,
            set_client_dir,
            allow_wsmod_settings,
            install_mod,
            adopt_mod,
            set_disabled,
            remove_mod,
            set_held,
            set_channel,
            set_prefs,
            update_all,
            rollback,
            remove,
            app_update,
            install_app_update
        ])
        .run(tauri::generate_context!())
        .expect("the app failed to start");
}
