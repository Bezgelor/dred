//! What the app remembers, in its own data folder: the server, the addons
//! folder, and what it manages there.

use crate::api::ReleaseFile;
use crate::error::Result;
use serde::{Deserialize, Serialize};
use std::fs;
use std::io::{self, Write};
use std::path::{Path, PathBuf};

pub const DEFAULT_SERVER: &str = "https://dred.bezgelor.com";

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(default)]
pub struct State {
    pub server: String,
    pub addons_dir: Option<PathBuf>,
    pub installed: Vec<Installed>,
    /// Explicit removals only. A scan that finds no files is never a deletion request.
    pub sync_removed: std::collections::BTreeSet<String>,
    /// The folder that holds WildStar64.exe, where native mods go.
    pub client_dir: Option<PathBuf>,
    pub mods: Vec<InstalledMod>,
    pub prefs: Prefs,
}

/// What the player chose on the Settings page.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default)]
pub struct Prefs {
    /// Hide the minimized window in the system tray, leaving DRED running.
    pub minimize_to_tray: bool,
    /// Hours between looks for updates while the app is open; 0 looks only at its start.
    pub check_hours: u32,
    /// Installs the updates a look finds without being asked.
    pub auto_update: bool,
    /// Native mods too, but never one whose update places more files.
    pub auto_native: bool,
    /// The channel a new install takes its versions from.
    pub channel: String,
    /// Earlier versions kept of each addon.
    pub keep_backups: usize,
    /// Removing an addon removes its saved settings too.
    pub delete_saves: bool,
}

impl Default for Prefs {
    fn default() -> Self {
        Prefs {
            minimize_to_tray: false,
            check_hours: 1,
            auto_update: false,
            auto_native: false,
            channel: "release".into(),
            keep_backups: 3,
            delete_saves: false,
        }
    }
}

impl Default for State {
    fn default() -> Self {
        State {
            server: DEFAULT_SERVER.to_string(),
            addons_dir: None,
            installed: Vec::new(),
            sync_removed: Default::default(),
            client_dir: None,
            mods: Vec::new(),
            prefs: Prefs::default(),
        }
    }
}

/// One addon the app manages.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct Installed {
    pub project: String,
    pub name: String,
    pub version: String,
    pub channel: String,
    /// The folders it owns in the addons folder.
    pub folders: Vec<String>,
    /// "installed" by the app, or "adopted" when found already in place.
    pub how: String,
    pub at: u64,
    /// The player chose this version over a newer one, so no update is offered.
    #[serde(default)]
    pub held: bool,
    /// Earlier versions kept for rollback, newest last.
    #[serde(default)]
    pub backups: Vec<Backup>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct Backup {
    pub version: String,
    pub folders: Vec<String>,
    /// The folder holding the copies, in the app's data folder.
    pub path: PathBuf,
    /// How many saved-settings files were copied with it.
    #[serde(default)]
    pub settings: usize,
    pub at: u64,
}

/// One native mod the app manages (spec 1.4).
#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
#[serde(default)]
pub struct InstalledMod {
    /// Keep alternate location checks available for offline re-enabling.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub component: Option<crate::api::ComponentRules>,
    /// An existing GitHub binary managed in place.
    pub upstream: bool,
    pub project: String,
    pub name: String,
    pub version: String,
    pub channel: String,
    /// The files it placed in the client folder, as their release declares them.
    pub files: Vec<ReleaseFile>,
    /// The folders made for them, outermost first.
    pub dirs: Vec<String>,
    /// Its program files are renamed, so that the game does not load them.
    pub disabled: bool,
    pub held: bool,
    pub at: u64,
    pub backups: Vec<ModBackup>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
#[serde(default)]
pub struct ModBackup {
    pub upstream: bool,
    pub version: String,
    pub files: Vec<ReleaseFile>,
    pub path: PathBuf,
    pub at: u64,
}

impl State {
    /// Reads the state file; a missing file is a first start.
    pub fn load(path: &Path) -> Result<State> {
        match fs::read(path) {
            Ok(b) => Ok(serde_json::from_slice(&b)?),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(State::default()),
            Err(e) => Err(e.into()),
        }
    }

    /// Writes the state file whole, through a temporary file, so a crash
    /// leaves the old state or the new one and never half of either.
    pub fn save(&self, path: &Path) -> Result<()> {
        if let Some(dir) = path.parent() {
            fs::create_dir_all(dir)?;
        }
        save_bytes(path, &path.with_extension("json.tmp"), &serde_json::to_vec_pretty(self)?).map_err(Into::into)
    }

    pub fn get(&self, project: &str) -> Option<&Installed> {
        self.installed.iter().find(|i| i.project == project)
    }

    pub fn get_mut(&mut self, project: &str) -> Option<&mut Installed> {
        self.installed.iter_mut().find(|i| i.project == project)
    }

    pub fn native(&self, project: &str) -> Option<&InstalledMod> {
        self.mods.iter().find(|m| m.project == project)
    }

    /// The project that owns an addon folder, if any (case ignored, as on Windows).
    pub fn owner_of(&self, folder: &str) -> Option<&Installed> {
        self.installed.iter().find(|i| i.folders.iter().any(|f| f.eq_ignore_ascii_case(folder)))
    }
}

/// Leave the previous metadata intact and release the staging space on failure.
pub(crate) fn save_bytes(path: &Path, tmp: &Path, bytes: &[u8]) -> io::Result<()> {
    let mut file = fs::File::create(tmp)?;
    let written = file.write_all(bytes).and_then(|_| file.sync_all());
    drop(file);
    let result = written.and_then(|_| rename(tmp, path));
    if result.is_err() {
        let _ = fs::remove_file(tmp);
    }
    result
}

/// Whether Windows refused because a program has the file open, or a file below the folder.
pub(crate) fn in_use(e: &io::Error) -> bool {
    const ACCESS_DENIED: i32 = 5;
    const SHARING_VIOLATION: i32 = 32;
    const LOCK_VIOLATION: i32 = 33;
    cfg!(windows) && matches!(e.raw_os_error(), Some(ACCESS_DENIED | SHARING_VIOLATION | LOCK_VIOLATION))
}

/// Renames a file or folder. On Windows an antivirus opens new files to read them, and
/// until it is done they cannot be moved: it is tried again for about a second.
pub(crate) fn rename(from: &Path, to: &Path) -> io::Result<()> {
    let mut wait = std::time::Duration::from_millis(10);
    loop {
        match fs::rename(from, to) {
            Err(e) if in_use(&e) && wait.as_millis() < 1000 => {
                std::thread::sleep(wait);
                wait *= 2;
            }
            done => return done,
        }
    }
}

/// A private test binary must never open a player's usual profile.
pub const PRIVATE_PREVIEW: bool = cfg!(debug_assertions) && option_env!("DRED_PRIVATE_PREVIEW").is_some();

/// The app's data folder.
pub fn data_dir() -> PathBuf {
    if PRIVATE_PREVIEW {
        return std::env::current_exe().expect("preview executable").with_file_name("profile");
    }
    dirs::data_dir().unwrap_or_else(std::env::temp_dir).join("dred")
}

pub fn now() -> u64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_secs()).unwrap_or(0)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn tray_is_opt_in_for_new_and_existing_installs() {
        let d = tempfile::tempdir().unwrap();
        let p = d.path().join("state.json");
        assert!(!State::load(&p).unwrap().prefs.minimize_to_tray);
        fs::write(&p, r#"{"prefs":{"check_hours":6}}"#).unwrap();
        let mut s = State::load(&p).unwrap();
        assert!(!s.prefs.minimize_to_tray);
        s.prefs.minimize_to_tray = true;
        s.save(&p).unwrap();
        let prefs = State::load(&p).unwrap().prefs;
        assert!(prefs.minimize_to_tray);
        assert_eq!(prefs.check_hours, 6);
    }

    #[test]
    fn failed_metadata_commit_removes_the_temporary_file() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("state.json");
        fs::create_dir(&path).unwrap();
        assert!(State::default().save(&path).is_err());
        assert!(path.is_dir());
        assert!(!path.with_extension("json.tmp").exists());
    }

    #[test]
    fn round_trip() {
        let d = tempfile::tempdir().unwrap();
        let p = d.path().join("sub/state.json");
        assert_eq!(State::load(&p).unwrap().server, DEFAULT_SERVER);
        let mut s = State::default();
        s.installed.push(Installed {
            project: "kit".into(),
            name: "Kit".into(),
            version: "1.0.0".into(),
            channel: "release".into(),
            folders: vec!["Kit".into()],
            how: "installed".into(),
            at: 1,
            held: false,
            backups: vec![],
        });
        s.save(&p).unwrap();
        let back = State::load(&p).unwrap();
        assert_eq!(back.installed, s.installed);
        assert_eq!(back.owner_of("kit").unwrap().project, "kit");
        assert!(back.owner_of("Other").is_none());
    }
}
