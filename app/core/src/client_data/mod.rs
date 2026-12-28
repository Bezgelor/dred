//! Explicit local changes to the selected WildStar installation. The recipe
//! ships with DRED. Downloads and addon manifests cannot supply edits.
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

fn backup(dir: &Path, revision: u32, state: Status) -> PathBuf {
    let name = match state {
        Status::Absent | Status::Blocked => unreachable!(),
        Status::Disabled => "disabled",
        Status::Enabled => "enabled",
        Status::Interrupted => "recover",
    };
    dir.join(format!(".dred-expanded-choices-v{revision}.{name}.zip"))
}

#[derive(Serialize)]
pub struct Info {
    status: Status,
    update: bool,
}

pub fn info(client: Option<&Path>) -> Info {
    let Some(client) = client else { return Info { status: Status::Absent, update: false } };
    match folder(client).and_then(|dir| installed(&dir, &BUILD)) {
        Ok((status, layout)) => Info { status, update: layout.revision < BUILD.revision },
        Err(_) => Info { status: Status::Blocked, update: false },
    }
}

pub fn status(client: &Path) -> Result<Status> {
    Ok(installed(&folder(client)?, &BUILD)?.0)
}

fn installed<'a>(dir: &Path, latest: &'a layout::Layout<'a>) -> Result<(Status, &'a layout::Layout<'a>)> {
    let mut found = (Status::Absent, latest);
    for layout in std::iter::once(latest).chain(latest.previous) {
        for state in [Status::Enabled, Status::Disabled, Status::Interrupted] {
            match backup(dir, layout.revision, state).symlink_metadata() {
                Ok(meta) => {
                    check(found.0 == Status::Absent && meta.is_file() && !redirect(&meta))?;
                    found = (state, layout);
                }
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => (),
                Err(e) => return Err(e.into()),
            }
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

pub fn change(client: &Path, action: Action) -> Result<()> {
    change_with(client, action, &BUILD)
}

fn change_with(client: &Path, action: Action, layout: &layout::Layout) -> Result<()> {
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
    let (state, current) = installed(&dir, layout)?;
    let plan = current.plan(&mut files)?;
    if matches!(action, Action::Update) {
        check(current.revision < layout.revision)?;
        let next = layout.plan(&mut files)?;
        return plan.update(&dir, &mut files, state, &next);
    }
    plan.apply(&dir, &mut files, state, action)
}
