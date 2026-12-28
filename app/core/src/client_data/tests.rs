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
    named("test-data", version, recipe)
}
fn named(project: &str, version: &str, recipe: serde_json::Value) -> Package {
    let mut zip = zip::ZipWriter::new(Cursor::new(Vec::new()));
    zip.start_file("client-data.json", zip::write::SimpleFileOptions::default()).unwrap();
    serde_json::to_writer(&mut zip, &serde_json::json!({"project":project,"version":version,"recipe":recipe})).unwrap();
    let bytes = zip.finish().unwrap().into_inner();
    let sum = sha256_hex(&bytes);
    let rec = Record { project, version, channel: "beta", published_at: "2026-12-26T12:00:00Z", sha256: &sum };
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

// Synthetic two-column TBL with nine templates. No game assets.
fn fixture(home: &Path, run: impl FnOnce(&Path, &Path, &Layout)) {
    let client = home.join("Client64");
    let dir = home.join("Patch");
    fs::create_dir(&client).unwrap();
    fs::create_dir(&dir).unwrap();
    fs::write(client.join("WildStar64.exe"), b"stub").unwrap();
    let packed = hex::decode(concat!(
        "5d0000800000261086cd9e4eaa777723ae751a4044a42024dc156c51017c8f408fc9f8bd5fde97d83c24b04198c635a7",
        "8b160cbe93119b0f9723362d04d7aba69ed2660f6fef7f3713499dbe147bff1d3f97444e15c1f9fde474700364790581",
        "506532fd6196b43a306a34881775240bc07a3dbe569652ce6ae4b8236fd9e1bb82bcdeecdcc2564b8e2e2696ef78ec4c",
        "058295ffffbd8a4c20"
    ))
    .unwrap();
    let colors = hex::decode("5d0000800000261086cd9e4eaa402fa3aefda30edf63c9913bc02bfb297583eb19cb830e2773786a61e43a01b4cdcbe2ab54e7f9471c18e389036b34fc3e9874838057139b1a4fbbfe3f6022d0d3fffcf62000").unwrap();
    let mut archive = vec![0; 2048];
    archive[..8].copy_from_slice(b"KCAP\x01\0\0\0");
    for (at, n) in [(520, 2048u64), (536, 640), (544, 3), (552, 1)] {
        archive[at..at + 8].copy_from_slice(&n.to_le_bytes());
    }
    archive[624..640].copy_from_slice(b"CRAA\x02\0\0\0\x02\0\0\0\x02\0\0\0");
    let mut index = [0; 160];
    index[4] = 2;
    for (i, (bytes, at, size, name)) in
        [(&packed, 1024u64, 2544u64, 0u32), (&colors, 1536, 224, 22)].into_iter().enumerate()
    {
        let hash = Sha1::digest(bytes);
        let len = (bytes.len() as u64).to_le_bytes();
        archive[at as usize..at as usize + bytes.len()].copy_from_slice(bytes);
        let block = 656 + i * 16;
        archive[block..block + 8].copy_from_slice(&at.to_le_bytes());
        archive[block + 8..block + 16].copy_from_slice(&len);
        let slot = 768 + i * 32;
        archive[slot] = 1 + i as u8;
        archive[slot + 4..slot + 24].copy_from_slice(&hash);
        archive[slot + 24..slot + 32].copy_from_slice(&len);
        let entry = &mut index[8 + i * 56..];
        entry[..4].copy_from_slice(&name.to_le_bytes());
        entry[4] = 5;
        entry[16..24].copy_from_slice(&size.to_le_bytes());
        entry[24..32].copy_from_slice(&len);
        entry[32..52].copy_from_slice(&hash);
    }
    index[120..153].copy_from_slice(b"CharacterCreation.tbl\0Colors.tbl\0");
    let mut parent = [0; 80];
    parent[8..16].copy_from_slice(&132000000000000000u64.to_le_bytes());
    parent[32..52].copy_from_slice(&Sha1::digest(index));
    fs::write(dir.join(FILES[0]), &archive).unwrap();
    fs::write(dir.join(FILES[1]), index).unwrap();
    fs::write(dir.join(FILES[2]), parent).unwrap();
    let layout = Layout {
        size: 2048,
        blocks: 640,
        block_count: 3,
        hashes: 768,
        count: 2,
        index_len: 160,
        db: 0,
        parent_len: 80,
        parent_entry: 0,
        block_digest: &sha256_hex(&archive[640..688]),
        hash_digest: &sha256_hex(&archive[768..832]),
        index_digest: &sha256_hex(&index),
        parent_digest: &sha256_hex(&parent),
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
                assert_eq!(&data[312..320], &[188, 2, 0, 0, 13, 0, 0, 0]);
                assert_eq!(&data[376..384], &[196, 2, 0, 0, 5, 0, 0, 0]);
                assert_eq!(Sha1::digest(data)[..], now[1].0[40..60]);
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
                    file.seek(SeekFrom::Start(689)).unwrap();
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
                "temp" => fs::write(dir.join(".dred-client-data-v2.tmp"), b"existing").unwrap(),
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
            assert_eq!(current.items[0].version, "1.0.0");
            assert_eq!(current.items[0].project, "test-data");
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

#[test]
fn independent_projects_share_a_table_without_overwriting_each_other() {
    fixture(tempdir().unwrap().path(), |client, dir, layout| {
        let original = snapshot(dir);
        apply(client, Action::Install, layout).unwrap();
        let first = snapshot(dir);
        let second = |action: Action, id: u32| {
            let p = serde_json::json!({"format":2,"build":16042,"table":"CharacterCreation.tbl",
            "changes":[{"operation":"clone","id":id,"source":480,"set":{"raceId":1}}]});
            let pkg = matches!(action, Action::Install).then(|| named("other", "1.0.0", p));
            change_with(client, action, layout, ("other", "1.0.0"), pkg, &keys())
        };
        assert!(second(Action::Install, 700).unwrap_err().to_string().contains("row 700"));
        assert_eq!(snapshot(dir), first);
        second(Action::Install, 710).unwrap();
        assert_eq!(info(Some(client), &keys()).items.len(), 2);
        second(Action::Disable, 710).unwrap();
        assert_eq!(snapshot(dir)[0].0, first[0].0);
        second(Action::Enable, 710).unwrap();
        apply(client, Action::Remove, layout).unwrap();
        let left = info(Some(client), &keys());
        assert_eq!(left.items.len(), 1);
        assert!(left.items[0].enabled);
        second(Action::Remove, 710).unwrap();
        assert_eq!(snapshot(dir), original);
    });
}

#[test]
fn generated_patch_installs_beside_legacy_mod_and_recovers_both() {
    fixture(tempdir().unwrap().path(), |client, dir, layout| {
        let original = snapshot(dir);
        let stock = patch_tests::colors();
        let mut edited = stock.clone();
        edited[196] = 5;
        let data = generate_patch(&stock, &edited).unwrap();
        let pkg = named("colors", "1.0.0", serde_json::from_slice(&data).unwrap());
        let colors = |a, p| change_with(client, a, layout, ("colors", "1.0.0"), p, &keys());
        colors(Action::Install, Some(pkg)).unwrap();
        let single = snapshot(dir);
        assert_eq!(&single[0].0[2056..2056 + edited.len()], edited.as_slice());
        apply(client, Action::Install, layout).unwrap();
        let both = snapshot(dir);
        assert_eq!(both[0].0[632], 4);
        assert_eq!(&both[1].0[96..116], &Sha1::digest(&edited)[..]);
        assert_eq!(&both[2].0[32..52], &Sha1::digest(&both[1].0)[..]);
        apply(client, Action::Disable, layout).unwrap();
        assert_eq!(snapshot(dir)[0].0, single[0].0);
        apply(client, Action::Enable, layout).unwrap();
        fs::rename(backup(dir, Status::Enabled), backup(dir, Status::Interrupted)).unwrap();
        colors(Action::Recover, None).unwrap();
        assert_eq!(snapshot(dir), original);
        assert!(info(Some(client), &keys()).items.iter().all(|m| !m.enabled));
        colors(Action::Enable, None).unwrap();
        assert_eq!(snapshot(dir)[0].0, single[0].0);
        colors(Action::Remove, None).unwrap();
        apply(client, Action::Remove, layout).unwrap();
        assert_eq!(snapshot(dir), original);
    });
}
