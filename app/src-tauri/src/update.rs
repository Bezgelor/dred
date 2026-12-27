//! Only DRED's own GitHub repository can offer app updates. Every installer
//! needs the publisher's version-bound signature, even with a GitHub attestation.
use super::{text, Answer, NewApp};
use praeco::{CheckOptions, Env, InstallKind, InstallOptions, Key, Source};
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
    } else {
        InstallKind::AppImage
    }
}

fn filename(version: &str) -> String {
    // Match installer-name.mjs. Copies using the retired key look for unqualified names.
    let suffix = if cfg!(windows) { "windows_x64-setup.exe" } else { "linux_amd64.AppImage" };
    format!("DRED_{version}_{suffix}")
}

impl Client {
    fn installed() -> Option<Self> {
        if !cfg!(all(target_arch = "x86_64", any(windows, target_os = "linux"))) {
            return None;
        }
        let env = Env::from_process();
        let exe = std::env::current_exe().ok()?;
        if !cfg!(windows) && (env.appimage.is_none() || !env.appdir.as_ref().is_some_and(|p| exe.starts_with(p))) {
            return None;
        }
        if praeco::detect(&env, &exe).kind != Some(kind()) {
            return None;
        }
        Some(Self { source: Source::github(REPO).ok()?, env, exe, key: KEY.into(), current: env!("CARGO_PKG_VERSION") })
    }

    fn find(&self) -> Answer<Option<NewApp>> {
        let opts = CheckOptions::new(self.source.clone(), self.current);
        let http = praeco::http::Http::for_source(&self.source);
        let (check, releases) = praeco::check::check_full(&http, &opts).map_err(text)?;
        let Some(offer) = check.releases.into_iter().next() else { return Ok(None) };
        let release = praeco::install::find_release(&releases, &offer.version).map_err(text)?;
        let name = filename(&offer.version);
        let has = |file: &str| release.assets.iter().any(|a| a.name == file);
        if !has(&name) || !has(&format!("{name}.sig")) {
            return Ok(None);
        }
        Ok(Some(NewApp { version: offer.version, notes: offer.notes }))
    }

    fn install(&self, version: &str) -> Answer<()> {
        if self.find()?.is_none_or(|offer| offer.version != version) {
            return Err("That version is no longer on offer. Check again.".into());
        }
        let mut opts = InstallOptions::new(self.source.clone(), version, &self.exe);
        opts.env = self.env.clone();
        opts.patterns.set(kind(), vec![filename(version)]);
        opts.publisher_key = Some(Key::parse(&self.key).map_err(text)?);
        #[cfg(windows)]
        {
            opts.installer_args = ["/P", "/R", "/UPDATE"].map(Into::into).to_vec();
            praeco::hand_over(&opts, &mut |_| {}).map_err(text)?;
        }
        #[cfg(not(windows))]
        praeco::install(&opts, &mut |_| {}).map_err(text)?;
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

#[cfg(all(test, target_os = "linux"))]
mod tests;
