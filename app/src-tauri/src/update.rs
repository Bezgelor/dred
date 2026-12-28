//! Only DRED's own GitHub repository can offer app updates. Every installer
//! needs the publisher's version-bound signature, even with a GitHub attestation.
use super::{text, Answer, NewApp};
use dred_core::api::{Client as Downloads, FileRef};
use praeco::{http::Http, release::Release, signed, verify, CheckOptions, Env, InstallKind, Key, Source};
use std::io::Write;
use std::path::PathBuf;

#[cfg(test)]
mod upgrade;

const REPO: &str = "Bezgelor/dred";
const KEY: &str = "dW50cnVzdGVkIGNvbW1lbnQ6IG1pbmlzaWduIHB1YmxpYyBrZXk6IEZEQjhCQjc2Qjg2N0E2NjAKUldSZ3BtZTRkcnU0L1ZtOFlKa1F2c0o4NXVVZ0RzNUozZEpBUzNqbk5Fb2Z3V0w1TnlNSkloNXoK";

struct Client {
    source: Source,
    env: Env,
    exe: PathBuf,
    key: String,
    current: &'static str,
}

fn kind() -> InstallKind {
    if cfg!(windows) {
        InstallKind::Nsis
    } else if cfg!(target_os = "macos") {
        InstallKind::AppBundle
    } else {
        InstallKind::AppImage
    }
}

fn filename(version: &str) -> String {
    // Match installer-name.mjs. Copies using the retired key look for unqualified names.
    let suffix = if cfg!(windows) {
        "windows_x64-setup.exe"
    } else if cfg!(target_os = "macos") {
        "macos_aarch64.app.tar.gz"
    } else {
        "linux_amd64.AppImage"
    };
    format!("DRED_{version}_{suffix}")
}

impl Client {
    fn installed() -> Option<Self> {
        if !cfg!(any(
            all(target_arch = "x86_64", any(windows, target_os = "linux")),
            all(target_arch = "aarch64", target_os = "macos")
        )) {
            return None;
        }
        let env = Env::from_process();
        let exe = std::env::current_exe().ok()?;
        if cfg!(target_os = "linux")
            && (env.appimage.is_none() || !env.appdir.as_ref().is_some_and(|p| exe.starts_with(p)))
        {
            return None;
        }
        if praeco::detect(&env, &exe).kind != Some(kind()) {
            return None;
        }
        Some(Self { source: Source::github(REPO).ok()?, env, exe, key: KEY.into(), current: env!("CARGO_PKG_VERSION") })
    }

    fn offer(&self) -> Answer<Option<(NewApp, Release)>> {
        let opts = CheckOptions::new(self.source.clone(), self.current);
        let http = Http::for_source(&self.source);
        let (check, releases) = praeco::check::check_full(&http, &opts).map_err(text)?;
        let Some(offer) = check.releases.into_iter().next() else { return Ok(None) };
        let release = praeco::install::find_release(&releases, &offer.version).map_err(text)?;
        let name = filename(&offer.version);
        let has = |file: &str| release.assets.iter().any(|a| a.name == file);
        if !has(&name) || !has(&format!("{name}.sig")) || !has(&format!("{name}.sha256")) {
            return Ok(None);
        }
        Ok(Some((NewApp { version: offer.version, notes: offer.notes }, release.clone())))
    }

    fn find(&self) -> Answer<Option<NewApp>> {
        Ok(self.offer()?.map(|(offer, _)| offer))
    }

    // Praeco's high-level installer owns its transfer. Use its public verification
    // and installation steps around the same resumable transfer as game files.
    fn install(&self, version: &str) -> Answer<()> {
        let (_, release) = self
            .offer()?
            .filter(|(offer, _)| offer.version == version)
            .ok_or("That version is no longer on offer. Check again.")?;
        let det = praeco::detect(&self.env, &self.exe);
        if det.kind != Some(kind()) || release.prerelease {
            return Err("This copy of DRED cannot install that update.".into());
        }
        let http = Http::for_source(&self.source);
        let plan = signed::plan(&http, &self.source, &release, None, &self.env).map_err(text)?;
        let asset = |name: &str| {
            let file = release.assets.iter().find(|a| a.name == name).ok_or("Missing DRED release file.")?;
            if !self.source.allows_download(&file.url.parse().map_err(text)?, &release.assets) {
                return Err("Unexpected DRED release address.".to_string());
            }
            Ok(file)
        };
        let name = filename(version);
        let installer = asset(&name)?;
        let checksum = asset(&format!("{name}.sha256"))?;
        let response = http.get(&checksum.url.parse().map_err(text)?, "text/plain", None, &[]).map_err(text)?;
        if response.status() != 200 {
            return Err("Could not retrieve the DRED update checksum.".into());
        }
        let bytes = praeco::http::read_body(response, 4096).map_err(text)?;
        let sha256 = verify::parse_checksum(&String::from_utf8_lossy(&bytes), &name, true)
            .ok_or("Invalid DRED update checksum.")?;
        let file = FileRef { name, size: installer.size, url: installer.url.clone(), sha256 };
        let downloads = Downloads::new(&self.source.releases_url()).map_err(text)?;
        let data = tauri::async_runtime::block_on(downloads.download(&file)).map_err(text)?;

        #[cfg(not(windows))]
        let base = {
            let tmp = praeco::install::temp_base(std::env::var_os("TMPDIR"));
            Some(tmp.canonicalize().unwrap_or(tmp))
        };
        #[cfg(windows)]
        let base: Option<PathBuf> = None;
        let dir = praeco::sys::private_dir("praeco-", base.as_deref()).map_err(text)?;
        let path = dir.path().join(&file.name);
        {
            let mut out = std::fs::File::create_new(&path).map_err(text)?;
            out.write_all(&data).map_err(text)?;
            out.sync_all().map_err(text)?;
        }
        drop(data);
        match plan {
            signed::Plan::Signed(bundle) => bundle.verify_file(&path).map_err(text)?,
            signed::Plan::Unsigned => {
                // Also check other published checksums, if present.
                verify::verify(&http, &self.source, &release, installer, &path).map_err(text)?;
            }
        }
        Key::parse(&self.key).map_err(text)?.check(&http, &self.source, &release, installer, &path).map_err(text)?;
        if verify::sha256_file(&path).map_err(text)? != file.sha256 {
            return Err("The installer changed after verification.".into());
        }
        #[cfg(windows)]
        {
            let args = ["/P", "/R", "/UPDATE"].map(Into::into);
            praeco::installer::start(&path, &file.sha256, &args, &det.target, det.all_users).map_err(text)?;
            let _ = dir.keep(); // NSIS runs from this directory after DRED exits.
        }
        #[cfg(target_os = "macos")]
        {
            // The real name of the executable is the one in the bundle.
            let exe = self.exe.canonicalize().map_err(text)?;
            praeco::files::replace_bundle(&path, &det.target, exe.file_name().unwrap_or_default()).map_err(text)?;
        }
        #[cfg(not(any(windows, target_os = "macos")))]
        praeco::files::replace_file_atomically(&path, &det.target).map_err(text)?;
        Ok(())
    }
}

pub fn supported() -> bool {
    Client::installed().is_some()
}

pub fn find() -> Answer<Option<NewApp>> {
    Client::installed().map_or(Ok(None), |client| client.find())
}

pub fn install(version: &str) -> Answer<()> {
    Client::installed().ok_or("This copy of DRED cannot update itself.")?.install(version)
}

#[cfg(all(test, any(target_os = "linux", target_os = "macos")))]
mod tests;
