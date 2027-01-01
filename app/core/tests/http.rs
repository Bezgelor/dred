//! The manager against a small HTTP server that answers as DRED's API does:
//! adoption by fingerprint, install with a required addon, update with a
//! backup, and the refusals.

use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use dred_core::fingerprint::{fingerprint_dir, sha256_hex};
use dred_core::manager::{InstallResult, Manager};
use dred_core::record::{canonical, Keys, Record};
use dred_core::state::State;
use ed25519_dalek::{Signer, SigningKey};
use std::collections::HashMap;
use std::fs;
use std::io::{BufRead, BufReader, Read, Write};
use std::net::TcpListener;
use std::path::Path;
use std::sync::{Arc, Mutex};

type Routes = Arc<Mutex<HashMap<String, Vec<u8>>>>;

/// Serves GET routes from the map (404 otherwise) and answers POST
/// /api/v1/fingerprints from the "fp:<sum>" entries.
fn serve(routes: Routes) -> String {
    let l = TcpListener::bind("127.0.0.1:0").unwrap();
    let addr = format!("http://{}", l.local_addr().unwrap());
    std::thread::spawn(move || {
        for conn in l.incoming() {
            let Ok(mut c) = conn else { continue };
            let mut r = BufReader::new(c.try_clone().unwrap());
            let mut first = String::new();
            r.read_line(&mut first).unwrap();
            let mut len = 0usize;
            loop {
                let mut h = String::new();
                r.read_line(&mut h).unwrap();
                if h.trim().is_empty() {
                    break;
                }
                if let Some(v) = h.to_ascii_lowercase().strip_prefix("content-length:") {
                    len = v.trim().parse().unwrap();
                }
            }
            let mut body = vec![0; len];
            r.read_exact(&mut body).unwrap();
            let mut parts = first.split_whitespace();
            let (method, target) = (parts.next().unwrap_or(""), parts.next().unwrap_or(""));
            let path = target.split('?').next().unwrap_or("");
            let routes = routes.lock().unwrap();
            let (status, out) = if method == "POST" && path == "/api/v1/fingerprints" {
                let asked: serde_json::Value = serde_json::from_slice(&body).unwrap();
                let matches: Vec<serde_json::Value> = asked["folders"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .filter_map(|s| routes.get(&format!("fp:{}", s.as_str().unwrap())))
                    .map(|m| serde_json::from_slice(m).unwrap())
                    .collect();
                ("200 OK", serde_json::to_vec(&serde_json::json!({ "matches": matches })).unwrap())
            } else if let Some(b) = routes.get(path) {
                ("200 OK", b.clone())
            } else {
                ("404 Not Found", br#"{"error":"not found"}"#.to_vec())
            };
            let _ = write!(c, "HTTP/1.1 {status}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n", out.len());
            let _ = c.write_all(&out);
        }
    });
    addr
}

fn zip_of(entries: &[(&str, &str)]) -> Vec<u8> {
    let mut w = zip::ZipWriter::new(std::io::Cursor::new(Vec::new()));
    for (name, body) in entries {
        w.start_file(*name, zip::write::SimpleFileOptions::default()).unwrap();
        w.write_all(body.as_bytes()).unwrap();
    }
    w.finish().unwrap().into_inner()
}

struct Dred {
    base: String,
    routes: Routes,
    key: SigningKey,
}

impl Dred {
    fn put(&self, path: &str, body: Vec<u8>) {
        self.routes.lock().unwrap().insert(path.to_string(), body);
    }

    fn project(&self, id: &str, kind: &str, latest: &[(&str, &str)]) {
        let latest: HashMap<_, _> = latest.iter().cloned().collect();
        let p = serde_json::json!({ "id": id, "kind": kind, "name": id.to_uppercase(), "latest": latest });
        self.put(&format!("/api/v1/projects/{id}"), serde_json::to_vec(&p).unwrap());
    }

    /// Publishes a signed release of `zip`; `served` is what the file URL
    /// actually returns (the same zip, unless the test tampers with it).
    fn release(&self, id: &str, version: &str, zip: &[u8], served: &[u8], deps: serde_json::Value) {
        let sha = sha256_hex(zip);
        let at = "2026-12-19T08:00:00Z";
        let rec = Record { project: id, version, channel: "release", sha256: &sha, published_at: at };
        let sig = self.key.sign(canonical(&rec).unwrap().as_bytes());
        let file = format!("/files/{id}-{version}.zip");
        let archive = zip::ZipArchive::new(std::io::Cursor::new(zip)).unwrap();
        let files: Vec<_> = archive.file_names().map(|name| serde_json::json!({"name": name})).collect();
        let r = serde_json::json!({
            "project": id, "version": version, "channel": "release", "state": "published",
            "dependencies": deps, "published_at": at, "files": files,
            "file": { "name": format!("{id}-{version}.zip"), "size": zip.len(), "sha256": sha, "url": format!("{}{file}", self.base) },
            "signed": { "key_id": "k1", "signature": B64.encode(sig.to_bytes()) },
        });
        self.put(&format!("/api/v1/projects/{id}/releases/{version}"), serde_json::to_vec(&r).unwrap());
        self.put(&file, served.to_vec());
    }
}

fn read(addons: &Path, p: &str) -> String {
    fs::read_to_string(addons.join(p)).unwrap()
}

#[tokio::test]
async fn adopt_install_update_and_refuse() {
    let routes: Routes = Arc::default();
    let base = serve(routes.clone());
    let d = Dred { base: base.clone(), routes, key: SigningKey::from_bytes(&[3u8; 32]) };
    let dir = tempfile::tempdir().unwrap();
    let addons = dir.path().join("Addons");

    // Already there by hand: one addon DRED knows by its fingerprint, one it does not.
    fs::create_dir_all(addons.join("Old")).unwrap();
    fs::write(addons.join("Old/toc.xml"), "old").unwrap();
    fs::create_dir_all(addons.join("Stray")).unwrap();
    fs::write(addons.join("Stray/toc.xml"), "mine").unwrap();
    let (_, old_sum) = fingerprint_dir(&addons, "Old").unwrap();
    let m = serde_json::json!({ "folder_sha256": old_sum, "project": "old", "version": "2.0.0", "url": "" });
    d.put(&format!("fp:{old_sum}"), serde_json::to_vec(&m).unwrap());
    d.project("old", "addon", &[("release", "2.0.0")]);

    let mut keys = Keys::default();
    keys.add("k1", &B64.encode(d.key.verifying_key().to_bytes())).unwrap();
    let state =
        State { server: base.clone(), addons_dir: Some(addons.clone()), installed: vec![], ..Default::default() };
    let mut mgr =
        Manager::new(state, dir.path().join("data/state.json"), dir.path().join("data/backups"), keys).unwrap();

    let folders = mgr.scan().await.unwrap();
    let how: Vec<_> = folders.iter().map(|f| (f.name.as_str(), f.how.as_str())).collect();
    assert_eq!(how, vec![("Old", "adopted"), ("Stray", "unmanaged")]);
    assert_eq!(mgr.state.get("old").unwrap().name, "OLD");

    // Kit requires Lib, which comes first.
    let lib = zip_of(&[("Lib/toc.xml", "lib 1")]);
    d.project("lib", "addon", &[("release", "1.0.0")]);
    d.release("lib", "1.0.0", &lib, &lib, serde_json::json!([]));
    let kit1 = zip_of(&[("Kit/toc.xml", "kit 1")]);
    d.project("kit", "addon", &[("release", "1.0.0")]);
    d.release(
        "kit",
        "1.0.0",
        &kit1,
        &kit1,
        serde_json::json!([{ "id": "lib", "version": "1.0.0", "type": "required" }]),
    );
    // The dependency and the addon both collide. Asking or running without
    // consent must leave both alone, even if just one was approved.
    for name in ["Lib", "Kit"] {
        fs::create_dir(addons.join(name)).unwrap();
        fs::write(addons.join(name).join("mine.lua"), "original").unwrap();
    }
    assert!(mgr.install("kit", "release").await.is_err());
    let InstallResult::Ask(offers) = mgr.install_request("kit", "release", None, &[]).await.unwrap() else {
        panic!("no offer")
    };
    assert_eq!(offers.len(), 2);
    assert!(mgr.install_request("kit", "release", None, &offers[..1]).await.is_err());
    for name in ["Lib", "Kit"] {
        assert_eq!(read(&addons, &format!("{name}/mine.lua")), "original");
    }
    let InstallResult::Done(done) = mgr.install_request("kit", "release", None, &offers).await.unwrap() else {
        panic!("approval was not accepted")
    };
    assert_eq!(done, vec!["LIB 1.0.0", "KIT 1.0.0"]);
    for id in ["kit", "lib"] {
        assert_eq!(mgr.rollback(id).unwrap(), "manual");
    }
    for name in ["Lib", "Kit"] {
        assert_eq!(read(&addons, &format!("{name}/mine.lua")), "original");
        fs::remove_dir_all(addons.join(name)).unwrap();
    }
    assert_eq!(mgr.install("kit", "release").await.unwrap(), vec!["LIB 1.0.0", "KIT 1.0.0"]);
    assert_eq!(read(&addons, "Kit/toc.xml"), "kit 1");
    assert_eq!(read(&addons, "Lib/toc.xml"), "lib 1");
    assert!(mgr.updates().await.unwrap().is_empty());

    // A new release: found as an update, installed, the old one kept.
    let kit2 = zip_of(&[("Kit/toc.xml", "kit 2")]);
    d.release(
        "kit",
        "1.1.0",
        &kit2,
        &kit2,
        serde_json::json!([{ "id": "lib", "version": "1.0.0", "type": "required" }]),
    );
    d.project("kit", "addon", &[("release", "1.1.0"), ("beta", "1.0.0")]);
    let ups = mgr.updates().await.unwrap();
    assert_eq!(ups.iter().map(|u| (u.project.as_str(), u.to.as_str())).collect::<Vec<_>>(), vec![("kit", "1.1.0")]);
    assert!(ups[0].changes.is_empty()); // the release list cannot be read: still offered

    // With the list: every release on the way, newest first, but for what this player does not get.
    let r = |version: &str, channel: &str, state: &str, changelog: &str| serde_json::json!({ "project": "kit", "version": version, "channel": channel, "state": state, "changelog": changelog });
    let list = serde_json::json!({ "releases": [
        r("1.0.0", "release", "published", "what they have"),
        r("1.0.2", "release", "published", "fix two"),
        r("1.0.10", "release", "published", "fix ten\n"),
        r("1.0.11", "release", "withdrawn", "broken"),
        r("1.0.12", "beta", "published", "a test"),
        r("1.0.13", "release", "published", " "),
        r("1.1.0", "release", "published", "new"),
        r("1.2.0", "release", "published", "past the offer"),
    ]});
    d.put("/api/v1/projects/kit/releases", serde_json::to_vec(&list).unwrap());
    let ups = mgr.updates().await.unwrap();
    let notes: Vec<_> = ups[0].changes.iter().map(|c| (c.version.as_str(), c.changelog.as_str())).collect();
    assert_eq!(notes, vec![("1.1.0", "new"), ("1.0.10", "fix ten"), ("1.0.2", "fix two")]);
    assert_eq!(mgr.install("kit", "release").await.unwrap(), vec!["KIT 1.1.0"]);
    assert_eq!(read(&addons, "Kit/toc.xml"), "kit 2");
    assert_eq!(mgr.state.get("kit").unwrap().backups.len(), 1);

    // On the beta channel its test versions are offered; back on release they are not.
    d.project("kit", "addon", &[("release", "1.1.0"), ("beta", "2.0.0")]);
    assert!(mgr.updates().await.unwrap().is_empty());
    mgr.set_channel("kit", "beta").unwrap();
    assert_eq!(mgr.updates().await.unwrap()[0].to, "2.0.0");
    mgr.set_channel("kit", "release").unwrap();
    assert!(mgr.updates().await.unwrap().is_empty());

    // A newer Lib that another addon needs comes in without changing Lib's channel.
    mgr.set_channel("lib", "beta").unwrap();
    let lib2 = zip_of(&[("Lib/toc.xml", "lib 2")]);
    d.release("lib", "2.0.0", &lib2, &lib2, serde_json::json!([]));
    d.project("lib", "addon", &[("release", "2.0.0")]);
    let user = zip_of(&[("User/toc.xml", "user")]);
    d.project("user", "addon", &[("release", "1.0.0")]);
    d.release(
        "user",
        "1.0.0",
        &user,
        &user,
        serde_json::json!([{ "id": "lib", "version": "2.0.0", "type": "required" }]),
    );
    assert_eq!(mgr.install("user", "release").await.unwrap(), vec!["LIB 2.0.0", "USER 1.0.0"]);
    assert_eq!(mgr.state.get("lib").unwrap().channel, "beta");

    // The player picks the older version: it is installed and held, until they let it go.
    assert_eq!(mgr.install_version("kit", "1.0.0").await.unwrap(), vec!["KIT 1.0.0"]);
    assert_eq!(read(&addons, "Kit/toc.xml"), "kit 1");
    assert!(mgr.state.get("kit").unwrap().held);
    assert!(mgr.updates().await.unwrap().is_empty());
    assert!(mgr.check().await.unwrap().listings.iter().any(|l| l.project == "kit")); // held, still listed
    mgr.set_held("kit", false).unwrap();
    assert_eq!(mgr.updates().await.unwrap().len(), 1);
    // The server's word on every addon, with those it no longer has left out.
    let listed = mgr.check().await.unwrap().listings;
    let latest = |id: &str| listed.iter().find(|l| l.project == id).map(|l| l.latest.clone());
    assert_eq!(latest("kit"), Some(Some("1.1.0".to_string())));
    assert_eq!(listed.len(), mgr.state.installed.len());
    assert_eq!(mgr.folder_of("kit").unwrap(), addons.join("Kit"));
    assert!(mgr.folder_of("nothing").is_err());
    // Picking the newest holds nothing back; a rollback does.
    assert_eq!(mgr.install_version("kit", "1.1.0").await.unwrap(), vec!["KIT 1.1.0"]);
    assert!(!mgr.state.get("kit").unwrap().held);
    assert_eq!(mgr.rollback("kit").unwrap(), "1.0.0");
    assert!(mgr.state.get("kit").unwrap().held);
    assert_eq!(mgr.install("kit", "release").await.unwrap(), vec!["KIT 1.1.0"]);
    assert!(!mgr.state.get("kit").unwrap().held);
    assert!(mgr.install_version("kit", "7.0.0").await.is_err());

    // A server that answers with another version, however well signed, is refused.
    let old = d.routes.lock().unwrap()["/api/v1/projects/kit/releases/1.0.0"].clone();
    d.put("/api/v1/projects/kit/releases/1.3.0", old);
    let err = mgr.install_version("kit", "1.3.0").await.unwrap_err().to_string();
    assert!(err.contains("with version 1.0.0"), "{err}");
    assert_eq!(read(&addons, "Kit/toc.xml"), "kit 2");

    // A file that is not what was signed is refused, and nothing changes.
    let kept = mgr.state.get("kit").unwrap().backups.len();
    let kit3 = zip_of(&[("Kit/toc.xml", "kit 3")]);
    let mut evil = kit3.clone();
    evil[0] ^= 1; // Same size, so only the whole-file hash catches the substitution here.
    d.release("kit", "1.2.0", &kit3, &evil, serde_json::json!([]));
    d.project("kit", "addon", &[("release", "1.2.0")]);
    let err = mgr.install("kit", "release").await.unwrap_err().to_string();
    assert!(err.contains("hash"), "{err}");
    assert_eq!(read(&addons, "Kit/toc.xml"), "kit 2");
    assert_eq!(mgr.state.get("kit").unwrap().version, "1.1.0");
    assert_eq!(mgr.state.get("kit").unwrap().backups.len(), kept);

    // What its page shows: whether the app would accept a release, before any download.
    let keys = mgr.keys();
    let mut r = mgr.api().release("kit", "1.1.0").await.unwrap();
    assert!(keys.check(&r).is_ok());
    r.version = "9.9.9".into();
    assert!(keys.check(&r).is_err());
    r.signed = None;
    assert!(keys.check(&r).is_err());

    // An addon that says it cannot run beside an installed one.
    let rival = zip_of(&[("Rival/toc.xml", "r")]);
    d.project("rival", "addon", &[("release", "1.0.0")]);
    d.release(
        "rival",
        "1.0.0",
        &rival,
        &rival,
        serde_json::json!([{ "id": "kit", "version": "", "type": "incompatible" }]),
    );
    assert!(mgr.install("rival", "release").await.unwrap_err().to_string().contains("does not work with"));

    // The addon installer must refuse other project types, including required dependencies.
    for (kind, label) in [("native", "native mod"), ("plugin", "DRED plugin"), ("client-data", "Client Data")] {
        d.project("other", kind, &[("release", "1.0.0")]);
        let error = mgr.install("other", "release").await.unwrap_err().to_string();
        assert!(error.contains(label), "{error}");
    }
    d.project("server", "plugin", &[("beta", "1.0.0")]);
    d.release(
        "rival",
        "1.0.0",
        &rival,
        &rival,
        serde_json::json!([{ "id": "server", "version": "", "type": "required" }]),
    );
    let error = mgr.install("rival", "release").await.unwrap_err().to_string();
    assert!(error.contains("SERVER") && error.contains("DRED plugin") && !error.contains("native mod"), "{error}");
    assert!(!addons.join("Rival").exists());

    // Gone by hand: the next scan forgets it.
    fs::remove_dir_all(addons.join("Lib")).unwrap();
    mgr.scan().await.unwrap();
    assert!(mgr.state.get("lib").is_none());
    assert!(mgr.state.get("kit").is_some());
}

#[tokio::test]
async fn native_mods() {
    let routes: Routes = Arc::default();
    let base = serve(routes.clone());
    let d = Dred { base: base.clone(), routes, key: SigningKey::from_bytes(&[3u8; 32]) };
    let dir = tempfile::tempdir().unwrap();
    let client = dir.path().join("Client64");
    fs::create_dir(&client).unwrap();
    fs::write(client.join("WildStar64.exe"), "game").unwrap();
    let mut keys = Keys::default();
    keys.add("k1", &B64.encode(d.key.verifying_key().to_bytes())).unwrap();
    let state = State { server: base.clone(), ..Default::default() };
    let mut mgr =
        Manager::new(state, dir.path().join("data/state.json"), dir.path().join("data/backups"), keys).unwrap();

    // Publishes a version of these files; the list holds it as `state`.
    let list = std::cell::RefCell::new(Vec::<serde_json::Value>::new());
    let publish = |version: &str, files: &[(&str, &str)]| {
        let zip = zip_of(files);
        d.release("light", version, &zip, &zip, serde_json::json!([]));
        let path = format!("/api/v1/projects/light/releases/{version}");
        let mut r: serde_json::Value = serde_json::from_slice(&d.routes.lock().unwrap()[&path]).unwrap();
        r["client_build"] = 16042.into();
        r["files"] = files
            .iter()
            .map(|(n, b)| serde_json::json!({ "name": n, "sha256": sha256_hex(b.as_bytes()), "size": b.len() }))
            .collect();
        d.put(&path, serde_json::to_vec(&r).unwrap());
        list.borrow_mut().push(r);
        let all = serde_json::json!({ "releases": *list.borrow() });
        d.put("/api/v1/projects/light/releases", serde_json::to_vec(&all).unwrap());
        d.project("light", "native", &[("release", version)]);
    };
    let agreed = |names: &[&str]| names.iter().map(|n| n.to_string()).collect::<Vec<_>>();
    publish("1.0.0", &[("version.dll", "one")]);

    let yes = agreed(&["version.dll"]);
    let err = mgr.install_mod("light", "release", None, Some(&yes)).await.unwrap_err().to_string();
    assert!(err.contains("client folder"), "{err}");
    mgr.set_client_dir(&client).unwrap();
    let err = mgr.install_mod("light", "release", None, None).await.unwrap_err().to_string();
    assert!(err.contains("not agreed"), "{err}");
    assert_eq!(mgr.install_mod("light", "release", None, Some(&yes)).await.unwrap(), "LIGHT 1.0.0");
    assert_eq!(read(&client, "version.dll"), "one");
    assert!(mgr.state.installed.is_empty(), "kept apart from addons");
    let c = mgr.check().await.unwrap();
    assert!(c.updates.is_empty() && c.withdrawn.is_empty());
    assert_eq!(c.listings.len(), 1);

    // The same files: updated like an addon.
    publish("1.1.0", &[("version.dll", "two")]);
    let u = mgr.updates().await.unwrap().remove(0);
    assert!(u.native && !u.asks);
    assert_eq!(mgr.update(&u).await.unwrap(), vec!["LIGHT 1.1.0"]);
    assert_eq!(read(&client, "version.dll"), "two");

    // A stale update or a catalogue that has fallen behind must never downgrade the copy on disk.
    d.project("light", "native", &[("release", "1.0.0")]);
    assert!(mgr.updates().await.unwrap().is_empty());
    assert!(mgr.update(&u).await.is_err());
    assert_eq!(read(&client, "version.dll"), "two");

    // One file more: the player is asked again.
    publish("1.2.0", &[("version.dll", "three"), ("extra.dll", "e")]);
    let u = mgr.updates().await.unwrap().remove(0);
    assert!(u.asks);
    assert!(mgr.update(&u).await.is_err());
    assert_eq!(read(&client, "version.dll"), "two");

    // An older one, picked by hand, stays.
    assert_eq!(mgr.install_mod("light", "release", Some("1.0.0"), Some(&yes)).await.unwrap(), "LIGHT 1.0.0");
    assert!(mgr.state.native("light").unwrap().held);
    assert!(mgr.updates().await.unwrap().is_empty());

    // Withdrawn: told, though it is held. So too when the whole mod is gone.
    list.borrow_mut()[0]["state"] = "withdrawn".into();
    list.borrow_mut()[0]["withdrawn_reason"] = "unsafe".into();
    let all = serde_json::json!({ "releases": *list.borrow() });
    d.put("/api/v1/projects/light/releases", serde_json::to_vec(&all).unwrap());
    let w = mgr.check().await.unwrap().withdrawn;
    assert_eq!((w.len(), w[0].version.as_str(), w[0].reason.as_str()), (1, "1.0.0", "unsafe"));
    d.routes.lock().unwrap().remove("/api/v1/projects/light");
    assert_eq!(mgr.check().await.unwrap().withdrawn.len(), 1);
    assert_eq!(mgr.folder_of("light").unwrap(), client);
    mgr.remove_mod("light").unwrap();
    assert_eq!(fs::read_dir(&client).unwrap().count(), 1);
}

#[tokio::test]
async fn checks_overlap_report_early_and_isolate_failure() {
    use dred_core::state::Installed;
    use std::time::Duration;
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let server = format!("http://{}", listener.local_addr().unwrap());
    let installed = (0..5)
        .map(|n| Installed {
            project: format!("addon-{n}"),
            name: format!("Addon {n}"),
            version: "1.0.0".into(),
            channel: "release".into(),
            folders: vec![],
            how: "installed".into(),
            at: 1,
            held: false,
            backups: vec![],
        })
        .collect();
    let state = State { server, installed, ..State::default() };
    let manager = Manager::new(state, "unused".into(), "unused".into(), Keys::default()).unwrap();
    let server = std::thread::spawn(move || {
        let read = || {
            let (mut conn, _) = listener.accept().unwrap();
            let mut request = String::new();
            let mut reader = BufReader::new(&mut conn);
            reader.read_line(&mut request).unwrap();
            for line in reader.lines() {
                if line.unwrap().is_empty() {
                    break;
                }
            }
            let id = request.split_whitespace().nth(1).unwrap().rsplit('/').next().unwrap().to_string();
            (id, conn)
        };
        // Hold the first four responses. The fifth must start as soon as one slot frees.
        let mut pending: Vec<_> = (0..4).map(|_| read()).collect();
        assert!(pending.iter().all(|(id, _)| id != "addon-4"));
        let (_, mut conn) = pending.swap_remove(pending.iter().position(|(id, _)| id == "addon-2").unwrap());
        write!(conn, "HTTP/1.1 503 Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n").unwrap();
        drop(conn);
        pending.push(read());
        for (id, mut conn) in pending {
            let body = serde_json::json!({"id":id,"kind":"addon","name":id,"latest":{"release":"1.0.0"}}).to_string();
            write!(conn, "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len())
                .unwrap();
        }
    });
    let mut events = Vec::new();
    let results = tokio::time::timeout(
        Duration::from_secs(5),
        manager.check_each(|id, r| events.push((id.to_string(), r.is_ok()))),
    )
    .await
    .unwrap();
    server.join().unwrap();
    assert_eq!(events[0], ("addon-2".to_owned(), false));
    assert_eq!(events.len(), 5);
    for (i, (id, result)) in results.iter().enumerate() {
        assert_eq!(id, &format!("addon-{i}"));
        assert_eq!(result.is_ok(), i != 2);
    }
}
