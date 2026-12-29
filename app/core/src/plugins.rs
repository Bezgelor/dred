//! Data-only plugins. The game installers never see these archives. Keep the
//! original signed bytes to recheck grants even on an offline startup.
use crate::api::{Client, Release};
use crate::local::{RuntimeSpec, Server};
use crate::record::Keys;
use crate::version::Version;
use crate::{Error, Result};
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    fs,
    io::{Cursor, Read},
    path::{Path, PathBuf},
};

const MAX: u64 = 64 * 1024;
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
    pub service: String,
    protocol: u32,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    runtime: Option<RuntimeSpec>,
    views: Vec<View>,
    author: String,
    source: String,
    license: String,
    overview: String,
    changelog: String,
    removal: String,
    description: String,
    permissions: Vec<String>,
    optional_permissions: Vec<String>,
}
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
struct View {
    id: String,
    label: String,
    scope: String,
    body: Vec<Control>,
}

// No javascript, URLs, selectors, native command names or filesystem paths.
// The same validation runs at review, activation and each offline read.
#[derive(Debug, Default, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default, deny_unknown_fields)]
struct Control {
    #[serde(rename = "type")]
    kind: String,
    label: String,
    button: String,
    op: String,
    confirm: String,
    primary: bool,
    all: bool,
    when: String,
    key: String,
    min: Option<u32>,
    max: Option<u32>,
    limit: Option<usize>,
    options: Vec<String>,
    children: Vec<Control>,
}

impl Control {
    fn contains(&self, op: &str) -> bool {
        self.op == op || self.children.iter().any(|c| c.contains(op))
    }
    fn valid(&self, manifest: &Manifest, scope: &str, depth: usize) -> bool {
        if depth > 6
            || (!self.children.is_empty() && !matches!(self.kind.as_str(), "panel" | "row" | "fields" | "points"))
            || !self.children.iter().all(|c| c.valid(manifest, scope, depth + 1))
        {
            return false;
        }
        if matches!(self.kind.as_str(), "panel" | "row" | "text") {
            return self.op.is_empty();
        }
        if manifest.service.is_empty() || !manifest.permits(&self.op) {
            return false;
        }
        let test = scope == "test";
        match self.kind.as_str() {
            "status" => self.op == if test { "test_status" } else { "status" },
            "button" if !self.label.is_empty() => {
                let op = self.op.as_str();
                let known = if test {
                    matches!(
                        op,
                        "test_status"
                            | "create_test"
                            | "test_account"
                            | "start_test"
                            | "play_test"
                            | "end_test"
                            | "inspect_build"
                            | "run_build"
                            | "seed"
                            | "preview"
                            | "apply"
                            | "snapshot"
                            | "reset"
                            | "compare"
                            | "smoke"
                            | "cancel"
                            | "field_kit"
                            | "report"
                            | "export_report"
                    )
                } else {
                    matches!(
                        op,
                        "status"
                            | "settings"
                            | "install_runtime"
                            | "check_updates"
                            | "setup"
                            | "create_account"
                            | "start"
                            | "stop"
                            | "play"
                            | "portal"
                            | "backup"
                            | "restore"
                            | "logs"
                            | "uninstall"
                    )
                };
                (known || (!test && op == "show_account"))
                    && (!matches!(
                        op,
                        "setup"
                            | "create_account"
                            | "stop"
                            | "restore"
                            | "uninstall"
                            | "create_test"
                            | "test_account"
                            | "end_test"
                            | "run_build"
                            | "apply"
                            | "reset"
                    ) || !self.confirm.is_empty())
            }
            "number" | "select" => {
                test && matches!(
                    self.key.as_str(),
                    "case" | "level" | "equipment" | "location" | "quest" | "stage" | "pair"
                ) && self.op.is_empty()
            }
            "digest" | "fields" | "results" | "report" => test && self.op.is_empty(),
            "client" | "events" | "points" => self.op.is_empty(),
            _ => false,
        }
    }
}

// No network requests, web documents or executable image formats in the rail.
fn valid_icon(icon: &str) -> bool {
    if icon.is_empty() {
        return true;
    }
    let Some((format, encoded)) = icon.split_once(',') else { return false };
    let Ok(bytes) = B64.decode(encoded) else { return false };
    match format {
        "data:image/x-icon;base64" if bytes.starts_with(&[0, 0, 1, 0]) && bytes.len() >= 6 => {
            let count = u16::from_le_bytes([bytes[4], bytes[5]]) as usize;
            (1..=16).contains(&count) && bytes.len() >= 6 + count * 16
        }
        "data:image/png;base64" if bytes.starts_with(b"\x89PNG\r\n\x1a\n\0\0\0\rIHDR") && bytes.len() >= 24 => {
            bytes[16..24].as_chunks::<4>().0.iter().all(|&n| (1..=256).contains(&u32::from_be_bytes(n)))
        }
        _ => false,
    }
}

impl Manifest {
    pub fn server(&self) -> Option<Server> {
        Server::resolve(&self.project, &self.id, &self.service, self.runtime.as_ref())
    }
    fn permits(&self, op: &str) -> bool {
        let has = |key: &str| self.permissions.iter().chain(&self.optional_permissions).any(|s| s == key);
        match op {
            "setup" | "create_test" => has("client.readSelected"),
            "play" | "play_test" => {
                has("launcher.local")
                    && (op != "play" || !self.server().is_some_and(|s| s.client_on_play) || has("client.readSelected"))
            }
            "show_account" => {
                has("account.reveal")
                    || self.runtime.is_none() && self.server().is_some_and(|server| server.legacy_account())
            }
            "restore" | "backup" | "check_updates" => has("world.backup"),
            "inspect_build" | "run_build" => has("build.runSelected"),
            "report" | "export_report" => has("report.export"),
            _ => true,
        }
    }
    fn declares(&self, op: &str) -> bool {
        self.views.iter().any(|v| v.body.iter().any(|c| c.contains(op)))
    }

    fn validate(&self, r: &Release) -> Result<()> {
        let target = format!("{}-{}", std::env::consts::OS, std::env::consts::ARCH);
        let mut ids = std::collections::HashSet::new();
        if self.kind != "plugin"
            || self.host_api != 2
            || self.project != r.project
            || self.version != r.version
            || self.min_dred != r.min_dred
            || self.name.trim().is_empty()
            || !valid_icon(&self.icon)
            || self.id.is_empty()
            || self.id.len() > 128
            || !self.id.bytes().all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b'-'))
            || self.views.is_empty()
            || self.views.len() > 12
            || !self.views.iter().all(|v| {
                !v.id.is_empty()
                    && !v.label.is_empty()
                    && ids.insert(&v.id)
                    && matches!(v.scope.as_str(), "personal" | "test")
                    && !v.body.is_empty()
                    && v.body.iter().all(|c| c.valid(self, &v.scope, 0))
            })
        {
            return Err(refuse("This plugin has an invalid identity, screen, action or host API."));
        }
        if !self.targets.contains(&target) {
            return Err(refuse(&format!("{} is not available for this computer yet ({target}).", self.name)));
        }
        let bad_access = || refuse("Unknown service, protocol or access requested.");
        if self.service.is_empty() {
            return if self.protocol == 0
                && self.runtime.is_none()
                && self.permissions.is_empty()
                && self.optional_permissions.is_empty()
                && self.views.iter().all(|v| v.scope == "personal")
            {
                Ok(())
            } else {
                Err(bad_access())
            };
        }
        let server = self.server().ok_or_else(bad_access)?;
        let mut seen = std::collections::HashSet::new();
        if self.protocol != 1
            || !cfg!(any(
                all(any(target_os = "linux", windows), target_arch = "x86_64"),
                all(target_os = "macos", target_arch = "aarch64")
            ))
            || !self.permissions.iter().all(|p| {
                seen.insert(p.as_str())
                    && matches!(
                        p.as_str(),
                        "runtime.manage" | "launcher.local" | "world.backup" | "client.readSelected" | "account.reveal"
                    )
            })
            || !seen.contains("runtime.manage")
            || !self.optional_permissions.iter().all(|p| {
                seen.insert(p.as_str())
                    && matches!(p.as_str(), "testWorld.manage" | "build.runSelected" | "report.export")
            })
            || ((!self.optional_permissions.is_empty() || self.views.iter().any(|v| v.scope == "test"))
                && !seen.contains("testWorld.manage"))
            || (server.legacy_account() && !self.optional_permissions.is_empty())
            || (self.runtime.is_some() && Version::parse(&self.min_dred) < Some(Version(0, 2, 4)))
        {
            return Err(bad_access());
        }
        Ok(())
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
        let manifest = parse_manifest(&bytes)?;
        manifest.validate(r)?;
        Ok(manifest)
    }
}

fn parse_manifest(bytes: &[u8]) -> Result<Manifest> {
    #[derive(Deserialize)]
    struct Header {
        #[serde(rename = "hostApi")]
        api: u32,
    }
    match serde_json::from_slice::<Header>(bytes).map(|h| h.api) {
        Ok(2) => serde_json::from_slice(bytes).map_err(|_| refuse("Invalid plugin manifest.")),
        Ok(1) => Err(refuse("This plugin uses the retired preview format. Check for a newer plugin release.")),
        Ok(_) => Err(refuse("Unsupported plugin format. Check for a DRED update.")),
        Err(_) => Err(refuse("Invalid plugin manifest.")),
    }
}

fn preflight<'a>(r: &'a Release, keys: &Keys) -> Result<&'a crate::api::FileRef> {
    if r.state != "published"
        || !matches!(r.channel.as_str(), "release" | "beta")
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
    compact: bool,
    previous: Option<String>,
}
#[derive(Serialize, Clone)]
pub struct Installed {
    pub channel: String,
    pub withdrawn: bool,
    pub manifest: Manifest,
    pub enabled: bool,
    pub compact: bool,
    pub previous: Option<String>,
}
#[derive(Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Change {
    Enable,
    Disable,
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
        crate::state::save_bytes(&path, &tmp, &bytes)?;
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
                    channel: s.package.release.channel,
                    withdrawn: s.withdrawn,
                    manifest,
                    enabled,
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
        if self.list().iter().any(|p| {
            p.manifest.project != *id
                && (p.manifest.id == reviewed.id
                    || (!reviewed.service.is_empty() && p.manifest.service == reviewed.service))
        }) {
            return Err(refuse("Another installed plugin already manages this service or identity."));
        }
        let mut saved = Saved { withdrawn: false, package, enabled: true, compact: false, previous: None };
        if self.path(id)?.try_exists()? {
            let (old, m) = self.read(id)?;
            if m.service != reviewed.service || m.id != reviewed.id || m.server() != reviewed.server() {
                return Err(refuse("Plugin identity or service changed. Remove the previous installation first."));
            }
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
        let (mut saved, _) = self.read(id)?;
        match action {
            Change::Disable => {
                saved.enabled = false;
            }
            Change::Enable if !self.safe && !saved.withdrawn => saved.enabled = true,
            Change::Compact => saved.compact = true,
            Change::Expanded => saved.compact = false,
            _ => return Err(refuse("Enable this plugin first.")),
        }
        self.save(id, &saved)
    }
    pub fn server(&self, id: &str) -> Option<Server> {
        self.read(id).ok()?.1.server()
    }
    pub fn local(&self, id: &str, op: &str) -> Result<Server> {
        let (s, m) = self.read(id)?;
        if self.safe || !s.enabled || s.withdrawn || !m.declares(op) {
            return Err(refuse("This plugin cannot use the requested service."));
        }
        m.server().ok_or_else(|| refuse("No server service for this plugin."))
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
            serde_json::from_str(include_str!("../../../scripts/plugins/legacy/bezgelor-server.json")).unwrap();
        m.version = version.into();
        if id != "bezgelor-server" {
            m.project = id.into();
            m.id = format!("com.bezgelor.{id}");
            m.service.clear();
            m.protocol = 0;
            m.permissions.clear();
            m.optional_permissions.clear();
            m.views.truncate(1);
            m.views[0].body = vec![Control { kind: "text".into(), label: "A guide".into(), ..Default::default() }];
        }
        signed(m, name)
    }
    fn signed(mut m: Manifest, name: &str) -> (Keys, Package) {
        // The host's own rules are the same on a system the server has no package for.
        let here = format!("{}-{}", std::env::consts::OS, std::env::consts::ARCH);
        if !m.targets.contains(&here) {
            m.targets.push(here);
        }
        let id = m.project.as_str();
        let version = m.version.as_str();
        let mut zip = zip::ZipWriter::new(Cursor::new(Vec::new()));
        zip.start_file(name, SimpleFileOptions::default()).unwrap();
        serde_json::to_writer(&mut zip, &m).unwrap();
        let bytes = zip.finish().unwrap().into_inner();
        let key = SigningKey::from_bytes(&[72; 32]);
        let mut keys = Keys::default();
        keys.add("test", &B64.encode(key.verifying_key().to_bytes())).unwrap();
        let sha256 = hex::encode(Sha256::digest(&bytes));
        let at = "2026-12-25T13:40:00Z";
        let channel = if id == "bezgelor-server" { "beta" } else { "release" };
        let record = Record { project: id, version, channel, sha256: &sha256, published_at: at };
        let sig = key.sign(canonical(&record).unwrap().as_bytes());
        let release = Release {
            project: id.into(),
            version: version.into(),
            min_dred: m.min_dred,
            channel: channel.into(),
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
    fn preview_format_is_detected_before_decoding_views() {
        let old = br#"{"hostApi":1,"views":["overview"]}"#;
        assert!(parse_manifest(old).unwrap_err().to_string().contains("retired preview"));
        assert!(parse_manifest(br#"{"hostApi":3}"#).unwrap_err().to_string().contains("DRED update"));
        assert!(parse_manifest(br#"{"hostApi":2,"views":["overview"]}"#).is_err());
    }
    #[test]
    fn a_system_without_a_package_is_named_in_the_refusal() {
        let (keys, p) = package("bezgelor-server", "plugin.json", "1.0.0");
        let mut m = p.verify(&keys).unwrap();
        m.targets = vec!["other-system".into()];
        let why = m.validate(&p.release).unwrap_err().to_string();
        assert!(why.contains("Bezgelor Server is not available for this computer yet"), "{why}");
        // A malformed plugin is still reported as one.
        m.id.clear();
        assert!(m.validate(&p.release).unwrap_err().to_string().contains("invalid identity"));
    }
    #[test]
    #[cfg(all(any(target_os = "linux", windows), target_arch = "x86_64"))]
    fn nexus_is_a_separate_service_with_only_personal_world_actions() {
        let (_, p) = package("nexus-forever", "plugin.json", "0.1.1");
        let mut m: Manifest =
            serde_json::from_str(include_str!("../../../scripts/plugins/legacy/nexus-forever.json")).unwrap();
        let mut r = p.release;
        r.min_dred = m.min_dred.clone();
        m.validate(&r).unwrap();
        m.permissions.pop();
        assert!(m.validate(&r).is_err());
        m.permissions.push("launcher.local".into());
        m.service = "com.bezgelor.local".into();
        assert!(m.validate(&r).is_err());
        m.service = "com.nexusforever.local".into();
        m.views[0].body.push(Control {
            kind: "button".into(),
            label: "Test".into(),
            op: "play_test".into(),
            ..Default::default()
        });
        assert!(m.validate(&r).is_err());
        m.views[0].body.pop();
        m.views[0].scope = "test".into();
        assert!(m.validate(&r).is_err());
    }
    fn third_server() -> serde_json::Value {
        let mut value: serde_json::Value =
            serde_json::from_str(include_str!("../../../scripts/plugins/legacy/nexus-forever.json")).unwrap();
        value["id"] = "org.example.third".into();
        value["project"] = "third-world".into();
        value["name"] = "Third World".into();
        value["service"] = "org.example.third.local".into();
        value["permissions"].as_array_mut().unwrap().push("account.reveal".into());
        value["minDred"] = "0.2.4".into();
        value["runtime"] = serde_json::json!({
            "feed":"https://dred.bezgelor.com/runtimes/third-world",
            "executable":"example-host",
            "publicKey":B64.encode(SigningKey::from_bytes(&[32;32]).verifying_key().to_bytes()),
            "clientOnPlay":true
        });
        value
    }

    #[test]
    fn catalogue_can_add_a_third_server_offline() {
        let (keys, p) = signed(serde_json::from_value(third_server()).unwrap(), "plugin.json");
        let tmp = tempfile::tempdir().unwrap();
        let mut host = Host::new(tmp.path(), keys.clone(), false);
        install(&mut host, package("bezgelor-server", "plugin.json", "1.0.0").1);
        install(
            &mut host,
            signed(
                serde_json::from_str(include_str!("../../../scripts/plugins/legacy/nexus-forever.json")).unwrap(),
                "plugin.json",
            )
            .1,
        );
        install(&mut host, p);
        let mut host = Host::new(tmp.path(), keys, false);
        assert_eq!(host.list().len(), 3);
        let third = host.local("third-world", "start").unwrap();
        assert!(third.root().ends_with("plugin-worlds/project-third-world"));
        assert!(host.local("third-world", "run_build").is_err());
        assert!(host.local("third-world", "check_updates").is_err());
        host.change("third-world", Change::Remove).unwrap();
        assert!(host.local("bezgelor-server", "start").unwrap().root().ends_with("local-server"));
        assert!(host.local("nexus-forever", "start").unwrap().root().ends_with("nexus-forever"));
    }

    #[test]
    fn upgrade_and_rollback_keep_world_and_signing_identity() {
        for (old, new) in [
            (
                include_str!("../../../scripts/plugins/legacy/bezgelor-server.json"),
                include_str!("../../../scripts/plugins/bezgelor-server.json"),
            ),
            (
                include_str!("../../../scripts/plugins/legacy/nexus-forever.json"),
                include_str!("../../../scripts/plugins/nexus-forever.json"),
            ),
        ] {
            let tmp = tempfile::tempdir().unwrap();
            let m: Manifest = serde_json::from_str(old).unwrap();
            let project = m.project.clone();
            let (keys, p) = signed(m, "plugin.json");
            let mut host = Host::new(tmp.path(), keys, false);
            install(&mut host, p);
            let original = host.local(&project, "start").unwrap();
            assert!(original.offered());
            for raw in [new, old] {
                install(&mut host, signed(serde_json::from_str(raw).unwrap(), "plugin.json").1);
                assert_eq!(host.local(&project, "start").unwrap(), original);
            }
            let mut bad: serde_json::Value = serde_json::from_str(new).unwrap();
            bad["runtime"]["publicKey"] = third_server()["runtime"]["publicKey"].clone();
            let (k, p) = signed(serde_json::from_value(bad).unwrap(), "plugin.json");
            assert!(p.verify(&k).is_err());
        }
    }

    #[test]
    fn reject_invalid_runtime_grants() {
        for (field, value) in [
            ("publicKey", "bad"),
            ("publicKey", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="),
            ("feed", "https://dred.bezgelor.com/runtimes/different"),
            ("feed", "http://localhost/third-world"),
            ("executable", "../other"),
            ("executable", "lpt1"),
            ("executable", "helper.exe"),
            ("executable", "com1"),
            ("executable", "con"),
        ] {
            let mut v = third_server();
            v["runtime"][field] = value.into();
            let (k, p) = signed(serde_json::from_value(v).unwrap(), "plugin.json");
            assert!(p.verify(&k).is_err(), "{field} {value}");
        }
        let mut v = third_server();
        v["runtime"]["command"] = "another".into();
        assert!(serde_json::from_value::<Manifest>(v).is_err());
        for grant in ["launcher.local", "account.reveal", "runtime.manage", "client.readSelected", "world.backup"] {
            let mut m: Manifest = serde_json::from_value(third_server()).unwrap();
            m.permissions.retain(|s| s != grant);
            let (k, p) = signed(m, "plugin.json");
            assert!(p.verify(&k).is_err(), "{grant}");
        }
    }

    #[test]
    fn changing_a_panel_and_identity_needs_no_host_release() {
        let (keys, p) = package("bezgelor-server", "plugin.json", "1.0.0");
        let mut m = p.verify(&keys).unwrap();
        let mut r = p.release;
        m.id = "org.example.world".into();
        m.project = "other-world".into();
        m.service = "org.example.world.local".into();
        m.min_dred = "0.2.4".into();
        r.min_dred = m.min_dred.clone();
        let mut spec = third_server()["runtime"].clone();
        spec["feed"] = "https://dred.bezgelor.com/runtimes/other-world".into();
        m.runtime = Some(serde_json::from_value(spec).unwrap());
        m.name = "My world".into();
        assert!(valid_icon(&m.icon));
        assert!(!valid_icon("https://example.com/icon.png"));
        assert!(!valid_icon("data:image/svg+xml;base64,PHN2Zy8+"));
        m.icon.clear();
        r.project = m.project.clone();
        m.views[0].label = "Dashboard".into();
        m.views.swap(0, 1);
        m.validate(&r).unwrap();
        m.views[0].body.push(Control {
            kind: "button".into(),
            label: "Bogus".into(),
            op: "shell".into(),
            ..Default::default()
        });
        assert!(m.validate(&r).is_err());
        m.views[0].body.pop();
        m.permissions.clear();
        assert!(m.validate(&r).is_err());
        m.service.clear();
        m.protocol = 0;
        m.optional_permissions.clear();
        assert!(m.validate(&r).is_err());
    }
    #[test]
    fn offline_isolation_grants_rollback_and_safe_mode() {
        let tmp = tempfile::tempdir().unwrap();
        let id = "bezgelor-server";
        let (keys, p) = package(id, "plugin.json", "1.0.0");
        let mut h = Host::new(tmp.path(), keys.clone(), false);
        assert!(h.list().is_empty());
        assert!(h.local(id, "start").is_err());
        install(&mut h, p.clone());
        install(&mut h, package("guide", "plugin.json", "1.0.0").1);
        h.change("guide", Change::Compact).unwrap();
        assert!(h.local("guide", "start").is_err());
        assert!(h.local(id, "shell").is_err());
        h.local(id, "start").unwrap();
        assert!(serde_json::from_str::<Change>(r#""developer_on""#).is_err());
        let mut h = Host::new(tmp.path(), keys.clone(), false);
        h.local(id, "start").unwrap();
        let safe = Host::new(tmp.path(), keys, true);
        assert!(safe.local(id, "start").is_err());
        assert!(safe.list().iter().all(|x| !x.enabled));
        install(&mut h, package(id, "plugin.json", "1.1.0").1);
        h.local(id, "start").unwrap();
        assert_eq!(h.list()[0].previous.as_deref(), Some("1.0.0"));
        install(&mut h, p);
        h.change(id, Change::Disable).unwrap();
        assert!(h.local(id, "start").is_err());
        h.change(id, Change::Enable).unwrap();
        h.local(id, "start").unwrap();
        h.withdraw(id, "1.0.0").unwrap();
        assert!(h.change(id, Change::Enable).is_err());
        assert!(h.local(id, "start").is_err());
        assert!(h.list()[0].withdrawn);
        h.change(id, Change::Remove).unwrap();
        assert_eq!(h.list().len(), 1);
        assert!(h.list()[0].compact);
        assert!(h.change("../guide", Change::Remove).is_err());
    }
    #[test]
    fn refuses_tampering_withdrawal_and_extra_paths() {
        let (keys, mut p) = package("bezgelor-server", "plugin.json", "1.0.0");
        assert!(package("bezgelor-server", "../plugin.json", "1.0.0").1.verify(&keys).is_err());
        assert!(p.verify(&Keys::default()).is_err());
        p.release.channel = "release".into();
        assert!(p.verify(&keys).is_err());
        p.release.channel = "beta".into();
        p.release.state = "withdrawn".into();
        assert!(p.verify(&keys).is_err());
        p.release.state = "published".into();
        p.release.min_dred = "0.1.0".into();
        assert!(p.verify(&keys).is_err());
        p.release.min_dred = "0.2.1".into();
        p.bytes.clear();
        assert!(p.verify(&keys).is_err());
        p.release.signed = None;
        assert!(p.verify(&keys).is_err());
    }
}
