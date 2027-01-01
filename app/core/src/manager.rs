//! Adopting, installing, updating, rolling back and removing addons (spec 6.1),
//! keeping the rules of spec 6.3.

use crate::api::{Client, Project, Release};
use crate::archive;
use crate::error::{Error, Result};
use crate::fingerprint::{fingerprint_dir, sha256_hex};
use crate::record::Keys;
use crate::settings;
use crate::state::{self, Backup, Installed, Prefs, State};
use crate::toc::{self, CLIENT_API};
use crate::version::{accepts, Version, CHANNELS};
use serde::{Deserialize, Serialize};
use std::collections::HashSet;
use std::fs;
use std::io::Read;
use std::path::{Path, PathBuf};

mod native;
mod sync;
pub use native::{LocalMod, ModMatch, ModTrouble, CLIENT_BUILD};

/// The most backups the player can have kept per addon. At least one is.
pub const MAX_BACKUPS: usize = 10;

/// The saved settings inside a backup: a dot name, which no addon folder has.
const SETTINGS: &str = ".settings";

/// A non-version in the rollback history. Restoring it ends management.
const MANUAL: &str = "manual";

/// Consent applies only to these folders, in this game copy, for this release.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct Takeover {
    project: String,
    name: String,
    version: String,
    sha256: String,
    addons: PathBuf,
    folders: Vec<String>,
}

#[derive(Serialize)]
pub enum InstallResult {
    Ask(Vec<Takeover>),
    Done(Vec<String>),
}

pub struct Manager {
    pub state: State,
    state_path: PathBuf,
    backups: PathBuf,
    keys: Keys,
    api: Client,
}

/// One folder in the addons folder, as a scan found it.
#[derive(Clone, Debug, Serialize, PartialEq)]
pub struct Folder {
    pub name: String,
    pub project: Option<String>,
    pub version: Option<String>,
    /// "installed", "adopted" or "unmanaged".
    pub how: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct Update {
    pub project: String,
    pub name: String,
    pub from: String,
    pub to: String,
    pub channel: String,
    /// What the update brings, the newest first. Empty if the list could not be read.
    pub changes: Vec<Change>,
    /// It is a native mod; with `asks`, one whose new version places files the
    /// player has not agreed to.
    pub native: bool,
    pub asks: bool,
}

/// An installed native mod whose version DRED has withdrawn (spec 1.4).
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Withdrawn {
    pub project: String,
    pub name: String,
    pub version: String,
    pub reason: String,
}

/// What a look at the server finds for the addons the app manages.
#[derive(Clone, Debug, Default, Serialize)]
pub struct Checked {
    pub updates: Vec<Update>,
    pub listings: Vec<Listing>,
    pub withdrawn: Vec<Withdrawn>,
}

impl Checked {
    pub fn extend(&mut self, other: Self) {
        self.updates.extend(other.updates);
        self.listings.extend(other.listings);
        self.withdrawn.extend(other.withdrawn);
    }
}

/// What the server lists for one of them, held ones too. An addon it no longer has is not here.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Listing {
    pub project: String,
    pub author: String,
    /// The address of its picture; empty if it has none.
    pub icon: String,
    /// The newest version on the channel the player gets.
    pub latest: Option<String>,
}

/// What one release says it changed.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Change {
    pub version: String,
    pub changelog: String,
}

/// A folder whose toc.xml is made for another game API version than the client's.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Outdated {
    pub folder: String,
    pub api: i64,
}

impl InstallResult {
    fn unattended(self) -> Result<Vec<String>> {
        match self {
            Self::Done(done) => Ok(done),
            Self::Ask(_) => {
                Err(Error::Refused("An existing folder needs your approval. Install this addon individually.".into()))
            }
        }
    }
}

impl Manager {
    /// Opens the app's state in its data folder.
    pub fn open(data: &Path) -> Result<Manager> {
        let state_path = data.join("state.json");
        let state = State::load(&state_path)?;
        Manager::new(state, state_path, data.join("backups"), Keys::trusted())
    }

    pub fn new(state: State, state_path: PathBuf, backups: PathBuf, keys: Keys) -> Result<Manager> {
        let api = Client::new(&state.server)?;
        Ok(Manager { state, state_path, backups, keys, api })
    }

    /// A client for the configured server, to browse without holding the manager.
    pub fn api(&self) -> Client {
        self.api.clone()
    }

    /// The keys releases are checked against.
    pub fn keys(&self) -> Keys {
        self.keys.clone()
    }

    /// Takes the player's choices from the Settings page.
    pub fn set_prefs(&mut self, p: Prefs) -> Result<()> {
        if !CHANNELS.contains(&p.channel.as_str()) {
            return Err(Error::Refused(format!("{:?} is not a channel", p.channel)));
        }
        self.state.prefs = Prefs { keep_backups: p.keep_backups.clamp(1, MAX_BACKUPS), ..p };
        self.save()
    }

    /// Whether the player wants this update installed without being asked.
    pub fn unasked(&self, u: &Update) -> bool {
        let p = &self.state.prefs;
        p.auto_update && (!u.native || (p.auto_native && !u.asks))
    }

    pub fn save(&self) -> Result<()> {
        self.state.save(&self.state_path)
    }

    fn check_addons_location(dir: &Path) -> Result<()> {
        if crate::folders::client_dir(dir).is_some() {
            return Err(Error::Refused(
                "That’s your game folder. Select it under Client folder below. Choose your Addons folder here.".into(),
            ));
        }
        Ok(())
    }

    /// A previous version could save the game folder as the addons folder.
    pub fn addons_warning(&self) -> Option<String> {
        Self::check_addons_location(self.state.addons_dir.as_deref()?).err().map(|e| e.to_string())
    }

    /// Sets the addons folder. It must exist, or its parent must (WildStar
    /// makes the Addons folder only when it is first needed).
    pub fn set_addons_dir(&mut self, dir: PathBuf) -> Result<()> {
        if !dir.is_absolute() {
            return Err(Error::Refused("choose a full folder path".into()));
        }
        Self::check_addons_location(&dir)?;
        if !dir.is_dir() {
            match dir.parent() {
                Some(p) if p.is_dir() => fs::create_dir(&dir)?,
                _ => return Err(Error::Refused(format!("{} does not exist", dir.display()))),
            }
        }
        if self.state.addons_dir.as_ref() != Some(&dir) {
            // Another folder is another game copy: what was managed there is not here.
            self.state.installed.clear();
        }
        self.state.addons_dir = Some(dir);
        self.save()
    }

    fn addons(&self) -> Result<PathBuf> {
        let d = self.state.addons_dir.clone().ok_or_else(|| Error::Refused("choose the addons folder first".into()))?;
        Self::check_addons_location(&d)?;
        if !d.is_dir() {
            return Err(Error::Refused(format!("the addons folder {} is gone", d.display())));
        }
        Ok(d)
    }

    /// Lists the addons folder, adopts folders whose fingerprints match a
    /// published release, and forgets addons whose folders were deleted by hand.
    pub async fn scan(&mut self) -> Result<Vec<Folder>> {
        let addons = self.addons()?;
        let names = folder_names(&addons)?;
        self.state.installed.retain(|i| i.folders.iter().any(|f| names.iter().any(|n| n.eq_ignore_ascii_case(f))));
        let mut sums = Vec::new();
        for n in &names {
            if self.state.owner_of(n).is_none() {
                if let Ok((_, sum)) = fingerprint_dir(&addons, n) {
                    sums.push((n.clone(), sum));
                }
            }
        }
        if !sums.is_empty() {
            let all: Vec<String> = sums.iter().map(|(_, s)| s.clone()).collect();
            let matches = self.api.fingerprints(&all).await?;
            for (folder, sum) in &sums {
                let Some(m) = matches.iter().find(|m| &m.folder_sha256 == sum) else { continue };
                if self.state.get(&m.project).is_some() {
                    continue;
                }
                let name = self.api.project(&m.project).await.map(|p| p.name).unwrap_or_else(|_| m.project.clone());
                // One that is a beta goes on getting betas: many addons have nothing else.
                let of = self.api.release(&m.project, &m.version).await.map(|r| r.channel).unwrap_or_default();
                let channel = CHANNELS.into_iter().find(|c| *c == of).unwrap_or("release");
                self.state.installed.push(Installed {
                    project: m.project.clone(),
                    name,
                    version: m.version.clone(),
                    channel: channel.into(),
                    folders: vec![folder.clone()],
                    how: "adopted".into(),
                    at: state::now(),
                    held: false,
                    backups: vec![],
                });
            }
        }
        self.save()?;
        Ok(names
            .into_iter()
            .map(|n| match self.state.owner_of(&n) {
                Some(i) => Folder {
                    name: n,
                    project: Some(i.project.clone()),
                    version: Some(i.version.clone()),
                    how: i.how.clone(),
                },
                None => Folder { name: n, project: None, version: None, how: "unmanaged".into() },
            })
            .collect())
    }

    /// Installs or updates a project on a channel, with the addons it requires.
    /// Returns what was installed, as "Name version".
    pub async fn install(&mut self, project: &str, channel: &str) -> Result<Vec<String>> {
        self.install_request(project, channel, None, &[]).await?.unattended()
    }

    pub async fn install_version(&mut self, project: &str, version: &str) -> Result<Vec<String>> {
        self.install_request(project, "", Some(version), &[]).await?.unattended()
    }

    /// Check the entire plan before installing even the first dependency. A
    /// confirmation repeats the check, then place checks the actual zip too.
    pub async fn install_request(
        &mut self,
        project: &str,
        channel: &str,
        version: Option<&str>,
        agreed: &[Takeover],
    ) -> Result<InstallResult> {
        let channel = match (version, self.state.get(project)) {
            (None, _) => channel.to_owned(),
            (Some(_), Some(i)) => i.channel.clone(),
            (Some(v), None) => self.api.release(project, v).await?.channel,
        };
        let mut plan = Vec::new();
        self.plan(project, &channel, version, &mut plan, &mut HashSet::new(), 0).await?;
        let mut offers = Vec::new();
        for (p, r, _) in &plan {
            self.keys.check(r)?;
            let folders: Vec<_> =
                r.files.iter().filter_map(|f| f.name.split_once('/').map(|(dir, _)| dir.to_owned())).collect();
            if let Some(offer) = self.takeover(p, r, &folders)? {
                offers.push(offer);
            }
        }
        if offers != agreed {
            if !agreed.is_empty() {
                return Err(Error::Refused("The install changed. Please start again.".into()));
            }
            return Ok(InstallResult::Ask(offers));
        }
        let newest = plan.iter().find(|(p, _, _)| p.id == project).and_then(|(p, _, _)| best(p, &channel));
        let done = self.carry_out(plan, agreed).await?;
        // Hold an explicitly chosen older version so update all won't undo it.
        if let (Some(n), Some(v)) = (newest.as_deref().and_then(Version::parse), version.and_then(Version::parse)) {
            if v < n {
                self.set_held(project, true)?;
            }
        }
        Ok(InstallResult::Done(done))
    }

    /// Holds an addon at the version it has, or lets it be updated again.
    pub fn set_held(&mut self, project: &str, held: bool) -> Result<()> {
        if self.state.native(project).is_some() {
            return self.change_mod(project, |m| m.held = held);
        }
        let i = self.state.get_mut(project).ok_or_else(|| Error::Refused(format!("{project} is not installed")))?;
        i.held = held;
        self.save()
    }

    /// Sets the channel an addon takes its updates from. It changes no file: an
    /// addon already newer than the channel's newest waits until that passes it.
    pub fn set_channel(&mut self, project: &str, channel: &str) -> Result<()> {
        if !CHANNELS.contains(&channel) {
            return Err(Error::Refused(format!("{channel:?} is not a channel")));
        }
        if let Some(m) = self.state.native(project) {
            if m.component.is_some() && channel != "release" {
                return Err(Error::Refused("Optional components follow stable releases.".into()));
            }
            return self.change_mod(project, |m| m.channel = channel.to_string());
        }
        let i = self.state.get_mut(project).ok_or_else(|| Error::Refused(format!("{project} is not installed")))?;
        i.channel = channel.to_string();
        self.save()
    }

    /// The addon folders, managed or not, that the client calls out of date.
    pub fn outdated(&self) -> Vec<Outdated> {
        let Ok(addons) = self.addons() else { return vec![] };
        let mut out = Vec::new();
        for folder in folder_names(&addons).unwrap_or_default() {
            let Ok(toc) = read_toc(&addons.join(&folder).join("toc.xml")) else { continue };
            if let Some(api) = toc::api_versions(&toc).into_iter().find(|v| *v != CLIENT_API) {
                out.push(Outdated { folder, api });
            }
        }
        out
    }

    async fn carry_out(&mut self, plan: Vec<(Project, Release, String)>, agreed: &[Takeover]) -> Result<Vec<String>> {
        let mut done = Vec::new();
        for (p, r, ch) in plan {
            let file = r.file.clone().ok_or_else(|| Error::Refused(format!("{} {} has no file", p.name, r.version)))?;
            let data = self.api.download(&file).await?;
            self.place(&p, &r, &ch, &data, agreed)?;
            done.push(format!("{} {}", p.name, r.version));
        }
        Ok(done)
    }

    async fn plan(
        &self,
        id: &str,
        channel: &str,
        want: Option<&str>,
        out: &mut Vec<(Project, Release, String)>,
        seen: &mut HashSet<String>,
        depth: usize,
    ) -> Result<()> {
        if !seen.insert(id.to_string()) {
            return Ok(());
        }
        if depth > 8 {
            return Err(Error::Refused("its required addons nest too deep".into()));
        }
        let p = self.api.project(id).await?;
        if p.discovery {
            return Err(Error::Refused(format!("{} is only listed on DRED; get it from its own page", p.name)));
        }
        if p.kind != "addon" {
            let reason = match p.kind.as_str() {
                "plugin" => "is a DRED plugin. Open its page in DRED to review permissions and install it separately.",
                "native" => "is a native mod. Open its page in DRED to review the files before installing it.",
                "client-data" => "is a Client Data mod. Open its page in DRED to review the game file changes.",
                _ => "cannot be installed as a WildStar addon.",
            };
            return Err(Error::Refused(format!("{} {reason}", p.name)));
        }
        // An addon another one needs comes from the steadiest channel that has it.
        let channel = match best(&p, channel) {
            None if depth > 0 => CHANNELS.into_iter().find(|c| best(&p, c).is_some()).unwrap_or(channel),
            _ => channel,
        };
        let version = match want {
            Some(v) => v.to_string(),
            None => best(&p, channel).ok_or_else(|| Error::Refused(format!("{} has no {channel} release", p.name)))?,
        };
        if self.state.get(id).is_some_and(|i| i.version == version) {
            return Ok(());
        }
        let r = self.api.release(id, &version).await?;
        // The record is signed for its own version: an older one must not pass for this one.
        if r.version != version {
            return Err(Error::Unsafe(format!("the server answered {} {version} with version {}", p.name, r.version)));
        }
        for d in &r.dependencies {
            match d.kind.as_str() {
                // A native mod is never brought in unasked; one that is here will do.
                "required" if self.state.native(&d.id).is_some() => {}
                "incompatible"
                    if self.state.native(&d.id).is_some()
                        || self.state.get(&d.id).is_some()
                        || out.iter().any(|(q, _, _)| q.id == d.id) =>
                {
                    return Err(Error::Refused(format!("{} does not work with {}, which is installed", p.name, d.id)));
                }
                "required" => {
                    let have = self.state.get(&d.id).and_then(|i| Version::parse(&i.version));
                    let need = Version::parse(&d.version);
                    if have.is_none() || need.is_some_and(|n| have.is_some_and(|h| h < n)) {
                        // One already here keeps the channel the player chose for it.
                        let on = self.state.get(&d.id).map_or("release", |i| i.channel.as_str());
                        Box::pin(self.plan(&d.id, on, None, out, seen, depth + 1)).await?;
                    }
                }
                _ => {}
            }
        }
        out.push((p, r, channel.to_string()));
        Ok(())
    }

    /// Where a managed addon's files are: its first folder.
    pub fn folder_of(&self, id: &str) -> Result<PathBuf> {
        if let Some(dir) = self.native_folder(id) {
            return dir;
        }
        let i = self.state.get(id).ok_or_else(|| Error::Refused(format!("{id} is not installed")))?;
        let dir = self.addons()?.join(i.folders.first().ok_or_else(|| Error::Refused(format!("{id} has no folder")))?);
        if !dir.is_dir() {
            return Err(Error::Refused(format!("{} is no longer there", dir.display())));
        }
        Ok(dir)
    }

    /// Recheck the row against this game copy and its current owners before acting.
    pub fn unmanaged_folder(&self, addons: &Path, name: &str) -> Result<PathBuf> {
        let dir = self.addons()?;
        checked(name)?;
        if dir != addons || self.state.owner_of(name).is_some() || !folder_names(&dir)?.iter().any(|n| n == name) {
            return Err(Error::Refused(format!("{name} is no longer an unmanaged addon here. Scan again.")));
        }
        let folder = dir.join(name);
        #[cfg(windows)]
        {
            use std::os::windows::fs::MetadataExt;
            // Junctions can lead out of Addons even when they look like directories.
            const FILE_ATTRIBUTE_REPARSE_POINT: u32 = 0x400;
            if fs::symlink_metadata(&folder)?.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0 {
                return Err(Error::Refused(format!("{name} links to another folder")));
            }
        }
        Ok(folder)
    }

    /// Keep the entire folder beside Addons. A failed rename leaves the original in place.
    pub fn remove_unmanaged(&self, addons: &Path, name: &str) -> Result<PathBuf> {
        let folder = self.unmanaged_folder(addons, name)?;
        let parent = addons.parent().ok_or_else(|| Error::Refused("no room beside Addons for a backup".into()))?;
        let backup = parent.join(format!("DRED-Removed-{}", nanos()));
        fs::create_dir(&backup)?;
        let saved = backup.join(name);
        if let Err(e) = state::rename(&folder, &saved) {
            let _ = fs::remove_dir(&backup);
            return Err(e.into());
        }
        Ok(saved)
    }

    /// The updates waiting for the addons the app manages, but for those held.
    pub async fn updates(&self) -> Result<Vec<Update>> {
        Ok(self.check().await?.updates)
    }

    /// Installs one of the updates a check found.
    pub async fn update(&mut self, u: &Update) -> Result<Vec<String>> {
        self.apply_update(u, false).await
    }

    /// No background path may request Windows administrator approval.
    pub async fn apply_update(&mut self, u: &Update, auto: bool) -> Result<Vec<String>> {
        if u.native && auto {
            return Ok(vec![self.auto_mod(u).await?]);
        }
        if u.native {
            return Ok(vec![self.install_mod(&u.project, &u.channel, None, None).await?]);
        }
        self.install(&u.project, &u.channel).await
    }

    /// The updates waiting, and what the server lists for every addon the app manages.
    pub async fn check(&self) -> Result<Checked> {
        let mut out = Checked::default();
        for (_, result) in self.check_each(|_, _| {}).await {
            out.extend(result?);
        }
        Ok(out)
    }

    /// Check up to four independent projects at once. Notify the UI as each finishes,
    /// but keep the original install order for dependencies and shared folders.
    pub async fn check_each(&self, mut report: impl FnMut(&str, &Result<Checked>)) -> Vec<(String, Result<Checked>)> {
        use std::future::{poll_fn, Future};
        use std::task::Poll;

        let addons = self.state.installed.iter().map(|i| (&i.project, &i.name, &i.version, &i.channel, i.held, false));
        let mods = self.state.mods.iter().map(|m| (&m.project, &m.name, &m.version, &m.channel, m.held, true));
        let mut todo = addons.chain(mods).enumerate().map(|(index, (id, name, version, channel, held, native))| {
            let check = self.check_one(id, name, version, channel, held, native);
            (index, id, Box::pin(check))
        });
        let mut results = Vec::new();
        let mut running: Vec<_> = todo.by_ref().take(4).collect();
        while !running.is_empty() {
            let (slot, result) = poll_fn(|cx| {
                for (slot, (_, _, check)) in running.iter_mut().enumerate() {
                    if let Poll::Ready(value) = check.as_mut().poll(cx) {
                        return Poll::Ready((slot, value));
                    }
                }
                Poll::Pending
            })
            .await;
            let (index, id, _) = running.swap_remove(slot);
            report(id, &result);
            results.push((index, (id.clone(), result)));
            if let Some(next) = todo.next() {
                running.push(next);
            }
        }
        results.sort_unstable_by_key(|(index, _)| *index);
        results.into_iter().map(|(_, row)| row).collect()
    }

    async fn check_one(
        &self,
        project: &str,
        name: &str,
        version: &str,
        channel: &str,
        held: bool,
        native: bool,
    ) -> Result<Checked> {
        let mut out = Checked::default();
        let gone = |reason: &str| Withdrawn {
            project: project.to_string(),
            name: name.to_string(),
            version: version.to_string(),
            reason: reason.to_string(),
        };
        let p = match self.api.project(project).await {
            Ok(p) => p,
            // Taken down or made private.
            Err(Error::Server(404, _)) => {
                if native {
                    out.withdrawn.push(gone("DRED no longer lists this mod"));
                }
                return Ok(out);
            }
            Err(e) => return Err(e),
        };
        let latest = best(&p, channel);
        out.listings.push(Listing {
            project: project.to_string(),
            author: p.author.clone(),
            icon: p.icon.clone(),
            latest: latest.clone(),
        });
        let mut releases = Vec::new();
        if native {
            // Withdrawn program code is news the player must get: a list that cannot be read is an error.
            releases = self.api.releases(project).await?;
            if let Some(r) = releases.iter().find(|r| r.version == version && r.state != "published") {
                out.withdrawn.push(gone(&r.withdrawn_reason));
            }
        }
        let (Some(to), Some(from)) = (latest, Version::parse(version)) else { return Ok(out) };
        if held || p.component.as_ref().is_some_and(|c| !c.supports(std::env::consts::OS)) {
            return Ok(out);
        }
        if let Some(top) = Version::parse(&to).filter(|t| *t > from) {
            if !native {
                // The notes are extra: an update is offered without them too.
                releases = self.api.releases(project).await.unwrap_or_default();
            }
            let asks =
                native && !releases.iter().find(|r| r.version == to).is_some_and(|r| self.accepted(project, r, None));
            out.updates.push(Update {
                changes: changes(&releases, channel, from, top),
                project: project.to_string(),
                name: name.to_string(),
                from: version.to_string(),
                to,
                channel: channel.to_string(),
                native,
                asks,
            });
        }
        Ok(out)
    }

    /// Checks a downloaded release: a published one of this project, the file's
    /// hash, and the signed record.
    fn verified(&self, p: &Project, r: &Release, data: &[u8]) -> Result<()> {
        if r.project != p.id || r.state != "published" {
            return Err(Error::Unsafe(format!("{} {} is not a published release of {}", r.project, r.version, p.id)));
        }
        let file = r.file.as_ref().ok_or_else(|| Error::Refused(format!("{} {} has no file", p.name, r.version)))?;
        if sha256_hex(data) != file.sha256 {
            return Err(Error::Unsafe(format!("{} {} does not match its published hash", p.name, r.version)));
        }
        self.keys.check(r)
    }

    /// Checks a downloaded release and puts it in place: the file's hash and the
    /// signed record first, then a safe extraction into staging, then the old
    /// folders to a backup and the new ones in.
    pub fn install_verified(&mut self, p: &Project, r: &Release, channel: &str, data: &[u8]) -> Result<()> {
        self.place(p, r, channel, data, &[])
    }

    fn takeover(&self, p: &Project, r: &Release, incoming: &[String]) -> Result<Option<Takeover>> {
        let addons = self.addons()?;
        let wanted: HashSet<_> = incoming.iter().map(|f| f.to_ascii_lowercase()).collect();
        let mut folders = Vec::new();
        for there in folder_names(&addons)? {
            if !wanted.contains(&there.to_ascii_lowercase()) {
                continue;
            }
            match self.state.owner_of(&there) {
                Some(o) if o.project == p.id => {}
                Some(o) => return Err(Error::Refused(format!("the folder {there} belongs to {}", o.name))),
                None if self.state.get(&p.id).is_some() => {
                    return Err(Error::Refused(format!("the update would replace an unmanaged folder, {there}")))
                }
                None => folders.push(there),
            }
        }
        if folders.is_empty() {
            return Ok(None);
        }
        let file = r.file.as_ref().ok_or_else(|| Error::Refused(format!("{} has no file", p.name)))?;
        Ok(Some(Takeover {
            project: p.id.clone(),
            name: p.name.clone(),
            version: r.version.clone(),
            sha256: file.sha256.clone(),
            addons,
            folders,
        }))
    }

    fn place(&mut self, p: &Project, r: &Release, channel: &str, data: &[u8], agreed: &[Takeover]) -> Result<()> {
        self.verified(p, r, data)?;
        let addons = self.addons()?;
        let staging = Scratch::new(&addons, "staging")?;
        let x = archive::extract(data, &staging.0)?;
        if !r.folder_sha256.is_empty() && x.folder_sha256 != r.folder_sha256 {
            return Err(Error::Unsafe(format!(
                "{} {} unpacks to other files than its release lists",
                p.name, r.version
            )));
        }
        let prev = self.state.get(&p.id).cloned();
        let offer = self.takeover(p, r, &x.folders)?;
        if offer.as_ref() != agreed.iter().find(|a| a.project == p.id) {
            return Err(Error::Refused(
                "Existing addon folders differ from the ones approved. Nothing was replaced.".into(),
            ));
        }
        let old = prev
            .as_ref()
            .map(|i| (i.version.as_str(), &i.folders))
            .or_else(|| offer.as_ref().map(|o| (MANUAL, &o.folders)));

        // The old version goes to a backup, then the new one in; on any failure
        // the old one comes back.
        let mut backup = None;
        if let Some((version, folders)) = old {
            let dir = self.backups.join(checked(&p.id)?).join(format!("{}-{}", checked(version)?, nanos()));
            fs::create_dir_all(&dir)?;
            let saved = match settings::save_dir(&addons) {
                Some(s) => settings::copy(&s, &dir.join(SETTINGS), folders),
                None => Ok(0),
            };
            let saved = match saved {
                Ok(n) => n,
                Err(e) => {
                    let _ = fs::remove_dir_all(&dir);
                    return Err(e);
                }
            };
            let mut moved = Vec::new();
            for f in folders {
                let from = addons.join(checked(f)?);
                if from.exists() {
                    if let Err(e) = move_dir(&from, &dir.join(f)) {
                        if !restore(&addons, &dir, &moved) {
                            return Err(stranded(e, &dir));
                        }
                        let _ = fs::remove_dir_all(&dir);
                        return Err(e);
                    }
                    moved.push(f.clone());
                }
            }
            backup = Some(Backup {
                version: version.to_owned(),
                folders: moved,
                path: dir,
                settings: saved,
                at: state::now(),
            });
        }
        // The backup must also survive a failed write of state.json.
        let undo = |e: Error, placed: &[String]| {
            for q in placed {
                let _ = fs::remove_dir_all(addons.join(q));
            }
            if let Some(b) = &backup {
                if !restore(&addons, &b.path, &b.folders) {
                    return stranded(e, &b.path);
                }
                let _ = fs::remove_dir_all(&b.path);
            }
            e
        };
        for (n, f) in x.folders.iter().enumerate() {
            if let Err(e) = state::rename(&staging.0.join(f), &addons.join(f)) {
                return Err(undo(e.into(), &x.folders[..n]));
            }
        }

        let mut backups = prev.as_ref().map(|i| i.backups.clone()).unwrap_or_default();
        backups.extend(backup.clone());
        let expired: Vec<_> =
            backups.drain(..backups.len().saturating_sub(self.state.prefs.keep_backups.max(1))).collect();
        self.state.installed.retain(|i| i.project != p.id);
        self.state.installed.push(Installed {
            project: p.id.clone(),
            name: p.name.clone(),
            version: r.version.clone(),
            channel: channel.to_string(),
            folders: x.folders,
            how: "installed".into(),
            at: state::now(),
            held: false,
            backups,
        });
        if let Err(e) = self.save() {
            let failed = self.state.installed.pop().expect("just installed");
            self.state.installed.extend(prev);
            return Err(undo(e, &failed.folders));
        }
        for old in expired {
            let _ = fs::remove_dir_all(&old.path);
        }
        Ok(())
    }

    /// Puts back the version before the last update, with the saved settings it
    /// had then. Settings made since for other characters stay as they are. The
    /// addon is then held, or the next "update all" would undo the rollback.
    /// Restoring the player's original copy instead ends management.
    pub fn rollback(&mut self, project: &str) -> Result<String> {
        if self.state.native(project).is_some() {
            return self.rollback_mod(project);
        }
        let addons = self.addons()?;
        let inst =
            self.state.get(project).cloned().ok_or_else(|| Error::Refused(format!("{project} is not installed")))?;
        let b = inst
            .backups
            .last()
            .cloned()
            .ok_or_else(|| Error::Refused(format!("{} has no earlier version kept", inst.name)))?;
        let aside = Scratch::new(&addons, "old")?;
        let saves = settings::save_dir(&addons).filter(|_| b.settings > 0);
        if let Some(s) = &saves {
            settings::copy(s, &aside.0.join(SETTINGS), &b.folders)?;
        }
        let mut moved = Vec::new();
        let mut placed = Vec::new();
        let swap = (|| {
            for f in &inst.folders {
                let from = addons.join(checked(f)?);
                if from.exists() {
                    move_dir(&from, &aside.0.join(f))?;
                    moved.push(f.clone());
                }
            }
            for f in &b.folders {
                let to = addons.join(checked(f)?);
                if to.exists() {
                    return Err(Error::Refused(format!("{f} is in the way")));
                }
                move_dir(&b.path.join(f), &to)?;
                placed.push(f.clone());
            }
            if let Some(s) = &saves {
                settings::copy(&b.path.join(SETTINGS), s, &b.folders)?;
            }
            // Keep the old files available until the state change is durable.
            if b.version == MANUAL {
                self.state.installed.retain(|i| i.project != project);
            } else {
                let i = self.state.get_mut(project).expect("checked above");
                i.version = b.version.clone();
                i.folders = b.folders.clone();
                i.backups.pop();
                i.held = true;
                i.at = state::now();
            }
            self.save()
        })();
        if let Err(e) = swap {
            self.state.installed.retain(|i| i.project != project);
            self.state.installed.push(inst);
            for f in &placed {
                let _ = move_dir(&addons.join(f), &b.path.join(f));
            }
            let mut back = restore(&addons, &aside.0, &moved);
            if let Some(s) = &saves {
                back &= settings::copy(&aside.0.join(SETTINGS), s, &b.folders).is_ok();
            }
            if !back {
                let e = stranded(e, &aside.0);
                std::mem::forget(aside); // the only copy: not to be deleted
                return Err(e);
            }
            return Err(e);
        }
        let _ = fs::remove_dir_all(&b.path);
        Ok(b.version)
    }

    /// Deletes an addon's folders and its backups, and its saved settings if the
    /// player wants that. If one folder cannot go, as when the game holds a file
    /// in it open, none does.
    pub fn remove(&mut self, project: &str) -> Result<()> {
        let addons = self.addons()?;
        let inst =
            self.state.get(project).cloned().ok_or_else(|| Error::Refused(format!("{project} is not installed")))?;
        let backups = self.backups.join(checked(project)?);
        let mut there = Vec::new();
        for f in &inst.folders {
            match fs::symlink_metadata(addons.join(checked(f)?)) {
                Ok(_) => there.push(f.clone()),
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
                Err(e) => return Err(e.into()),
            }
        }
        let aside = Scratch::new(&addons, "old")?;
        for (n, f) in there.iter().enumerate() {
            if let Err(e) = state::rename(&addons.join(f), &aside.0.join(f)) {
                if !restore(&addons, &aside.0, &there[..n]) {
                    let e = stranded(e.into(), &aside.0);
                    std::mem::forget(aside); // the only copy: not to be deleted
                    return Err(e);
                }
                return Err(e.into());
            }
        }
        drop(aside);
        let _ = fs::remove_dir_all(backups);
        if inst.how == "installed" && self.sync_connected() {
            self.state.sync_removed.insert(project.to_owned());
        }
        self.state.installed.retain(|i| i.project != project);
        self.save()?;
        if let Some(saves) = settings::save_dir(&addons).filter(|_| self.state.prefs.delete_saves) {
            settings::delete(&saves, &inst.folders)?;
        }
        Ok(())
    }
}

/// The newest version a project offers a player on `channel`.
pub fn best(p: &Project, channel: &str) -> Option<String> {
    accepts(channel)
        .iter()
        .filter_map(|c| p.latest.get(*c))
        .filter_map(|v| Version::parse(v).map(|p| (p, v)))
        .max_by_key(|(p, _)| *p)
        .map(|(_, v)| v.clone())
}

/// The changelogs of the releases after `from`, up to `to`, that a player on
/// `channel` gets: an update can pass over several.
fn changes(releases: &[Release], channel: &str, from: Version, to: Version) -> Vec<Change> {
    let mut all: Vec<_> = releases
        .iter()
        .filter(|r| r.state == "published" && accepts(channel).contains(&r.channel.as_str()))
        .filter(|r| !r.changelog.trim().is_empty())
        .filter_map(|r| Version::parse(&r.version).map(|v| (v, r)))
        .filter(|(v, _)| *v > from && *v <= to)
        .collect();
    all.sort_by_key(|(v, _)| std::cmp::Reverse(*v));
    all.into_iter()
        .map(|(_, r)| Change { version: r.version.clone(), changelog: r.changelog.trim().to_string() })
        .collect()
}

/// A toc.xml as text. They are small; what lies past the limit is not read.
fn read_toc(path: &Path) -> Result<String> {
    let mut data = Vec::new();
    fs::File::open(path)?.take(1 << 20).read_to_end(&mut data)?;
    Ok(String::from_utf8_lossy(&data).into_owned())
}

/// The addon folders in the addons folder, by name: the app's own scratch
/// folders (dot names) and loose files are not addons.
fn folder_names(addons: &Path) -> Result<Vec<String>> {
    let mut out = Vec::new();
    for e in fs::read_dir(addons)? {
        let e = e?;
        let Ok(name) = e.file_name().into_string() else { continue };
        if !name.starts_with('.') && e.file_type()?.is_dir() {
            out.push(name);
        }
    }
    out.sort_by_key(|n| n.to_lowercase());
    Ok(out)
}

/// A name from the state file, used only as one folder name.
fn checked(name: &str) -> Result<&str> {
    if name.is_empty() || name == "." || name == ".." || name.contains(['/', '\\', ':', '\0']) {
        return Err(Error::Unsafe(format!("{name:?} is not a folder name")));
    }
    Ok(name)
}

/// Moves a folder, copying when it crosses file systems (the backups live in
/// the app's data folder, which may be on another disk than the game).
fn move_dir(from: &Path, to: &Path) -> Result<()> {
    if to.exists() {
        return Err(Error::Refused(format!("{} already exists", to.display())));
    }
    if let Some(p) = to.parent() {
        fs::create_dir_all(p)?;
    }
    if state::rename(from, to).is_ok() {
        return Ok(());
    }
    // Out of the way in one step before it is deleted, so a file the game holds
    // open stops the move with the folder whole rather than half gone.
    let gone = from.with_file_name(format!(".dred-gone-{}-{}", std::process::id(), nanos()));
    if let Err(e) = copy_dir(from, to).and_then(|_| Ok(state::rename(from, &gone)?)) {
        let _ = fs::remove_dir_all(to);
        return Err(e);
    }
    let _ = fs::remove_dir_all(&gone);
    Ok(())
}

fn nanos() -> u128 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_nanos()).unwrap_or(0)
}

fn copy_dir(from: &Path, to: &Path) -> Result<()> {
    fs::create_dir(to)?;
    for e in fs::read_dir(from)? {
        let e = e?;
        let t = e.file_type()?;
        if t.is_dir() {
            copy_dir(&e.path(), &to.join(e.file_name()))?;
        } else if t.is_file() {
            fs::copy(e.path(), to.join(e.file_name()))?;
        } else {
            return Err(Error::Refused(format!("Cannot back up {} across disks", e.path().display())));
        }
    }
    Ok(())
}

/// Moves folders back from `from` into the addons folder, and says whether all
/// of them made it: what did not is still in `from`, which must then be kept.
fn restore(addons: &Path, from: &Path, folders: &[String]) -> bool {
    // Every folder is tried, whatever happened to the one before.
    let failed = folders.iter().filter(|f| move_dir(&from.join(f), &addons.join(f)).is_err()).count();
    failed == 0
}

/// The error for a change that failed and could not be undone.
fn stranded(e: Error, at: &Path) -> Error {
    Error::Refused(format!("{e}; the old files could not be put back and are kept in {}", at.display()))
}

/// A scratch folder inside the addons folder (so moves out of it stay on one
/// file system), removed when dropped.
struct Scratch(PathBuf);

impl Scratch {
    fn new(addons: &Path, what: &str) -> Result<Scratch> {
        let p = addons.join(format!(".dred-{what}-{}-{}", std::process::id(), nanos()));
        fs::create_dir(&p)?;
        Ok(Scratch(p))
    }
}

impl Drop for Scratch {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::api::{FileRef, Signature};
    use crate::archive::tests::make_zip;
    use crate::record::{canonical, Record};
    use base64::engine::general_purpose::STANDARD as B64;
    use base64::Engine;
    use ed25519_dalek::{Signer, SigningKey};

    pub(super) struct Fixture {
        pub(super) _dir: tempfile::TempDir,
        pub(super) addons: PathBuf,
        pub(super) key: SigningKey,
        pub(super) m: Manager,
    }

    pub(super) fn fixture() -> Fixture {
        let dir = tempfile::tempdir().unwrap();
        let addons = dir.path().join("Addons");
        fs::create_dir(&addons).unwrap();
        let key = SigningKey::from_bytes(&[7u8; 32]);
        let mut keys = Keys::default();
        keys.add("k1", &B64.encode(key.verifying_key().to_bytes())).unwrap();
        let state = State {
            server: "http://127.0.0.1:9".into(),
            addons_dir: Some(addons.clone()),
            installed: vec![],
            ..Default::default()
        };
        let m = Manager::new(state, dir.path().join("data/state.json"), dir.path().join("data/backups"), keys).unwrap();
        Fixture { _dir: dir, addons, key, m }
    }

    fn project() -> Project {
        Project { id: "kit".into(), name: "Kit".into(), kind: "addon".into(), ..Default::default() }
    }

    pub(super) fn release(key: &SigningKey, version: &str, data: &[u8]) -> Release {
        let sha = sha256_hex(data);
        let at = "2026-12-18T10:00:00Z";
        let rec = Record { project: "kit", version, channel: "release", sha256: &sha, published_at: at };
        let sig = key.sign(canonical(&rec).unwrap().as_bytes());
        Release {
            project: "kit".into(),
            version: version.into(),
            channel: "release".into(),
            state: "published".into(),
            file: Some(FileRef { name: "kit.zip".into(), size: data.len() as u64, sha256: sha, url: String::new() }),
            published_at: at.into(),
            signed: Some(Signature { key_id: "k1".into(), signature: B64.encode(sig.to_bytes()) }),
            ..Default::default()
        }
    }

    fn read(f: &Fixture, p: &str) -> String {
        fs::read_to_string(f.addons.join(p)).unwrap()
    }

    #[test]
    fn install_update_rollback_remove() {
        let mut f = fixture();
        let v1 = make_zip(&[("Kit/toc.xml", b"one")]);
        let v2 = make_zip(&[("Kit/toc.xml", b"two")]);
        let r1 = release(&f.key, "1.0.0", &v1);
        f.m.install_verified(&project(), &r1, "release", &v1).unwrap();
        assert_eq!(read(&f, "Kit/toc.xml"), "one");

        let r2 = release(&f.key, "1.1.0", &v2);
        f.m.install_verified(&project(), &r2, "release", &v2).unwrap();
        assert_eq!(read(&f, "Kit/toc.xml"), "two");
        let i = f.m.state.get("kit").unwrap();
        assert_eq!((i.version.as_str(), i.backups.len()), ("1.1.0", 1));

        assert_eq!(f.m.rollback("kit").unwrap(), "1.0.0");
        assert_eq!(read(&f, "Kit/toc.xml"), "one");
        assert!(f.m.rollback("kit").is_err(), "nothing older kept");

        // Only addon folders are left: no scratch folders behind.
        let names: Vec<String> =
            fs::read_dir(&f.addons).unwrap().map(|e| e.unwrap().file_name().into_string().unwrap()).collect();
        assert_eq!(names, vec!["Kit"]);

        f.m.remove("kit").unwrap();
        assert!(!f.addons.join("Kit").exists());
        assert!(f.m.state.get("kit").is_none());
        // The state was saved.
        let saved = State::load(&f.m.state_path).unwrap();
        assert!(saved.installed.is_empty());
    }

    #[test]
    fn several_folders_move_together() {
        let mut f = fixture();
        let v1 = make_zip(&[("Kit/toc.xml", b"one"), ("Kit_Map/toc.xml", b"map one"), ("Kit_Old/toc.xml", b"old")]);
        let v2 = make_zip(&[("Kit/toc.xml", b"two"), ("Kit_Map/toc.xml", b"map two"), ("Kit_New/toc.xml", b"new")]);
        let (r1, r2) = (release(&f.key, "1.0.0", &v1), release(&f.key, "1.1.0", &v2));
        let names = |f: &Fixture| folder_names(&f.addons).unwrap();

        // One of them is in the way: nothing is installed.
        fs::create_dir(f.addons.join("Kit_Map")).unwrap();
        assert!(matches!(f.m.install_verified(&project(), &r1, "release", &v1), Err(Error::Refused(_))));
        assert_eq!(names(&f), vec!["Kit_Map"]);
        fs::remove_dir(f.addons.join("Kit_Map")).unwrap();

        f.m.install_verified(&project(), &r1, "release", &v1).unwrap();
        assert_eq!(names(&f), vec!["Kit", "Kit_Map", "Kit_Old"]);
        f.m.install_verified(&project(), &r2, "release", &v2).unwrap();
        assert_eq!(names(&f), vec!["Kit", "Kit_Map", "Kit_New"], "a folder the new version dropped goes");
        assert_eq!(read(&f, "Kit_Map/toc.xml"), "map two");
        f.m.rollback("kit").unwrap();
        assert_eq!(names(&f), vec!["Kit", "Kit_Map", "Kit_Old"]);
        assert_eq!(read(&f, "Kit_Map/toc.xml"), "map one");
        f.m.remove("kit").unwrap();
        assert!(names(&f).is_empty());
    }

    /// A file that is open on Windows holds its folder: the other folders must stay too.
    #[cfg(windows)]
    #[test]
    fn a_folder_in_use_stops_a_removal_whole() {
        let mut f = fixture();
        let z = make_zip(&[("Kit/toc.xml", b"one"), ("Kit_Map/toc.xml", b"map")]);
        let r = release(&f.key, "1.0.0", &z);
        f.m.install_verified(&project(), &r, "release", &z).unwrap();
        let open = fs::File::open(f.addons.join("Kit_Map/toc.xml")).unwrap();
        let e = f.m.remove("kit").unwrap_err().to_string();
        assert!(e.contains("close it and try again"), "{e}");
        assert_eq!(folder_names(&f.addons).unwrap(), vec!["Kit", "Kit_Map"]);
        assert!(f.m.state.get("kit").is_some());
        // Let go of within the second, as an antivirus does, it goes through.
        let t = std::thread::spawn(move || {
            std::thread::sleep(std::time::Duration::from_millis(200));
            drop(open);
        });
        f.m.remove("kit").unwrap();
        t.join().unwrap();
        assert_eq!(fs::read_dir(&f.addons).unwrap().count(), 0);
    }

    #[test]
    fn rollback_brings_the_settings_back() {
        let mut f = fixture();
        let saves = f.addons.parent().unwrap().join("AddonSaveData/acct");
        fs::create_dir_all(&saves).unwrap();
        fs::write(saves.join("Kit_0_Acct.xml"), "settings 1").unwrap();
        fs::write(saves.join("Other_0_Acct.xml"), "other 1").unwrap();
        let (v1, v2) = (make_zip(&[("Kit/toc.xml", b"one")]), make_zip(&[("Kit/toc.xml", b"two")]));
        let (r1, r2) = (release(&f.key, "1.0.0", &v1), release(&f.key, "1.1.0", &v2));
        f.m.install_verified(&project(), &r1, "release", &v1).unwrap();
        f.m.install_verified(&project(), &r2, "release", &v2).unwrap();
        let b = f.m.state.get("kit").unwrap().backups[0].clone();
        assert_eq!(b.settings, 1);
        assert_eq!(fs::read_to_string(saves.join("Kit_0_Acct.xml")).unwrap(), "settings 1", "an update leaves them");

        // The new version and the player change things; another character appears.
        for (name, body) in
            [("Kit_0_Acct.xml", "settings 2"), ("Other_0_Acct.xml", "other 2"), ("Kit_0_Char.xml", "new")]
        {
            fs::write(saves.join(name), body).unwrap();
        }
        // A rollback that cannot finish changes nothing: the backup's folder is gone.
        fs::rename(b.path.join("Kit"), b.path.join("Gone")).unwrap();
        assert!(f.m.rollback("kit").is_err());
        assert_eq!(read(&f, "Kit/toc.xml"), "two");
        assert_eq!(fs::read_to_string(saves.join("Kit_0_Acct.xml")).unwrap(), "settings 2");
        assert_eq!(f.m.state.get("kit").unwrap().version, "1.1.0");

        fs::rename(b.path.join("Gone"), b.path.join("Kit")).unwrap();
        f.m.rollback("kit").unwrap();
        assert_eq!(read(&f, "Kit/toc.xml"), "one");
        for (name, body) in
            [("Kit_0_Acct.xml", "settings 1"), ("Other_0_Acct.xml", "other 2"), ("Kit_0_Char.xml", "new")]
        {
            assert_eq!(fs::read_to_string(saves.join(name)).unwrap(), body, "{name}");
        }
    }

    #[test]
    fn follows_the_preferences() {
        let mut f = fixture();
        let saves = f.addons.parent().unwrap().join("AddonSaveData/acct");
        fs::create_dir_all(&saves).unwrap();
        fs::write(saves.join("Kit_0_Acct.xml"), "mine").unwrap();
        fs::write(saves.join("Other_0_Acct.xml"), "other").unwrap();
        assert!(f.m.set_prefs(Prefs { channel: "nightly".into(), ..Default::default() }).is_err());
        f.m.set_prefs(Prefs { keep_backups: 0, ..Default::default() }).unwrap();
        for v in ["1.0.0", "1.1.0", "1.2.0"] {
            let z = make_zip(&[("Kit/toc.xml", v.as_bytes())]);
            let r = release(&f.key, v, &z);
            f.m.install_verified(&project(), &r, "release", &z).unwrap();
        }
        assert_eq!(f.m.state.get("kit").unwrap().backups.len(), 1, "at least one is kept");
        f.m.set_prefs(Prefs { delete_saves: true, ..Default::default() }).unwrap();
        assert!(State::load(&f.m.state_path).unwrap().prefs.delete_saves, "saved");
        f.m.remove("kit").unwrap();
        assert!(!saves.join("Kit_0_Acct.xml").exists());
        assert!(saves.join("Other_0_Acct.xml").exists());

        let u = |native, asks| Update {
            project: "kit".into(),
            name: String::new(),
            from: String::new(),
            to: String::new(),
            channel: "release".into(),
            changes: vec![],
            native,
            asks,
        };
        assert!(!f.m.unasked(&u(false, false)), "off until the player turns it on");
        f.m.set_prefs(Prefs { auto_update: true, ..Default::default() }).unwrap();
        assert!(f.m.unasked(&u(false, false)) && !f.m.unasked(&u(true, false)));
        f.m.set_prefs(Prefs { auto_update: true, auto_native: true, ..Default::default() }).unwrap();
        assert!(f.m.unasked(&u(true, false)) && !f.m.unasked(&u(true, true)));
    }

    #[test]
    fn refuses_what_does_not_check() {
        let mut f = fixture();
        let v1 = make_zip(&[("Kit/toc.xml", b"one")]);
        let mut r = release(&f.key, "1.0.0", &v1);

        let tampered = make_zip(&[("Kit/toc.xml", b"evil")]);
        assert!(matches!(f.m.install_verified(&project(), &r, "release", &tampered), Err(Error::Unsafe(_))));

        let other = SigningKey::from_bytes(&[9u8; 32]);
        let forged = release(&other, "1.0.0", &v1);
        assert!(matches!(f.m.install_verified(&project(), &forged, "release", &v1), Err(Error::Unsafe(_))));

        r.folder_sha256 = "00".repeat(32);
        assert!(matches!(f.m.install_verified(&project(), &r, "release", &v1), Err(Error::Unsafe(_))));

        r.folder_sha256.clear();
        r.signed = None;
        assert!(matches!(f.m.install_verified(&project(), &r, "release", &v1), Err(Error::Unsafe(_))));

        assert!(!f.addons.join("Kit").exists());
        assert_eq!(fs::read_dir(&f.addons).unwrap().count(), 0);
    }

    #[test]
    fn unmanaged_removal_keeps_the_folder_and_frees_the_name() {
        let mut f = fixture();
        let dir = f.addons.join("Kit");
        fs::create_dir(&dir).unwrap();
        fs::write(dir.join("mine.lua"), "mine").unwrap();
        assert_eq!(f.m.unmanaged_folder(&f.addons, "Kit").unwrap(), dir);
        let saved = f.m.remove_unmanaged(&f.addons, "Kit").unwrap();
        assert!(!saved.starts_with(&f.addons));
        assert_eq!(fs::read_to_string(saved.join("mine.lua")).unwrap(), "mine");
        assert!(!dir.exists());
        let zip = make_zip(&[("Kit/toc.xml", b"one")]);
        let r = release(&f.key, "1.0.0", &zip);
        f.m.install_verified(&project(), &r, "release", &zip).unwrap();
        assert!(f.m.remove_unmanaged(&f.addons, "Kit").is_err());
        assert_eq!(read(&f, "Kit/toc.xml"), "one");
        assert!(saved.join("mine.lua").exists());
    }

    #[test]
    fn unmanaged_actions_refuse_stale_or_unsafe_paths() {
        let f = fixture();
        let parent = f.addons.parent().unwrap();
        fs::create_dir(f.addons.join("Kit")).unwrap();
        fs::create_dir(f.addons.join(".dred-staging")).unwrap();
        fs::write(f.addons.join("file"), "file").unwrap();
        assert!(f.m.remove_unmanaged(parent, "Kit").is_err());
        for name in ["", ".", "..", "../Addons", ".dred-staging", "Kit/other", "missing", "file", "kit"] {
            assert!(f.m.unmanaged_folder(&f.addons, name).is_err(), "{name}");
        }
        #[cfg(unix)]
        {
            std::os::unix::fs::symlink(parent, f.addons.join("Link")).unwrap();
            assert!(f.m.remove_unmanaged(&f.addons, "Link").is_err());
        }
        assert!(f.addons.join("Kit").is_dir());
    }

    #[test]
    fn leaves_unmanaged_folders_alone() {
        let mut f = fixture();
        fs::create_dir(f.addons.join("kit")).unwrap();
        fs::write(f.addons.join("kit/mine.lua"), "mine").unwrap();
        let v1 = make_zip(&[("Kit/toc.xml", b"one")]);
        let r = release(&f.key, "1.0.0", &v1);
        assert!(matches!(f.m.install_verified(&project(), &r, "release", &v1), Err(Error::Refused(_))));
        assert_eq!(read(&f, "kit/mine.lua"), "mine");
    }

    #[test]
    fn takeover_requires_the_exact_offer_and_restores_the_unmanaged_copy() {
        let mut f = fixture();
        fs::create_dir(f.addons.join("kit")).unwrap();
        fs::write(f.addons.join("kit/mine.lua"), "mine").unwrap();
        let save = f.addons.parent().unwrap().join("AddonSaveData/account/Kit_0_Acct.xml");
        fs::create_dir_all(save.parent().unwrap()).unwrap();
        fs::write(&save, "before").unwrap();
        let zip = make_zip(&[("Kit/toc.xml", b"one"), ("Extra/toc.xml", b"two")]);
        let r = release(&f.key, "1.0.0", &zip);
        let folders = vec!["Extra".into(), "Kit".into()];
        let offer = f.m.takeover(&project(), &r, &folders).unwrap().unwrap();
        assert_eq!(offer.folders, ["kit"]);
        let mut wrong = offer.clone();
        wrong.version = "0.1.0".into();
        assert!(f.m.place(&project(), &r, "release", &zip, &[wrong]).is_err());
        fs::create_dir(f.addons.join("Extra")).unwrap();
        assert!(f.m.place(&project(), &r, "release", &zip, std::slice::from_ref(&offer)).is_err());
        assert_eq!(read(&f, "kit/mine.lua"), "mine");
        fs::remove_dir(f.addons.join("Extra")).unwrap();
        f.m.place(&project(), &r, "release", &zip, &[offer]).unwrap();
        assert_eq!(read(&f, "Kit/toc.xml"), "one");
        fs::write(&save, "after").unwrap();
        f.m.state = State::load(&f.m.state_path).unwrap();
        assert_eq!(f.m.rollback("kit").unwrap(), "manual");
        assert_eq!(read(&f, "kit/mine.lua"), "mine");
        assert_eq!(fs::read_to_string(save).unwrap(), "before");
        assert!(!f.addons.join("Extra").exists());
        assert!(State::load(&f.m.state_path).unwrap().get("kit").is_none());
    }

    #[test]
    fn failed_state_writes_undo_both_takeover_and_restore() {
        let mut f = fixture();
        fs::create_dir(f.addons.join("Kit")).unwrap();
        fs::write(f.addons.join("Kit/mine.lua"), "mine").unwrap();
        let zip = make_zip(&[("Kit/toc.xml", b"one")]);
        let r = release(&f.key, "1.0.0", &zip);
        let offer = f.m.takeover(&project(), &r, &["Kit".into()]).unwrap().unwrap();
        let blocked = f.m.state_path.with_extension("json.tmp");
        fs::create_dir_all(&blocked).unwrap();
        assert!(f.m.place(&project(), &r, "release", &zip, std::slice::from_ref(&offer)).is_err());
        assert_eq!(read(&f, "Kit/mine.lua"), "mine");
        assert!(f.m.state.get("kit").is_none());
        fs::remove_dir(&blocked).unwrap();
        f.m.place(&project(), &r, "release", &zip, &[offer]).unwrap();
        fs::create_dir(&blocked).unwrap();
        assert!(f.m.rollback("kit").is_err());
        assert_eq!(read(&f, "Kit/toc.xml"), "one");
        fs::remove_dir(&blocked).unwrap();
        f.m.rollback("kit").unwrap();
        assert_eq!(read(&f, "Kit/mine.lua"), "mine");
    }

    #[test]
    fn a_chosen_channel_stays() {
        let mut f = fixture();
        let (v1, v2) = (make_zip(&[("Kit/toc.xml", b"one")]), make_zip(&[("Kit/toc.xml", b"two")]));
        let (r1, r2) = (release(&f.key, "1.0.0", &v1), release(&f.key, "1.1.0", &v2));
        f.m.install_verified(&project(), &r1, "release", &v1).unwrap();
        f.m.install_verified(&project(), &r2, "release", &v2).unwrap();
        f.m.set_channel("kit", "beta").unwrap();
        assert_eq!(State::load(&f.m.state_path).unwrap().get("kit").unwrap().channel, "beta", "saved");
        assert!(f.m.set_channel("kit", "nightly").is_err());
        assert!(f.m.set_channel("other", "beta").is_err());
        f.m.rollback("kit").unwrap();
        assert_eq!(f.m.state.get("kit").unwrap().channel, "beta", "a rollback keeps the player's choice");
    }

    #[test]
    fn lists_addons_made_for_another_api() {
        let f = fixture();
        for (folder, toc) in [
            ("New", "<Addon Name='New' APIVersion='16'/>"),
            ("Old", "<Addon Name='Old' APIVersion='12'/>"),
            ("Odd", "not xml"),
        ] {
            fs::create_dir(f.addons.join(folder)).unwrap();
            fs::write(f.addons.join(folder).join("toc.xml"), toc).unwrap();
        }
        fs::create_dir(f.addons.join("Empty")).unwrap();
        assert_eq!(f.m.outdated(), vec![Outdated { folder: "Old".into(), api: 12 }]);
    }

    #[test]
    fn picks_the_best_version() {
        let mut p = project();
        p.latest.insert("release".into(), "1.2.0".into());
        p.latest.insert("beta".into(), "1.10.0-x".into());
        p.latest.insert("alpha".into(), "2.0.0".into());
        assert_eq!(best(&p, "release").as_deref(), Some("1.2.0"));
        assert_eq!(best(&p, "beta").as_deref(), Some("1.2.0"));
        assert_eq!(best(&p, "alpha").as_deref(), Some("2.0.0"));
        assert_eq!(best(&project(), "release"), None);
    }
}
