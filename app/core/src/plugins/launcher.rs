//! An optional portable launcher. The signed package selects a digest, never a path,
//! shell command, environment, redirect destination or command-line argument.
use super::*;
use std::sync::atomic::{AtomicBool, Ordering};
use std::{collections::BTreeMap, path::Path, process::Command};

pub(super) const SERVICE: &str = "com.chaosfox26.launcher";
const EXE: &str = if cfg!(windows) { "WSLauncher.exe" } else { "WSLauncher" };
const DOCS: [&str; 3] = ["LICENSE", "THIRD-PARTY-NOTICES.txt", "source.tgz"];

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub(super) struct Asset {
    size: u64,
    sha256: String,
}
pub(super) type Files = BTreeMap<String, Asset>;

pub(super) fn valid(files: &Files) -> bool {
    files.len() == DOCS.len() + 2
        && DOCS.into_iter().chain(["WSLauncher", "WSLauncher.exe"]).all(|name| {
            files.get(name).is_some_and(|a| {
                (1..=128 << 20).contains(&a.size)
                    && a.sha256.len() == 64
                    && a.sha256.bytes().all(|b| b.is_ascii_digit() || matches!(b, b'a'..=b'f'))
            })
        })
}

fn trusted(path: &Path, asset: &Asset) -> Result<bool> {
    let info = match path.symlink_metadata() {
        Ok(m) if m.is_file() && !link(&m) => m,
        Ok(_) => return Err(refuse("Unexpected launcher path.")),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(false),
        Err(e) => return Err(e.into()),
    };
    if info.len() != asset.size {
        return Ok(false);
    }
    let mut hash = Sha256::new();
    std::io::copy(&mut fs::File::open(path)?.take(asset.size + 1), &mut hash)?;
    Ok(hex::encode(hash.finalize()) == asset.sha256)
}

fn link(m: &fs::Metadata) -> bool {
    #[cfg(windows)]
    {
        use std::os::windows::fs::MetadataExt;
        m.file_attributes() & 0x400 != 0
    }
    #[cfg(not(windows))]
    m.is_symlink()
}

fn directory(root: &Path) -> Result<()> {
    let meta = root.symlink_metadata()?;
    if !meta.is_dir() || link(&meta) {
        return Err(refuse("Unexpected launcher folder."));
    }
    Ok(())
}

fn store(path: &Path, asset: &Asset, bytes: &[u8], executable: bool) -> Result<()> {
    if bytes.len() as u64 != asset.size || hex::encode(Sha256::digest(bytes)) != asset.sha256 {
        return Err(refuse("The launcher download does not match the signed plugin."));
    }
    let tmp = path.with_added_extension("installing");
    let mut f = fs::File::create_new(&tmp)?;
    let commit = || -> Result<()> {
        f.write_all(bytes)?;
        if executable {
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                f.set_permissions(fs::Permissions::from_mode(0o700))?;
            }
        }
        f.sync_all()?;
        drop(f);
        crate::state::rename(&tmp, path)?;
        Ok(())
    };
    let result = commit();
    if result.is_err() {
        let _ = fs::remove_file(tmp);
    }
    result
}

async fn prepare(api: &Client, root: &Path, files: &Files) -> Result<()> {
    fs::create_dir_all(root)?;
    directory(root)?;
    for name in DOCS.into_iter().chain([EXE]) {
        let asset = &files[name];
        let path = root.join(name);
        if !trusted(&path, asset)? {
            let url = format!("{}/runtimes/launcher/{}", api.base(), asset.sha256);
            let bytes = api
                .download(&crate::api::FileRef {
                    name: name.into(),
                    url,
                    size: asset.size,
                    sha256: asset.sha256.clone(),
                })
                .await?;
            store(&path, asset, &bytes, name == EXE)?;
        }
    }
    Ok(())
}

// The host serializes launches and removal. An exited child releases this flag.
static RUNNING: AtomicBool = AtomicBool::new(false);
pub(super) fn ensure_closed() -> Result<()> {
    if RUNNING.load(Ordering::Acquire) {
        return Err(refuse("Close WS Launcher before opening it again or removing it."));
    }
    Ok(())
}

impl Host {
    pub async fn open_launcher(&self, api: &Client, project: &str) -> Result<()> {
        let (saved, manifest) = self.read(project)?;
        if self.safe
            || saved.withdrawn
            || !saved.enabled
            || manifest.service != SERVICE
            || !manifest.declares("open_launcher")
        {
            return Err(refuse("This plugin cannot open the launcher."));
        }
        let root = self.root.join("ws-launcher");
        ensure_closed()?;
        prepare(api, &root, &manifest.files).await?;
        let path = root.join(EXE);
        if !trusted(&path, &manifest.files[EXE])? {
            return Err(refuse("The launcher changed before startup."));
        }
        let mut child = Command::new(path).current_dir(root).spawn()?;
        RUNNING.store(true, Ordering::Release);
        std::thread::spawn(move || {
            let _ = child.wait();
            RUNNING.store(false, Ordering::Release);
        });
        Ok(())
    }
}

// Preserve the upstream portable data directory and any unknown files.
pub(super) fn remove(root: &Path) -> Result<()> {
    ensure_closed()?;
    if !root.try_exists()? {
        return Ok(());
    }
    directory(root)?;
    for name in [EXE].into_iter().chain(DOCS) {
        match fs::remove_file(root.join(name)) {
            Ok(()) => {}
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
            Err(e) => return Err(e.into()),
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    fn asset(data: &[u8]) -> Asset {
        Asset { size: data.len() as u64, sha256: hex::encode(Sha256::digest(data)) }
    }
    #[test]
    fn fixed_names_and_digests() {
        let mut files: Files =
            DOCS.into_iter().chain(["WSLauncher", "WSLauncher.exe"]).map(|n| (n.into(), asset(n.as_bytes()))).collect();
        assert!(valid(&files));
        files.insert("../other".into(), asset(b"extra"));
        assert!(!valid(&files));
        files.remove(EXE);
        assert!(!valid(&files));
    }
    #[test]
    fn refuses_corruption_and_preserves_portable_data() {
        let tmp = tempfile::tempdir().unwrap();
        let exe = tmp.path().join(EXE);
        let data = tmp.path().join("data");
        fs::create_dir(&data).unwrap();
        fs::write(data.join("config.json"), "saved").unwrap();
        store(&exe, &asset(b"old"), b"old", true).unwrap();
        assert!(store(&exe, &asset(b"new"), b"bad", true).is_err());
        assert!(trusted(&exe, &asset(b"old")).unwrap());
        store(&exe, &asset(b"new"), b"new", true).unwrap();
        assert!(!trusted(&exe, &asset(b"old")).unwrap());
        remove(tmp.path()).unwrap();
        assert!(!exe.exists());
        assert_eq!(fs::read(data.join("config.json")).unwrap(), b"saved");
    }
    #[cfg(unix)]
    #[test]
    fn refuses_links() {
        let tmp = tempfile::tempdir().unwrap();
        let link = tmp.path().join("alias");
        std::os::unix::fs::symlink(tmp.path(), &link).unwrap();
        assert!(remove(&link).is_err());
        assert!(trusted(&link, &asset(b"")).is_err());
    }
}
