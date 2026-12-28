//! Private, line-framed v1 control pipe for the separately distributed server helpers.
//! Only the host supplies paths. The helper resolves opaque IDs within the selected world.
use crate::{plugins::check_version, version::Version, Error, Result};
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use ed25519_dalek::{Signature, VerifyingKey};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    fs,
    io::{BufRead, BufReader, Read, Write},
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::mpsc,
    thread,
    time::Duration,
};

const LIMIT: u64 = 128 * 1024;
const UNAVAILABLE: &str =
    "A signed server package for this computer is required. Your world and game files are unchanged.";
fn denied(s: &str) -> Error {
    Error::Refused(s.into())
}

/// Native service binding. The signed UI cannot supply a path, key or URL.
#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub enum Server {
    #[default]
    Bezgelor,
    Nexus,
}

impl Server {
    pub fn root(self) -> PathBuf {
        crate::state::data_dir().join(match self {
            Self::Bezgelor => "local-server",
            Self::Nexus => "nexus-forever",
        })
    }

    fn public_key(self) -> Option<[u8; 32]> {
        #[cfg(debug_assertions)]
        if let Ok(key) = std::env::var(match self {
            Self::Bezgelor => "DRED_DEV_RUNTIME_PUBLIC_KEY",
            Self::Nexus => "DRED_DEV_NEXUS_PUBLIC_KEY",
        }) {
            return B64.decode(key).ok()?.try_into().ok();
        }
        let key = match self {
            Self::Bezgelor => option_env!("DRED_RUNTIME_PUBLIC_KEY"),
            Self::Nexus => option_env!("DRED_NEXUS_PUBLIC_KEY"),
        }?;
        B64.decode(key).ok()?.try_into().ok()
    }

    fn feed(self) -> Option<String> {
        #[cfg(debug_assertions)]
        if let Ok(url) = std::env::var(match self {
            Self::Bezgelor => "DRED_DEV_RUNTIME_FEED",
            Self::Nexus => "DRED_DEV_NEXUS_FEED",
        }) {
            if url.starts_with("http://127.0.0.1:") {
                return Some(url);
            }
        }
        match self {
            Self::Bezgelor => option_env!("DRED_RUNTIME_FEED"),
            Self::Nexus => option_env!("DRED_NEXUS_FEED"),
        }
        .filter(|s| s.starts_with("https://"))
        .map(str::to_owned)
    }

    pub fn offered(self) -> bool {
        self.public_key().is_some() && self.feed().is_some()
    }

    fn helper_name(self) -> String {
        let name = match self {
            Self::Bezgelor => "bezgelor-local",
            Self::Nexus => "nexus-local",
        };
        format!("{name}{}", std::env::consts::EXE_SUFFIX)
    }
}

#[derive(Deserialize, Serialize, PartialEq, Eq, Debug)]
#[serde(deny_unknown_fields)]
pub struct Distribution {
    protocol: u8,
    version: String,
    target: String,
    min_dred: String,
    client_build: u32,
    helper_sha256: String,
    helper_size: u64,
}
fn target() -> String {
    format!("{}-{}", std::env::consts::OS, std::env::consts::ARCH)
}
fn bad() -> Error {
    denied("Cannot verify the server runtime. Reinstall its signed package.")
}
fn authenticate(bytes: &[u8], sig: &[u8], key: Option<[u8; 32]>) -> Result<Distribution> {
    let key = key.ok_or_else(|| denied(UNAVAILABLE))?;
    VerifyingKey::from_bytes(&key)
        .map_err(|_| bad())?
        .verify_strict(bytes, &Signature::from_slice(sig).map_err(|_| bad())?)
        .map_err(|_| bad())?;
    let m: Distribution = serde_json::from_slice(bytes)?;
    check_version(env!("CARGO_PKG_VERSION"), &m.min_dred)?;
    if m.protocol != 1
        || m.client_build != 16042
        || Version::parse(&m.version).is_none()
        || m.target != target()
        || !(1..=crate::api::MAX_DOWNLOAD).contains(&m.helper_size)
        || m.helper_sha256.len() != 64
        || !m.helper_sha256.bytes().all(|b| b.is_ascii_hexdigit())
    {
        return Err(bad());
    }
    Ok(m)
}
fn metadata(path: &Path, key: Option<[u8; 32]>) -> Result<Distribution> {
    let mut bytes = Vec::new();
    fs::File::open(path.join("manifest.json"))
        .map_err(|_| denied(UNAVAILABLE))?
        .take(LIMIT + 1)
        .read_to_end(&mut bytes)?;
    let mut sig = Vec::new();
    fs::File::open(path.join("manifest.sig"))?.take(65).read_to_end(&mut sig)?;
    if bytes.len() as u64 > LIMIT {
        return Err(bad());
    }
    authenticate(&bytes, &sig, key)
}
impl Server {
    fn verified(self, path: &Path, key: Option<[u8; 32]>) -> Result<PathBuf> {
        let m = metadata(path, key)?;
        let helper = path.join(self.helper_name());
        if !helper.is_absolute() || !helper.symlink_metadata()?.is_file() {
            return Err(bad());
        }
        let mut hash = Sha256::new();
        let size = std::io::copy(&mut fs::File::open(&helper)?.take(m.helper_size + 1), &mut hash)?;
        if size != m.helper_size || hex::encode(hash.finalize()) != m.helper_sha256 {
            return Err(bad());
        }
        Ok(helper)
    }

    // Fetch a signed bootstrap helper, never an URL or command supplied by a plugin.
    // The helper owns the much larger server installation, migrations and recovery.
    fn address(self, part: &str) -> Result<String> {
        let base = self.feed().ok_or_else(|| denied(UNAVAILABLE))?;
        Ok(format!("{}/{}/{}", base.trim_end_matches('/'), target(), part))
    }

    async fn fetch(self, part: &str, limit: u64) -> Result<Vec<u8>> {
        let url = self.address(part)?;
        let mut response = reqwest::Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .timeout(Duration::from_secs(30))
            .build()?
            .get(url)
            .send()
            .await?;
        if !response.status().is_success() {
            return Err(denied(UNAVAILABLE));
        }
        let mut data = Vec::new();
        while let Some(chunk) = response.chunk().await? {
            if (data.len() + chunk.len()) as u64 > limit {
                return Err(bad());
            }
            data.extend_from_slice(&chunk);
        }
        Ok(data)
    }
    pub async fn offer(self) -> Result<Distribution> {
        authenticate(
            &self.fetch("manifest.json", LIMIT).await?,
            &self.fetch("manifest.sig", 64).await?,
            self.public_key(),
        )
    }
    pub async fn install(self, root: &Path, reviewed: Distribution) -> Result<()> {
        let bytes = self.fetch("manifest.json", LIMIT).await?;
        let sig = self.fetch("manifest.sig", 64).await?;
        let m = authenticate(&bytes, &sig, self.public_key())?;
        if reviewed != m {
            return Err(denied("The runtime changed. Review its new version first."));
        }
        let dest = root.join("runtime");
        if dest.try_exists()? {
            return Err(denied("Local Server is already installed."));
        }
        let http = crate::download::client().redirect(reqwest::redirect::Policy::none()).build()?;
        let data =
            crate::download::fetch(&http, &self.address(&m.helper_sha256)?, m.helper_size, &m.helper_sha256).await?;
        fs::create_dir_all(root)?;
        let stage = root.join(format!("stage-{}-{}", std::process::id(), crate::state::now()));
        fs::create_dir(&stage)?;
        let result = (|| {
            for (name, contents) in
                [("manifest.json", bytes), ("manifest.sig", sig), (self.helper_name().as_str(), data)]
            {
                let mut file = fs::File::create_new(stage.join(name))?;
                file.write_all(&contents)?;
                file.sync_all()?;
            }
            let _helper = self.verified(&stage, self.public_key())?;
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                fs::set_permissions(_helper, fs::Permissions::from_mode(0o700))?;
            }
            crate::state::rename(&stage, &dest)?;
            Ok(())
        })();
        if result.is_err() {
            let _ = fs::remove_dir_all(stage);
        }
        result
    }
}
/// A new executable and its migrated world become visible together. The initial
/// install stays at the original path, including for existing DRED profiles.
fn active(root: &Path) -> Result<PathBuf> {
    let id = match fs::read_to_string(root.join("current")) {
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(root.to_owned()),
        other => other?,
    };
    if !id.starts_with("server-") || !id[7..].bytes().all(|b| b.is_ascii_digit() || b == b'-') {
        return Err(bad());
    }
    Ok(root.join(id))
}

pub fn installed(root: &Path) -> bool {
    active(root).is_ok_and(|p| p.join("runtime/manifest.json").is_file())
}

#[derive(Serialize, Deserialize, Debug)]
pub struct Upgrade {
    current: String,
    package: Distribution,
}

fn newer(current: &str, offered: &str) -> Result<bool> {
    Ok(Version::parse(offered).ok_or_else(bad)? > Version::parse(current).ok_or_else(bad)?)
}

impl Server {
    pub async fn check_upgrade(self, root: &Path) -> Result<Option<Upgrade>> {
        let current = metadata(&active(root)?.join("runtime"), self.public_key())?.version;
        let package = self.offer().await?;
        Ok(newer(&current, &package.version)?.then_some(Upgrade { current, package }))
    }

    fn prepare(self, old: &Path, new: &Path) -> Result<()> {
        let exe = self.verified(&new.join("runtime"), self.public_key())?;
        let mut cmd = Command::new(exe);
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            cmd.creation_flags(0x08000000);
        }
        let mut child = cmd
            .current_dir(new.join("runtime"))
            .arg("--prepare-update")
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()?;
        let sent = serde_json::to_writer(child.stdin.take().unwrap(), &old.join("personal"));
        let result = child.wait_with_output()?;
        sent?;
        if !result.status.success()
            || result.stdout != b"prepared-v1\n"
            || old.join("personal").exists() != new.join("personal").is_dir()
        {
            return Err(denied("Could not prepare the new server. Check disk space and local ports. Your previous server and world are still selected."));
        }
        Ok(())
    }

    pub async fn upgrade(self, root: &Path, reviewed: Upgrade) -> Result<()> {
        let old = active(root)?;
        let m = metadata(&old.join("runtime"), self.public_key())?;
        if reviewed.current != m.version || !newer(&m.version, &reviewed.package.version)? {
            return Err(denied("Check for server updates again."));
        }
        // An independently started supervisor uses this same lock. Never copy a live DB.
        let lock = fs::File::options().write(true).create(true).truncate(false).open(old.join("personal.lock"))?;
        let mut retries = 20;
        loop {
            match lock.try_lock() {
                Ok(()) => break,
                Err(std::fs::TryLockError::WouldBlock) if retries > 0 => {
                    retries -= 1;
                    thread::sleep(Duration::from_millis(50));
                }
                _ => return Err(denied("Stop Local Server and any test world before updating.")),
            }
        }
        if active(root)? != old {
            return Err(denied("The active world changed. Check for updates again."));
        }
        let id = format!("server-{}-{}", crate::state::now(), std::process::id());
        let new = root.join(&id);
        fs::create_dir(&new)?;
        let result = async {
            self.install(&new, reviewed.package).await?;
            self.prepare(&old, &new)?;
            let temp = new.join("activate");
            let mut f = fs::File::create_new(&temp)?;
            f.write_all(id.as_bytes())?;
            f.sync_all()?;
            drop(f);
            crate::state::rename(&temp, &root.join("current"))?;
            Ok(())
        }
        .await;
        if result.is_err() {
            let _ = fs::remove_dir_all(&new);
        }
        result
    }
}
#[derive(Debug, Serialize, Deserialize)]
#[serde(tag = "op", rename_all = "snake_case", deny_unknown_fields)]
pub enum Action {
    Status,
    Setup,
    Start,
    Stop,
    Play,
    Portal,
    CreateAccount,
    Backup,
    Restore { id: u32 },
    Logs,
    Update,
    Uninstall,
    CreateTest,
    TestStatus,
    TestAccount,
    StartTest,
    PlayTest,
    EndTest,
    InspectBuild,
    RunBuild { digest: String },
    Seed { pair: Option<u8> },
    Preview { pair: u8, level: u8, equipment: u32, location: u32, quest: u32, stage: u32 },
    Apply { id: u32 },
    Snapshot,
    Reset { id: u32 },
    Compare { id: u32 },
    Smoke,
    Cancel,
    FieldKit { id: u32 },
    Report,
}
impl Action {
    pub fn developer(&self) -> bool {
        !matches!(
            self,
            Self::Status
                | Self::Setup
                | Self::Start
                | Self::Stop
                | Self::Play
                | Self::Portal
                | Self::CreateAccount
                | Self::Backup
                | Self::Restore { .. }
                | Self::Logs
                | Self::Update
                | Self::Uninstall
        )
    }
    fn validate(&self) -> Result<()> {
        let valid = match self {
            Self::Seed { pair: Some(p) } => *p < 12,
            Self::Preview { pair, level, .. } => *pair < 12 && (1..=50).contains(level),
            Self::RunBuild { digest } => digest.len() == 64 && digest.bytes().all(|b| b.is_ascii_hexdigit()),
            _ => true,
        };
        if valid {
            Ok(())
        } else {
            Err(denied("Invalid test character, level or build digest."))
        }
    }
}
#[derive(Serialize, Deserialize, Debug)]
#[serde(rename_all = "snake_case")]
pub enum Stage {
    Missing,
    Stopped,
    Starting,
    Running,
    Stopping,
    Busy,
    Failed,
}
#[derive(Debug, Serialize, Deserialize)]
pub struct Point {
    pub id: u32,
    pub time: u64,
    pub size: u64,
}
#[derive(Debug, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Step {
    AuthListener,
    RealmListener,
    WorldListener,
    Ready,
    Login,
    Realm,
    Character,
    Enter,
    Gameplay,
    Logout,
    Restart,
    Persistence,
    FieldKit,
    Baseline,
    Candidate,
}
#[derive(Debug, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Outcome {
    Pass,
    Fail,
    Skipped,
    Blocked,
}
#[derive(Debug, Serialize, Deserialize)]
pub struct ResultRow {
    step: Step,
    outcome: Outcome,
    ms: u64,
}
#[derive(Debug, Serialize, Deserialize)]
pub struct Status {
    protocol: u8,
    request: u64,
    pub stage: Stage,
    pub version: String,
    pub message: String,
    #[serde(default)]
    pub capabilities: Vec<String>,
    #[serde(default)]
    pub players: Option<u32>,
    #[serde(default)]
    pub uptime: Option<u64>,
    #[serde(default)]
    pub memory: Option<u64>,
    #[serde(default)]
    pub points: Vec<Point>,
    #[serde(default)]
    pub events: Vec<String>,
    #[serde(default)]
    pub digest: Option<String>,
    #[serde(default)]
    pub preview: Option<u32>,
    #[serde(default)]
    pub run: Option<u64>,
    #[serde(default)]
    pub results: Vec<ResultRow>,
}
impl Status {
    // Do not include arbitrary text from helper messages, paths, logs or accounts.
    pub fn report(&self) -> Result<String> {
        let run = self.run.ok_or_else(|| denied("No test run selected."))?;
        let version = Version::parse(&self.version).ok_or_else(|| denied("Unknown runtime version."))?;
        let mut out = format!(
            "# Bezgelor test run {run}\n\nDRED {} · {}-{} · Bezgelor {version} · client 16042\n",
            env!("CARGO_PKG_VERSION"),
            std::env::consts::OS,
            std::env::consts::ARCH
        );
        if let Some(digest) = &self.digest {
            if digest.len() == 64 && digest.bytes().all(|b| b.is_ascii_hexdigit()) {
                out.push_str(&format!("\nBuild {digest}\n"))
            }
        }
        for r in &self.results {
            out.push_str(&format!("\n- {:?} — {:?} ({} ms)", r.step, r.outcome, r.ms))
        }
        Ok(out)
    }
}
struct Pipe {
    child: Option<Child>,
    rx: mpsc::Receiver<Vec<u8>>,
    sequence: u64,
}
impl Pipe {
    fn start(exe: &Path) -> Result<Self> {
        let mut cmd = Command::new(exe);
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            cmd.creation_flags(0x08000000);
        }
        let mut child = cmd
            .arg("--control-stdio")
            .current_dir(exe.parent().ok_or_else(|| denied(UNAVAILABLE))?)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()?;
        let mut out = BufReader::new(child.stdout.take().unwrap());
        let (tx, rx) = mpsc::sync_channel(1);
        thread::spawn(move || loop {
            let mut line = Vec::new();
            if (&mut out).take(LIMIT + 1).read_until(b'\n', &mut line).is_err()
                || !line.ends_with(b"\n")
                || line.len() as u64 > LIMIT
                || tx.send(line).is_err()
            {
                break;
            }
        });
        Ok(Self { child: Some(child), rx, sequence: 0 })
    }
    fn send(&mut self, action: &Action, folder: Option<&Path>) -> Result<Status> {
        self.sequence += 1;
        let world = if action.developer() { "disposable" } else { "personal" };
        let req =
            serde_json::json!({"protocol":1,"request":self.sequence,"world":world,"action":action,"selected":folder});
        let stdin = self
            .child
            .as_mut()
            .and_then(|child| child.stdin.as_mut())
            .ok_or_else(|| denied("Local Server disconnected."))?;
        serde_json::to_writer(&mut *stdin, &req)?;
        stdin.write_all(b"\n")?;
        stdin.flush()?;
        let bytes = self
            .rx
            .recv_timeout(Duration::from_secs(15))
            .map_err(|_| denied("Local Server stopped responding. Check the service before trying again."))?;
        let response: Status = serde_json::from_slice(&bytes)?;
        if response.protocol != 1 || response.request != self.sequence {
            return Err(denied("Unexpected Local Server response."));
        }
        Ok(response)
    }
}
impl Drop for Pipe {
    fn drop(&mut self) {
        if let Some(mut child) = self.child.take() {
            drop(child.stdin.take());
            // End of input requests an orderly shutdown. Reap only this child.
            thread::spawn(move || {
                let _ = child.wait();
            });
        }
    }
}

#[derive(Default)]
struct Session {
    busy: bool,
    capabilities: Vec<String>,
    selected: Option<String>,
    preview: Option<u32>,
}
impl Session {
    fn permits(&self, a: &Action) -> bool {
        if matches!(a, Action::Status | Action::TestStatus) {
            return true;
        }
        let op = serde_json::to_value(a).unwrap_or_default();
        if !self.capabilities.iter().any(|c| Some(c.as_str()) == op["op"].as_str()) {
            return false;
        }
        match a {
            Action::RunBuild { digest } => self.selected.as_ref() == Some(digest),
            Action::Apply { id } => self.preview == Some(*id),
            _ => true,
        }
    }
    fn accept(&mut self, a: &Action, status: &Status) {
        self.busy = matches!(status.stage, Stage::Running | Stage::Busy | Stage::Starting | Stage::Stopping);
        self.capabilities.clone_from(&status.capabilities);
        self.selected = if matches!(a, Action::InspectBuild) { status.digest.clone() } else { None };
        self.preview = if matches!(a, Action::Preview { .. }) { status.preview } else { None };
    }
}

#[derive(Default)]
pub struct Runtime {
    server: Server,
    pipe: Option<Pipe>,
    worlds: [Session; 2],
    report: Option<String>,
}
fn wait_stopped(mut status: Status, mut refresh: impl FnMut() -> Result<Status>) -> Result<()> {
    let deadline = std::time::Instant::now() + Duration::from_secs(120);
    while matches!(status.stage, Stage::Stopping) && std::time::Instant::now() < deadline {
        thread::sleep(Duration::from_millis(250));
        status = refresh()?;
    }
    if !matches!(status.stage, Stage::Stopped | Stage::Missing) {
        return Err(denied("Local Server is still active. Check its status before quitting."));
    }
    Ok(())
}

impl Runtime {
    pub fn new(server: Server) -> Self {
        Self { server, ..Self::default() }
    }
    pub fn report(&self) -> Result<&str> {
        self.report.as_deref().ok_or_else(|| denied("Preview the report first."))
    }
    pub fn shutdown(&mut self, root: &Path) -> Result<()> {
        for (i, action) in [(1, Action::EndTest), (0, Action::Stop)] {
            if self.worlds[i].busy {
                let poll = || if i == 0 { Action::Status } else { Action::TestStatus };
                let current = self.request(root, poll(), None)?;
                if !self.worlds[i].busy {
                    continue;
                }
                let status =
                    if matches!(current.stage, Stage::Stopping) { current } else { self.request(root, action, None)? };
                wait_stopped(status, || self.request(root, poll(), None))?;
            }
        }
        self.disconnect()
    }
    pub fn disconnect(&mut self) -> Result<()> {
        if self.worlds.iter().any(|s| s.busy) {
            return Err(denied("Stop the server and any test run first."));
        }
        *self = Self::new(self.server);
        Ok(())
    }
    pub fn request(&mut self, root: &Path, action: Action, folder: Option<&Path>) -> Result<Status> {
        action.validate()?;
        if action.developer() {
            self.report = None;
        }
        let world = &mut self.worlds[usize::from(action.developer())];
        if !world.permits(&action) {
            return Err(denied("This action is unavailable. Check the world’s status first."));
        }
        if self.pipe.is_none() {
            let exe = self.server.verified(&active(root)?.join("runtime"), self.server.public_key())?;
            self.pipe = Some(Pipe::start(&exe)?);
        }
        let result = self.pipe.as_mut().unwrap().send(&action, folder);
        match result {
            Ok(status) => {
                if matches!(status.stage, Stage::Failed) {
                    world.capabilities.clear();
                    return Err(denied(&status.message));
                }
                world.accept(&action, &status);
                if matches!(action, Action::Report) {
                    self.report = Some(status.report()?);
                }
                Ok(status)
            }
            Err(e) => {
                *self = Self::new(self.server);
                Err(e)
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use ed25519_dalek::{Signer, SigningKey};

    #[test]
    fn a_valid_signature_cannot_cover_another_platform_or_helper() {
        let dir = tempfile::tempdir().unwrap();
        let key = SigningKey::from_bytes(&[31; 32]);
        let pin = Some(key.verifying_key().to_bytes());
        let helper = dir.path().join(Server::Bezgelor.helper_name());
        fs::write(&helper, b"test").unwrap();
        let mut m = Distribution {
            version: "1.2.9".into(),
            target: target(),
            protocol: 1,
            helper_size: 4,
            helper_sha256: hex::encode(Sha256::digest(b"test")),
            client_build: 16042,
            min_dred: "0.2.0".into(),
        };
        let sign = |m: &Distribution| {
            let body = serde_json::to_vec(m).unwrap();
            fs::write(dir.path().join("manifest.sig"), key.sign(&body).to_bytes()).unwrap();
            fs::write(dir.path().join("manifest.json"), body).unwrap();
        };
        sign(&m);
        assert_eq!(Server::Bezgelor.verified(dir.path(), pin).unwrap(), helper);
        assert!(Server::Nexus.verified(dir.path(), pin).is_err());
        let mut nf = Runtime::new(Server::Nexus);
        nf.disconnect().unwrap();
        assert_eq!(nf.server, Server::Nexus);
        assert!(Server::Bezgelor.verified(dir.path(), None).is_err());
        assert!(Server::Bezgelor.verified(dir.path(), Some([31; 32])).is_err());
        fs::write(&helper, b"edit").unwrap();
        assert!(Server::Bezgelor.verified(dir.path(), pin).is_err());
        fs::write(&helper, b"test").unwrap();
        m.target = "not-this-host".into();
        sign(&m);
        assert!(Server::Bezgelor.verified(dir.path(), pin).is_err());
        m.target = target();
        m.protocol = 2;
        sign(&m);
        assert!(Server::Bezgelor.verified(dir.path(), pin).is_err());
        m.protocol = 1;
        m.min_dred = "9.0.0".into();
        sign(&m);
        assert!(Server::Bezgelor.verified(dir.path(), pin).is_err());
    }
    #[test]
    fn update_selection_uses_numeric_versions_and_confines_paths() {
        assert!(newer("1.2.9", "1.2.10").unwrap());
        assert!(!newer("1.2.10", "1.2.9").unwrap());
        assert!(!newer("1.2.10", "1.2.10").unwrap());
        assert!(newer("1.2.9", "2.0").is_err());
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        assert_eq!(active(root).unwrap(), root);
        fs::write(root.join("current"), "server-../other").unwrap();
        assert!(active(root).is_err());
        fs::write(root.join("current"), "server-123-4").unwrap();
        assert_eq!(active(root).unwrap(), root.join("server-123-4"));
    }
    #[test]
    fn shutdown_waits_until_the_world_is_saved() {
        let reply = |stage: &str| {
            serde_json::from_value(serde_json::json!({
                "protocol":1,"request":2,"stage":stage,"version":"0.1.0","message":""
            }))
            .unwrap()
        };
        let mut polls = 0;
        wait_stopped(reply("stopping"), || {
            polls += 1;
            Ok(reply(if polls == 1 { "stopping" } else { "stopped" }))
        })
        .unwrap();
        assert_eq!(polls, 2);
        assert!(wait_stopped(reply("running"), || panic!("unexpected poll")).is_err());
    }
    #[test]
    fn world_grants_and_previews_are_scoped() {
        let mut rt = Runtime::default();
        let s = &mut rt.worlds[1];
        let status:Status=serde_json::from_str(r#"{"protocol":1,"request":1,"stage":"running","version":"1.2.9","message":"private","run":13,"preview":2,"capabilities":["run_build","apply"],"events":["private"],"results":[{"step":"gameplay","outcome":"blocked","ms":12}]}"#).unwrap();
        assert!(!s.permits(&Action::Smoke));
        assert!(Action::Seed { pair: Some(12) }.validate().is_err());
        assert!(Action::Seed { pair: Some(11) }.validate().is_ok());
        assert!(Action::RunBuild { digest: "../bad".into() }.validate().is_err());
        s.accept(&Action::Preview { pair: 0, level: 12, equipment: 0, location: 0, quest: 0, stage: 0 }, &status);
        assert!(s.permits(&Action::Apply { id: 2 }));
        assert!(!s.permits(&Action::Apply { id: 3 }));
        assert!(!s.permits(&Action::RunBuild { digest: "0".repeat(64) }));
        assert!(!rt.worlds[0].permits(&Action::Apply { id: 2 }));
        assert!(rt.disconnect().is_err());
        let report = status.report().unwrap();
        assert!(report.contains("Blocked") && !report.contains("private"));
    }
}
