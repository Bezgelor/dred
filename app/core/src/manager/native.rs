//! Native client mods (spec 1.4): program files placed next to the game client.
//! Only files a signed release declares are placed, nothing that is not DRED's
//! is replaced, and removing a mod takes away what DRED placed and no more.

use super::*;
use crate::fingerprint::hash_file;
use crate::folders;
use crate::state::{InstalledMod, ModBackup};

/// The WildStar client build native mods are made for.
pub const CLIENT_BUILD: i64 = 16042;

/// What a disabled mod's program files end with.
const OFF: &str = ".dred-off";

/// What is wrong with a mod's files on disk: an antivirus may have taken one,
/// or the player replaced it.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct ModTrouble {
    pub project: String,
    pub missing: Vec<String>,
    pub changed: Vec<String>,
}

impl Manager {
    /// Sets the client folder: the one that holds WildStar64.exe, or the
    /// install folder above it.
    pub fn set_client_dir(&mut self, picked: &Path) -> Result<()> {
        let dir = folders::client_dir(picked).filter(|d| d.is_absolute()).ok_or_else(|| {
            Error::Refused(format!(
                "{} does not hold WildStar64.exe, nor does a Client64 folder in it",
                picked.display()
            ))
        })?;
        if self.state.client_dir.as_ref() == Some(&dir) {
            return Ok(());
        }
        if !self.state.mods.is_empty() {
            if self.state.client_dir.as_ref().is_some_and(|d| d.is_dir()) {
                return Err(Error::Refused(
                    "remove your native mods first: they are in the client folder used until now".into(),
                ));
            }
            self.state.mods.clear(); // gone with their folder
        }
        self.state.client_dir = Some(dir);
        self.save()
    }

    fn client(&self) -> Result<PathBuf> {
        let d = self
            .state
            .client_dir
            .clone()
            .ok_or_else(|| Error::Refused("choose WildStar's client folder first".into()))?;
        folders::client_dir(&d)
            .filter(|found| *found == d)
            .ok_or_else(|| Error::Refused(format!("{} no longer holds WildStar64.exe", d.display())))
    }

    fn native(&self, id: &str) -> Result<&InstalledMod> {
        self.state.native(id).ok_or_else(|| Error::Refused(format!("{id} is not installed")))
    }

    pub(super) fn native_folder(&self, id: &str) -> Option<Result<PathBuf>> {
        self.state.native(id).map(|_| self.client())
    }

    /// Installs or updates a native mod; with no version, the newest on the
    /// channel. `agreed` is the file list the player was shown and accepted. An
    /// update may go without it only while it adds no file.
    pub async fn install_mod(
        &mut self,
        id: &str,
        channel: &str,
        version: Option<&str>,
        agreed: Option<&[String]>,
    ) -> Result<String> {
        let p = self.api.project(id).await?;
        if p.discovery {
            return Err(Error::Refused(format!("{} is only listed on DRED; get it from its own page", p.name)));
        }
        if p.kind != "native" {
            return Err(Error::Refused(format!("{} is not a native mod", p.name)));
        }
        let channel = self.state.native(id).map_or(channel, |m| m.channel.as_str()).to_string();
        let newest = best(&p, &channel);
        let version = match version {
            Some(v) => v.to_string(),
            None => newest.clone().ok_or_else(|| Error::Refused(format!("{} has no {channel} release", p.name)))?,
        };
        let r = self.api.release(id, &version).await?;
        if r.version != version {
            return Err(Error::Unsafe(format!("the server answered {} {version} with version {}", p.name, r.version)));
        }
        if !self.accepted(id, &r, agreed) {
            return Err(Error::Refused(format!(
                "{} {version} places files you have not agreed to; open its page to see them",
                p.name
            )));
        }
        for d in &r.dependencies {
            let have = self.state.get(&d.id).map(|i| &i.version).or(self.state.native(&d.id).map(|m| &m.version));
            let have = have.and_then(|v| Version::parse(v));
            let short = Version::parse(&d.version).is_some_and(|need| have.is_some_and(|h| h < need));
            match d.kind.as_str() {
                "incompatible" if have.is_some() => {
                    return Err(Error::Refused(format!("{} does not work with {}, which is installed", p.name, d.id)));
                }
                "required" if have.is_none() || short => {
                    return Err(Error::Refused(format!("{} needs {} {}; install that first", p.name, d.id, d.version)));
                }
                _ => {}
            }
        }
        let file = r.file.clone().ok_or_else(|| Error::Refused(format!("{} {version} has no file", p.name)))?;
        let data = self.api.download(&file).await?;
        self.install_mod_verified(&p, &r, &channel, &data)?;
        let older = match (newest.as_deref().and_then(Version::parse), Version::parse(&version)) {
            (Some(n), Some(v)) => v < n,
            _ => false,
        };
        if older {
            self.change_mod(id, |m| m.held = true)?;
        }
        Ok(format!("{} {version}", p.name))
    }

    /// Whether the player has agreed to every file the release places.
    pub(super) fn accepted(&self, id: &str, r: &Release, agreed: Option<&[String]>) -> bool {
        r.files.iter().all(|f| match agreed {
            Some(names) => names.contains(&f.name),
            None => self.state.native(id).is_some_and(|m| m.files.iter().any(|g| g.name == f.name)),
        })
    }

    /// Checks a downloaded release as for addons, and its file list against what
    /// the zip holds, then puts the files in place.
    pub fn install_mod_verified(&mut self, p: &Project, r: &Release, channel: &str, data: &[u8]) -> Result<()> {
        self.verified(p, r, data)?;
        if r.client_build != CLIENT_BUILD {
            return Err(Error::Refused(format!(
                "{} {} is made for client build {}, not {CLIENT_BUILD}",
                p.name, r.version, r.client_build
            )));
        }
        if r.files.is_empty() {
            return Err(Error::Unsafe(format!("{} {} declares no files", p.name, r.version)));
        }
        for f in &r.files {
            plain(&f.name)?;
        }
        let client = self.client()?;
        let scratch = Scratch::new(&client, "staging").map_err(|e| no_write(e, &client))?;
        fs::create_dir(scratch.0.join("new"))?;
        archive::extract_declared(data, &scratch.0.join("new"), &r.files)?;
        let prev = self.state.native(&p.id).cloned().unwrap_or_default();
        let next = InstalledMod {
            project: p.id.clone(),
            name: p.name.clone(),
            version: r.version.clone(),
            channel: channel.to_string(),
            files: r.files.clone(),
            at: state::now(),
            held: false,
            ..prev
        };
        self.put(&client, next, scratch, true)
    }

    /// Replaces a mod's files with those in the scratch folder's "new", keeping
    /// the files it had as a backup when asked to. Settings the player changed stay.
    fn put(&mut self, client: &Path, mut next: InstalledMod, scratch: Scratch, backup: bool) -> Result<()> {
        let prev = self.state.native(&next.project).cloned();
        let (mut out, mut kept) = (Vec::new(), Vec::new());
        if let Some(prev) = &prev {
            for f in &prev.files {
                let Some(at) = find(client, &on_disk(&f.name, prev.disabled))? else { continue };
                if hash_file(&at)?.0 == f.sha256 {
                    out.push((f.name.clone(), at));
                } else if is_settings(&f.name) {
                    kept.push(f.name.clone());
                } else {
                    return Err(Error::Refused(format!(
                        "{} was changed since DRED placed it; move it away first",
                        at.display()
                    )));
                }
            }
        }
        let mut place = Vec::new();
        for f in &next.files {
            if kept.contains(&f.name) {
                continue;
            }
            if let Some(o) = self.state.mods.iter().find(|m| m.project != next.project && owns(m, &f.name)) {
                return Err(Error::Refused(format!("{} also places {}, and is installed", o.name, f.name)));
            }
            let name = on_disk(&f.name, next.disabled);
            if let Some(at) = find(client, &name)? {
                if !out.iter().any(|(_, o)| *o == at) {
                    if is_settings(&f.name) {
                        continue; // the player's, from an earlier install
                    }
                    return Err(Error::Refused(format!(
                        "{} is already there and DRED did not place it; move it away first",
                        at.display()
                    )));
                }
            }
            let from = scratch.0.join("new").join(&f.name);
            if from.exists() {
                place.push((from, target(client, &name)?));
            }
        }
        free(out.iter().map(|(_, at)| at))?;

        let mut saved = None;
        if let Some(prev) = prev.filter(|p| backup && p.version != next.version) {
            if out.len() + kept.len() == prev.files.len() {
                let path = self.backups.join(checked(&prev.project)?).join(format!("{}-{}", prev.version, nanos()));
                if let Err(e) = copy_out(&out, &path) {
                    let _ = fs::remove_dir_all(&path);
                    return Err(e);
                }
                saved = Some(ModBackup { version: prev.version, files: prev.files, path, at: state::now() });
            }
        }
        let aside = scratch.0.join("old");
        let mut moves: Vec<_> = out.into_iter().map(|(name, at)| (at, aside.join(name))).collect();
        moves.extend(place);
        match run_moves(client, &moves, Some(scratch)) {
            Ok(made) => next.dirs.extend(made),
            Err(e) => {
                if let Some(b) = saved {
                    let _ = fs::remove_dir_all(b.path);
                }
                return Err(e);
            }
        }
        next.backups.extend(saved);
        while next.backups.len() > self.state.prefs.keep_backups {
            let _ = fs::remove_dir_all(next.backups.remove(0).path);
        }
        self.state.mods.retain(|m| m.project != next.project);
        self.state.mods.push(next);
        self.save()
    }

    /// Puts back the version before the last update, and holds the mod there.
    pub(super) fn rollback_mod(&mut self, id: &str) -> Result<String> {
        let mut next = self.native(id)?.clone();
        let b =
            next.backups.pop().ok_or_else(|| Error::Refused(format!("{} has no earlier version kept", next.name)))?;
        let client = self.client()?;
        let scratch = Scratch::new(&client, "staging").map_err(|e| no_write(e, &client))?;
        for f in &b.files {
            let from = b.path.join(plain(&f.name)?);
            if !from.exists() && is_settings(&f.name) {
                continue; // the player's were never moved
            }
            if hash_file(&from)?.0 != f.sha256 {
                return Err(Error::Unsafe(format!("the kept copy of {} was changed", f.name)));
            }
            copy_file(&from, &scratch.0.join("new").join(&f.name))?;
        }
        next.version = b.version.clone();
        next.files = b.files;
        next.held = true;
        next.at = state::now();
        self.put(&client, next, scratch, false)?;
        let _ = fs::remove_dir_all(&b.path);
        Ok(b.version)
    }

    /// Removes a mod's files, its backups and the folders made for it. A file
    /// changed since it was placed is the player's: it stays, and is named.
    pub fn remove_mod(&mut self, id: &str) -> Result<Vec<String>> {
        let client = self.client()?;
        let m = self.native(id)?.clone();
        let scratch = Scratch::new(&client, "old").map_err(|e| no_write(e, &client))?;
        let (mut moves, mut left) = (Vec::new(), Vec::new());
        for f in &m.files {
            let name = on_disk(plain(&f.name)?, m.disabled);
            match find(&client, &name)? {
                Some(at) if hash_file(&at)?.0 == f.sha256 => moves.push((at, scratch.0.join(&f.name))),
                Some(_) => left.push(name),
                None => {}
            }
        }
        free(moves.iter().map(|(at, _)| at))?;
        run_moves(&client, &moves, Some(scratch))?;
        for d in m.dirs.iter().rev() {
            let _ = fs::remove_dir(client.join(plain(d)?)); // only if empty
        }
        let _ = fs::remove_dir_all(self.backups.join(checked(id)?));
        self.state.mods.retain(|m| m.project != id);
        self.save()?;
        Ok(left)
    }

    /// Switches a mod off by renaming its program files, or on again.
    pub fn set_disabled(&mut self, id: &str, disabled: bool) -> Result<()> {
        let client = self.client()?;
        let m = self.native(id)?.clone();
        if m.disabled == disabled {
            return Ok(());
        }
        let mut moves = Vec::new();
        for f in m.files.iter().filter(|f| !is_settings(&f.name)) {
            let to = on_disk(plain(&f.name)?, disabled);
            let Some(from) = find(&client, &on_disk(&f.name, m.disabled))? else { continue };
            if let Some(there) = find(&client, &to)? {
                return Err(Error::Refused(format!("{} is in the way; move it away first", there.display())));
            }
            moves.push((from, target(&client, &to)?));
        }
        free(moves.iter().map(|(from, _)| from))?;
        run_moves(&client, &moves, None)?;
        self.change_mod(id, |m| m.disabled = disabled)
    }

    pub(super) fn change_mod(&mut self, id: &str, change: impl FnOnce(&mut InstalledMod)) -> Result<()> {
        let m = self.state.mods.iter_mut().find(|m| m.project == id);
        change(m.ok_or_else(|| Error::Refused(format!("{id} is not installed")))?);
        self.save()
    }

    /// The mods whose files are not as DRED placed them. Settings are the player's.
    pub fn mod_trouble(&self) -> Vec<ModTrouble> {
        let Ok(client) = self.client() else { return vec![] };
        let mut out = Vec::new();
        for m in &self.state.mods {
            let mut t = ModTrouble { project: m.project.clone(), missing: vec![], changed: vec![] };
            for f in m.files.iter().filter(|f| !is_settings(&f.name)) {
                match find(&client, &on_disk(&f.name, m.disabled)) {
                    Ok(Some(at)) if hash_file(&at).is_ok_and(|(sum, _)| sum == f.sha256) => {}
                    Ok(Some(_)) => t.changed.push(f.name.clone()),
                    _ => t.missing.push(f.name.clone()),
                }
            }
            if !(t.missing.is_empty() && t.changed.is_empty()) {
                out.push(t);
            }
        }
        out
    }
}

fn owns(m: &InstalledMod, name: &str) -> bool {
    m.files.iter().any(|f| f.name.eq_ignore_ascii_case(name))
}

/// Files a player edits: kept when a mod is updated or removed.
fn is_settings(name: &str) -> bool {
    let ext = name.rsplit('.').next().unwrap_or("").to_ascii_lowercase();
    matches!(ext.as_str(), "ini" | "cfg" | "conf" | "json" | "toml")
}

fn on_disk(name: &str, disabled: bool) -> String {
    if disabled && !is_settings(name) {
        format!("{name}{OFF}")
    } else {
        name.to_string()
    }
}

/// A file's name from a release or the state file, used only below the client folder.
fn plain(name: &str) -> Result<&str> {
    if !archive::safe_name(name) || name.ends_with('/') || name.split('/').any(archive::reserved) {
        return Err(Error::Unsafe(format!("{name:?} is not a file name a mod may use")));
    }
    Ok(name)
}

/// The file or folder of that name below `root`, whatever its case: Windows
/// and Wine see two names that differ only in case as one.
fn find(root: &Path, name: &str) -> Result<Option<PathBuf>> {
    let mut at = root.to_path_buf();
    for part in name.split('/') {
        match entry(&at, part)? {
            Some(p) => at = p,
            None => return Ok(None),
        }
    }
    Ok(Some(at))
}

fn entry(dir: &Path, name: &str) -> Result<Option<PathBuf>> {
    for e in fs::read_dir(dir)? {
        let e = e?;
        if e.file_name().to_str().is_some_and(|n| n.eq_ignore_ascii_case(name)) {
            return Ok(Some(e.path()));
        }
    }
    Ok(None)
}

/// Where a new file goes: in the folders that are there, whatever their case.
fn target(root: &Path, name: &str) -> Result<PathBuf> {
    let mut at = root.to_path_buf();
    for part in name.split('/') {
        let there = if at.is_dir() { entry(&at, part)? } else { None };
        at = there.unwrap_or_else(|| at.join(part));
    }
    Ok(at)
}

/// Refuses while the game holds one of the files open: Windows does not let a
/// loaded library be opened for writing.
fn free<'a>(files: impl Iterator<Item = &'a PathBuf>) -> Result<()> {
    for f in files {
        fs::OpenOptions::new()
            .write(true)
            .open(f)
            .map_err(|e| Error::Refused(format!("{} cannot be changed ({e}); close WildStar first", f.display())))?;
    }
    Ok(())
}

fn no_write(e: Error, client: &Path) -> Error {
    match e {
        Error::Io(e) if e.kind() == std::io::ErrorKind::PermissionDenied => Error::Refused(format!(
            "DRED may not write to {}: your account has no right to change it",
            client.display()
        )),
        e => e,
    }
}

fn copy_file(from: &Path, to: &Path) -> Result<()> {
    if let Some(dir) = to.parent() {
        fs::create_dir_all(dir)?;
    }
    fs::copy(from, to)?;
    Ok(())
}

fn copy_out(files: &[(String, PathBuf)], to: &Path) -> Result<()> {
    fs::create_dir_all(to)?;
    files.iter().try_for_each(|(name, at)| copy_file(at, &to.join(name)))
}

/// Renames files in order, making the folders they need, and returns the ones
/// made in the client folder. If one fails, the ones before it are undone. What
/// cannot be undone stays in the scratch folder, which is then kept.
fn run_moves(client: &Path, moves: &[(PathBuf, PathBuf)], scratch: Option<Scratch>) -> Result<Vec<String>> {
    let mut made = Vec::new();
    for (n, (from, to)) in moves.iter().enumerate() {
        let Err(e) = move_file(from, to, &mut made) else { continue };
        let stuck = moves[..n].iter().rev().filter(|(from, to)| state::rename(to, from).is_err()).count();
        for d in made.iter().rev() {
            let _ = fs::remove_dir(d);
        }
        return Err(match scratch {
            Some(s) if stuck > 0 => {
                let e = stranded(e, &s.0);
                std::mem::forget(s); // the only copy: not to be deleted
                e
            }
            _ => e,
        });
    }
    let inside = |d: &PathBuf| {
        let rel = d.strip_prefix(client).ok()?.to_str()?.replace('\\', "/");
        (!rel.starts_with(".dred-")).then_some(rel)
    };
    Ok(made.iter().filter_map(inside).collect())
}

fn move_file(from: &Path, to: &Path, made: &mut Vec<PathBuf>) -> Result<()> {
    let missing: Vec<&Path> = to.ancestors().skip(1).take_while(|d| !d.exists()).collect();
    for d in missing.into_iter().rev() {
        fs::create_dir(d)?;
        made.push(d.to_path_buf());
    }
    if fs::symlink_metadata(to).is_ok() {
        return Err(Error::Refused(format!("{} already exists", to.display())));
    }
    Ok(state::rename(from, to)?)
}

#[cfg(test)]
mod tests {
    use super::super::tests::{fixture, release, Fixture};
    use super::*;
    use crate::api::ReleaseFile;
    use crate::archive::tests::make_zip;

    fn light() -> Project {
        Project { id: "kit".into(), name: "Light".into(), kind: "native".into(), ..Default::default() }
    }

    /// A signed native release of these files.
    fn native(f: &Fixture, version: &str, files: &[(&str, &[u8])]) -> (Release, Vec<u8>) {
        let data = make_zip(files);
        let files = files
            .iter()
            .map(|(n, b)| ReleaseFile { name: n.to_string(), sha256: sha256_hex(b), size: b.len() as u64 })
            .collect();
        let r = release(&f.key, version, &data);
        (Release { client_build: CLIENT_BUILD, files, ..r }, data)
    }

    /// A game folder with the client in it, chosen as the player would.
    fn game() -> (Fixture, PathBuf) {
        let mut f = fixture();
        let client = f.addons.parent().unwrap().join("WildStar/Client64");
        fs::create_dir_all(&client).unwrap();
        fs::write(client.join("WildStar64.exe"), "game").unwrap();
        fs::write(client.join("d3d11.dll"), "the game's").unwrap();
        f.m.set_client_dir(client.parent().unwrap()).unwrap();
        assert_eq!(f.m.state.client_dir.as_ref(), Some(&client));
        (f, client)
    }

    fn put(f: &mut Fixture, version: &str, files: &[(&str, &[u8])]) -> Result<()> {
        let (r, data) = native(f, version, files);
        f.m.install_mod_verified(&light(), &r, "release", &data)
    }

    /// Every file and folder below the client folder, with each file's text.
    fn tree(dir: &Path) -> Vec<String> {
        fn walk(dir: &Path, rel: &str, out: &mut Vec<String>) {
            for e in fs::read_dir(dir).unwrap().flatten() {
                let name = format!("{rel}{}", e.file_name().to_str().unwrap());
                if e.path().is_dir() {
                    out.push(format!("{name}/"));
                    walk(&e.path(), &format!("{name}/"), out);
                } else {
                    out.push(format!("{name}={}", fs::read_to_string(e.path()).unwrap()));
                }
            }
        }
        let mut out = Vec::new();
        walk(dir, "", &mut out);
        out.sort();
        out
    }

    const GAME: [&str; 2] = ["WildStar64.exe=game", "d3d11.dll=the game's"];

    fn with(more: &[&str]) -> Vec<String> {
        let mut v: Vec<String> = GAME.iter().chain(more).map(|s| s.to_string()).collect();
        v.sort();
        v
    }

    #[test]
    fn install_update_rollback_remove() {
        let (mut f, client) = game();
        put(&mut f, "1.0.0", &[("version.dll", b"one"), ("light/data.bin", b"d1")]).unwrap();
        let one = with(&["light/", "light/data.bin=d1", "version.dll=one"]);
        assert_eq!(tree(&client), one);
        assert!(f.m.mod_trouble().is_empty());

        put(&mut f, "1.1.0", &[("version.dll", b"two"), ("light/new/x.bin", b"x")]).unwrap();
        assert_eq!(tree(&client), with(&["light/", "light/new/", "light/new/x.bin=x", "version.dll=two"]));
        assert_eq!(f.m.rollback("kit").unwrap(), "1.0.0");
        let m = f.m.state.native("kit").unwrap().clone();
        assert_eq!((m.version.as_str(), m.held, m.backups.len()), ("1.0.0", true, 0));
        assert!(f.m.rollback("kit").is_err(), "nothing older kept");
        assert!(f.m.mod_trouble().is_empty());

        assert!(f.m.remove_mod("kit").unwrap().is_empty());
        assert_eq!(tree(&client), with(&[]), "the folder is as it was");
        assert!(State::load(&f.m.state_path).unwrap().mods.is_empty());
    }

    #[test]
    fn disable_and_enable() {
        let (mut f, client) = game();
        put(&mut f, "1.0.0", &[("version.dll", b"one"), ("light.ini", b"i")]).unwrap();
        f.m.set_disabled("kit", true).unwrap();
        assert_eq!(tree(&client), with(&["light.ini=i", "version.dll.dred-off=one"]));
        assert!(f.m.mod_trouble().is_empty());
        // An update leaves it off, and so does going back.
        put(&mut f, "1.1.0", &[("version.dll", b"two"), ("light.ini", b"i")]).unwrap();
        assert_eq!(tree(&client), with(&["light.ini=i", "version.dll.dred-off=two"]));
        f.m.rollback("kit").unwrap();
        assert_eq!(tree(&client), with(&["light.ini=i", "version.dll.dred-off=one"]));
        // Another version.dll has come meanwhile: it is not replaced.
        fs::write(client.join("Version.DLL"), "other").unwrap();
        assert!(f.m.set_disabled("kit", false).is_err());
        fs::remove_file(client.join("Version.DLL")).unwrap();
        f.m.set_disabled("kit", false).unwrap();
        assert_eq!(tree(&client), with(&["light.ini=i", "version.dll=one"]));
        f.m.set_disabled("kit", true).unwrap();
        f.m.remove_mod("kit").unwrap();
        assert_eq!(tree(&client), with(&[]));
    }

    #[test]
    fn settings_are_the_players() {
        let (mut f, client) = game();
        put(&mut f, "1.0.0", &[("version.dll", b"one"), ("light/a.ini", b"default")]).unwrap();
        fs::write(client.join("light/a.ini"), "mine").unwrap();
        fs::write(client.join("light/made.log"), "log").unwrap();
        put(&mut f, "1.1.0", &[("version.dll", b"two"), ("light/a.ini", b"default 2")]).unwrap();
        let has = |more: &str| with(&["light/", "light/a.ini=mine", "light/made.log=log", more]);
        assert_eq!(tree(&client), has("version.dll=two"));
        f.m.rollback("kit").unwrap();
        assert_eq!(tree(&client), has("version.dll=one"));
        assert_eq!(f.m.remove_mod("kit").unwrap(), vec!["light/a.ini"]);
        assert_eq!(tree(&client), with(&["light/", "light/a.ini=mine", "light/made.log=log"]));
        // Installed again, it finds them.
        put(&mut f, "1.1.0", &[("version.dll", b"two"), ("light/a.ini", b"default 2")]).unwrap();
        assert_eq!(tree(&client), has("version.dll=two"));
    }

    #[test]
    fn leaves_what_is_not_its_own() {
        let (mut f, client) = game();
        fs::write(client.join("Version.dll"), "by hand").unwrap();
        for name in ["version.dll", "D3D11.dll", "wildstar64.exe", "version.dll/x.dll"] {
            assert!(put(&mut f, "1.0.0", &[("a/new.dll", b"a"), (name, b"one")]).is_err(), "{name}");
        }
        assert_eq!(tree(&client), with(&["Version.dll=by hand"]), "nothing is left behind");
        fs::remove_file(client.join("Version.dll")).unwrap();

        // Changed since: it is the player's now. Gone: it can be put back.
        put(&mut f, "1.0.0", &[("version.dll", b"one"), ("b.dll", b"b")]).unwrap();
        fs::write(client.join("version.dll"), "changed").unwrap();
        fs::remove_file(client.join("b.dll")).unwrap();
        let t = f.m.mod_trouble();
        assert_eq!((&t[0].missing[..], &t[0].changed[..]), (&["b.dll".into()][..], &["version.dll".into()][..]));
        assert!(put(&mut f, "1.1.0", &[("version.dll", b"two"), ("b.dll", b"b")]).is_err());
        fs::remove_file(client.join("version.dll")).unwrap();
        put(&mut f, "1.0.0", &[("version.dll", b"one"), ("b.dll", b"b")]).unwrap();
        assert!(f.m.mod_trouble().is_empty());
        fs::write(client.join("version.dll"), "changed").unwrap();
        assert_eq!(f.m.remove_mod("kit").unwrap(), vec!["version.dll"]);
        assert_eq!(tree(&client), with(&["version.dll=changed"]));
    }

    #[test]
    fn refuses_what_does_not_check() {
        let (mut f, client) = game();
        let (good, data) = native(&f, "1.0.0", &[("version.dll", b"one")]);
        let files = |n: &str, b: &[u8]| ReleaseFile { name: n.into(), sha256: sha256_hex(b), size: b.len() as u64 };
        let mut bad = vec![
            ("another client build", Release { client_build: 1, ..good.clone() }),
            ("no list", Release { files: vec![], ..good.clone() }),
            ("another file in the list", Release { files: vec![files("version.dll", b"two")], ..good.clone() }),
            ("an unlisted file", Release { files: vec![files("other.dll", b"one")], ..good.clone() }),
            (
                "one listed and not there",
                Release { files: vec![good.files[0].clone(), files("x.dll", b"x")], ..good.clone() },
            ),
            ("no signature", Release { signed: None, ..good.clone() }),
            ("withdrawn", Release { state: "withdrawn".into(), ..good.clone() }),
        ];
        for name in ["../version.dll", "/version.dll", "a\\b.dll", "nul.dll", "x/"] {
            bad.push(("a bad name", Release { files: vec![files(name, b"one")], ..good.clone() }));
        }
        for (why, r) in bad {
            assert!(f.m.install_mod_verified(&light(), &r, "release", &data).is_err(), "{why}");
        }
        assert_eq!(tree(&client), with(&[]));
        f.m.install_mod_verified(&light(), &good, "release", &data).unwrap();

        // The player's agreement covers the files they saw, and an update's only if it adds none.
        let (more, _) = native(&f, "1.1.0", &[("version.dll", b"two"), ("extra.dll", b"e")]);
        assert!(f.m.accepted("kit", &good, None));
        assert!(!f.m.accepted("kit", &more, None));
        assert!(!f.m.accepted("other", &good, None));
        assert!(f.m.accepted("kit", &more, Some(&["extra.dll".to_string(), "version.dll".to_string()])));
        // The client folder cannot be changed under an installed mod.
        assert!(f.m.set_client_dir(&f.addons.clone()).is_err());
    }

    #[test]
    fn a_failed_change_is_undone() {
        let d = tempfile::tempdir().unwrap();
        let at = |n: &str| d.path().join(n);
        fs::write(at("a"), "a").unwrap();
        fs::write(at("b"), "b").unwrap();
        let scratch = Scratch::new(d.path(), "old").unwrap();
        let moves = [(at("a"), scratch.0.join("deep/a")), (at("b"), at("new/a")), (at("gone"), at("new/b"))];
        assert!(run_moves(d.path(), &moves, Some(scratch)).is_err());
        assert_eq!(tree(d.path()), vec!["a=a", "b=b"]);
    }
}
