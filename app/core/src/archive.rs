//! Reading release zips safely (spec 6.3: the app re-checks archive safety
//! itself, whatever the server checked). Files are written only into a fresh
//! staging folder; the manager moves them into place afterwards.

use crate::api::ReleaseFile;
use crate::error::{Error, Result};
use crate::fingerprint::{folder_sum, FileSum};
use sha2::{Digest, Sha256};
use std::collections::{BTreeSet, HashSet};
use std::fs;
use std::io::{self, Read, Write};
use std::path::Path;

/// The server's own limits (internal/addonzip).
pub const MAX_ENTRIES: usize = 5000;
pub const MAX_EXPANDED: u64 = 200 << 20;

/// What a zip held, once extracted.
#[derive(Debug)]
pub struct Extracted {
    /// Its top-level folders, each one addon folder.
    pub folders: Vec<String>,
    pub files: Vec<FileSum>,
    pub folder_sha256: String,
}

/// Whether a path in a zip may be written: relative, "/" between parts, no
/// empty, "." or ".." part, no drive letter, backslash or NUL. The same rule as
/// the server's.
pub fn safe_name(name: &str) -> bool {
    if name.is_empty() || name.starts_with('/') || name.contains(['\\', ':', '\0']) {
        return false;
    }
    name.trim_end_matches('/').split('/').all(|el| !el.is_empty() && el != "." && el != "..")
}

/// Names Windows will not create, whatever the extension.
pub(crate) fn reserved(el: &str) -> bool {
    let stem = el.split('.').next().unwrap_or("").to_ascii_uppercase();
    matches!(stem.as_str(), "CON" | "PRN" | "AUX" | "NUL")
        || (stem.len() == 4
            && (stem.starts_with("COM") || stem.starts_with("LPT"))
            && stem.as_bytes()[3].is_ascii_digit())
        || el.ends_with('.')
        || el.ends_with(' ')
}

/// Extracts `data` into `staging`, which must be an empty folder. Every file
/// must sit inside a top-level folder; links, unsafe names, names that differ
/// only in case and archives over the limits are refused.
pub fn extract(data: &[u8], staging: &Path) -> Result<Extracted> {
    let files = unpack(data, staging, |name, parts| {
        if parts.len() < 2 {
            return Err(Error::Unsafe(format!("{name} is not inside an addon folder")));
        }
        if parts[0].starts_with('.') {
            return Err(Error::Unsafe(format!("{name}: an addon folder cannot start with a dot")));
        }
        Ok(())
    })?;
    let folders: BTreeSet<String> = files.iter().filter_map(|f| f.path.split('/').next()).map(str::to_string).collect();
    let lower: HashSet<String> = folders.iter().map(|f| f.to_lowercase()).collect();
    if lower.len() < folders.len() {
        return Err(Error::Unsafe("the zip holds addon folders that differ only in case".into()));
    }
    let folder_sha256 = folder_sum(&files);
    Ok(Extracted { folders: folders.into_iter().collect(), files, folder_sha256 })
}

/// Extracts a native mod's zip into `staging`, which must be an empty folder.
/// It must hold exactly the files its release declares, with their hashes.
pub fn extract_declared(data: &[u8], staging: &Path, declared: &[ReleaseFile]) -> Result<()> {
    let files = unpack(data, staging, |name, _| {
        if declared.iter().any(|d| d.name == name) {
            return Ok(());
        }
        Err(Error::Unsafe(format!("{name} is not among the files the release declares")))
    })?;
    for d in declared {
        if !files.iter().any(|f| f.path == d.name && f.sha256 == d.sha256) {
            return Err(Error::Unsafe(format!("{} is missing or not the file the release declares", d.name)));
        }
    }
    Ok(())
}

/// Writes a zip's files into `staging`, each once `allow` has let its name
/// through. Links, unsafe names and archives over the limits are refused.
fn unpack(data: &[u8], staging: &Path, allow: impl Fn(&str, &[&str]) -> Result<()>) -> Result<Vec<FileSum>> {
    if fs::read_dir(staging)?.next().is_some() {
        return Err(Error::Refused("the staging folder is not empty".into()));
    }
    let mut zip = zip::ZipArchive::new(io::Cursor::new(data))?;
    if zip.is_empty() {
        return Err(Error::Unsafe("the zip holds no files".into()));
    }
    if zip.len() > MAX_ENTRIES {
        return Err(Error::Unsafe(format!("the zip holds more than {MAX_ENTRIES} entries")));
    }
    let mut seen = HashSet::new();
    let mut files = Vec::new();
    let mut left = MAX_EXPANDED;
    for i in 0..zip.len() {
        let mut f = zip.by_index(i)?;
        let name = f.name().to_string();
        if !safe_name(&name) {
            return Err(Error::Unsafe(format!("unsafe path {name:?}")));
        }
        if f.unix_mode().is_some_and(|m| m & 0o170000 == 0o120000) {
            return Err(Error::Unsafe(format!("{name} is a link")));
        }
        let parts: Vec<&str> = name.trim_end_matches('/').split('/').collect();
        if let Some(bad) = parts.iter().find(|p| reserved(p)) {
            return Err(Error::Unsafe(format!("{name}: {bad:?} is not a name Windows allows")));
        }
        if !seen.insert(name.trim_end_matches('/').to_lowercase()) {
            return Err(Error::Unsafe(format!("{name} is in the zip twice (ignoring case)")));
        }
        if f.is_dir() {
            continue;
        }
        allow(&name, &parts)?;
        let dest = parts.iter().fold(staging.to_path_buf(), |p, el| p.join(el));
        if let Some(dir) = dest.parent() {
            fs::create_dir_all(dir)?;
        }
        let mut out = fs::OpenOptions::new().write(true).create_new(true).open(&dest)?;
        let mut h = Sha256::new();
        let mut size = 0u64;
        let mut buf = [0u8; 64 * 1024];
        let mut limited = (&mut f).take(left + 1);
        loop {
            let n = limited.read(&mut buf).map_err(|e| Error::Unsafe(format!("{name}: {e}")))?;
            if n == 0 {
                break;
            }
            size += n as u64;
            if size > left {
                return Err(Error::Unsafe(format!("the zip expands to more than {} MB", MAX_EXPANDED >> 20)));
            }
            h.update(&buf[..n]);
            out.write_all(&buf[..n])?;
        }
        left -= size;
        files.push(FileSum { path: parts.join("/"), sha256: hex::encode(h.finalize()), size });
    }
    if files.is_empty() {
        return Err(Error::Unsafe("the zip holds no files".into()));
    }
    Ok(files)
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use zip::write::SimpleFileOptions;

    pub fn make_zip(entries: &[(&str, &[u8])]) -> Vec<u8> {
        let mut w = zip::ZipWriter::new(io::Cursor::new(Vec::new()));
        for (name, body) in entries {
            if name.ends_with('/') {
                w.add_directory(*name, SimpleFileOptions::default()).unwrap();
            } else {
                w.start_file(*name, SimpleFileOptions::default()).unwrap();
                w.write_all(body).unwrap();
            }
        }
        w.finish().unwrap().into_inner()
    }

    #[test]
    fn extracts_and_fingerprints() {
        let d = tempfile::tempdir().unwrap();
        let z = make_zip(&[("Kit/", b""), ("Kit/toc.xml", b"<Addon/>\n"), ("Kit/Lua/main.lua", b"print(1)\n")]);
        let x = extract(&z, d.path()).unwrap();
        assert_eq!(x.folders, vec!["Kit"]);
        assert_eq!(x.folder_sha256, "94e0cbef0756b47be6d74eb48634450b310ecf410265987613151cd44a07c5cd");
        assert_eq!(fs::read(d.path().join("Kit/Lua/main.lua")).unwrap(), b"print(1)\n");
    }

    #[test]
    fn extracts_several_folders() {
        let d = tempfile::tempdir().unwrap();
        let z = make_zip(&[("UI_Map/toc.xml", b"2"), ("UI/toc.xml", b"1")]);
        let x = extract(&z, d.path()).unwrap();
        assert_eq!(x.folders, vec!["UI", "UI_Map"]);
        assert_eq!(x.files.len(), 2);
        assert_eq!(fs::read(d.path().join("UI_Map/toc.xml")).unwrap(), b"2");
    }

    #[test]
    fn refuses_unsafe() {
        for (name, why) in [
            ("../evil.lua", "parent"),
            ("/abs/x", "absolute"),
            ("Kit\\x.lua", "backslash"),
            ("C:/x", "drive"),
            ("loose.lua", "outside a folder"),
            (".hidden/x", "dot folder"),
            ("Kit/CON.txt", "reserved"),
            ("Kit/x. ", "trailing"),
        ] {
            let d = tempfile::tempdir().unwrap();
            let z = make_zip(&[(name, b"x")]);
            assert!(extract(&z, d.path()).is_err(), "{why}: {name}");
        }
        let d = tempfile::tempdir().unwrap();
        let z = make_zip(&[("Kit/a.lua", b"1"), ("Kit/A.lua", b"2")]);
        assert!(extract(&z, d.path()).is_err(), "case clash");
        let d = tempfile::tempdir().unwrap();
        let z = make_zip(&[("Kit/a.lua", b"1"), ("kit/b.lua", b"2")]);
        assert!(extract(&z, d.path()).is_err(), "folders differ in case");
        let d = tempfile::tempdir().unwrap();
        assert!(extract(b"not a zip", d.path()).is_err());
    }

    #[test]
    fn refuses_links() {
        let mut w = zip::ZipWriter::new(io::Cursor::new(Vec::new()));
        w.add_symlink("Kit/link", "/etc/passwd", SimpleFileOptions::default()).unwrap();
        let z = w.finish().unwrap().into_inner();
        let d = tempfile::tempdir().unwrap();
        assert!(extract(&z, d.path()).is_err());
    }

    #[test]
    fn names() {
        assert!(safe_name("Kit/toc.xml"));
        assert!(safe_name("Kit/"));
        assert!(!safe_name("Kit//x"));
        assert!(!safe_name("Kit/./x"));
        assert!(reserved("com1.txt") && reserved("nul") && !reserved("console.lua"));
    }
}
