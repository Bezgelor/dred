//! Finding WildStar's addons folder (spec 6.1): in %APPDATA% on Windows; inside
//! a Wine or Proton prefix on Linux, the Steam Deck and macOS. The player can
//! always pick another folder.

use serde::Serialize;
use std::fs;
use std::path::{Path, PathBuf};

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Candidate {
    pub path: PathBuf,
    /// Where it was found: "Windows", "Bezgelor prefix", "Steam (Proton)" and so on.
    pub source: String,
    /// Whether the Addons folder itself exists yet (WildStar makes it only
    /// when an addon is first installed by hand).
    pub exists: bool,
}

/// Every addons folder that looks real on this machine, best first.
pub fn candidates() -> Vec<Candidate> {
    let mut out = Vec::new();
    if cfg!(windows) {
        if let Some(roaming) = dirs::config_dir() {
            push_roaming(&mut out, &roaming, "Windows");
        }
        return out;
    }
    for (prefix, source) in prefixes() {
        from_prefix(&mut out, &prefix, &source);
    }
    out
}

/// The Addons folder under a roaming application-data folder, if WildStar has
/// been run there.
fn push_roaming(out: &mut Vec<Candidate>, roaming: &Path, source: &str) {
    let game = roaming.join("NCSOFT").join("WildStar");
    if !game.is_dir() {
        return;
    }
    let path = game.join("Addons");
    if out.iter().any(|c| c.path == path) {
        return;
    }
    let exists = path.is_dir();
    out.push(Candidate { path, source: source.to_string(), exists });
}

/// Every user's roaming folder inside one Wine prefix.
pub fn from_prefix(out: &mut Vec<Candidate>, prefix: &Path, source: &str) {
    let Ok(users) = fs::read_dir(prefix.join("drive_c").join("users")) else {
        return;
    };
    let mut users: Vec<PathBuf> = users.flatten().map(|e| e.path()).collect();
    users.sort();
    for u in users {
        if u.file_name().is_some_and(|n| n == "Public") {
            continue;
        }
        push_roaming(out, &u.join("AppData").join("Roaming"), source);
    }
}

/// WildStar's program, which the client folder is known by.
const CLIENT_EXE: &str = "WildStar64.exe";

/// The folder that holds WildStar64.exe, given it or the install folder above it.
pub fn client_dir(picked: &Path) -> Option<PathBuf> {
    [picked.to_path_buf(), picked.join("Client64")].into_iter().find(|d| d.join(CLIENT_EXE).is_file())
}

/// Every client folder found on this machine, best first.
pub fn clients() -> Vec<Candidate> {
    let mut out = standard_clients();
    // macOS asks the player before an app may read the Desktop, so it is left out there.
    if let Some(path) = dirs::desktop_dir().filter(|_| !cfg!(target_os = "macos")) {
        desktop_clients(&mut out, &path);
    }
    out
}

fn standard_clients() -> Vec<Candidate> {
    let mut out = Vec::new();
    if cfg!(windows) {
        for var in ["ProgramFiles(x86)", "ProgramFiles"] {
            if let Some(p) = std::env::var_os(var).map(PathBuf::from) {
                push_client(&mut out, &p.join("NCSOFT").join("WildStar"), "Windows");
                push_client(&mut out, &p.join("Steam/steamapps/common/WildStar"), "Steam");
            }
        }
        for p in ["C:\\WildStar", "C:\\Games\\WildStar"] {
            push_client(&mut out, Path::new(p), "Windows");
        }
        return out;
    }
    if let Some(home) = dirs::home_dir() {
        if let Some(p) = bezgelor_config(&config_dir(&home), "CLIENT_DIR") {
            push_client(&mut out, &p, "Bezgelor install");
        }
        for lib in steam_libraries(&home) {
            push_client(&mut out, &lib.join("steamapps/common/WildStar"), "Steam");
        }
    }
    for (prefix, source) in prefixes() {
        for p in ["Program Files (x86)/NCSOFT/WildStar", "Program Files/NCSOFT/WildStar", "WildStar"] {
            push_client(&mut out, &prefix.join("drive_c").join(p), &source);
        }
    }
    out
}

// A portable install can have any name. Only inspect immediate directories
// and their Client64 child, without walking the player's other files.
fn desktop_clients(out: &mut Vec<Candidate>, desktop: &Path) {
    let Ok(entries) = fs::read_dir(desktop) else { return };
    for entry in entries.flatten().filter(|e| e.file_type().is_ok_and(|t| t.is_dir())) {
        push_client(out, &entry.path(), "Desktop");
    }
}

/// Adds an install's client folder, unless it is there under another path (a
/// Wine prefix often links to the install).
fn push_client(out: &mut Vec<Candidate>, install: &Path, source: &str) {
    let Some(path) = client_dir(install) else { return };
    let real = |p: &Path| fs::canonicalize(p).unwrap_or_else(|_| p.to_path_buf());
    if !out.iter().any(|c| real(&c.path) == real(&path)) {
        out.push(Candidate { path, source: source.to_string(), exists: true });
    }
}

fn config_dir(home: &Path) -> PathBuf {
    std::env::var_os("XDG_CONFIG_HOME").map(PathBuf::from).unwrap_or_else(|| home.join(".config"))
}

/// A folder named in the configuration bezgelor-linux.sh or bezgelor-macos.sh writes.
fn bezgelor_config(config: &Path, key: &str) -> Option<PathBuf> {
    ["linux.conf", "macos.conf"].iter().find_map(|name| {
        let text = fs::read_to_string(config.join("bezgelor").join(name)).ok()?;
        config_value(&text, key).filter(|p| !p.is_empty()).map(PathBuf::from)
    })
}

/// The Wine command bezgelor-macos.sh puts beside its prefix, if that prefix holds this Addons folder.
pub fn bezgelor_wine(addons: &Path) -> Option<PathBuf> {
    let drive = addons.ancestors().find(|p| p.file_name().is_some_and(|n| n == "drive_c"))?;
    let wine = drive.parent()?.parent()?.join("bin/wine");
    wine.is_file().then_some(wine)
}

/// Steam's library folders, its own first.
fn steam_libraries(home: &Path) -> Vec<PathBuf> {
    let mut out = Vec::new();
    for root in [".steam/steam", ".local/share/Steam", ".var/app/com.valvesoftware.Steam/.local/share/Steam"] {
        let root = home.join(root);
        out.push(root.clone());
        if let Ok(vdf) = fs::read_to_string(root.join("steamapps").join("libraryfolders.vdf")) {
            out.extend(library_paths(&vdf).into_iter().map(PathBuf::from));
        }
    }
    out
}

/// The Wine prefixes worth looking in, most likely first.
fn prefixes() -> Vec<(PathBuf, String)> {
    let mut out = Vec::new();
    let Some(home) = dirs::home_dir() else {
        return out;
    };
    // The prefix bezgelor-linux.sh makes, or the one its configuration names.
    if let Some(p) = bezgelor_config(&config_dir(&home), "PREFIX") {
        out.push((p, "Bezgelor prefix".to_string()));
    }
    let data = std::env::var_os("XDG_DATA_HOME").map(PathBuf::from).unwrap_or_else(|| home.join(".local/share"));
    out.push((data.join("bezgelor").join("prefix"), "Bezgelor prefix".to_string()));
    // The one bezgelor-macos.sh makes.
    out.push((data.join("bezgelor/macos/prefix"), "Bezgelor prefix".to_string()));
    // Steam's Proton prefixes, in every Steam library.
    for lib in steam_libraries(&home) {
        let Ok(games) = fs::read_dir(lib.join("steamapps").join("compatdata")) else {
            continue;
        };
        for g in games.flatten() {
            out.push((g.path().join("pfx"), "Steam (Proton)".to_string()));
        }
    }
    // CrossOver on macOS, then a plain Wine prefix.
    if let Ok(bottles) = fs::read_dir(home.join("Library/Application Support/CrossOver/Bottles")) {
        for b in bottles.flatten() {
            out.push((b.path(), "CrossOver".to_string()));
        }
    }
    out.push((home.join(".wine"), "Wine".to_string()));
    out
}

/// KEY="value" from a shell-style file, read and never run, as the installer
/// reads its own.
fn config_value(text: &str, key: &str) -> Option<String> {
    text.lines().rev().find_map(|l| {
        let v = l.trim().strip_prefix(key)?.strip_prefix('=')?;
        Some(v.trim_matches('"').to_string())
    })
}

/// The "path" values of Steam's libraryfolders.vdf.
fn library_paths(vdf: &str) -> Vec<String> {
    vdf.lines()
        .filter_map(|l| {
            let mut q = l.split('"').skip(1).step_by(2);
            if q.next()? != "path" {
                return None;
            }
            q.next().map(|p| p.replace("\\\\", "\\"))
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn finds_in_a_prefix() {
        let d = tempfile::tempdir().unwrap();
        let roaming = d.path().join("drive_c/users/steamuser/AppData/Roaming");
        fs::create_dir_all(roaming.join("NCSOFT/WildStar")).unwrap();
        fs::create_dir_all(d.path().join("drive_c/users/Public/AppData/Roaming/NCSOFT/WildStar")).unwrap();
        let mut out = Vec::new();
        from_prefix(&mut out, d.path(), "Test");
        assert_eq!(
            out,
            vec![Candidate { path: roaming.join("NCSOFT/WildStar/Addons"), source: "Test".into(), exists: false }]
        );
        fs::create_dir_all(roaming.join("NCSOFT/WildStar/Addons")).unwrap();
        let mut out = Vec::new();
        from_prefix(&mut out, d.path(), "Test");
        from_prefix(&mut out, d.path(), "Again");
        assert_eq!(out.len(), 1);
        assert!(out[0].exists);
    }

    #[test]
    fn finds_the_client() {
        let d = tempfile::tempdir().unwrap();
        let exe = d.path().join("WildStar/Client64");
        fs::create_dir_all(&exe).unwrap();
        assert_eq!(client_dir(&d.path().join("WildStar")), None);
        fs::write(exe.join(CLIENT_EXE), "").unwrap();
        assert_eq!(client_dir(&d.path().join("WildStar")), Some(exe.clone()));
        assert_eq!(client_dir(&exe), Some(exe.clone()));
        let mut out = Vec::new();
        push_client(&mut out, &d.path().join("WildStar"), "One");
        push_client(&mut out, &exe, "Two");
        assert_eq!(out, vec![Candidate { path: exe, source: "One".into(), exists: true }]);
    }

    #[test]
    fn desktop_clients_are_shallow_and_unique() {
        let desktop = tempfile::tempdir().unwrap();
        for name in ["My game/Client64", "Another copy", "Downloads/unrelated/game"] {
            let dir = desktop.path().join(name);
            fs::create_dir_all(&dir).unwrap();
            fs::write(dir.join(CLIENT_EXE), "game").unwrap();
        }
        let mut found = Vec::new();
        desktop_clients(&mut found, desktop.path());
        desktop_clients(&mut found, desktop.path());
        assert_eq!(found.len(), 2);
        assert!(found.iter().any(|c| c.path == desktop.path().join("My game/Client64")));
        assert!(found.iter().any(|c| c.path == desktop.path().join("Another copy")));
    }

    #[test]
    fn reads_the_bezgelor_install_on_a_mac() {
        let d = tempfile::tempdir().unwrap();
        fs::create_dir_all(d.path().join("bezgelor")).unwrap();
        assert_eq!(bezgelor_config(d.path(), "CLIENT_DIR"), None);
        fs::write(d.path().join("bezgelor/macos.conf"), "SERVER=x\nCLIENT_DIR=/Users/me/My Games/WildStar\n").unwrap();
        assert_eq!(bezgelor_config(d.path(), "CLIENT_DIR"), Some("/Users/me/My Games/WildStar".into()));

        let addons = d.path().join("macos/prefix/drive_c/users/crossover/AppData/Roaming/NCSOFT/WildStar/Addons");
        assert_eq!(bezgelor_wine(&addons), None);
        let wine = d.path().join("macos/bin/wine");
        fs::create_dir_all(wine.parent().unwrap()).unwrap();
        fs::write(&wine, "").unwrap();
        assert_eq!(bezgelor_wine(&addons), Some(wine));
        assert_eq!(bezgelor_wine(d.path()), None);
    }

    #[test]
    fn reads_configs() {
        assert_eq!(config_value("SERVER=\"x\"\nPREFIX=\"/games/ws\"\n", "PREFIX").as_deref(), Some("/games/ws"));
        assert_eq!(config_value("PREFIXES=\"no\"", "PREFIX"), None);
        let vdf = "\"libraryfolders\"\n{\n\t\"0\"\n\t{\n\t\t\"path\"\t\t\"/mnt/games/Steam\"\n\t\t\"label\"\t\t\"\"\n\t}\n}\n";
        assert_eq!(library_paths(vdf), vec!["/mnt/games/Steam"]);
    }
}
