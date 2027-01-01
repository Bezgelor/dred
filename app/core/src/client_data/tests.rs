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
    let message = apply(&client, Action::Install, &BUILD).unwrap_err().to_string();
    assert!(message.contains("ClientData.index (11 bytes), index length, expected 12435112 bytes"), "{message}");
    assert!(message.contains(&format!(
        "actual SHA-256 {}, expected SHA-256 {}",
        sha256_hex(b"unsupported"),
        BUILD.index_digest
    )));
    assert!(!message.contains(home.path().to_str().unwrap()));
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
    packed_fixture(home, 0, 0, run)
}

fn packed_fixture(home: &Path, pad: usize, extra: usize, run: impl FnOnce(&Path, &Path, &Layout)) {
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
    // KCAP allocations have a capacity word at each end. Padding or
    // directory capacity can differ without changing any indexed contents.
    let blocks = 656 + packed.len().next_multiple_of(16) + pad + 16;
    let hashes = blocks + 384 + extra + 16;
    let colors_at = hashes + 640 + 16;
    let end = colors_at + colors.len().next_multiple_of(16) + 8;
    let mut archive = vec![0; end];
    archive[..8].copy_from_slice(b"KCAP\x01\0\0\0");
    for (at, n) in [(520, end), (536, blocks), (544, 6), (552, 1)] {
        archive[at..at + 8].copy_from_slice(&(n as u64).to_le_bytes());
    }
    archive[624..640].copy_from_slice(b"CRAA\x02\0\0\0\x03\0\0\0\x02\0\0\0");
    for (at, capacity) in [
        (576, 32),
        (624, 16),
        (656, blocks - 672),
        (blocks, 384 + extra),
        (hashes, 640),
        (colors_at, end - colors_at - 8),
    ] {
        for pos in [at - 8, at + capacity] {
            archive[pos..pos + 8].copy_from_slice(&(capacity as u64).to_le_bytes());
        }
    }
    for (i, (at, len)) in
        [(624usize, 16usize), (hashes, 640), (576, 32), (656, packed.len()), (colors_at, colors.len())]
            .into_iter()
            .enumerate()
    {
        let block = blocks + (i + 1) * 16;
        archive[block..block + 8].copy_from_slice(&(at as u64).to_le_bytes());
        archive[block + 8..block + 16].copy_from_slice(&(len as u64).to_le_bytes());
    }
    let mut index = [0; 160];
    index[4] = 2;
    for (i, (bytes, at, size, name)) in
        [(&packed, 656usize, 2544u64, 0u32), (&colors, colors_at, 224, 22), (&vec![0; 32], 576, 0, 0)]
            .into_iter()
            .enumerate()
    {
        let hash = Sha1::digest(bytes);
        let len = (bytes.len() as u64).to_le_bytes();
        archive[at..at + bytes.len()].copy_from_slice(bytes);
        let slot = hashes + i * 32;
        archive[slot] = [4, 5, 3][i];
        archive[slot + 4..slot + 24].copy_from_slice(&hash);
        archive[slot + 24..slot + 32].copy_from_slice(&len);
        if i == 2 {
            continue;
        }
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
        english: language::ENGLISH,
        count: 3,
        index_len: 160,
        db: 0,
        parent_len: 80,
        parent_entry: 0,
        catalog_digest: &archive::catalog_digest(&archive[hashes..hashes + 96]),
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
                let data = &now[0].0[original[0].0.len() + 8..now[0].0.len() - 8];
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
                0 => file.set_len(original[0].0.len() as u64 + 31).unwrap(),
                1 => {
                    file.seek(SeekFrom::Start(u64::from_le_bytes(original[0].0[536..544].try_into().unwrap()) + 97))
                        .unwrap();
                    file.write_all(&[0; 9]).unwrap();
                }
                _ => {
                    file.seek(SeekFrom::Start(original[0].0.len() as u64 + 12)).unwrap();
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
            let message = apply(client, op, layout).unwrap_err().to_string();
            if conflict == "backup" {
                let view = info(Some(client), &keys());
                assert_eq!(view.status, Status::Blocked);
                assert_eq!(view.problem.as_deref(), Some(message.as_str()));
                assert!(
                    message.contains(".dred-client-data-v2.enabled.zip (3 bytes), backup ZIP directory"),
                    "{message}"
                );
            }
            assert!(!message.contains(dir.to_str().unwrap()), "{conflict}: {message}");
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
#[cfg(target_os = "macos")]
fn wine_shows_the_client_as_the_program_or_in_its_command_line() {
    for line in [
        r"WildStar64.exe   /var/folders/x/T//winetemp-1/WildStar64.exe Z:\Games\Wild Star\Client64\WildStar64.exe /auth 127.0.0.1",
        r"wine             C:\Program Files (x86)\NCSOFT\WildStar\Client64\WildStar64.exe /auth 127.0.0.1",
        "wine             WildStar64.exe /auth 127.0.0.1",
        "wine             /engine/bin/wine /Games/WildStar/WS-Launcher.exe",
    ] {
        assert!(check_listed(line).is_err(), "{line}");
    }
    for line in [
        r"wine             C:\windows\system32\services.exe",
        "wineserver       /Games/WildStar64/engine/bin/wineserver",
        "dred-app         /Applications/DRED.app/Contents/MacOS/dred-app",
        "TextEdit         /System/Applications/TextEdit.app/Contents/MacOS/TextEdit /tmp/WildStar64.exe.txt",
    ] {
        check_listed(line).unwrap();
    }
}

#[test]
#[cfg(any(windows, target_os = "linux", target_os = "macos"))]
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
        assert_eq!(&single[0].0[original[0].0.len() + 8..original[0].0.len() + 8 + edited.len()], edited.as_slice());
        apply(client, Action::Install, layout).unwrap();
        let both = snapshot(dir);
        assert_eq!(both[0].0[632], 5);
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

#[test]
fn different_archive_layouts_restore_exactly() {
    for (padding, extra) in [(16, 0), (0, 128), (16, 256)] {
        packed_fixture(tempdir().unwrap().path(), padding, extra, |client, dir, layout| {
            let original = snapshot(dir);
            apply(client, Action::Install, layout).unwrap();
            apply(client, Action::Disable, layout).unwrap();
            assert_eq!(snapshot(dir), original);
            apply(client, Action::Enable, layout).unwrap();
            apply(client, Action::Remove, layout).unwrap();
            assert_eq!(snapshot(dir), original);
        });
    }
}

// Insert an unreferenced allocation before an existing tag (or at EOF).
// Relocate the directory and its pointers, preserving the packed contents.
fn add_free(a: &mut Vec<u8>, start: usize, size: usize) {
    let get = |a: &[u8], at| u64::from_le_bytes(a[at..at + 8].try_into().unwrap()) as usize;
    let put = |a: &mut [u8], at, n: usize| a[at..at + 8].copy_from_slice(&(n as u64).to_le_bytes());
    let len = a.len() + size;
    let free = get(a, 528) + size;
    let blocks = get(a, 536);
    for at in std::iter::once(536).chain((blocks..blocks + get(a, 544) * 16).step_by(16)) {
        let offset = get(a, at);
        if offset > start {
            put(a, at, offset + size);
        }
    }
    put(a, 520, len);
    put(a, 528, free);
    let tag = (16 - size as i64).to_le_bytes();
    let mut gap = vec![0x55; size];
    gap[..8].copy_from_slice(&tag);
    gap[size - 8..].copy_from_slice(&tag);
    a.splice(start..start, gap);
}

#[test]
fn verified_free_space_survives_changes_and_recovery() {
    for multiple in [false, true] {
        packed_fixture(tempdir().unwrap().path(), 16, 128, |client, dir, layout| {
            let path = dir.join(FILES[0]);
            let mut a = fs::read(&path).unwrap();
            add_free(&mut a, 648, 32);
            if multiple {
                let end = a.len();
                add_free(&mut a, end, 64);
                add_free(&mut a, 568, 48);
                add_free(&mut a, 568, 32);
            }
            fs::write(&path, a).unwrap();
            let original = snapshot(dir);
            let report = verify::verify_with(client, &keys(), layout);
            assert!(report.ok, "{}", report.text);
            assert!(report.text.contains(if multiple {
                "Verified 176 free bytes in 4 blocks"
            } else {
                "Verified 32 free bytes in 1 block"
            }));
            for op in [Action::Install, Action::Disable, Action::Enable, Action::Remove] {
                apply(client, op, layout).unwrap();
                assert!(verify::verify_with(client, &keys(), layout).ok);
            }
            assert_eq!(snapshot(dir), original);
            apply(client, Action::Install, layout).unwrap();
            fs::rename(backup(dir, Status::Enabled), backup(dir, Status::Interrupted)).unwrap();
            let mut partial = fs::read(&path).unwrap();
            partial[520..528].copy_from_slice(&original[0].0[520..528]);
            partial.truncate(original[0].0.len() + 12);
            fs::write(path, partial).unwrap();
            apply(client, Action::Recover, layout).unwrap();
            assert_eq!(snapshot(dir), original);
        });
    }
}

#[test]
fn invalid_free_space_never_reaches_a_write() {
    fixture(tempdir().unwrap().path(), |client, dir, layout| {
        let path = dir.join(FILES[0]);
        let mut stock = fs::read(&path).unwrap();
        add_free(&mut stock, 648, 32);
        for fault in ["undeclared", "excess", "positive", "zero", "unaligned", "overlap", "min", "footer", "occupied"] {
            let mut a = stock.clone();
            match fault {
                "undeclared" => a[528] = 0,
                "excess" => a[528] = 64,
                "footer" => a[672] ^= 1,
                "occupied" => a[616..624].copy_from_slice(&(-16i64).to_le_bytes()),
                _ => {
                    let tag: i64 = match fault {
                        "positive" => 16,
                        "zero" => 0,
                        "unaligned" => -15,
                        "overlap" => -32,
                        "min" => i64::MIN,
                        _ => unreachable!(),
                    };
                    a[648..656].copy_from_slice(&tag.to_le_bytes());
                }
            }
            fs::write(&path, a).unwrap();
            let before = snapshot(dir);
            assert!(!verify::verify_with(client, &keys(), layout).ok, "{fault}");
            assert!(apply(client, Action::Install, layout).is_err(), "{fault}");
            assert_eq!(snapshot(dir), before, "{fault}");
            assert_eq!(fs::read_dir(dir).unwrap().count(), 3);
        }
    });
}

#[test]
fn relocated_directories_must_be_safe_before_any_write() {
    for fault in [
        "header size",
        "count",
        "overflow",
        "unaligned",
        "capacity",
        "hash capacity",
        "padding",
        "alias",
        "duplicate",
        "digest",
        "length",
        "payload",
        "spare block",
        "spare hash",
        "truncated",
        "extra tail",
    ] {
        packed_fixture(tempdir().unwrap().path(), 16, 128, |client, dir, layout| {
            let path = dir.join(FILES[0]);
            let mut a = fs::read(&path).unwrap();
            let blocks = u64::from_le_bytes(a[536..544].try_into().unwrap()) as usize;
            let hashes = u64::from_le_bytes(a[blocks + 32..blocks + 40].try_into().unwrap()) as usize;
            match fault {
                "header size" => a[520] ^= 16,
                "count" => a[544] += 1,
                "overflow" => a[536..544].copy_from_slice(&(u64::MAX - 15).to_le_bytes()),
                "unaligned" => a[blocks + 32] += 1,
                "capacity" => a[blocks - 8..blocks].fill(255),
                "hash capacity" => a[hashes + 640] ^= 16,
                "padding" => a[648] ^= 16,
                "alias" => a[blocks + 48..blocks + 56].copy_from_slice(&(hashes as u64).to_le_bytes()),
                "duplicate" => a[hashes + 32] = a[hashes],
                "digest" => a[hashes + 68] ^= 1,
                "length" => a[blocks + 88] ^= 1,
                "payload" => a[656] ^= 1,
                "spare block" => a[blocks + 96] = 1,
                "spare hash" => a[hashes + 96] = 1,
                "truncated" => a.truncate(a.len() - 1),
                "extra tail" => a.extend([0; 16]),
                _ => unreachable!(),
            }
            fs::write(path, &a).unwrap();
            let before = snapshot(dir);
            let message = apply(client, Action::Install, layout).unwrap_err().to_string();
            assert!(message.contains(&format!("ClientData.archive ({} bytes)", a.len())), "{fault}: {message}");
            assert!(!message.contains(dir.to_str().unwrap()));
            match fault {
                "digest" => {
                    let actual = archive::catalog_digest(&a[hashes..hashes + 96]);
                    assert!(message.contains(&format!("blocks at {blocks}, hashes at {hashes}")));
                    assert!(message
                        .contains(&format!("actual SHA-256 {actual}, expected SHA-256 {}", layout.catalog_digest)));
                }
                "spare block" | "spare hash" | "header size" | "count" => {
                    assert!(message.contains("record at") && message.contains("expected SHA-256"), "{message}");
                }
                "payload" => {
                    assert!(message.contains("expected SHA-1") && message.contains("packed CharacterCreation.tbl"))
                }
                _ => {}
            }
            assert_eq!(snapshot(dir), before, "{fault}");
            assert_eq!(fs::read_dir(dir).unwrap().count(), 3, "{fault}");
        });
    }
}

#[test]
fn reordered_hashes_and_torn_header_can_be_recovered() {
    packed_fixture(tempdir().unwrap().path(), 16, 0, |client, dir, layout| {
        let path = dir.join(FILES[0]);
        let mut a = fs::read(&path).unwrap();
        let blocks = u64::from_le_bytes(a[536..544].try_into().unwrap()) as usize;
        let hashes = u64::from_le_bytes(a[blocks + 32..blocks + 40].try_into().unwrap()) as usize;
        a[hashes..hashes + 96].rotate_left(32);
        fs::write(&path, a).unwrap();
        let original = snapshot(dir);
        apply(client, Action::Install, layout).unwrap();
        fs::rename(backup(dir, Status::Enabled), backup(dir, Status::Interrupted)).unwrap();
        let mut a = fs::read(&path).unwrap();
        a[520] = original[0].0[520];
        a.truncate(original[0].0.len() + 12);
        fs::write(path, a).unwrap();
        apply(client, Action::Recover, layout).unwrap();
        assert_eq!(snapshot(dir), original);
    });
}

#[test]
fn client_data_lock_lasts_exactly_as_long_as_the_owner() {
    let dir = tempdir().unwrap();
    let path = dir.path().join("WildStar64.exe");
    fs::write(&path, b"stub").unwrap();
    let owner = lock(&path, false).unwrap();
    // On Unix a child between fork and exec can retain a duplicate of
    // the locked descriptor. Model that window without a timing race.
    #[cfg(unix)]
    let _inherited = owner.try_clone().unwrap();
    assert!(lock(&path, false).is_err());
    drop(owner);
    lock(&path, false).unwrap();
}

#[cfg(unix)]
#[test]
fn client_data_lock_reports_the_system_error_unless_busy() {
    use std::fs::TryLockError;
    let path = Path::new("Patch/ClientData.index");
    let busy = lock_error(path, TryLockError::WouldBlock).to_string();
    assert!(busy.contains("ClientData.index is in use"));
    let other = lock_error(path, TryLockError::Error(std::io::Error::other("test filesystem error"))).to_string();
    assert!(other.contains("ClientData.index") && other.contains("test filesystem error"));
    assert!(!other.contains("in use"));
}

#[test]
fn file_checks_report_what_was_verified_without_paths() {
    for which in [1, 2] {
        fixture(tempdir().unwrap().path(), |client, dir, layout| {
            let path = dir.join(FILES[which]);
            let mut bytes = fs::read(&path).unwrap();
            let expected = sha256_hex(&bytes);
            bytes[0] ^= 1;
            fs::write(&path, &bytes).unwrap();
            let before = snapshot(dir);
            let message = apply(client, Action::Install, layout).unwrap_err().to_string();
            assert!(message.contains(FILES[which]), "{message}");
            assert!(message.contains(&format!("{} bytes", bytes.len())));
            assert!(message.contains(&format!("actual SHA-256 {}", sha256_hex(&bytes))));
            assert!(message.contains(&format!("expected SHA-256 {expected}")));
            assert!(!message.contains(dir.to_str().unwrap()));
            assert_eq!(snapshot(dir), before);
            assert_eq!(status(client).unwrap(), Status::Absent);
        });
    }
}

#[test]
fn signed_table_digest_error_identifies_uncompressed_contents() {
    fixture(tempdir().unwrap().path(), |client, dir, layout| {
        let stock = patch_tests::colors();
        let mut edited = stock.clone();
        edited[196] = 5;
        let data = generate_patch(&stock, &edited).unwrap();
        let mut recipe: serde_json::Value = serde_json::from_slice(&data).unwrap();
        let expected = "1".repeat(64);
        recipe["sha256"] = serde_json::json!(expected);
        let pkg = named("colors", "1.0.0", recipe);
        let before = snapshot(dir);
        let message = change_with(client, Action::Install, layout, ("colors", "1.0.0"), Some(pkg), &keys())
            .unwrap_err()
            .to_string();
        assert!(message.contains("original Colors.tbl"), "{message}");
        assert!(message.contains(&format!("actual SHA-256 {}, expected SHA-256 {expected}", sha256_hex(&stock))));
        assert_eq!(snapshot(dir), before);
    });
}

#[test]
fn verification_is_read_only_across_install_disable_and_recovery() {
    packed_fixture(tempdir().unwrap().path(), 16, 128, |client, dir, layout| {
        let verify = |state: Status| {
            let before = snapshot(dir);
            let journal = || fs::read(backup(dir, state)).unwrap();
            let saved = (state != Status::Absent).then(journal);
            let result = verify::verify_with(client, &keys(), layout);
            assert_eq!(result.ok, state != Status::Interrupted, "{}", result.text);
            assert!(result.text.contains(&format!("DRED backup: {state:?}")));
            assert!(result.text.contains("blocks at") && result.text.contains("Hashes at"));
            assert!(result.text.contains(layout.catalog_digest));
            assert!(result.text.contains(&sha256_hex(&before[1].0)));
            assert!(result.text.contains(&sha256_hex(&before[2].0)));
            assert!(!result.text.contains(dir.parent().unwrap().to_str().unwrap()));
            assert_eq!(before, snapshot(dir));
            assert_eq!(saved, (state != Status::Absent).then(journal));
            assert_eq!(status(client).unwrap(), state);
        };
        verify(Status::Absent);
        apply(client, Action::Install, layout).unwrap();
        verify(Status::Enabled);
        apply(client, Action::Disable, layout).unwrap();
        verify(Status::Disabled);
        fs::rename(backup(dir, Status::Disabled), backup(dir, Status::Interrupted)).unwrap();
        verify(Status::Interrupted);
    });
}

#[test]
fn kcap_diagnostics_identify_unsupported_fields_without_writing() {
    packed_fixture(tempdir().unwrap().path(), 16, 0, |client, dir, layout| {
        let path = dir.join(FILES[0]);
        let stock = fs::read(&path).unwrap();
        let blocks = u64::from_le_bytes(stock[536..544].try_into().unwrap());
        for (offset, replacement, reason) in [
            (0, 0, "KCAP magic at byte 0: got 00434150, expected 4b434150"),
            (4, 2, "KCAP version at byte 4: got 2, expected 1"),
            (528, 17, "KCAP free space at byte 528: invalid size 17 bytes"),
            (552, 3, "KCAP info block at byte 552: got 3, expected 1"),
        ] {
            let mut data = stock.clone();
            data[offset] = replacement;
            data[32..39].copy_from_slice(b"private");
            fs::write(&path, data).unwrap();
            let before = snapshot(dir);
            let report = verify::verify_with(client, &keys(), layout);
            let (details, failure) = report.text.split_once("FAIL · ").unwrap();
            assert!(!report.ok && failure.contains(reason), "{}", report.text);
            assert!(details.contains(&format!("Declared {} bytes, blocks at {blocks}, count 6", stock.len())));
            assert!(details.contains("KCAP magic") && details.contains("free bytes") && details.contains("info block"));
            assert!(!details.contains("Block capacity"));
            let error = apply(client, Action::Install, layout).unwrap_err().to_string();
            assert!(error.contains(reason), "{error}");
            for message in [&report.text, &error] {
                assert!(!message.contains(dir.parent().unwrap().to_str().unwrap()));
                assert!(!message.contains("private"));
            }
            assert_eq!(snapshot(dir), before);
            assert_eq!(status(client).unwrap(), Status::Absent);
        }
        fs::write(&path, &stock[..559]).unwrap();
        let report = verify::verify_with(client, &keys(), layout);
        assert!(!report.ok && report.text.contains("truncated KCAP header"));
        assert!(!report.text.contains("Declared") && !report.text.contains("KCAP magic"));
    });
}

#[test]
fn verification_reports_missing_or_changed_files_without_paths() {
    fixture(tempdir().unwrap().path(), |client, dir, layout| {
        let original = snapshot(dir);
        for (i, at) in [(0, 656), (1, 0), (2, 0)] {
            let path = dir.join(FILES[i]);
            let mut bytes = original[i].0.clone();
            bytes[at] ^= 1;
            fs::write(&path, bytes).unwrap();
            let before = snapshot(dir);
            let result = verify::verify_with(client, &keys(), layout);
            assert!(!result.ok && result.text.contains(&format!("FAIL · {}", FILES[i])), "{}", result.text);
            assert!(result.text.contains("actual SHA-256"));
            assert_eq!(snapshot(dir), before);
            fs::write(path, &original[i].0).unwrap();
        }
        fs::remove_file(dir.join(FILES[1])).unwrap();
        let result = verify::verify_with(client, &keys(), layout);
        assert!(!result.ok && result.text.contains("ClientData.index: missing"));
        assert!(result.text.contains(layout.parent_digest));
        assert!(!result.text.contains(dir.parent().unwrap().to_str().unwrap()));
        assert!(!dir.join(FILES[1]).exists());
        fs::write(dir.join(FILES[1]), &original[1].0).unwrap();
        fs::write(backup(dir, Status::Enabled), b"private backup contents").unwrap();
        let result = verify::verify_with(client, &keys(), layout);
        assert!(!result.ok && result.text.contains("backup ZIP directory"));
        assert!(!result.text.contains("private backup contents"));
    });
}

// A synthetic English resource with three IDs and two kinds of placeholder.
fn english_fixture(run: impl FnOnce(&Path, &Path, &Layout)) {
    fixture(tempdir().unwrap().path(), |client, dir, base| {
        let packed = hex::decode(concat!(
            "5d00008000002c1146ce3e2fee50f3c934a48abe9dd38eabb7f5d054c118a07aa97c4cec2e27153d95603f0dec90e822",
            "2bd1cdafeb612f7493b7f75575d2262c60756287f835392250f718975c6365f5bce1a6a9bfffffe8530000"
        ))
        .unwrap();
        let mut archive = vec![0; 1032];
        let mut index = vec![0; 56];
        archive[520..528].copy_from_slice(&1032u64.to_le_bytes());
        archive[544] = 1;
        archive[632] = 1;
        archive[832..832 + packed.len()].copy_from_slice(&packed);
        index[4] = 5;
        index[16..24].copy_from_slice(&272u64.to_le_bytes());
        index[24..32].copy_from_slice(&(packed.len() as u64).to_le_bytes());
        index[32..52].copy_from_slice(&Sha1::digest(&packed));
        let mut parent = fs::read(dir.join(FILES[2])).unwrap();
        parent.resize(136, 0);
        parent.copy_within(8..16, 88);
        parent[112..132].copy_from_slice(&Sha1::digest(&index));
        fs::write(dir.join(FILES[2]), &parent).unwrap();
        fs::write(dir.join(EN_FILES[0]), &archive).unwrap();
        fs::write(dir.join(EN_FILES[1]), &index).unwrap();
        let english = language::Profile {
            size: 1032,
            blocks: 640,
            block_count: 1,
            hashes: 720,
            hash_count: 1,
            packed_at: 832,
            index_len: 56,
            entry: 0,
            parent: 80,
            header_digest: &sha256_hex(&archive[..640]),
            blocks_digest: &sha256_hex(&archive[640..656]),
            hashes_digest: &sha256_hex(&archive[720..752]),
            index_digest: &sha256_hex(&index),
            packed_digest: &sha256_hex(&packed),
        };
        run(client, dir, &Layout { english, parent_len: 136, parent_digest: &sha256_hex(&parent), ..*base })
    })
}

fn dictionary(version: &str, value: &str) -> Package {
    let mut pack = named(
        "dictionary",
        version,
        serde_json::json!({"format":3,"build":16042,"strings":{"1":value,"2":"missing argument"}}),
    );
    pack.release.min_dred = "0.2.8".into();
    pack
}

#[test]
fn language_pack_updates_and_restores_beside_tables() {
    english_fixture(|client, dir, layout| {
        let en = || EN_FILES.map(|f| fs::read(dir.join(f)).unwrap());
        let before = en();
        let original = snapshot(dir);
        let change = |action, version: &str, incoming| {
            change_with(client, action, layout, ("dictionary", version), incoming, &keys())
        };
        change(Action::Install, "1.0.0", Some(dictionary("1.0.0", "Hola $(player.name) ☀"))).unwrap();
        let first = en();
        let text = String::from_utf16(
            &first[0][1040 + 192..first[0].len() - 8]
                .as_chunks::<2>()
                .0
                .iter()
                .map(|p| u16::from_le_bytes([p[0], p[1]]))
                .collect::<Vec<_>>(),
        )
        .unwrap();
        assert!(text.contains("Hola $(player.name) ☀") && text.contains("%s wins") && text.contains("Stay"));
        assert!(info(Some(client), &keys()).items[0].table.contains("1 kept in English"));
        assert_eq!(&snapshot(dir)[2].0[112..132], &Sha1::digest(&first[1])[..]);
        apply(client, Action::Install, layout).unwrap();
        assert_eq!(en(), first);
        let table = snapshot(dir)[0].0.clone();
        change(Action::Disable, "1.0.0", None).unwrap();
        assert_eq!(en(), before);
        assert_eq!(snapshot(dir)[0].0, table);
        change(Action::Update, "1.0.1", Some(dictionary("1.0.1", "Hej $(player.name)"))).unwrap();
        assert_eq!(en(), before);
        change(Action::Enable, "1.0.1", None).unwrap();
        assert_ne!(en(), first);
        assert!(verify::verify_with(client, &keys(), layout).ok);
        change(Action::Remove, "1.0.1", None).unwrap();
        assert_eq!(en(), before);
        assert_eq!(snapshot(dir)[0].0, table);
        apply(client, Action::Remove, layout).unwrap();
        assert_eq!(snapshot(dir), original);
    });
}

#[test]
fn language_pack_refuses_unknown_ids_modified_files_and_conflicts_and_recovers_partial_writes() {
    english_fixture(|client, dir, layout| {
        let original = snapshot(dir);
        let archive = dir.join(EN_FILES[0]);
        let before = fs::read(&archive).unwrap();
        let change = |action, incoming| change_with(client, action, layout, ("dictionary", "1.0.0"), incoming, &keys());
        let pkg = || Some(dictionary("1.0.0", "Hola $(player.name)"));
        for strings in
            [serde_json::json!({"4":"x"}), serde_json::json!({"1":"lost name"}), serde_json::json!({"2":"%s\0"})]
        {
            assert!(change(
                Action::Install,
                Some(named("dictionary", "1.0.0", serde_json::json!({"format":3,"build":16042,"strings":strings})))
            )
            .is_err());
        }
        for offset in [300, 640, 656, 720, 752, 832] {
            let mut bad = before.clone();
            bad[offset] ^= 1;
            fs::write(&archive, &bad).unwrap();
            assert!(change(Action::Install, pkg()).is_err());
            assert_eq!(fs::read(&archive).unwrap(), bad);
            assert_eq!(snapshot(dir), original);
        }
        apply(client, Action::Install, layout).unwrap();
        let active = snapshot(dir);
        let mut conflict = before.clone();
        conflict[656] = 1;
        fs::write(&archive, conflict).unwrap();
        assert!(change(Action::Install, pkg()).is_err());
        assert_eq!(snapshot(dir), active);
        apply(client, Action::Remove, layout).unwrap();
        fs::write(&archive, &before).unwrap();
        change(Action::Install, pkg()).unwrap();
        let other = named("other", "1.0.0", serde_json::json!({"format":3,"build":16042,"strings":{"3":"x"}}));
        assert!(change_with(client, Action::Install, layout, ("other", "1.0.0"), Some(other), &keys()).is_err());
        fs::rename(backup(dir, Status::Enabled), backup(dir, Status::Interrupted)).unwrap();
        OpenOptions::new().write(true).open(&archive).unwrap().set_len(1094).unwrap();
        change(Action::Recover, None).unwrap();
        assert_eq!(fs::read(&archive).unwrap(), before);
        assert_eq!(snapshot(dir), original);
        change(Action::Remove, None).unwrap();
    });
}
