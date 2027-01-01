//! Native client mods (spec 1.4): program files placed next to the game client.
//! Only files a signed release declares are placed, nothing that is not DRED's
//! is replaced, and removing a mod takes away what DRED placed and no more.

use super::*;
use crate::api::{ComponentRules, ReleaseFile};
use crate::fingerprint::hash_file;
use crate::folders;
use crate::state::{InstalledMod, ModBackup};
use std::collections::HashMap;

#[cfg(any(windows, test))]
mod protected;
#[cfg(windows)]
mod shell;

/// The WildStar client build native mods are made for.
pub const CLIENT_BUILD: i64 = 16042;

/// What a disabled mod's program files end with.
const OFF: &str = ".dred-off";

/// A potential match from the catalogue. The signed zip must corroborate the
/// file list before we can manage any of the player's existing files.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct ModMatch {
    project: String,
    client: PathBuf,
    version: String,
    sha256: String,
    files: Vec<String>,
    upstream: Option<ReleaseFile>,
}

#[derive(Debug, PartialEq, Eq, Serialize)]
pub enum LocalMod {
    Match(ModMatch),
    Upstream(String),
    Conflict(String),
    Unavailable(String),
}

/// What is wrong with a mod's files on disk: an antivirus may have taken one,
/// or the player replaced it.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct ModTrouble {
    pub project: String,
    pub missing: Vec<String>,
    pub changed: Vec<String>,
}

enum Request<'a> {
    Install,
    Adopt(&'a ModMatch),
    Component(&'a str),
}

fn check_component(client: &Path, rules: &ComponentRules) -> Result<()> {
    if !rules.supports(std::env::consts::OS) {
        return Err(Error::Refused("This component is unavailable on this system.".into()));
    }
    for name in &rules.conflicts {
        if find(client, plain(name)?)?.is_some() {
            return Err(Error::Refused(format!("{name} is already installed. DRED left it alone.")));
        }
    }
    Ok(())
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

    /// The wizard and Settings probe the same operation the installer needs.
    /// Choosing a protected client is valid and never prompts for elevation.
    pub fn client_warning(&self) -> Option<String> {
        self.state.client_dir.as_ref()?;
        let client = match self.client() {
            Ok(client) => client,
            Err(e) => return Some(e.to_string()),
        };
        match Scratch::new(&client, "check") {
            Ok(_) => None,
            Err(e) if cfg!(windows) && approval_needed(&e, true) =>
                Some("Windows will ask for administrator approval to change native mods in this folder. Start these updates in My Addons. Regular addons still work.".into()),
            Err(e) => Some(no_write(e, &client).to_string()),
        }
    }

    /// Check the saved executable location without probing write access. Local
    /// Server only reads the client, including installations under Program Files.
    pub fn client(&self) -> Result<PathBuf> {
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

    /// Check for a manual installation without uploading any local file information.
    pub fn local_mod(&self, p: &Project, releases: &[Release]) -> Result<Option<LocalMod>> {
        if p.kind != "native" || p.discovery || self.state.client_dir.is_none() || self.state.native(&p.id).is_some() {
            return Ok(None);
        }
        let client = self.client()?;
        if let Some(rules) = &p.component {
            check_component(&client, rules)?;
            for r in releases.iter().filter(|r| {
                r.project == p.id && r.state == "published" && r.channel == "release" && self.keys.check(r).is_ok()
            }) {
                for f in &r.files {
                    if find(&client, plain(&f.name)?)?.is_some() {
                        return Ok(Some(LocalMod::Conflict(f.name.clone())));
                    }
                }
            }
            return Ok(None);
        }
        let mut conflict = None;
        let mut matches = Vec::new();
        // Many releases use the same paths. Hash each local file once per check.
        let mut hashes = HashMap::new();
        for r in releases {
            if r.project != p.id
                || r.state != "published"
                || r.client_build != CLIENT_BUILD
                || self.keys.check(r).is_err()
            {
                continue;
            }
            let mut complete = true;
            let mut program = false;
            for f in &r.files {
                let Some(path) = find(&client, plain(&f.name)?)? else {
                    complete = false;
                    continue;
                };
                if !is_settings(&f.name) {
                    conflict.get_or_insert_with(|| f.name.clone());
                    program |= f.name.to_ascii_lowercase().ends_with(".dll");
                }
                if self.state.mods.iter().any(|m| owns(m, &f.name))
                    || f.name.eq_ignore_ascii_case("WildStar64.exe")
                    || !fs::metadata(&path).is_ok_and(|m| m.is_file() && m.len() == f.size)
                    || f.size > archive::MAX_EXPANDED
                    || hashes
                        .entry(path.clone())
                        .or_insert_with(|| hash_file(&path).ok())
                        .as_ref()
                        .is_none_or(|(hash, size)| *size != f.size || *hash != f.sha256)
                {
                    complete = false;
                }
            }
            if complete && program {
                if let (Some(v), Some(file)) = (Version::parse(&r.version), &r.file) {
                    matches.push((
                        v,
                        ModMatch {
                            project: p.id.clone(),
                            client: client.clone(),
                            version: r.version.clone(),
                            sha256: file.sha256.clone(),
                            upstream: None,
                            files: r.files.iter().map(|f| f.name.clone()).collect(),
                        },
                    ));
                }
            }
        }
        // The author's build can differ byte for byte from ours. The GitHub
        // fingerprint identifies only that DLL, never the rest of the folder.
        let mut known = None;
        for f in &p.upstream {
            let Some(v) = Version::parse(&f.version) else { continue };
            if f.client_build != CLIENT_BUILD
                || !f.name.to_ascii_lowercase().ends_with(".dll")
                || f.size == 0
                || f.size > archive::MAX_EXPANDED
                || self.state.mods.iter().any(|m| owns(m, &f.name))
            {
                continue;
            }
            let Some(path) = find(&client, plain(&f.name)?)? else { continue };
            if !fs::metadata(&path).is_ok_and(|m| m.is_file() && m.len() == f.size)
                || hashes
                    .entry(path.clone())
                    .or_insert_with(|| hash_file(&path).ok())
                    .as_ref()
                    .is_none_or(|(hash, size)| *size != f.size || *hash != f.sha256)
            {
                continue;
            }
            if known.is_none_or(|prev| v > prev) {
                known = Some(v)
            }
            if let Some(r) = releases.iter().find(|r| {
                r.version == f.version
                    && r.project == p.id
                    && r.state == "published"
                    && r.channel == "release"
                    && r.client_build == CLIENT_BUILD
                    && r.files.iter().any(|g| g.name == f.name)
                    && self.keys.check(r).is_ok()
            }) {
                if let Some(file) = &r.file {
                    matches.push((
                        v,
                        ModMatch {
                            project: p.id.clone(),
                            client: client.clone(),
                            version: f.version.clone(),
                            sha256: file.sha256.clone(),
                            files: vec![f.name.clone()],
                            upstream: Some(ReleaseFile {
                                name: f.name.clone(),
                                sha256: f.sha256.clone(),
                                size: f.size,
                            }),
                        },
                    ));
                }
            }
        }
        if let Some(v) = known {
            if !matches.iter().any(|(m, _)| *m >= v) {
                return Ok(Some(LocalMod::Upstream(v.to_string())));
            }
        }
        Ok(matches
            .into_iter()
            .max_by_key(|(v, m)| (*v, m.upstream.is_none()))
            .map(|(_, m)| LocalMod::Match(m))
            .or_else(|| conflict.map(LocalMod::Conflict)))
    }

    /// Adoption records ownership only. Never fall through to a normal install,
    /// even if the game folder or its contents changed during confirmation.
    pub async fn adopt_mod(&mut self, id: &str, offer: &ModMatch) -> Result<String> {
        self.apply_mod(id, "release", Some(&offer.version), Some(&offer.files), Request::Adopt(offer), false).await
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
        self.apply_mod(id, channel, version, agreed, Request::Install, true).await
    }

    pub(super) async fn auto_mod(&mut self, u: &Update) -> Result<String> {
        if let Some(warning) = self.client_warning() {
            return Err(Error::Refused(warning));
        }
        self.apply_mod(&u.project, &u.channel, None, None, Request::Install, false).await
    }

    pub async fn install_component(
        &mut self,
        parent: &str,
        id: &str,
        version: &str,
        agreed: &[String],
    ) -> Result<String> {
        self.apply_mod(id, "release", Some(version), Some(agreed), Request::Component(parent), true).await
    }

    async fn apply_mod(
        &mut self,
        id: &str,
        channel: &str,
        version: Option<&str>,
        agreed: Option<&[String]>,
        request: Request<'_>,
        interactive: bool,
    ) -> Result<String> {
        let p = self.api.project(id).await?;
        if p.id != id {
            return Err(Error::Unsafe("The server returned a different project.".into()));
        }
        if p.discovery {
            return Err(Error::Refused(format!("{} is only listed on DRED; get it from its own page", p.name)));
        }
        if p.kind != "native" {
            return Err(Error::Refused(format!("{} is not a native mod", p.name)));
        }
        let adoption = match request {
            Request::Component(parent) => {
                if self.state.get(parent).is_none() && self.state.native(parent).is_none() {
                    return Err(Error::Refused("Install the main project first.".into()));
                }
                let owner = self.api.project(parent).await?;
                if owner.id != parent
                    || !matches!(owner.kind.as_str(), "native" | "addon")
                    || owner.component.is_some()
                    || self.state.native(id).is_some()
                    || p.component.is_none()
                    || p.state != "listed"
                    || version != p.latest.get("release").map(String::as_str)
                    || !owner.components.iter().any(|c| c.id == id && c.rules.supports(std::env::consts::OS))
                {
                    return Err(Error::Refused(
                        "The component offer changed. Reopen the project and check again.".into(),
                    ));
                }
                None
            }
            _ if p.component.is_some() && (self.state.native(id).is_none() || matches!(request, Request::Adopt(_))) => {
                return Err(Error::Refused("Add this component through a project that recommends it.".into()));
            }
            Request::Adopt(offer) => Some(offer),
            Request::Install => None,
        };
        if let Some(rules) = &p.component {
            check_component(&self.client()?, rules)?;
        }
        let channel = self.state.native(id).map_or(channel, |m| m.channel.as_str()).to_string();
        let newest = best(&p, &channel);
        if let (None, Some(current), Some(latest)) = (version, self.state.native(id), newest.as_deref()) {
            if Version::parse(latest) < Version::parse(&current.version) {
                return Err(Error::Refused(format!(
                    "{} {} is newer than {latest}. Keeping your version.",
                    p.name, current.version
                )));
            }
        }
        let version = match version {
            Some(v) => v.to_string(),
            None => newest.clone().ok_or_else(|| Error::Refused(format!("{} has no {channel} release", p.name)))?,
        };
        let r = self.api.release(id, &version).await?;
        if r.version != version {
            return Err(Error::Unsafe(format!("the server answered {} {version} with version {}", p.name, r.version)));
        }
        // Adoption never places release files. Its exact, possibly smaller,
        // set is checked against the verified archive and local copy below.
        if adoption.is_none() && !self.accepted(id, &r, agreed) {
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
        if let Some(offer) = adoption {
            self.adopt_verified(&p, &r, &data, offer)?;
            return Ok(format!("{} {version}", p.name));
        }
        self.place_mod(&p, &r, &channel, &data, interactive)?;
        let older = match (newest.as_deref().and_then(Version::parse), Version::parse(&version)) {
            (Some(n), Some(v)) => v < n,
            _ => false,
        };
        if older {
            self.change_mod(id, |m| m.held = true)?;
        }
        Ok(format!("{} {version}", p.name))
    }

    fn adopt_verified(&mut self, p: &Project, r: &Release, data: &[u8], offer: &ModMatch) -> Result<()> {
        self.verified(p, r, data)?;
        // Only the archive digest is signed, not the API's individual file hashes.
        let scratch = Scratch::new(&std::env::temp_dir(), "verify")?;
        archive::extract_declared(data, &scratch.0, &r.files)?;
        if self.local_mod(p, std::slice::from_ref(r))? != Some(LocalMod::Match(offer.clone())) {
            return Err(Error::Refused("The installed files or release changed. Check the mod again.".into()));
        }
        self.state.mods.push(InstalledMod {
            project: p.id.clone(),
            name: p.name.clone(),
            version: r.version.clone(),
            channel: r.channel.clone(),
            upstream: offer.upstream.is_some(),
            files: offer.upstream.clone().map_or_else(|| r.files.clone(), |f| vec![f]),
            at: state::now(),
            ..Default::default()
        });
        if let Err(e) = self.save() {
            self.state.mods.pop();
            return Err(e);
        }
        Ok(())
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
        self.place_mod(p, r, channel, data, true)
    }

    fn place_mod(&mut self, p: &Project, r: &Release, channel: &str, data: &[u8], interactive: bool) -> Result<()> {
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
        if p.component.is_some() && (r.channel != "release" || r.state != "published") {
            return Err(Error::Refused("Components need a published stable release.".into()));
        }
        let scratch = mod_scratch(&client, interactive)?;
        fs::create_dir(scratch.0.join("new"))?;
        archive::extract_declared(data, &scratch.0.join("new"), &r.files)?;
        let prev = self.state.native(&p.id).cloned().unwrap_or_default();
        let next = InstalledMod {
            component: p.component.clone(),
            project: p.id.clone(),
            name: p.name.clone(),
            version: r.version.clone(),
            channel: channel.to_string(),
            files: r.files.clone(),
            at: state::now(),
            held: false,
            upstream: false,
            ..prev
        };
        self.put(&client, next, scratch, true)
    }

    /// Replaces a mod's files with those in the scratch folder's "new", keeping
    /// the files it had as a backup when asked to. Settings the player changed stay.
    fn put(&mut self, client: &Path, mut next: InstalledMod, scratch: Scratch, backup: bool) -> Result<()> {
        if let Some(rules) = &next.component {
            check_component(client, rules)?;
        }
        let prev = self.state.native(&next.project).cloned();
        let action = format!("{} {}", if backup { "update" } else { "restore" }, next.name);
        let (mut out, mut kept) = (Vec::new(), Vec::new());
        if let Some(prev) = &prev {
            for f in &prev.files {
                let Some(at) = find(client, &on_disk(&f.name, prev.disabled))? else { continue };
                if hash_file(&at).map_err(|e| mod_access(&action, &at, e))?.0 == f.sha256 {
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
        if scratch.0.parent() == Some(client) {
            free(&action, out.iter().map(|(_, at)| at))?;
        }

        let mut saved = None;
        if let Some(prev) = prev.filter(|p| backup && p.version != next.version) {
            if out.len() + kept.len() == prev.files.len() {
                let path = self.backups.join(checked(&prev.project)?).join(format!("{}-{}", prev.version, nanos()));
                if let Err(e) = copy_out(&out, &path) {
                    let _ = fs::remove_dir_all(&path);
                    return Err(e);
                }
                saved = Some(ModBackup {
                    upstream: prev.upstream,
                    version: prev.version,
                    files: prev.files,
                    path,
                    at: state::now(),
                });
            }
        }
        let aside = scratch.0.join("old");
        let mut moves: Vec<_> = out.into_iter().map(|(name, at)| (at, aside.join(name))).collect();
        moves.extend(place);
        match commit_mod(client, &moves, scratch, &next.files) {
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
        let scratch = mod_scratch(&client, true)?;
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
        next.upstream = b.upstream;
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
        let scratch = mod_scratch(&client, true)?;
        let (mut moves, mut left) = (Vec::new(), Vec::new());
        for f in &m.files {
            let name = on_disk(plain(&f.name)?, m.disabled);
            match find(&client, &name)? {
                Some(at) if hash_file(&at)?.0 == f.sha256 => moves.push((at, scratch.0.join(&f.name))),
                Some(_) => left.push(name),
                None => {}
            }
        }
        if scratch.0.parent() == Some(&client) {
            free(&format!("remove {}", m.name), moves.iter().map(|(at, _)| at))?;
        }
        commit_mod(&client, &moves, scratch, &[])?;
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
        if let (false, Some(rules)) = (disabled, &m.component) {
            check_component(&client, rules)?;
        }
        let mut moves = Vec::new();
        for f in m.files.iter().filter(|f| !is_settings(&f.name)) {
            let to = on_disk(plain(&f.name)?, disabled);
            let enabling_component = !disabled && m.component.is_some();
            let Some(from) = find(&client, &on_disk(&f.name, m.disabled))? else {
                if enabling_component {
                    return Err(Error::Refused(format!(
                        "{} is missing. Repair {} before enabling it.",
                        f.name, m.name
                    )));
                }
                continue;
            };
            if enabling_component && hash_file(&from)?.0 != f.sha256 {
                return Err(Error::Refused(format!("{} has changed. DRED left {} disabled.", f.name, m.name)));
            }
            if let Some(there) = find(&client, &to)? {
                return Err(Error::Refused(format!("{} is in the way; move it away first", there.display())));
            }
            moves.push((from, target(&client, &to)?));
        }
        #[cfg(windows)]
        if let Err(e) = Scratch::new(&client, "check") {
            if approval_needed(&e, true) {
                shell::apply(&client, &moves, None, &[])?;
                return self.change_mod(id, |m| m.disabled = disabled);
            }
            return Err(no_write(e, &client));
        }
        free(
            &format!("switch {} {}", m.name, if disabled { "off" } else { "on" }),
            moves.iter().map(|(from, _)| from),
        )?;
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
            let meta = fs::symlink_metadata(e.path())?;
            #[cfg(windows)]
            let linked = {
                use std::os::windows::fs::MetadataExt;
                meta.file_attributes() & 0x400 != 0 // FILE_ATTRIBUTE_REPARSE_POINT, including junctions
            };
            #[cfg(not(windows))]
            let linked = meta.is_symlink();
            if linked {
                return Err(Error::Refused(format!("{} is a link. DRED will leave it alone.", e.path().display())));
            }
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
fn free<'a>(action: &str, files: impl Iterator<Item = &'a PathBuf>) -> Result<()> {
    for f in files {
        fs::OpenOptions::new().write(true).open(f).map_err(|e| mod_access(action, f, e))?;
    }
    Ok(())
}

fn mod_access(action: &str, file: &Path, e: std::io::Error) -> Error {
    if state::in_use(&e) || e.kind() == std::io::ErrorKind::ExecutableFileBusy {
        // Windows can also report access denied for a loaded DLL.
        let hint = if e.kind() == std::io::ErrorKind::PermissionDenied {
            " If the game is already closed, check your write permissions."
        } else {
            ""
        };
        return Error::Refused(format!("Close WildStar to {action}, then try again.{hint}"));
    }
    Error::Refused(format!("DRED couldn’t access {} ({e}).", file.display()))
}

fn approval_needed(e: &Error, interactive: bool) -> bool {
    interactive && matches!(e, Error::Io(err) if err.kind() == std::io::ErrorKind::PermissionDenied)
}

fn mod_scratch(client: &Path, interactive: bool) -> Result<Scratch> {
    match Scratch::new(client, "staging") {
        Ok(s) => Ok(s),
        Err(e) if cfg!(windows) && approval_needed(&e, interactive) => Scratch::new(&std::env::temp_dir(), "native"),
        Err(e) if cfg!(windows) && approval_needed(&e, true) => {
            Err(Error::Refused("Windows needs administrator approval. Choose Update in My Addons.".into()))
        }
        Err(e) => Err(no_write(e, client)),
    }
}

fn commit_mod(
    client: &Path,
    moves: &[(PathBuf, PathBuf)],
    scratch: Scratch,
    _incoming: &[ReleaseFile],
) -> Result<Vec<String>> {
    #[cfg(windows)]
    if scratch.0.parent() != Some(client) {
        return shell::apply(client, moves, Some(scratch), _incoming);
    }
    run_moves(client, moves, Some(scratch))
}

fn no_write(e: Error, client: &Path) -> Error {
    match e {
        Error::Io(e) if e.kind() == std::io::ErrorKind::PermissionDenied => Error::Refused(format!(
            "DRED can’t save native mods in {}. Check the Client folder in Settings and choose a game installation you can write to.",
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

    #[test]
    fn components_fail_closed_outside_the_configured_platforms() {
        let rules = ComponentRules { windows: true, linux: true, ..Default::default() };
        for os in ["windows", "linux"] {
            assert!(rules.supports(os));
        }
        for os in ["macos", "android", "unknown"] {
            assert!(!rules.supports(os));
        }
        let (mut f, client) = game();
        let before = tree(&client);
        let p = Project { component: Some(ComponentRules::default()), ..light() };
        let (r, data) = native(&f, "1.0.0", &[("render.dll", b"new")]);
        assert!(f.m.install_mod_verified(&p, &r, "release", &data).is_err());
        assert_eq!(tree(&client), before);
    }

    #[test]
    #[cfg(any(windows, target_os = "linux"))]
    fn optional_component_respects_manual_files_even_after_consent() {
        let (mut f, client) = game();
        let p = Project {
            component: Some(ComponentRules {
                windows: true,
                linux: true,
                conflicts: vec!["extra/Render.dll".into()],
                ..Default::default()
            }),
            ..light()
        };
        let (r, data) = native(&f, "1.0.0", &[("render.dll", b"new"), ("other.dll", b"second")]);
        let inspect = |f: &Fixture| f.m.local_mod(&p, std::slice::from_ref(&r)).unwrap();
        fs::write(client.join("RENDER.dll"), "new").unwrap();
        assert!(matches!(inspect(&f), Some(LocalMod::Conflict(_))));
        assert!(f.m.install_mod_verified(&p, &r, "release", &data).is_err());
        fs::remove_file(client.join("RENDER.dll")).unwrap();
        assert!(inspect(&f).is_none());
        fs::create_dir(client.join("Extra")).unwrap();
        let custom = client.join("Extra/render.dll");
        fs::write(&custom, "manual").unwrap();
        let before = tree(&client);
        assert!(f.m.install_mod_verified(&p, &r, "release", &data).is_err());
        assert_eq!(tree(&client), before);
        fs::remove_file(&custom).unwrap();
        f.m.install_mod_verified(&p, &r, "release", &data).unwrap();
        f.m.set_disabled("kit", true).unwrap();
        fs::write(&custom, "manual").unwrap();
        assert!(f.m.set_disabled("kit", false).is_err());
        f.m.remove_mod("kit").unwrap();
        assert_eq!(tree(&client), before);
    }

    // WSMod 0.4.1's documented addon-installer layout. Only the test data
    // knows these paths. A real project supplies them via its approved build.
    #[test]
    #[cfg(any(windows, target_os = "linux"))]
    fn paired_component_preserves_the_loader_and_manual_copies() {
        let (mut f, client) = game();
        let pair = ["wsmod/mods/d3d11.dll", "wsmod/mods/dxgi.dll"];
        let p = Project {
            component: Some(ComponentRules {
                windows: true,
                linux: true,
                conflicts: vec!["d3d11.dll".into(), "dxgi.dll".into()],
                ..Default::default()
            }),
            ..light()
        };
        fs::write(client.join("version.dll"), "loader").unwrap();
        let (r, data) = native(&f, "1.0.0", &[(pair[0], b"first"), (pair[1], b"second")]);
        fs::remove_file(client.join("d3d11.dll")).unwrap(); // fixture's fake game DLL
        fs::create_dir_all(client.join("wsmod/mods")).unwrap();
        fs::write(client.join("wsmod/settings.ini"), "player").unwrap();
        for name in ["D3D11.dll", "dxgi.dll", "wsmod/mods/d3d11.dll", "wsmod/mods/DXGI.DLL"] {
            fs::write(client.join(name), "manual").unwrap();
            let before = tree(&client);
            assert!(f.m.install_mod_verified(&p, &r, "release", &data).is_err(), "{name}");
            assert_eq!(tree(&client), before);
            fs::remove_file(client.join(name)).unwrap();
        }
        let original = tree(&client);
        f.m.install_mod_verified(&p, &r, "release", &data).unwrap();
        let installed = tree(&client);
        let (r2, data2) = native(&f, "1.0.1", &[(pair[0], b"new1"), (pair[1], b"new2")]);
        f.m.install_mod_verified(&p, &r2, "release", &data2).unwrap();
        assert_eq!(fs::read(client.join(pair[0])).unwrap(), b"new1");
        assert_eq!(fs::read(client.join(pair[1])).unwrap(), b"new2");
        f.m.rollback_mod("kit").unwrap();
        assert_eq!(tree(&client), installed);
        f.m.set_disabled("kit", true).unwrap();
        let off = client.join(on_disk(pair[1], true));
        fs::remove_file(&off).unwrap();
        assert!(f.m.set_disabled("kit", false).is_err());
        assert!(!client.join(pair[0]).exists());
        fs::write(&off, "changed").unwrap();
        assert!(f.m.set_disabled("kit", false).is_err());
        fs::write(&off, "second").unwrap();
        f.m.set_disabled("kit", false).unwrap();
        assert_eq!(tree(&client), installed);
        f.m.remove_mod("kit").unwrap();
        assert_eq!(tree(&client), original);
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

    #[test]
    fn wsmod_notices_leave_the_runtime_directory_to_the_game() {
        let (mut f, client) = game();
        let files: &[(&str, &[u8])] = &[
            ("version.dll", b"mod"),
            ("WSMod-docs/LICENSE.txt", b"license"),
            ("WSMod-docs/THIRD_PARTY_NOTICES.txt", b"notice"),
        ];
        put(&mut f, "1.0.0", files).unwrap();
        assert!(!client.join("wsmod").exists());
        assert_eq!(
            tree(&client),
            with(&[
                "version.dll=mod",
                "WSMod-docs/",
                "WSMod-docs/LICENSE.txt=license",
                "WSMod-docs/THIRD_PARTY_NOTICES.txt=notice"
            ])
        );
        f.m.remove_mod("kit").unwrap();
        assert_eq!(tree(&client), with(&[]));

        put(
            &mut f,
            "1.0.0",
            &[("version.dll", b"old"), ("wsmod/LICENSE.txt", b"old"), ("wsmod/THIRD_PARTY_NOTICES.txt", b"old")],
        )
        .unwrap();
        let settings = client.join("wsmod/settings.ini");
        fs::write(&settings, "mine").unwrap();
        let (r, data) = native(&f, "1.1.0", files);
        assert!(!f.m.accepted("kit", &r, None));
        f.m.install_mod_verified(&light(), &r, "release", &data).unwrap();
        assert!(!client.join("wsmod/LICENSE.txt").exists());
        assert!(!client.join("wsmod/THIRD_PARTY_NOTICES.txt").exists());
        assert_eq!(fs::read(&settings).unwrap(), b"mine");
        f.m.rollback_mod("kit").unwrap();
        assert_eq!(fs::read(client.join("wsmod/LICENSE.txt")).unwrap(), b"old");
        assert!(!client.join("WSMod-docs/LICENSE.txt").exists());
        f.m.remove_mod("kit").unwrap();
        assert_eq!(tree(&client), with(&["wsmod/", "wsmod/settings.ini=mine"]));
    }

    fn with(more: &[&str]) -> Vec<String> {
        let mut v: Vec<String> = GAME.iter().chain(more).map(|s| s.to_string()).collect();
        v.sort();
        v
    }

    #[test]
    fn game_folders_cannot_be_used_for_addons() {
        let (mut f, client) = game();
        for path in [&*client, client.parent().unwrap()] {
            assert!(f.m.set_addons_dir(path.to_owned()).unwrap_err().to_string().contains("game folder"));
            assert_eq!(f.m.addons().unwrap(), f.addons);
        }
        f.m.state.addons_dir = Some(client);
        assert!(f.m.addons().is_err(), "a saved game path must be blocked too");
        assert!(f.m.addons_warning().is_some());
    }

    #[test]
    fn github_dll_needs_the_same_reviewed_version_and_explicit_consent() {
        let (mut f, client) = game();
        let (old, _) = native(&f, "0.1.10", &[("version.dll", b"old")]);
        let (r, data) = native(&f, "0.2.0", &[("version.dll", b"dred"), ("mod/LICENSE.txt", b"notice")]);
        let mut p = light();
        p.upstream.push(crate::api::UpstreamDLL {
            version: "0.2.0".into(),
            name: "version.dll".into(),
            sha256: sha256_hex(b"github"),
            size: 6,
            client_build: CLIENT_BUILD,
        });
        let dll = client.join("version.dll");
        fs::write(&dll, "github").unwrap();
        let before = tree(&client);
        assert_eq!(f.m.local_mod(&p, &[old]).unwrap(), Some(LocalMod::Upstream("0.2.0".into())));
        let inspect = |m: &Manager, p: &Project| m.local_mod(p, std::slice::from_ref(&r)).unwrap();
        let Some(LocalMod::Match(offer)) = inspect(&f.m, &p) else { panic!() };
        assert!(offer.upstream.is_some());
        assert_eq!(offer.files, ["version.dll"]);
        fs::write(&dll, "changed").unwrap();
        assert!(f.m.adopt_verified(&p, &r, &data, &offer).is_err());
        fs::write(&dll, "github").unwrap();
        assert!(f.m.adopt_verified(&light(), &r, &data, &offer).is_err());
        f.m.adopt_verified(&p, &r, &data, &offer).unwrap();
        assert_eq!(tree(&client), before);
        let managed = f.m.native("kit").unwrap();
        assert_eq!(managed.version, "0.2.0");
        assert_eq!(managed.files.len(), 1);
        assert_eq!(managed.files[0].sha256, sha256_hex(b"github"));
        assert!(!f.m.accepted("kit", &r, None));
    }
    #[test]
    fn manual_mod_keeps_the_exact_version_and_files() {
        let (mut f, client) = game();
        let (old, _) = native(&f, "0.1.10", &[("version.dll", b"old")]);
        let (new, data) = native(&f, "0.2.0", &[("version.dll", b"new")]);
        fs::write(client.join("Version.DLL"), "new").unwrap();
        let before = tree(&client);
        assert!(matches!(f.m.local_mod(&light(), std::slice::from_ref(&old)).unwrap(), Some(LocalMod::Conflict(_))));
        let Some(LocalMod::Match(offer)) = f.m.local_mod(&light(), &[old, new.clone()]).unwrap() else { panic!() };
        assert_eq!(offer.version, "0.2.0");
        f.m.adopt_verified(&light(), &new, &data, &offer).unwrap();
        assert_eq!(tree(&client), before);
        assert_eq!(f.m.native("kit").unwrap().version, "0.2.0");
        assert!(f.m.local_mod(&light(), &[new]).unwrap().is_none());
    }

    #[test]
    fn manual_mod_consent_is_bound_to_the_game_and_verified_files() {
        let (mut f, client) = game();
        let (r, data) = native(&f, "1.0.0", &[("version.dll", b"mod"), ("notice.txt", b"text")]);
        let dll = client.join("version.dll");
        fs::write(&dll, "mod").unwrap();
        let inspect = |m: &Manager, r: &Release| m.local_mod(&light(), std::slice::from_ref(r)).unwrap();
        assert!(matches!(inspect(&f.m, &r), Some(LocalMod::Conflict(_))));
        fs::write(client.join("notice.txt"), "text").unwrap();
        let Some(LocalMod::Match(offer)) = inspect(&f.m, &r) else { panic!() };
        for bad in [
            Release { state: "withdrawn".into(), ..r.clone() },
            Release { signed: None, ..r.clone() },
            Release { client_build: 1, ..r.clone() },
        ] {
            assert!(!matches!(inspect(&f.m, &bad), Some(LocalMod::Match(_))));
        }
        let mut stale = offer.clone();
        stale.client = f.addons.clone();
        assert!(f.m.adopt_verified(&light(), &r, &data, &stale).is_err());
        let mut forged = r.clone();
        forged.files.pop();
        let Some(LocalMod::Match(wrong)) = inspect(&f.m, &forged) else { panic!() };
        assert!(f.m.adopt_verified(&light(), &forged, &data, &wrong).is_err());
        fs::write(&dll, "changed").unwrap();
        assert!(f.m.adopt_verified(&light(), &r, &data, &offer).is_err());
        assert_eq!(fs::read(&dll).unwrap(), b"changed");
        assert!(f.m.state.mods.is_empty());
        fs::write(&dll, "mod").unwrap();
        fs::create_dir_all(f.m.state_path.with_extension("json.tmp")).unwrap();
        assert!(f.m.adopt_verified(&light(), &r, &data, &offer).is_err());
        assert!(f.m.state.mods.is_empty());
        assert_eq!(fs::read(&dll).unwrap(), b"mod");
        #[cfg(unix)]
        {
            fs::remove_file(&dll).unwrap();
            let outside = f.addons.join("original");
            fs::write(&outside, "mod").unwrap();
            std::os::unix::fs::symlink(outside, dll).unwrap();
            assert!(f.m.local_mod(&light(), &[r]).is_err());
        }
    }

    #[test]
    fn client_access_is_checked_without_changing_the_game() {
        let (f, client) = game();
        let before = tree(&client);
        assert_eq!(f.m.client().unwrap(), client);
        assert_eq!(f.m.client_warning(), None);
        assert_eq!(tree(&client), before);
        fs::remove_file(client.join("WildStar64.exe")).unwrap();
        assert!(f.m.client().is_err());
        assert!(f.m.client_warning().unwrap().contains("WildStar64.exe"));
    }

    #[test]
    fn a_denied_background_update_never_opens_an_approval_dialog() {
        let denied = || Error::Io(std::io::ErrorKind::PermissionDenied.into());
        assert!(approval_needed(&denied(), true));
        assert!(!approval_needed(&denied(), false));
        assert!(!approval_needed(&Error::Io(std::io::ErrorKind::NotFound.into()), true));
        let message = no_write(denied(), Path::new("Client64")).to_string();
        assert!(message.contains("Client64") && message.contains("Settings"));
        assert!(!message.contains("no right"));
    }

    #[test]
    fn busy_mod_names_the_mod_and_explains_how_to_retry() {
        let file = Path::new("version.dll");
        let busy = mod_access("update Light", file, std::io::ErrorKind::ExecutableFileBusy.into());
        assert!(busy.to_string().contains("Close WildStar to update Light"));
        let missing = mod_access("update Light", file, std::io::ErrorKind::NotFound.into());
        assert!(!missing.to_string().contains("WildStar"));
    }

    #[cfg(windows)]
    #[test]
    fn a_loaded_dll_leaves_the_update_available_for_the_next_check() {
        use std::os::windows::fs::OpenOptionsExt;
        let (mut f, client) = game();
        put(&mut f, "1.0.0", &[("version.dll", b"one")]).unwrap();
        let dll = client.join("version.dll");
        let lock = fs::OpenOptions::new().read(true).share_mode(1).open(&dll).unwrap();
        let err = put(&mut f, "1.1.0", &[("version.dll", b"two")]).unwrap_err();
        assert!(err.to_string().contains("Close WildStar to update Light"));
        assert_eq!(fs::read(&dll).unwrap(), b"one");
        assert_eq!(f.m.state.native("kit").unwrap().version, "1.0.0");
        drop(lock);
        put(&mut f, "1.1.0", &[("version.dll", b"two")]).unwrap();
        assert_eq!(fs::read(&dll).unwrap(), b"two");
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
