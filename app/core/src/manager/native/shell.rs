//! Protected client folders. The Windows shell brokers individual file operations.
//! No elevated DRED, user-supplied program, script or persistent service.
use super::*;
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use windows::core::{w, HSTRING, PCWSTR, PWSTR};
use windows::Win32::Foundation::{CloseHandle, LocalFree, HANDLE, HLOCAL, WAIT_OBJECT_0};
use windows::Win32::Security::{
    Authorization::ConvertSidToStringSidW, GetTokenInformation, TokenUser, TOKEN_QUERY, TOKEN_USER,
};
use windows::Win32::System::{Com::*, SystemInformation::GetSystemDirectoryW, Threading::*};
use windows::Win32::UI::Shell::*;

type WinResult<T> = windows::core::Result<T>;

fn stopped() -> Error {
    Error::Refused("Windows didn’t finish changing the game files. Close WildStar and try again. Approve the Windows prompt, or choose a writable game folder in Settings.".into())
}

#[cfg_attr(test, track_caller)]
fn win<T>(r: WinResult<T>) -> Result<T> {
    #[cfg(test)]
    if let Err(e) = &r {
        eprintln!("Windows call at {} failed with {e}", std::panic::Location::caller());
    }
    r.map_err(|e| match e.code().0 as u32 {
        0x800704c7 | 0x80004004 => Error::Refused("Windows approval was cancelled. You can try again any time.".into()),
        _ => Error::Refused(format!("{} ({e})", stopped())),
    })
}

// Tauri commands can be running in a multithreaded apartment. Do not send any
// COM objects across threads, and balance every successful CoInitializeEx.
fn apartment<T: Send>(job: impl FnOnce() -> Result<T> + Send) -> Result<T> {
    std::thread::scope(|scope| {
        scope
            .spawn(|| {
                // SAFETY: this thread is new, and all shell objects drop before uninitialization.
                unsafe {
                    win(CoInitializeEx(None, COINIT_APARTMENTTHREADED).ok())?;
                    let result = job();
                    CoUninitialize();
                    result
                }
            })
            .join()
            .map_err(|_| stopped())?
    })
}

fn item(path: &Path) -> Result<IShellItem> {
    // Archive names use forward slashes. The shell parses display names
    // more strictly than ordinary filesystem calls. Rejoin each component
    // with a native separator, keeping the original Windows characters.
    let native: PathBuf = path.components().collect();
    let path = HSTRING::from(native.as_os_str());
    // SAFETY: the path lives through the call. No binding context is required.
    win(unsafe { SHCreateItemFromParsingName(&path, None) })
}

fn shell_batch(queue: impl FnOnce(&IFileOperation) -> Result<()>) -> Result<()> {
    // SAFETY: called only within apartment(). Each item is queued before the
    // synchronous operation. The shell may report success after cancellation.
    unsafe {
        let op: IFileOperation = win(CoCreateInstance(&FileOperation, None, CLSCTX_INPROC_SERVER))?;
        win(op.SetOperationFlags(
            FOFX_SHOWELEVATIONPROMPT
                | FOF_NOERRORUI
                | FOFX_EARLYFAILURE
                | FOF_NOCOPYSECURITYATTRIBS
                | FOF_SILENT
                | FOFX_NOCOPYHOOKS,
        ))?;
        queue(&op)?;
        win(op.PerformOperations())?;
        if win(op.GetAnyOperationsAborted())?.as_bool() {
            return Err(stopped());
        }
    }
    Ok(())
}

// Hold the directories open without delete sharing until the shell has
// finished. Reject network/device paths, junctions and symbolic links.
fn pin(path: &Path) -> Result<Vec<fs::File>> {
    use std::path::{Component, Prefix};
    let mut parts = path.components();
    if !matches!(parts.next(), Some(Component::Prefix(p)) if matches!(p.kind(), Prefix::Disk(_)))
        || !matches!(parts.next(), Some(Component::RootDir))
        || !parts.all(|c| matches!(c, Component::Normal(_)))
    {
        return Err(Error::Refused("Choose a local WildStar installation in Settings.".into()));
    }
    let mut dirs = Vec::new();
    for dir in path.ancestors().collect::<Vec<_>>().into_iter().rev() {
        let file = fs::OpenOptions::new()
            .read(true)
            .access_mode(0x80) // FILE_READ_ATTRIBUTES
            .share_mode(3) // FILE_SHARE_READ | FILE_SHARE_WRITE
            .custom_flags(0x02200000) // BACKUP_SEMANTICS | OPEN_REPARSE_POINT
            .open(dir)?;
        let meta = file.metadata()?;
        if !meta.is_dir() || meta.file_attributes() & 0x400 != 0 {
            return Err(Error::Refused(format!(
                "Choose the real game folder in Settings. {} is a link or not a folder.",
                dir.display()
            )));
        }
        dirs.push(file);
    }
    Ok(dirs)
}

fn make_folder(dir: &Path) -> Result<()> {
    let parent = item(dir.parent().ok_or_else(stopped)?)?;
    let name = HSTRING::from(dir.file_name().ok_or_else(stopped)?);
    // SAFETY: the shell receives an existing parent and a single leaf.
    shell_batch(|op| win(unsafe { op.NewItem(&parent, 0x10, &name, PCWSTR::null(), None) }))?;
    if !dir.is_dir() {
        return Err(stopped());
    }
    Ok(())
}

// Keep the verified bytes locked against writes and replacement while
// Windows is waiting for approval. Only staged files may enter the game.
fn lock_source(path: &Path, stage: &Scratch, incoming: &[ReleaseFile]) -> Result<fs::File> {
    let entry = incoming.iter().find(|f| stage.0.join("new").join(&f.name) == path).ok_or_else(stopped)?;
    let held = fs::OpenOptions::new().read(true).share_mode(1).custom_flags(0x00200000).open(path)?;
    let meta = held.metadata()?;
    if !meta.is_file() || meta.file_attributes() & 0x400 != 0 || hash_file(path)?.0 != entry.sha256 {
        return Err(Error::Unsafe("A staged mod file changed. Try the install again.".into()));
    }
    Ok(held)
}

pub(super) fn apply(
    client: &Path,
    moves: &[(PathBuf, PathBuf)],
    scratch: Option<Scratch>,
    incoming: &[ReleaseFile],
) -> Result<Vec<String>> {
    if moves.is_empty() {
        return Ok(vec![]);
    }
    apartment(|| {
        let mut scratch = scratch;
        let mut pins = pin(client)?;
        for (from, _) in moves {
            if !from.starts_with(client) {
                let stage = scratch.as_ref().ok_or_else(stopped)?;
                pins.extend(pin(from.parent().ok_or_else(stopped)?)?);
                pins.push(lock_source(from, stage, incoming)?);
            }
        }
        if !client.join("WildStar64.exe").is_file() {
            return Err(stopped());
        }
        let mut made = vec![];
        let mut parents = HashSet::new();
        for (from, to) in moves {
            for path in [from, to] {
                let parent = path.parent().ok_or_else(stopped)?;
                if !parents.insert(parent) {
                    continue;
                }
                if parent.starts_with(client) {
                    let mut here = client.to_owned();
                    for part in parent.strip_prefix(client).unwrap().iter() {
                        here.push(part);
                        if !here.try_exists()? {
                            make_folder(&here)?;
                            made.push(here.strip_prefix(client).unwrap().to_string_lossy().replace('\\', "/"));
                        }
                        pins.extend(pin(&here)?);
                    }
                } else if scratch.as_ref().is_some_and(|s| parent.starts_with(&s.0)) {
                    fs::create_dir_all(parent)?;
                    pins.extend(pin(parent)?);
                } else {
                    return Err(stopped());
                }
            }
        }
        protected::commit(client, moves, &mut scratch, transfer)?;
        Ok(made)
    })
}

fn transfer(client: &Path, files: &[(PathBuf, PathBuf)]) -> Result<()> {
    shell_batch(|op| {
        for (from, to) in files {
            let src = item(from)?;
            let dest = item(to.parent().ok_or_else(stopped)?)?;
            let name = HSTRING::from(to.file_name().ok_or_else(stopped)?);
            // SAFETY: items and strings live until queued. Copy incoming files
            // so they inherit the game folder's security, even on the same disk.
            unsafe {
                if from.parent() == to.parent() {
                    win(op.RenameItem(&src, &name, None))?;
                } else if from.starts_with(client) {
                    win(op.MoveItem(&src, &dest, &name, None))?;
                } else {
                    win(op.CopyItem(&src, &dest, &name, None))?;
                }
            }
        }
        Ok(())
    })
}

// WSMod 0.3 creates and rotates settings.ini and diagnostics.ini in wsmod.
// Only request permission to create files here. Never grant directory creation,
// delete-child, access to subfolders (including mods), or rights on Client64.
fn account() -> Result<String> {
    // SAFETY: TOKEN_USER and its variable SID fit in this aligned buffer.
    // The SID belongs to the original process, even for over-the-shoulder UAC.
    unsafe {
        let mut token = HANDLE::default();
        win(OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &mut token))?;
        let mut buf = [0u64; 32];
        let mut len = 0;
        let result =
            GetTokenInformation(token, TokenUser, Some(buf.as_mut_ptr().cast()), size_of_val(&buf) as u32, &mut len);
        let _ = CloseHandle(token);
        win(result)?;
        let user = &*buf.as_ptr().cast::<TOKEN_USER>();
        let mut sid = PWSTR::null();
        win(ConvertSidToStringSidW(user.User.Sid, &mut sid))?;
        let text = sid.to_string();
        LocalFree(Some(HLOCAL(sid.0.cast())));
        text.map_err(|_| stopped())
    }
}

fn grant_create(dir: &Path) -> Result<()> {
    let _pins = pin(dir)?;
    let name = dir.to_str().filter(|s| !s.contains(['"', '*', '?'])).ok_or_else(stopped)?;
    let args = HSTRING::from(format!(r#""{name}" /grant *{}:(WD) /L"#, account()?));
    // SAFETY: fixed absolute Windows utility, no command interpreter. All
    // buffers live through ShellExecuteExW. Close the one returned handle.
    unsafe {
        let mut buf = [0u16; 512];
        let n = GetSystemDirectoryW(Some(&mut buf)) as usize;
        if n == 0 || n >= buf.len() {
            return Err(stopped());
        }
        let system = PathBuf::from(String::from_utf16(&buf[..n]).map_err(|_| stopped())?);
        let exe = HSTRING::from(system.join("icacls.exe").as_os_str());
        let cwd = HSTRING::from(system.as_os_str());
        let mut run = SHELLEXECUTEINFOW {
            cbSize: size_of::<SHELLEXECUTEINFOW>() as u32,
            fMask: SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC | SEE_MASK_FLAG_NO_UI,
            lpVerb: w!("runas"),
            lpFile: PCWSTR(exe.as_ptr()),
            lpParameters: PCWSTR(args.as_ptr()),
            lpDirectory: PCWSTR(cwd.as_ptr()),
            ..Default::default()
        };
        win(ShellExecuteExW(&mut run))?;
        if run.hProcess.is_invalid() {
            return Err(stopped());
        }
        let mut code = 1;
        let ok = WaitForSingleObject(run.hProcess, INFINITE) == WAIT_OBJECT_0
            && GetExitCodeProcess(run.hProcess, &mut code).is_ok()
            && code == 0;
        let _ = CloseHandle(run.hProcess);
        if !ok {
            return Err(Error::Refused("Windows did not allow WSMod to create settings files.".into()));
        }
    }
    Ok(())
}

// Once the folder exists WSMod only needs to create files here. Avoid
// creating settings files ourselves, which would suppress WSMod's defaults.
fn can_create(dir: &Path) -> bool {
    let probe = dir.join(format!(".dred-check-{}-{}", std::process::id(), nanos()));
    fs::OpenOptions::new()
        .create_new(true)
        .write(true)
        .custom_flags(0x04000000) // DELETE_ON_CLOSE
        .open(probe)
        .is_ok()
}

fn needs_settings_access(client: &Path) -> bool {
    let dir = client.join("wsmod");
    match dir.try_exists() {
        Ok(true) => match pin(&dir) {
            Ok(_pins) => !can_create(&dir),
            Err(_) => false,
        },
        Ok(false) => {
            // WSMod makes its own directory on first launch. Windows can grant
            // file and directory creation independently. Probe without writing.
            let Ok(_pins) = pin(client) else { return false };
            fs::OpenOptions::new()
                .access_mode(0x04) // FILE_ADD_SUBDIRECTORY
                .custom_flags(0x02200000) // BACKUP_SEMANTICS | OPEN_REPARSE_POINT
                .open(client)
                .is_err()
        }
        Err(_) => false,
    }
}

impl Manager {
    fn wsmod_dir(&self) -> Result<PathBuf> {
        let client = self.client()?;
        let m = self.native("wsmod")?;
        let dll = m.files.iter().find(|f| f.name.eq_ignore_ascii_case("version.dll")).ok_or_else(stopped)?;
        let path = find(&client, &on_disk(&dll.name, m.disabled))?.ok_or_else(stopped)?;
        if hash_file(&path)?.0 != dll.sha256 {
            return Err(Error::Refused("Check the installed copy of WSMod first.".into()));
        }
        Ok(client.join("wsmod"))
    }

    pub fn needs_wsmod_settings(&self) -> bool {
        self.state.native("wsmod").is_some() && self.state.client_dir.as_deref().is_some_and(needs_settings_access)
    }

    pub fn allow_wsmod_settings(&self) -> Result<()> {
        let dir = self.wsmod_dir()?;
        apartment(|| {
            let _pins = pin(dir.parent().ok_or_else(stopped)?)?;
            if !dir.try_exists()? {
                make_folder(&dir)?;
            }
            let _dir = pin(&dir)?;
            if !can_create(&dir) {
                grant_create(&dir)?;
            }
            if !can_create(&dir) {
                return Err(Error::Refused(
                    "WSMod still can’t save settings here. Choose a writable game installation in Settings.".into(),
                ));
            }
            Ok(())
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn rejects_remote_paths_and_identifies_current_player() {
        assert!(pin(Path::new(r"\\server\share\Client64")).is_err());
        assert!(pin(Path::new(r"\\?\C:\Client64")).is_err());
        assert!(account().unwrap().starts_with("S-1-"));
    }

    #[test]
    fn wsmod_checks_folder_creation_only_until_first_launch() {
        let root = tempfile::tempdir().unwrap();
        let client = root.path().join("Client64");
        let dir = client.join("wsmod");
        fs::create_dir(&client).unwrap();
        assert!(!needs_settings_access(&client));
        assert!(!dir.exists());

        // Restrict only this test directory, without inheritance or elevation.
        let deny = |path: &Path, right: &str| {
            assert!(std::process::Command::new("icacls.exe")
                .arg(path)
                .arg("/deny")
                .arg(format!("*{}:({right})", account().unwrap()))
                .status()
                .unwrap()
                .success());
        };
        deny(&client, "AD"); // add subdirectories
        assert!(can_create(&client));
        assert!(needs_settings_access(&client));
        assert!(!dir.exists());
        let other = root.path().join("OtherClient");
        fs::create_dir(&other).unwrap();
        deny(&other, "WD"); // add files
        assert!(!needs_settings_access(&other));
        let dir = other.join("wsmod");
        fs::create_dir(&dir).unwrap();
        assert!(!needs_settings_access(&other));
        deny(&dir, "WD");
        assert!(needs_settings_access(&other));
    }

    #[test]
    fn staged_file_must_still_match_and_stay_locked_during_approval() {
        let root = tempfile::tempdir().unwrap();
        let stage = Scratch::new(root.path(), "test").unwrap();
        fs::create_dir(stage.0.join("new")).unwrap();
        let file = stage.0.join("new/version.dll");
        let manifest = [ReleaseFile { name: "version.dll".into(), sha256: sha256_hex(b"abc"), size: 3 }];
        fs::write(&file, b"bad").unwrap();
        assert!(lock_source(&file, &stage, &manifest).is_err());
        fs::write(&file, b"abc").unwrap();
        let hold = lock_source(&file, &stage, &manifest).unwrap();
        assert!(fs::write(&file, b"bad").is_err());
        assert!(fs::remove_file(&file).is_err());
        drop(hold);
        assert_eq!(fs::read(file).unwrap(), b"abc");
    }

    // Exercise the real Shell COM path without requiring an interactive UAC
    // desktop on a CI runner. Use two local directories we already own.
    #[test]
    fn shell_installs_updates_switches_and_removes_files() {
        let root = tempfile::tempdir().unwrap();
        let client = root.path().join("Client64");
        fs::create_dir(&client).unwrap();
        fs::write(client.join("WildStar64.exe"), b"game").unwrap();
        let dll = client.join("version.dll");
        let doc = client.join("WSMod-docs/LICENSE.txt");
        for version in [b"one", b"two"] {
            let stage = Scratch::new(root.path(), "test").unwrap();
            let mut moves = vec![];
            for to in [&dll, &doc] {
                if to.exists() {
                    moves.push((to.clone(), stage.0.join("old").join(to.file_name().unwrap())));
                }
            }
            let mut incoming = vec![];
            fs::create_dir_all(stage.0.join("new/WSMod-docs")).unwrap();
            for to in [&dll, &doc] {
                let rel = to.strip_prefix(&client).unwrap();
                let from = stage.0.join("new").join(rel);
                incoming.push(ReleaseFile {
                    name: rel.to_string_lossy().into_owned(),
                    sha256: sha256_hex(version),
                    size: version.len() as u64,
                });
                fs::write(&from, version).unwrap();
                moves.push((from, to.clone()));
            }
            let path = stage.0.clone();
            apply(&client, &moves, Some(stage), &incoming).unwrap_or_else(|e| panic!("placing {version:?}: {e}"));
            assert!(!path.exists());
            assert_eq!(fs::read(&dll).unwrap(), version);
            assert_eq!(fs::read(&doc).unwrap(), version);
        }
        let off = client.join("version.dll.dred-off");
        apply(&client, &[(dll.clone(), off.clone())], None, &[]).unwrap();
        let stage = Scratch::new(root.path(), "test").unwrap();
        apply(&client, &[(off.clone(), stage.0.join("old")), (doc.clone(), stage.0.join("notice"))], Some(stage), &[])
            .unwrap();
        assert!(!dll.exists() && !off.exists() && !doc.exists());
        assert!(!client.join("wsmod").exists());
        assert_eq!(fs::read(client.join("WildStar64.exe")).unwrap(), b"game");
    }
}
