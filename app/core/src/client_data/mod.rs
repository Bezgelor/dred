//! Reviewed Client Data releases supply template IDs and races. The desktop
//! owns all file paths, offsets, validation and recovery.
mod package;
use crate::{record::Keys, version::Version};
pub use package::Package;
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
    dir.join(format!(".dred-expanded-choices-v1.{name}.zip"))
}

#[derive(Serialize)]
pub struct Info {
    status: Status,
    project: String,
    name: String,
    version: String,
    channel: String,
}

pub fn info(client: Option<&Path>, keys: &Keys) -> Info {
    let empty = |status| Info {
        status,
        project: String::new(),
        name: String::new(),
        version: String::new(),
        channel: String::new(),
    };
    let Some(client) = client else { return empty(Status::Absent) };
    match folder(client).and_then(|dir| installed(&dir)) {
        Ok((status, Some(p))) if p.verify(keys).is_ok() => Info {
            status,
            project: p.release.project,
            name: p.name,
            version: p.release.version,
            channel: p.release.channel,
        },
        Ok((Status::Absent, None)) => empty(Status::Absent),
        _ => empty(Status::Blocked),
    }
}

pub fn status(client: &Path) -> Result<Status> {
    Ok(installed(&folder(client)?)?.0)
}

fn installed(dir: &Path) -> Result<(Status, Option<Package>)> {
    let mut found = (Status::Absent, None);
    for state in [Status::Enabled, Status::Disabled, Status::Interrupted] {
        let path = backup(dir, state);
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

fn lock(path: &Path, writable: bool) -> Result<File> {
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
        file.try_lock()
            .map_err(|_| Error::Refused("WildStar files are in use. Close the game and launcher first.".into()))?;
    }
    Ok(file)
}

#[cfg(any(windows, target_os = "linux"))]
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
    #[cfg(any(target_os = "linux", windows))]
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
            Error::Refused(format!(
                "Can’t open {name} in {}. Close WildStar and the launcher, and check that you can edit the game folder. {e}",
                dir.display()
            ))
        })
    };
    let mut files = [open(FILES[0])?, open(FILES[1])?, open(FILES[2])?];
    let (state, current) = installed(&dir)?;
    let matches = |p: &Package| (p.release.project.as_str(), p.release.version.as_str()) == expected;
    if matches!(action, Action::Install) {
        check(state == Status::Absent)?;
        let new = incoming.filter(matches).ok_or_else(changed)?;
        return layout.plan(&mut files, &new, keys)?.apply(&dir, &mut files, state, action);
    }
    let old = current.ok_or_else(changed)?;
    let plan = layout.plan(&mut files, &old, keys)?;
    if matches!(action, Action::Update) {
        let new = incoming.filter(matches).ok_or_else(changed)?;
        if old.release.project != new.release.project
            || Version::parse(&new.release.version) <= Version::parse(&old.release.version)
        {
            return Err(changed());
        }
        if !new.verify(keys)?.starts_with(&old.verify(keys)?) {
            return Err(Error::Refused("This update would change existing character template IDs. Keep the installed version and contact the author.".into()));
        }
        let next = layout.plan(&mut files, &new, keys)?;
        return plan.update(&dir, &mut files, state, &next);
    }
    if !matches(&old) || incoming.is_some() {
        return Err(changed());
    }
    plan.apply(&dir, &mut files, state, action)
}

fn changed() -> Error {
    Error::Refused(
        "Client Data changed or another project already manages this table. Check My Addons before continuing.".into(),
    )
}
