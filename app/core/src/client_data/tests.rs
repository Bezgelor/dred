use super::*;
use crate::{
    api::{FileRef, Release, Signature},
    record::{canonical, Record},
};
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use ed25519_dalek::{Signer, SigningKey};
use std::io::Cursor;
use tempfile::tempdir;

fn keys() -> Keys {
    let mut keys = Keys::default();
    keys.add("test", &B64.encode(SigningKey::from_bytes(&[2; 32]).verifying_key().as_bytes())).unwrap();
    keys
}

fn sample() -> serde_json::Value {
    serde_json::from_str(include_str!("../../../e2e/fixtures/expanded-race-class-choices.json")).unwrap()
}

fn package(version: &str, recipe: serde_json::Value) -> Package {
    let mut zip = zip::ZipWriter::new(Cursor::new(Vec::new()));
    zip.start_file("client-data.json", zip::write::SimpleFileOptions::default()).unwrap();
    serde_json::to_writer(&mut zip, &serde_json::json!({"project":"test-data","version":version,"recipe":recipe}))
        .unwrap();
    let bytes = zip.finish().unwrap().into_inner();
    let sum = sha256_hex(&bytes);
    let rec =
        Record { project: "test-data", version, channel: "beta", published_at: "2026-12-26T12:00:00Z", sha256: &sum };
    let sig = SigningKey::from_bytes(&[2; 32]).sign(canonical(&rec).unwrap().as_bytes());
    Package {
        name: "Test Data".into(),
        bytes: B64.encode(&bytes),
        release: Release {
            project: rec.project.into(),
            version: version.into(),
            channel: rec.channel.into(),
            published_at: rec.published_at.into(),
            state: "published".into(),
            client_build: 16042,
            min_dred: "0.2.4".into(),
            signed: Some(Signature { key_id: "test".into(), signature: B64.encode(sig.to_bytes()) }),
            file: Some(FileRef { sha256: sum, size: bytes.len() as u64, ..Default::default() }),
            ..Default::default()
        },
    }
}

fn apply(client: &Path, action: Action, layout: &Layout) -> Result<()> {
    let data = matches!(action, Action::Install).then(|| package("1.0.0", sample()));
    change_with(client, action, layout, ("test-data", "1.0.0"), data, &keys())
}

#[test]
fn reject_unsigned_tampered_or_unsupported_changes_before_writing() {
    fixture(tempdir().unwrap().path(), |client, dir, layout| {
        let original = snapshot(dir);
        for bad in [
            "signature",
            "payload",
            "build",
            "unknown",
            "duplicate",
            "unavailable",
            "out of bounds",
            "version",
            "withdrawn",
        ] {
            let mut recipe = sample();
            match bad {
                "build" => recipe["build"] = 1.into(),
                "unknown" => recipe["path"] = "path".into(),
                "duplicate" => recipe["changes"][0] = recipe["changes"][1].clone(),
                "unavailable" => recipe["changes"][0]["template"] = 600.into(),
                "out of bounds" => recipe["changes"][0]["template"] = 700.into(),
                _ => (),
            }
            let mut pkg = package("1.0.0", recipe);
            match bad {
                "signature" => pkg.release.signed = None,
                "payload" => pkg.bytes.clear(),
                "version" => pkg.release.version = "2.0.0".into(),
                "withdrawn" => pkg.release.state = "withdrawn".into(),
                _ => (),
            }
            assert!(
                change_with(client, Action::Install, layout, ("test-data", "1.0.0"), Some(pkg), &keys()).is_err(),
                "{bad}"
            );
            assert_eq!(snapshot(dir), original);
            assert_eq!(status(client).unwrap(), Status::Absent);
        }
    });
}

#[test]
fn new_install_leaves_an_unrecognized_game_alone() {
    let home = tempdir().unwrap();
    let client = home.path().join("Client64");
    let patch = home.path().join("Patch");
    fs::create_dir(&client).unwrap();
    fs::create_dir(&patch).unwrap();
    fs::write(client.join("WildStar64.exe"), b"test").unwrap();
    for name in FILES {
        fs::write(patch.join(name), b"unsupported").unwrap();
    }
    assert!(apply(&client, Action::Install, &BUILD).is_err());
    assert_eq!(status(&client).unwrap(), Status::Absent);
    for name in FILES {
        assert_eq!(fs::read(patch.join(name)).unwrap(), b"unsupported");
    }
    assert_eq!(fs::read_dir(patch).unwrap().count(), 3);
}

use crate::fingerprint::sha256_hex;
use layout::Layout;
use sha1::{Digest, Sha1};

// Synthetic LZMA stream of a zero-filled 43344-byte buffer. Only the first
// field in each 112-byte row is set, to 1..341 followed by the nine template
// numbers. No game assets are required on either CI platform.
fn fixture(home: &Path, run: impl FnOnce(&Path, &Path, &Layout)) {
    let client = home.join("Client64");
    let dir = home.join("Patch");
    fs::create_dir(&client).unwrap();
    fs::create_dir(&dir).unwrap();
    fs::write(client.join("WildStar64.exe"), b"stub").unwrap();
    let packed = hex::decode(concat!(
        "5d0000800000006e98469889851d14ca52b4dede6a4c552c4c59e1acbf0093339eae97f82bc367984ada610a9d41402a",
        "003fb3c00d160fd83b5a79a8c1e3117cef99ea6df37203d06047aa12b1c1b3120522bfa829ca3853777bed16634bb82b",
        "8a4cc09bef0f83b46cd34288586d1d7a93ac89d9a615ce981f130ca57b23971e591c93a967359ad96f272bb635ac1605",
        "974e0b01e2d49c94dc17b4f15da863219c782a02a3af9966f58cf6d819241c83fb2e4af83da9bc7b07b4d557bb4a4b75",
        "7cdea6e06e75d0ff19fddc1e678e1925dacc1266cd0809709d4e6c247b2e475effb008ad3ec72326eb946d065eb700e8",
        "6cf887e60336998a0dbb5a2b9a9027ed08135b85ee288b0926b805224330a2ea2cd238e32aa7102285b47f816e611bf3",
        "409f0ffc61bf05949ca81c551deeb65fe63ebc3fec10f150707ef478b25aa52cb559383fbbd9dc042f1bb58ed66fba7d",
        "479f3f8f5e8140f083a41037b6f5465aac989ba4ce71498df192a01691698dda382fb1be71806364372a265d99bc2df5",
        "e48884417e9502c4d15b331dbae350150f7ac9bc0a0c468338b9f439759c56306a752e7deb4a8758205653182c0ae971",
        "b5b83bd6fe96902890ab801b66c3594f3137aeffaa1a7838aa5cd949b31db8274a2fdbd6586f07862372caaf6c8fe258",
        "39c770846519d917c88b5a60e9cd14c3f2581ffb7d36dcf281a5315a617b6590129ceee3201f40ebabdb0f7cafb15981",
        "c2f82f89c49b6421899a13497a62467fce05715bbabeea5545da276aff562bccac33eaeb12370c1bdc43fa6a1cb7cb73",
        "beb1ce71e87fd05e11c3743afe3b3d556cda9f7dbfc9512afffe65e9fb"
    ))
    .unwrap();
    let original = table::decode(&packed).unwrap();
    let mut archive = vec![0; 2048];
    archive[..8].copy_from_slice(b"KCAP\x01\0\0\0");
    for (at, n) in [(520, 2048u64), (536, 640), (544, 2), (552, 1)] {
        archive[at..at + 8].copy_from_slice(&n.to_le_bytes());
    }
    archive[624..640].copy_from_slice(b"CRAA\x02\0\0\0\x01\0\0\0\x02\0\0\0");
    archive[800..800 + packed.len()].copy_from_slice(&packed);
    let mut index = [0; 80];
    index[4] = 5;
    index[16..24].copy_from_slice(&43344u64.to_le_bytes());
    index[24..32].copy_from_slice(&(packed.len() as u64).to_le_bytes());
    index[32..52].copy_from_slice(&Sha1::digest(&packed));
    let mut parent = [0; 80];
    parent[8..16].copy_from_slice(&132000000000000000u64.to_le_bytes());
    parent[32..52].copy_from_slice(&Sha1::digest(index));
    fs::write(dir.join(FILES[0]), &archive).unwrap();
    fs::write(dir.join(FILES[1]), index).unwrap();
    fs::write(dir.join(FILES[2]), parent).unwrap();
    let layout = Layout {
        size: 2048,
        blocks: 640,
        block_count: 2,
        hashes: 704,
        count: 1,
        compressed: 800,
        packed_len: packed.len(),
        index_len: 80,
        entry: 0,
        parent_len: 80,
        parent_entry: 0,
        block_digest: &sha256_hex(&archive[640..672]),
        hash_digest: &sha256_hex(&archive[704..736]),
        packed_digest: &sha256_hex(&packed),
        index_digest: &sha256_hex(&index),
        parent_digest: &sha256_hex(&parent),
        stock_digest: &sha256_hex(&original),
    };
    run(&client, &dir, &layout)
}

fn snapshot(dir: &Path) -> [(Vec<u8>, SystemTime); 3] {
    FILES.map(|name| {
        let path = dir.join(name);
        (fs::read(&path).unwrap(), path.metadata().unwrap().modified().unwrap())
    })
}

#[test]
fn toggling_and_removing_restore_all_three_files() {
    fixture(tempdir().unwrap().path(), |client, dir, layout| {
        let original = snapshot(dir);
        for (op, state) in [
            (Action::Install, Status::Enabled),
            (Action::Disable, Status::Disabled),
            (Action::Enable, Status::Enabled),
            (Action::Remove, Status::Absent),
        ] {
            apply(client, op, layout).unwrap();
            assert_eq!(status(client).unwrap(), state);
            let now = snapshot(dir);
            if state == Status::Enabled {
                let data = &now[0].0[2056..now[0].0.len() - 8];
                assert_eq!(sha256_hex(data), "14b603b5ad49b6b0790e1db61e4f57e01f95fd40aa4864db3394ab3ad41b11f6");
                assert_eq!(Sha1::digest(data)[..], now[1].0[32..52]);
                assert_eq!(Sha1::digest(&now[1].0)[..], now[2].0[32..52]);
                assert!(backup(dir, state).is_file());
            } else {
                assert_eq!(now, original);
            }
        }
        assert_eq!(fs::read_dir(dir).unwrap().count(), 3);
    });
}

#[test]
fn recover_interrupted_writes_only_when_they_match_the_recipe() {
    for cut in [0, 1, 2] {
        fixture(tempdir().unwrap().path(), |client, dir, layout| {
            let original = snapshot(dir);
            apply(client, Action::Install, layout).unwrap();
            fs::rename(backup(dir, Status::Enabled), backup(dir, Status::Interrupted)).unwrap();
            let mut file = OpenOptions::new().write(true).open(dir.join(FILES[0])).unwrap();
            match cut {
                0 => file.set_len(2079).unwrap(),
                1 => {
                    file.seek(SeekFrom::Start(673)).unwrap();
                    file.write_all(&[0; 9]).unwrap();
                }
                _ => {
                    file.seek(SeekFrom::Start(2060)).unwrap();
                    file.write_all(&[255]).unwrap();
                }
            }
            drop(file);
            let before = snapshot(dir);
            let result = apply(client, Action::Recover, layout);
            if cut == 2 {
                assert!(result.is_err());
                assert_eq!(snapshot(dir), before);
                assert_eq!(status(client).unwrap(), Status::Interrupted);
            } else {
                result.unwrap();
                assert_eq!(snapshot(dir), original);
                assert_eq!(status(client).unwrap(), Status::Disabled);
                apply(client, Action::Remove, layout).unwrap();
                assert_eq!(status(client).unwrap(), Status::Absent);
            }
        });
    }
}

#[test]
fn conflicts_are_preserved() {
    for conflict in ["index", "tail", "backup", "linked", "open", "temp"] {
        fixture(tempdir().unwrap().path(), |client, dir, layout| {
            let mut op = Action::Install;
            let mut guard = None;
            match conflict {
                "temp" => fs::write(dir.join(".dred-expanded-choices-v1.tmp"), b"existing").unwrap(),
                "linked" => fs::hard_link(dir.join(FILES[0]), dir.join("other")).unwrap(),
                "open" => guard = Some(lock(&dir.join(FILES[2]), true).unwrap()),
                _ => {
                    apply(client, Action::Install, layout).unwrap();
                    op = Action::Remove;
                    match conflict {
                        "backup" => fs::write(backup(dir, Status::Enabled), b"bad").unwrap(),
                        "tail" => OpenOptions::new()
                            .append(true)
                            .open(dir.join(FILES[0]))
                            .unwrap()
                            .write_all(b"other")
                            .unwrap(),
                        _ => OpenOptions::new().write(true).open(dir.join(FILES[1])).unwrap().write_all(&[1]).unwrap(),
                    }
                }
            }
            let before = guard.is_none().then(|| snapshot(dir));
            assert!(apply(client, op, layout).is_err(), "{conflict}");
            if let Some(s) = before {
                assert_eq!(snapshot(dir), s);
            }
        });
    }
}

#[test]
fn update_preserves_the_original_and_the_enabled_preference() {
    for enabled in [true, false] {
        fixture(tempdir().unwrap().path(), |client, dir, old| {
            let original = snapshot(dir);
            let mut smaller = sample();
            smaller["changes"].as_array_mut().unwrap().truncate(3);
            change_with(client, Action::Install, old, ("test-data", "0.9.0"), Some(package("0.9.0", smaller)), &keys())
                .unwrap();
            let first = snapshot(dir);
            let mut reordered = sample();
            reordered["changes"].as_array_mut().unwrap().reverse();
            let update = |recipe| {
                change_with(
                    client,
                    Action::Update,
                    old,
                    ("test-data", "1.0.0"),
                    Some(package("1.0.0", recipe)),
                    &keys(),
                )
            };
            assert!(update(reordered).is_err());
            assert_eq!(snapshot(dir), first);
            if !enabled {
                change_with(client, Action::Disable, old, ("test-data", "0.9.0"), None, &keys()).unwrap();
            }
            update(sample()).unwrap();
            let current = info(Some(client), &keys());
            assert_eq!(current.status, if enabled { Status::Enabled } else { Status::Disabled });
            assert_eq!(current.version, "1.0.0");
            assert_eq!(current.project, "test-data");
            assert!(update(sample()).is_err());
            if enabled {
                assert!(snapshot(dir)[0].0.len() > first[0].0.len());
            }
            apply(client, Action::Remove, old).unwrap();
            assert_eq!(snapshot(dir), original);
        });
    }
}

#[test]
#[cfg(target_os = "linux")]
fn wine_can_name_the_client_after_a_launch_argument() {
    let proc = tempdir().unwrap();
    fs::write(proc.path().join("comm"), "auth\n").unwrap();
    fs::write(proc.path().join("maps"), "other").unwrap();
    check_wine(proc.path()).unwrap();
    fs::write(proc.path().join("maps"), "r--p /Games/WildStar/Client64/WildStar64.exe\n").unwrap();
    assert!(check_wine(proc.path()).is_err());
}

#[test]
#[cfg(any(windows, target_os = "linux"))]
fn refuse_a_running_game_or_launcher() {
    for name in ["WildStar64.exe", "WS-Launcher.exe", "WildStarLauncher.exe"] {
        assert!(check_process(name).is_err());
    }
    check_process("dred.exe").unwrap();
}
