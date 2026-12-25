//! Data-only plugins. The game installers never see these archives. Keep the
//! original signed bytes to recheck grants even on an offline startup.
use crate::api::{Client, Release};
use crate::record::Keys;
use crate::version::Version;
use crate::{Error, Result};
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    fs,
    io::{Cursor, Read, Write},
    path::{Path, PathBuf},
};

const MAX: u64 = 64 * 1024;
pub const LOCAL: &str = "com.bezgelor.local-server";
fn refuse(reason: &str) -> Error {
    Error::Refused(reason.into())
}
pub fn check_version(have: &str, need: &str) -> Result<()> {
    match (Version::parse(have), Version::parse(need)) {
        (Some(h), Some(n)) if h >= n => Ok(()),
        (Some(_), Some(_)) => Err(refuse(&format!("This plugin needs DRED {need} or newer. You have {have}."))),
        _ => Err(refuse("Invalid DRED version requirement.")),
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Manifest {
    kind: String,
    pub id: String,
    pub project: String,
    pub version: String,
    host_api: u32,
    min_dred: String,
    targets: Vec<String>,
    name: String,
    icon: String,
    service: String,
    protocol: u32,
    views: Vec<String>,
    description: String,
    permissions: Vec<String>,
    optional_permissions: Vec<String>,
}
impl Manifest {
    fn validate(&self, r: &Release) -> Result<()> {
        let target = format!("{}-{}", std::env::consts::OS, std::env::consts::ARCH);
        if self.kind != "plugin"
            || self.host_api != 1
            || self.project != r.project
            || self.version != r.version
            || self.min_dred != r.min_dred
            || !self.targets.contains(&target)
            || self.id != format!("com.bezgelor.{}", self.project)
            || self.views.is_empty()
            || !self.views.iter().all(|v| matches!(v.as_str(), "overview" | "settings" | "logs" | "backups"))
        {
            return Err(refuse("This plugin does not match its listing, host API or platform."));
        }
        match self.id.as_str() {
            LOCAL
                if self.service == "com.bezgelor.local"
                    && self.protocol == 1
                    && self.permissions
                        == ["client.readSelected", "runtime.manage", "world.backup", "launcher.local"]
                    && self.optional_permissions == ["testWorld.manage", "build.runSelected", "report.export"] =>
            {
                Ok(())
            }
            _ if self.id != LOCAL
                && self.service.is_empty()
                && self.protocol == 0
                && self.permissions.is_empty()
                && self.optional_permissions.is_empty()
                && self.views == ["overview", "settings"] =>
            {
                Ok(())
            }
            _ => Err(refuse("Unknown service, protocol or access requested.")),
        }
    }
}

#[derive(Clone, Serialize, Deserialize)]
struct Package {
    release: Release,
    bytes: String,
}
impl Package {
    fn verify(&self, keys: &Keys) -> Result<Manifest> {
        let r = &self.release;
        let f = preflight(r, keys)?;
        let data = B64.decode(&self.bytes).map_err(|_| refuse("Invalid plugin archive."))?;
        if data.len() as u64 != f.size || hex::encode(Sha256::digest(&data)) != f.sha256 {
            return Err(refuse("The plugin file has changed."));
        }
        let mut archive = zip::ZipArchive::new(Cursor::new(data))?;
        if archive.len() != 1 {
            return Err(refuse("Only plugin.json is allowed."));
        }
        let file = archive.by_index(0)?;
        if file.name() != "plugin.json" || !file.is_file() || file.is_symlink() || file.size() > MAX {
            return Err(refuse("Invalid plugin manifest."));
        }
        let mut bytes = Vec::new();
        file.take(MAX + 1).read_to_end(&mut bytes)?;
        if bytes.len() as u64 > MAX {
            return Err(refuse("Plugin manifest too large."));
        }
        let manifest: Manifest = serde_json::from_slice(&bytes)?;
        manifest.validate(r)?;
        Ok(manifest)
    }
}

fn preflight<'a>(r: &'a Release, keys: &Keys) -> Result<&'a crate::api::FileRef> {
    if r.state != "published"
        || r.channel != "release"
        || Version::parse(&r.version).is_none()
        || !r.dependencies.is_empty()
    {
        return Err(refuse("This plugin release is unavailable or requires unsupported dependencies."));
    }
    check_version(env!("CARGO_PKG_VERSION"), &r.min_dred)?;
    keys.check(r)?;
    r.file.as_ref().filter(|f| f.size <= MAX).ok_or_else(|| refuse("Missing or oversized plugin file."))
}

#[derive(Serialize, Deserialize)]
struct Saved {
    #[serde(default)]
    withdrawn: bool,
    package: Package,
    enabled: bool,
    developer: bool,
    compact: bool,
    previous: Option<String>,
}
#[derive(Serialize, Clone)]
pub struct Installed {
    pub withdrawn: bool,
    pub manifest: Manifest,
    pub enabled: bool,
    pub developer: bool,
    pub compact: bool,
    pub previous: Option<String>,
}
#[derive(Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Change {
    Enable,
    Disable,
    DeveloperOn,
    DeveloperOff,
    Compact,
    Expanded,
    Remove,
}

pub struct Host {
    root: PathBuf,
    keys: Keys,
    safe: bool,
    pending: Option<Package>,
}
impl Host {
    pub fn new(data: &Path, keys: Keys, safe: bool) -> Self {
        Self { root: data.join("plugins"), keys, safe, pending: None }
    }
    fn path(&self, id: &str) -> Result<PathBuf> {
        if id.is_empty()
            || id.len() > 64
            || !id.bytes().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'-')
        {
            return Err(refuse("Invalid plugin project."));
        }
        Ok(self.root.join(format!("plugin-{id}.json")))
    }
    fn read(&self, id: &str) -> Result<(Saved, Manifest)> {
        let saved: Saved = serde_json::from_reader(fs::File::open(self.path(id)?)?.take(512 * 1024))?;
        let m = saved.package.verify(&self.keys)?;
        if m.project != id {
            return Err(refuse("Plugin identity mismatch."));
        }
        Ok((saved, m))
    }
    fn save(&self, id: &str, saved: &Saved) -> Result<()> {
        let path = self.path(id)?;
        fs::create_dir_all(&self.root)?;
        let tmp = path.with_extension("tmp");
        let bytes = serde_json::to_vec(saved)?;
        if bytes.len() > 512 * 1024 {
            return Err(refuse("Plugin metadata too large."));
        }
        let mut f = fs::File::create(&tmp)?;
        f.write_all(&bytes)?;
        f.sync_all()?;
        drop(f);
        crate::state::rename(&tmp, &path)?;
        Ok(())
    }
    pub fn list(&self) -> Vec<Installed> {
        let Ok(files) = fs::read_dir(&self.root) else { return Vec::new() };
        let mut plugins: Vec<_> = files
            .flatten()
            .filter_map(|entry| {
                let name = entry.file_name();
                let id = name.to_str()?.strip_prefix("plugin-")?.strip_suffix(".json")?;
                let (s, manifest) = self.read(id).ok()?;
                let enabled = s.enabled && !s.withdrawn && !self.safe;
                Some(Installed {
                    withdrawn: s.withdrawn,
                    manifest,
                    enabled,
                    developer: enabled && s.developer,
                    compact: s.compact,
                    previous: s.previous,
                })
            })
            .collect();
        plugins.sort_by(|a, b| a.manifest.id.cmp(&b.manifest.id));
        plugins
    }
    pub async fn review(&mut self, api: &Client, id: &str, version: &str) -> Result<Manifest> {
        self.pending = None;
        self.path(id)?;
        if self.safe {
            return Err(refuse("Restart without --no-plugins to install a plugin."));
        }
        let p = api.project(id).await?;
        if p.kind != "plugin" || p.id != id || p.discovery {
            return Err(refuse("This is not an installable DRED plugin."));
        }
        let r = api.release(id, version).await?;
        if r.project != id || r.version != version {
            return Err(refuse("Unexpected plugin release."));
        }
        let f = preflight(&r, &self.keys)?;
        let bytes = B64.encode(api.download(f).await?);
        let package = Package { release: r, bytes };
        let manifest = package.verify(&self.keys)?;
        self.pending = Some(package);
        Ok(manifest)
    }
    pub fn activate(&mut self, reviewed: Manifest) -> Result<()> {
        let package = self.pending.take().ok_or_else(|| refuse("Review this release first."))?;
        if self.safe || package.verify(&self.keys)? != reviewed {
            return Err(refuse("Review this release again."));
        }
        let id = &reviewed.project;
        let mut saved =
            Saved { withdrawn: false, package, enabled: true, developer: false, compact: false, previous: None };
        if self.path(id)?.try_exists()? {
            let (old, m) = self.read(id)?;
            saved.previous = Some(m.version);
            saved.enabled = old.enabled;
            saved.compact = old.compact;
        }
        self.save(id, &saved)
    }
    /// A known withdrawal remains blocked across offline restarts. Installing a
    /// different reviewed version is the only way to restore service.
    pub fn withdraw(&mut self, id: &str, version: &str) -> Result<()> {
        let (mut saved, m) = self.read(id)?;
        if m.version == version && !saved.withdrawn {
            saved.withdrawn = true;
            saved.enabled = false;
            saved.developer = false;
            self.pending = None;
            self.save(id, &saved)?;
        }
        Ok(())
    }
    pub fn change(&mut self, id: &str, action: Change) -> Result<()> {
        let path = self.path(id)?;
        if matches!(action, Change::Remove) {
            fs::remove_file(path)?;
            return Ok(());
        }
        let (mut saved, m) = self.read(id)?;
        match action {
            Change::Disable => {
                saved.enabled = false;
                saved.developer = false;
            }
            Change::Enable if !self.safe && !saved.withdrawn => saved.enabled = true,
            Change::DeveloperOn if !self.safe && saved.enabled && m.id == LOCAL => saved.developer = true,
            Change::DeveloperOff => saved.developer = false,
            Change::Compact => saved.compact = true,
            Change::Expanded => saved.compact = false,
            _ => return Err(refuse("Enable this plugin first.")),
        }
        self.save(id, &saved)
    }
    pub fn local(&self, dev: bool) -> Result<()> {
        let (s, m) = self.read("local-server")?;
        if self.safe || !s.enabled || s.withdrawn || m.id != LOCAL || (dev && !s.developer) {
            return Err(refuse("The requested Local Server tool is disabled."));
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::api::{FileRef, Signature};
    use crate::record::{canonical, Record};
    use ed25519_dalek::{Signer, SigningKey};
    use zip::write::SimpleFileOptions;

    fn package(id: &str, name: &str, version: &str) -> (Keys, Package) {
        let mut m: Manifest =
            serde_json::from_str(include_str!("../../../internal/plugins/local-server.json")).unwrap();
        m.version = version.into();
        if id != "local-server" {
            m.project = id.into();
            m.id = format!("com.bezgelor.{id}");
            m.service.clear();
            m.protocol = 0;
            m.permissions.clear();
            m.optional_permissions.clear();
            m.views = vec!["overview".into(), "settings".into()];
        }
        let mut zip = zip::ZipWriter::new(Cursor::new(Vec::new()));
        zip.start_file(name, SimpleFileOptions::default()).unwrap();
        serde_json::to_writer(&mut zip, &m).unwrap();
        let bytes = zip.finish().unwrap().into_inner();
        let key = SigningKey::from_bytes(&[72; 32]);
        let mut keys = Keys::default();
        keys.add("test", &B64.encode(key.verifying_key().to_bytes())).unwrap();
        let sha256 = hex::encode(Sha256::digest(&bytes));
        let at = "2026-12-25T13:40:00Z";
        let record = Record { project: id, version, channel: "release", sha256: &sha256, published_at: at };
        let sig = key.sign(canonical(&record).unwrap().as_bytes());
        let release = Release {
            project: id.into(),
            version: version.into(),
            min_dred: m.min_dred,
            channel: "release".into(),
            published_at: at.into(),
            state: "published".into(),
            file: Some(FileRef { sha256, size: bytes.len() as u64, ..Default::default() }),
            signed: Some(Signature { key_id: "test".into(), signature: B64.encode(sig.to_bytes()) }),
            ..Default::default()
        };
        (keys, Package { release, bytes: B64.encode(bytes) })
    }
    fn install(host: &mut Host, p: Package) {
        let manifest = p.verify(&host.keys).unwrap();
        host.pending = Some(p);
        host.activate(manifest).unwrap();
    }
    #[test]
    fn offline_isolation_grants_rollback_and_safe_mode() {
        let tmp = tempfile::tempdir().unwrap();
        let id = "local-server";
        let (keys, p) = package(id, "plugin.json", "1.0.0");
        let mut h = Host::new(tmp.path(), keys.clone(), false);
        assert!(h.list().is_empty());
        assert!(h.local(false).is_err());
        install(&mut h, p.clone());
        install(&mut h, package("guide", "plugin.json", "1.0.0").1);
        h.change("guide", Change::Compact).unwrap();
        assert!(h.change("guide", Change::DeveloperOn).is_err());
        h.local(false).unwrap();
        assert!(h.local(true).is_err());
        h.change(id, Change::DeveloperOn).unwrap();
        let mut h = Host::new(tmp.path(), keys.clone(), false);
        h.local(true).unwrap();
        let safe = Host::new(tmp.path(), keys, true);
        assert!(safe.local(false).is_err());
        assert!(safe.list().iter().all(|x| !x.enabled));
        install(&mut h, package(id, "plugin.json", "1.1.0").1);
        assert!(h.local(true).is_err());
        assert_eq!(h.list()[1].previous.as_deref(), Some("1.0.0"));
        install(&mut h, p);
        h.change(id, Change::Disable).unwrap();
        assert!(h.local(false).is_err());
        h.change(id, Change::Enable).unwrap();
        assert!(h.local(true).is_err());
        h.withdraw(id, "1.0.0").unwrap();
        assert!(h.change(id, Change::Enable).is_err());
        assert!(h.local(false).is_err());
        assert!(h.list()[1].withdrawn);
        h.change(id, Change::Remove).unwrap();
        assert_eq!(h.list().len(), 1);
        assert!(h.list()[0].compact);
        assert!(h.change("../guide", Change::Remove).is_err());
    }
    #[test]
    fn refuses_tampering_withdrawal_and_extra_paths() {
        let (keys, mut p) = package("local-server", "plugin.json", "1.0.0");
        assert!(package("local-server", "../plugin.json", "1.0.0").1.verify(&keys).is_err());
        assert!(p.verify(&Keys::default()).is_err());
        p.release.state = "withdrawn".into();
        assert!(p.verify(&keys).is_err());
        p.release.state = "published".into();
        p.release.min_dred = "0.1.0".into();
        assert!(p.verify(&keys).is_err());
        p.release.min_dred = "0.2.0".into();
        p.bytes.clear();
        assert!(p.verify(&keys).is_err());
        p.release.signed = None;
        assert!(p.verify(&keys).is_err());
    }
}
