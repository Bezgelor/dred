//! The app's own updates (spec 6.3): a feed at DRED's publisher, and files signed
//! with a key built into the app. It is not a release key (docs/SIGNING.md): a
//! DRED server that is taken over must not be able to replace the app.

#[cfg(target_os = "linux")]
use tauri::Manager;
use tauri::{AppHandle, Runtime, Url};
use tauri_plugin_updater::{Error, Update, UpdaterBuilder, UpdaterExt};

/// The public key the app's updates are signed with, as the Tauri tools print it.
/// With no key the app never looks for updates.
const KEY: &str = "dW50cnVzdGVkIGNvbW1lbnQ6IG1pbmlzaWduIHB1YmxpYyBrZXk6IDhEN0MwRjYyMEZFMzRDQUEKUldTcVRPTVBZZzk4amREUzJFRi96TVkrMHhMeFNWZ0hSWm9UaW1ZTWdmdWN1aUthNFlGUzliZWoK";

/// Where the app looks. It belongs to whoever ships the app, so it does not follow
/// the DRED server the player chose.
const FEED: &str = "https://dred.bezgelor.com/app/latest.json";

/// How long to wait for the feed. The download itself has no limit.
const WAIT: std::time::Duration = std::time::Duration::from_secs(20);

pub struct Source {
    key: String,
    feed: Url,
}

impl Source {
    /// What this build updates from, or None when it does not update itself. Debug
    /// builds only may take a key and a feed from DRED_APP_DEV_UPDATE_KEY and
    /// DRED_APP_DEV_UPDATE_FEED.
    pub fn built_in() -> Option<Source> {
        #[cfg(debug_assertions)]
        if let (Ok(key), Ok(feed)) =
            (std::env::var("DRED_APP_DEV_UPDATE_KEY"), std::env::var("DRED_APP_DEV_UPDATE_FEED"))
        {
            return Some(Source { key, feed: feed.parse().ok()? });
        }
        if KEY.is_empty() {
            return None;
        }
        Some(Source { key: KEY.into(), feed: FEED.parse().ok()? })
    }
}

/// Whether this copy of the app can be replaced in place. On Linux only an AppImage
/// can: a package belongs to the system, and would need administrator rights.
fn replaceable<R: Runtime>(app: &AppHandle<R>) -> bool {
    #[cfg(target_os = "linux")]
    return app.env().appimage.is_some();
    #[cfg(not(target_os = "linux"))]
    {
        let _ = app;
        true
    }
}

/// The newer version on offer, if this copy updates itself and there is one.
pub async fn find<R: Runtime>(app: &AppHandle<R>) -> Result<Option<Update>, Error> {
    match Source::built_in() {
        Some(source) if replaceable(app) => builder(app, &source)?.build()?.check().await,
        _ => Ok(None),
    }
}

fn builder<R: Runtime>(app: &AppHandle<R>, source: &Source) -> Result<UpdaterBuilder, Error> {
    app.updater_builder().pubkey(&source.key).timeout(WAIT).endpoints(vec![source.feed.clone()])
}

#[cfg(all(test, target_os = "linux"))]
mod tests {
    use super::*;
    use base64::engine::general_purpose::STANDARD as B64;
    use base64::Engine;
    use ed25519_dalek::{Signer, SigningKey};
    use std::io::{BufRead, BufReader, Write};
    use std::path::PathBuf;

    const ID: [u8; 8] = *b"testtest";

    /// The public key as the Tauri tools write it: minisign's file, in base64.
    fn public(k: &SigningKey) -> String {
        let raw = [b"Ed".as_slice(), &ID, k.verifying_key().as_bytes()].concat();
        B64.encode(format!("untrusted comment: minisign public key\n{}\n", B64.encode(raw)))
    }

    /// A minisign signature of data, with the trusted comment the Tauri tools write.
    fn sign(k: &SigningKey, data: &[u8], comment: &str) -> String {
        let sig = k.sign(data).to_bytes();
        let raw = [b"Ed".as_slice(), &ID, &sig].concat();
        let global = k.sign(&[sig.as_slice(), comment.as_bytes()].concat()).to_bytes();
        B64.encode(format!(
            "untrusted comment: signature\n{}\ntrusted comment: {comment}\n{}\n",
            B64.encode(raw),
            B64.encode(global)
        ))
    }

    /// Enough of an ELF header for the updater to take the bytes for an AppImage.
    fn program(tail: &str) -> Vec<u8> {
        let mut b = b"\x7fELF".to_vec();
        b.resize(64, 0);
        b.extend(tail.bytes());
        b
    }

    /// Serves a feed announcing `version`, and the file; returns the feed's address.
    fn serve(version: &str, signature: &str, file: Vec<u8>) -> Url {
        let l = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let base = format!("http://{}", l.local_addr().unwrap());
        let feed = serde_json::json!({"version": version, "notes": "What changed.",
            "platforms": {format!("linux-{}", std::env::consts::ARCH): {"signature": signature, "url": format!("{base}/file")}}});
        std::thread::spawn(move || {
            for c in l.incoming() {
                let mut c = c.unwrap();
                let mut first = String::new();
                let mut r = BufReader::new(c.try_clone().unwrap());
                r.read_line(&mut first).unwrap();
                let mut line = String::new();
                while r.read_line(&mut line).unwrap() > 2 {
                    line.clear();
                }
                let body = if first.contains("/file") { file.clone() } else { feed.to_string().into_bytes() };
                write!(c, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: {}\r\n\r\n", body.len()).unwrap();
                c.write_all(&body).unwrap();
            }
        });
        format!("{base}/latest.json").parse().unwrap()
    }

    /// Runs one update of an app at 1.0.0 with the shipped plugin settings. Returns
    /// the version installed, if any, and what the app's file then holds.
    fn update(key: &SigningKey, feed: Url) -> (Result<Option<String>, Error>, Vec<u8>) {
        let dir = tempfile::tempdir().unwrap();
        let exe: PathBuf = dir.path().join("DRED.AppImage");
        std::fs::write(&exe, program("old")).unwrap();
        let mut ctx = tauri::test::mock_context(tauri::test::noop_assets());
        let shipped: serde_json::Value = serde_json::from_str(include_str!("../tauri.conf.json")).unwrap();
        ctx.config_mut().plugins.0.insert("updater".into(), shipped["plugins"]["updater"].clone());
        ctx.package_info_mut().version = "1.0.0".parse().unwrap();
        let app = tauri::test::mock_builder().plugin(tauri_plugin_updater::Builder::new().build()).build(ctx).unwrap();
        let source = Source { key: public(key), feed };
        let done = tauri::async_runtime::block_on(async {
            let up = builder(app.handle(), &source)?.executable_path(&exe).build()?;
            let Some(u) = up.check().await? else { return Ok(None) };
            let bytes = u.download(|_, _| {}, || {}).await?;
            u.install(bytes)?;
            Ok(Some(u.version))
        });
        (done, std::fs::read(&exe).unwrap())
    }

    fn key(n: u8) -> SigningKey {
        SigningKey::from_bytes(&[n; 32])
    }

    #[test]
    fn a_signed_newer_version_replaces_the_app() {
        let new = program("new");
        let sig = sign(&key(1), &new, "timestamp:1\tfile:DRED.AppImage\tversion:1.1.0");
        let (done, file) = update(&key(1), serve("1.1.0", &sig, new.clone()));
        assert_eq!(done.unwrap().as_deref(), Some("1.1.0"));
        assert_eq!(file, new);
    }

    #[test]
    fn the_same_or_an_older_version_is_not_an_update() {
        let f = program("new");
        for v in ["1.0.0", "0.9.0"] {
            let sig = sign(&key(1), &f, &format!("version:{v}"));
            let (done, file) = update(&key(1), serve(v, &sig, f.clone()));
            assert_eq!(done.unwrap(), None, "{v}");
            assert_eq!(file, program("old"));
        }
    }

    #[test]
    fn a_bad_update_leaves_the_app_alone() {
        let new = program("new");
        let good = sign(&key(1), &new, "version:1.1.0");
        for (what, announced, sig, file) in [
            ("another key", "1.1.0", sign(&key(2), &new, "version:1.1.0"), new.clone()),
            ("a changed file", "1.1.0", good.clone(), program("bad")),
            // An old release that was once signed, announced as a new one.
            ("an old file under a new number", "1.2.0", good, new.clone()),
            ("a signature that names no version", "1.1.0", sign(&key(1), &new, "timestamp:1"), new.clone()),
            ("no signature", "1.1.0", String::new(), new.clone()),
        ] {
            let (done, left) = update(&key(1), serve(announced, &sig, file));
            let e = done.expect_err(what);
            println!("{what}: {e}");
            assert_eq!(left, program("old"), "{what}");
        }
    }
}
