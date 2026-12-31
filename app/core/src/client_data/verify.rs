//! Read-only support report. Never include local paths, package text or raw OS
//! messages. Open only the configured client's fixed files and never call apply.
use super::*;
use crate::fingerprint::sha256_hex;
use std::fmt::Write as _;

#[derive(Serialize)]
pub struct Verification {
    pub ok: bool,
    pub text: String,
}

pub fn verify_installation(client: &Path, keys: &Keys) -> Verification {
    verify_with(client, keys, &BUILD)
}

pub(super) fn verify_with(client: &Path, keys: &Keys, layout: &layout::Layout) -> Verification {
    let mut text = format!(
        "DRED {} ({}, {}) · Client Data · WildStar 16042\n",
        env!("CARGO_PKG_VERSION"),
        std::env::consts::OS,
        std::env::consts::ARCH
    );
    let ok = match inspect(client, keys, layout, &mut text) {
        Ok(()) => {
            text.push_str("PASS · Layout, catalogue, indexes and checked tables match.");
            true
        }
        Err(reason) => {
            text.push_str("FAIL · ");
            text.push_str(&reason);
            false
        }
    };
    Verification { ok, text }
}

// Only FileCheck emits this fixed diagnostic. Other errors may originate in a
// ZIP, manifest, or filesystem and must not be copied into the shared report.
fn detail(error: Error, fallback: &str) -> String {
    if let Error::Refused(message) = error {
        if let Some((_, line)) = message.split_once("\nClient Data check: ") {
            return line.to_owned();
        }
    }
    fallback.to_owned()
}

fn inspect(client: &Path, keys: &Keys, layout: &layout::Layout, text: &mut String) -> std::result::Result<(), String> {
    let dir = checked_folder(client).map_err(|e| match e {
        Error::Refused(s) if s.starts_with("Close WildStar") => "Close WildStar and its launcher and try again.",
        _ => "Check the Client64 folder and the Patch folder beside it. Close WildStar and its launcher.",
    })?;
    let _game = lock(&client.join("WildStar64.exe"), false)
        .map_err(|_| "Cannot open WildStar64.exe. Check the folder and close the game.")?;
    let backups = installed(&dir);
    match &backups {
        Ok((state, _)) => {
            let _ = writeln!(text, "DRED backup: {state:?}");
        }
        Err(_) => text.push_str("DRED backup: unreadable or conflicting\n"),
    }
    let mut open = |name: &str| {
        let mut file = match lock(&dir.join(name), false) {
            Ok(file) => file,
            Err(e) => {
                let reason = match &e {
                    Error::Io(err) if err.kind() == std::io::ErrorKind::NotFound => "missing",
                    _ => "cannot open safely or in use",
                };
                let _ = writeln!(text, "{name}: {}", detail(e, reason));
                return None;
            }
        };
        let len = file.metadata().ok()?.len();
        let _ = write!(text, "{name}: {len} bytes");
        // Limit the read even if an index was replaced with a very large file.
        if name != FILES[0] && len <= BUILD.index_len as u64 * 2 {
            if let Ok(data) = read(&mut file, 0, len as usize) {
                let _ = write!(text, ", SHA-256 {}", sha256_hex(&data));
            }
        }
        text.push('\n');
        Some(file)
    };
    let [archive, index, parent] = FILES.map(&mut open);
    let mut archive = archive.ok_or("Cannot check ClientData.archive.")?;
    let mut files = Vec::new();
    if matches!(&backups,Ok((_,Some(b))) if b.language.is_some()) {
        for name in EN_FILES {
            files.push(open(name).ok_or("Cannot check English language files.")?);
        }
    }
    let directory = archive::Directory::inspect(&mut archive, layout.count, layout.catalog_digest, |line| {
        let _ = writeln!(text, "{line}");
    })
    .map_err(|e| detail(e, "Cannot read the archive directory."))?;
    text.push_str("Archive layout and original catalogue: OK\n");
    files.splice(
        ..0,
        [archive, index.ok_or("Cannot check ClientData.index.")?, parent.ok_or("Cannot check Patch.index.")?],
    );
    let (state, bundle) = backups.map_err(|e| detail(e, "Check the DRED backup. Keep all backups in place."))?;
    let bundle = bundle.unwrap_or_default();
    let plan = layout
        .build_plan(&mut files, &bundle, keys, Some(directory))
        .map_err(|e| detail(e, "Unable to verify the indexes, tables or signed backup."))?;
    // Compare current edits and the entire recovery journal, not just the
    // normalized stock indexes. Interrupted changes are never a clean pass.
    plan.validate(&mut files, state).map_err(|e| detail(e, "Game data differs from the expected state."))?;
    if state != Status::Absent {
        plan.verify_journal(&backup(&dir, state)).map_err(|e| detail(e, "Backup verification failed."))?;
        text.push_str("Backup contents: OK\n");
    }
    if state == Status::Interrupted {
        return Err("Interrupted change. Use Restore original in My Addons before playing.".into());
    }
    Ok(())
}
