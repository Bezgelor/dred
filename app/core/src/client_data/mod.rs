//! Reviewed Client Data releases supply named row changes. The desktop
//! owns all file paths, offsets, validation and recovery.
mod patch;
pub use patch::{generate_patch, preview_patch, MAX_PATCH, MAX_TABLE};
mod package;
#[cfg(test)]
mod patch_tests;
use crate::{record::Keys, version::Version};
pub use package::Package;
mod archive;
mod layout;
mod table;
#[cfg(test)]
mod tests;
mod transaction;

use crate::{Error, Result};
use layout::{read, Plan, BUILD};
use serde::{Deserialize, Serialize};
use std::fs::{self, File, OpenOptions};
use std::io::{Read, Seek, SeekFrom, Write};
use std::path::{Path, PathBuf};
use std::time::SystemTime;

const FILES: [&str; 3] = ["ClientData.archive", "ClientData.index", "Patch.index"];

#[derive(Debug, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Action {
    Install,
    Update,
    Disable,
    Enable,
    Remove,
    Recover,
}

#[derive(Debug, Clone, Copy, Eq, PartialEq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Status {
    Absent,
    Blocked,
    Enabled,
    Disabled,
    Interrupted,
}

fn check(ok: bool) -> Result<()> {
    if ok {
        Ok(())
    } else {
        Err(Error::Refused("These files don’t match the supported WildStar 16042 installation or DRED’s backup. Keep your backup and check for other client changes.".into()))
    }
}

fn folder(client: &Path) -> Result<PathBuf> {
    Ok(client.parent().ok_or_else(|| Error::Refused("Choose the Client64 folder in Settings.".into()))?.join("Patch"))
}

fn backup(dir: &Path, state: Status) -> PathBuf {
    let name = match state {
        Status::Absent | Status::Blocked => unreachable!(),
        Status::Disabled => "disabled",
        Status::Enabled => "enabled",
        Status::Interrupted => "recover",
    };
    dir.join(format!(".dred-client-data-v2.{name}.zip"))
}

#[derive(Serialize, Deserialize)]
struct Item {
    package: Package,
    enabled: bool,
}
#[derive(Serialize, Deserialize, Default)]
struct Bundle {
    items: Vec<Item>,
    // Used only to reconstruct the stock index in memory, before checking its digest.
    records: Vec<(usize, Vec<u8>)>,
}
#[derive(Serialize)]
pub struct Info {
    status: Status,
    items: Vec<Installed>,
}
#[derive(Serialize)]
struct Installed {
    project: String,
    name: String,
    version: String,
    channel: String,
    enabled: bool,
    table: String,
}

pub fn info(client: Option<&Path>, keys: &Keys) -> Info {
    let empty = |status| Info { status, items: vec![] };
    let Some(client) = client else { return empty(Status::Absent) };
    match folder(client).and_then(|dir| installed(&dir)) {
        Ok((status, Some(bundle))) => {
            let mut items = vec![];
            for item in bundle.items {
                let p = item.package;
                let Ok(patch) = p.verify(keys) else { return empty(Status::Blocked) };
                items.push(Installed {
                    project: p.release.project,
                    name: p.name,
                    version: p.release.version,
                    channel: p.release.channel,
                    enabled: status == Status::Enabled && item.enabled,
                    table: patch.table,
                });
            }
            Info { status, items }
        }
        Ok((Status::Absent, None)) => empty(Status::Absent),
        _ => empty(Status::Blocked),
    }
}

pub fn status(client: &Path) -> Result<Status> {
    Ok(installed(&folder(client)?)?.0)
}

fn installed(dir: &Path) -> Result<(Status, Option<Bundle>)> {
    let mut found = (Status::Absent, None);
    for state in [Status::Enabled, Status::Disabled, Status::Interrupted] {
        let path = backup(dir, state);
        // A pre-release v1 backup must be removed by its original build.
        let legacy = path.with_file_name(
            path.file_name().unwrap().to_string_lossy().replace("client-data-v2", "expanded-choices-v1"),
        );
        if legacy.try_exists()? {
            return Err(Error::Refused(
                "Remove the test Client Data mod with the previous build before continuing.".into(),
            ));
        }
        match path.symlink_metadata() {
            Ok(meta) => {
                check(found.0 == Status::Absent && meta.is_file() && !redirect(&meta))?;
                found = (state, Some(transaction::read_package(&path)?));
            }
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => (),
            Err(e) => return Err(e.into()),
        }
    }
    Ok(found)
}

#[cfg(windows)]
fn redirect(m: &fs::Metadata) -> bool {
    use std::os::windows::fs::MetadataExt;
    m.file_attributes() & 0x400 != 0
}
#[cfg(not(windows))]
fn redirect(m: &fs::Metadata) -> bool {
    m.is_symlink()
}

struct LockedFile(File);

impl std::ops::Deref for LockedFile {
    type Target = File;
    fn deref(&self) -> &File {
        &self.0
    }
}

impl std::ops::DerefMut for LockedFile {
    fn deref_mut(&mut self) -> &mut File {
        &mut self.0
    }
}

#[cfg(unix)]
impl Drop for LockedFile {
    fn drop(&mut self) {
        // A concurrent fork can keep the descriptor alive until exec.
        // Release our lock at the end of the operation, even in that window.
        let _ = self.0.unlock();
    }
}

#[cfg(unix)]
fn lock_error(path: &Path, error: std::fs::TryLockError) -> Error {
    use std::fs::TryLockError;
    let name = path.file_name().unwrap_or_default().to_string_lossy();
    Error::Refused(match error {
        TryLockError::WouldBlock => format!("{name} is in use. Close WildStar and its launcher and try again."),
        TryLockError::Error(e) => format!("DRED couldn't lock {name} for exclusive access. {e}"),
    })
}

fn lock(path: &Path, writable: bool) -> Result<LockedFile> {
    let meta = path.symlink_metadata()?;
    check(meta.is_file() && !redirect(&meta))?;
    let mut options = OpenOptions::new();
    options.read(true).write(writable);
    #[cfg(windows)]
    {
        use std::os::windows::fs::OpenOptionsExt;
        options.share_mode(0).custom_flags(0x00200000); // OPEN_REPARSE_POINT
    }
    let file = options.open(path)?;
    #[cfg(windows)]
    {
        use std::os::windows::io::AsRawHandle;
        use windows::Win32::{
            Foundation::HANDLE,
            Storage::FileSystem::{GetFileInformationByHandle, BY_HANDLE_FILE_INFORMATION},
        };
        let mut info = BY_HANDLE_FILE_INFORMATION::default();
        // SAFETY: file owns this live handle and info is writable for the call.
        unsafe { GetFileInformationByHandle(HANDLE(file.as_raw_handle()), &mut info) }
            .map_err(|e| Error::Refused(e.to_string()))?;
        check(info.nNumberOfLinks == 1 && !redirect(&file.metadata()?))?;
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::MetadataExt;
        let opened = file.metadata()?;
        check(opened.nlink() == 1 && opened.ino() == meta.ino() && opened.dev() == meta.dev())?;
        file.try_lock().map_err(|e| lock_error(path, e))?;
    }
    Ok(LockedFile(file))
}

#[cfg(any(windows, target_os = "linux", target_os = "macos"))]
fn check_process(name: &str) -> Result<()> {
    if ["wildstar64", "wildstar.exe", "wildstarlaunch", "ws-launcher", "wslauncher", "ncsoftlauncher"]
        .iter()
        .any(|prefix| name.trim().to_ascii_lowercase().starts_with(prefix))
    {
        return Err(Error::Refused("Close WildStar and the launcher before changing Client Data.".into()));
    }
    Ok(())
}

#[cfg(target_os = "linux")]
fn check_wine(process: &Path) -> Result<()> {
    let Ok(name) = fs::read_to_string(process.join("comm")) else { return Ok(()) };
    check_process(&name)?;
    // The game's /auth launch argument can become Wine's process name. Check
    // its mapped executable, so an unrelated process called auth is harmless.
    if name.trim() == "auth"
        && fs::read_to_string(process.join("maps")).is_ok_and(|maps| {
            maps.lines().any(|line| line.trim_end().to_ascii_lowercase().ends_with("/wildstar64.exe"))
        })
    {
        return Err(Error::Refused("Close WildStar and the launcher before changing Client Data.".into()));
    }
    Ok(())
}

#[cfg(target_os = "linux")]
fn check_running() -> Result<()> {
    for proc in fs::read_dir("/proc")?.flatten() {
        if proc.file_name().to_string_lossy().parse::<u32>().is_ok() {
            check_wine(&proc.path())?;
        }
    }
    Ok(())
}

/// One line of `ps`: the program's name, then its command line. Depending on its version,
/// Wine shows the game as the program or only as a Windows path in the command line.
#[cfg(target_os = "macos")]
fn check_listed(line: &str) -> Result<()> {
    check_process(line)?;
    line.split(|c: char| c.is_whitespace() || matches!(c, '/' | '\\'))
        .filter(|word| word.to_ascii_lowercase().ends_with(".exe"))
        .try_for_each(check_process)
}

#[cfg(target_os = "macos")]
fn check_running() -> Result<()> {
    let ps = std::process::Command::new("/bin/ps").args(["-axww", "-o", "ucomm=,args="]).output()?;
    if !ps.status.success() {
        return Err(Error::Refused("Can’t check whether WildStar is running. Nothing was changed.".into()));
    }
    String::from_utf8_lossy(&ps.stdout).lines().try_for_each(check_listed)
}

#[cfg(windows)]
fn check_running() -> Result<()> {
    use windows::Win32::{Foundation::CloseHandle, System::Diagnostics::ToolHelp::*};
    let mut entry = PROCESSENTRY32W { dwSize: std::mem::size_of::<PROCESSENTRY32W>() as u32, ..Default::default() };
    // SAFETY: process enumeration writes to the sized entry. The snapshot
    // belongs to this call and is closed before propagating a refusal.
    unsafe {
        let snapshot = CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0).map_err(|e| Error::Refused(e.to_string()))?;
        let mut result = Process32FirstW(snapshot, &mut entry).map_err(|e| Error::Refused(e.to_string()));
        while result.is_ok() {
            let name = entry.szExeFile.split(|c| *c == 0).next().unwrap_or_default();
            result = check_process(&String::from_utf16_lossy(name));
            if result.is_err() || Process32NextW(snapshot, &mut entry).is_err() {
                break;
            }
        }
        let _ = CloseHandle(snapshot);
        result
    }
}

pub fn change(
    client: &Path,
    action: Action,
    id: &str,
    version: &str,
    incoming: Option<Package>,
    keys: &Keys,
) -> Result<()> {
    change_with(client, action, &BUILD, (id, version), incoming, keys)
}

fn change_with(
    client: &Path,
    action: Action,
    layout: &layout::Layout,
    expected: (&str, &str),
    incoming: Option<Package>,
    keys: &Keys,
) -> Result<()> {
    #[cfg(any(windows, target_os = "linux", target_os = "macos"))]
    check_running()?;
    let dir = folder(client)?;
    for path in [client, &dir] {
        let meta = path.symlink_metadata().map_err(|e| {
            Error::Refused(format!(
                "Can’t open the WildStar folder {}. Choose a full installation of build 16042 in Settings. {e}",
                path.display()
            ))
        })?;
        check(meta.is_dir() && !redirect(&meta))?;
    }
    let _game = lock(&client.join("WildStar64.exe"), false)?;
    let open = |name: &str| {
        lock(&dir.join(name), true).map_err(|e| {
            if matches!(e, Error::Refused(_)) {
                return e;
            }
            Error::Refused(format!(
                "Can’t open {name} in {}. Close WildStar and the launcher, and check that you can edit the game folder. {e}",
                dir.display()
            ))
        })
    };
    let mut files = [open(FILES[0])?, open(FILES[1])?, open(FILES[2])?];
    let (state, current) = installed(&dir)?;
    let matches = |p: &Package| (p.release.project.as_str(), p.release.version.as_str()) == expected;
    let mut bundle = current.unwrap_or_default();
    let old = if state != Status::Absent {
        let plan = layout.plan(&mut files, &bundle, keys)?;
        check(serde_json::to_vec(&bundle)? == plan.package)?;
        Some(plan)
    } else {
        None
    };
    let index = bundle.items.iter().position(|i| i.package.release.project == expected.0);
    if state == Status::Disabled {
        for item in &mut bundle.items {
            item.enabled = false;
        }
    }
    if matches!(action, Action::Install) {
        check(index.is_none() && state != Status::Interrupted)?;
        bundle.items.push(Item { package: incoming.filter(matches).ok_or_else(changed)?, enabled: true });
    } else {
        let pos = index.ok_or_else(changed)?;
        let item = &mut bundle.items[pos];
        if matches!(action, Action::Update) {
            let new = incoming.filter(matches).ok_or_else(changed)?;
            if Version::parse(&new.release.version) <= Version::parse(&item.package.release.version) {
                return Err(changed());
            }
            let prev = item.package.verify(keys)?;
            let patch = new.verify(keys)?;
            if patch.table != prev.table {
                return Err(Error::Refused("An update cannot switch game tables.".into()));
            }
            if patch.table == "CharacterCreation.tbl" && !prev.changes.iter().all(|c| patch.changes.contains(c)) {
                return Err(Error::Refused("This update would change existing character template IDs. Keep the installed version and contact the author.".into()));
            }
            item.package = new;
        } else {
            if incoming.is_some() || !matches(&item.package) {
                return Err(changed());
            }
            match action {
                Action::Recover => return old.ok_or_else(changed)?.apply(&dir, &mut files, state, action),
                Action::Remove if bundle.items.len() == 1 => {
                    return old.ok_or_else(changed)?.apply(&dir, &mut files, state, action)
                }
                Action::Remove => {
                    bundle.items.remove(pos);
                }
                Action::Enable if !bundle.items[pos].enabled => bundle.items[pos].enabled = true,
                Action::Disable if bundle.items[pos].enabled => bundle.items[pos].enabled = false,
                _ => return Err(changed()),
            }
        }
    }
    let next = layout.plan(&mut files, &bundle, keys)?;
    if let Some(plan) = old {
        plan.update(&dir, &mut files, state, &next)
    } else {
        next.apply(&dir, &mut files, state, action)
    }
}

fn changed() -> Error {
    Error::Refused(
        "Client Data changed or another project already manages this table. Check My Addons before continuing.".into(),
    )
}
