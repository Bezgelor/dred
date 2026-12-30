use super::*;
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use blake2::Digest as _;
use ed25519_dalek::{Signer, SigningKey};
use sha2::Digest;
use std::io::{BufRead, BufReader, Write};

const ID: [u8; 8] = *b"testtest";

/// The public key as the Tauri tools write it: minisign's file, in base64.
fn public(k: &SigningKey) -> String {
    let raw = [b"Ed".as_slice(), &ID, k.verifying_key().as_bytes()].concat();
    B64.encode(format!("untrusted comment: minisign public key\n{}\n", B64.encode(raw)))
}

/// A minisign signature of data, with the trusted comment the Tauri tools write.
fn sign(k: &SigningKey, data: &[u8], comment: &str) -> String {
    let sig = k.sign(&blake2::Blake2b512::digest(data)).to_bytes();
    let raw = [b"ED".as_slice(), &ID, &sig].concat();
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

/// What a release holds for this system: the AppImage itself, or the packed application.
fn package(program: &[u8]) -> Vec<u8> {
    if cfg!(target_os = "linux") {
        return program.to_vec();
    }
    let dir = tempfile::tempdir().unwrap();
    app(dir.path(), program);
    let tar = std::process::Command::new("tar")
        .env("COPYFILE_DISABLE", "1")
        .args(["--no-xattrs", "-czf", "-", "-C"])
        .arg(dir.path())
        .arg("DRED.app")
        .output()
        .unwrap();
    assert!(tar.status.success());
    tar.stdout
}

/// Puts the app in a folder; its executable.
fn app(dir: &std::path::Path, program: &[u8]) -> PathBuf {
    let exe = dir.join(if cfg!(target_os = "macos") { "DRED.app/Contents/MacOS/dred-app" } else { "DRED.AppImage" });
    std::fs::create_dir_all(exe.parent().unwrap()).unwrap();
    std::fs::write(&exe, program).unwrap();
    #[cfg(unix)]
    std::fs::set_permissions(&exe, std::os::unix::fs::PermissionsExt::from_mode(0o755)).unwrap();
    exe
}

/// GitHub's release list, a correct checksum even for the tampered file,
/// and a separate publisher signature.
fn serve(version: &str, signature: &str, file: Vec<u8>) -> Source {
    let l = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let base = format!("http://{}", l.local_addr().unwrap());
    let name = filename(version);
    let mut files = std::collections::HashMap::new();
    files.insert(format!("{name}.sha256"), format!("{:x}", sha2::Sha256::digest(&file)).into_bytes());
    files.insert(name.clone(), file);
    if !signature.is_empty() {
        files.insert(format!("{}.sig", filename(version)), signature.as_bytes().to_vec());
    }
    let assets = files
        .keys()
        .map(|n| {
            serde_json::json!({
                "name":n, "size":files[n].len(), "browser_download_url":format!("{base}/{REPO}/releases/download/v{version}/{n}")
            })
        })
        .collect::<Vec<_>>();
    let feed = serde_json::json!([{"tag_name":version,"assets":assets}]);
    std::thread::spawn(move || {
        let mut cut = false;
        for c in l.incoming() {
            let mut c = c.unwrap();
            let mut first = String::new();
            let mut r = BufReader::new(c.try_clone().unwrap());
            r.read_line(&mut first).unwrap();
            let mut line = String::new();
            let mut resume = false;
            while r.read_line(&mut line).unwrap() > 2 {
                resume |= line.trim().eq_ignore_ascii_case("range: bytes=32-");
                line.clear();
            }
            let path = first.split_whitespace().nth(1).unwrap();
            let body =
                files.get(path.rsplit('/').next().unwrap()).cloned().unwrap_or_else(|| feed.to_string().into_bytes());
            if path.ends_with(&name) {
                if !cut {
                    cut = true;
                    write!(c, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: {}\r\n\r\n", body.len())
                        .unwrap();
                    c.write_all(&body[..32]).unwrap();
                    continue;
                }
                assert!(resume);
                let len = body.len();
                write!(
                    c,
                    "HTTP/1.1 206 Partial Content\r\nConnection: close\r\nContent-Range: bytes 32-{}/{len}\r\nContent-Length: {}\r\n\r\n",
                    len - 1,
                    len - 32
                ).unwrap();
                c.write_all(&body[32..]).unwrap();
                continue;
            }
            write!(c, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: {}\r\n\r\n", body.len()).unwrap();
            c.write_all(&body).unwrap();
        }
    });
    Source::github_with_api_base(REPO, &base).unwrap()
}

fn update(key: &SigningKey, source: Source) -> (Answer<Option<String>>, Vec<u8>) {
    let dir = tempfile::tempdir().unwrap();
    let exe = app(dir.path(), &program("old"));
    let mut env = Env::from_process();
    if cfg!(target_os = "linux") {
        env.appimage = Some(exe.clone());
        env.appdir = Some(dir.path().into());
    }
    let client = Client { source, env, exe: exe.clone(), key: public(key), current: "1.0.0" };
    let done =
        client.find().and_then(|found| found.map(|u| client.install(&u.version).map(|()| u.version)).transpose());
    (done, std::fs::read(&exe).unwrap())
}

fn key(n: u8) -> SigningKey {
    SigningKey::from_bytes(&[n; 32])
}

#[test]
fn a_signed_newer_version_resumes_and_replaces_the_app() {
    let new = package(&program("new"));
    let sig = sign(&key(1), &new, "timestamp:1\tfile:DRED.AppImage\tversion:1.1.0");
    let (done, file) = update(&key(1), serve("1.1.0", &sig, new));
    assert_eq!(done.unwrap().as_deref(), Some("1.1.0"));
    assert_eq!(file, program("new"));
}

#[test]
fn the_same_or_an_older_version_is_not_an_update() {
    let f = package(&program("new"));
    for v in ["1.0.0", "0.9.0"] {
        let sig = sign(&key(1), &f, &format!("version:{v}"));
        let (done, file) = update(&key(1), serve(v, &sig, f.clone()));
        assert_eq!(done.unwrap(), None, "{v}");
        assert_eq!(file, program("old"));
    }
}

#[test]
fn a_bad_update_leaves_the_app_alone() {
    let new = package(&program("new"));
    let good = sign(&key(1), &new, "version:1.1.0");
    for (what, announced, sig, file) in [
        ("another key", "1.1.0", sign(&key(2), &new, "version:1.1.0"), new.clone()),
        ("a changed file", "1.1.0", good.clone(), package(&program("bad"))),
        // An old release that was once signed, announced as a new one.
        ("an old file under a new number", "1.2.0", good, new.clone()),
        ("a signature that names no version", "1.1.0", sign(&key(1), &new, "timestamp:1"), new.clone()),
        ("no signature", "1.1.0", String::new(), new.clone()),
    ] {
        let (done, left) = update(&key(1), serve(announced, &sig, file));
        assert!(matches!(done, Err(_) | Ok(None)), "{what}");
        assert_eq!(left, program("old"), "{what}");
    }
}
