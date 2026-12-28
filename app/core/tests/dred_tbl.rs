use std::{fs, process::Command};
use tempfile::tempdir;

#[test]
fn compare_preview_and_refuse_to_overwrite() {
    let dir = tempdir().unwrap();
    let original = dir.path().join("original.tbl");
    let edited = dir.path().join("edited.tbl");
    let output = dir.path().join("changes.json");
    let preview = dir.path().join("preview.tbl");

    let mut table = vec![0u8; 224];
    table[..4].copy_from_slice(b"LBTD");
    for (at, n) in [
        (8, 5u64),
        (24, 8),
        (32, 2),
        (40, 16),
        (48, 1),
        (56, 8),
        (64, 96),
        (72, 2),
        (80, 112),
        (112, 3),
        (128, 3),
        (136, 2),
        (144, 6),
        (152, 3),
    ] {
        table[at..at + 8].copy_from_slice(&n.to_le_bytes());
    }
    table[96..104].copy_from_slice(b"T\0e\0s\0t\0");
    table[160..168].copy_from_slice(b"I\0D\0\0\0x\0");
    table[192] = 1;
    table[208..212].fill(255);
    fs::write(&original, &table).unwrap();
    table[196] = 42;
    fs::write(&edited, &table).unwrap();

    let run = || Command::new(env!("CARGO_BIN_EXE_dred-tbl")).args([&original, &edited, &output]).output().unwrap();
    let result = run();
    assert!(result.status.success(), "{:?}", String::from_utf8_lossy(&result.stderr));
    let patch = fs::read_to_string(&output).unwrap();
    assert!(patch.contains("Test.tbl") && patch.contains("\"x\":42"));
    assert!(!run().status.success());
    assert_eq!(fs::read_to_string(&output).unwrap(), patch);
    assert!(Command::new(env!("CARGO_BIN_EXE_dred-tbl"))
        .arg("--preview")
        .args([original, output, preview.clone()])
        .status()
        .unwrap()
        .success());
    assert_eq!(fs::read(preview).unwrap(), table);
}
