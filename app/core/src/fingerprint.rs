//! Addon fingerprints (spec 6.1), computed exactly as the server does: one line
//! per file, "path<TAB>sha256<LF>", sorted by path, hashed with SHA-256. Paths
//! are under the addons folder ("Folder/sub/name"), with "/" between parts and
//! their case kept; folders are not files.

use sha2::{Digest, Sha256};
use std::fs;
use std::io;
use std::path::Path;

#[derive(Clone, Debug, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub struct FileSum {
    pub path: String,
    pub sha256: String,
    pub size: u64,
}

/// Combines file sums into a folder's fingerprint.
pub fn folder_sum(files: &[FileSum]) -> String {
    let mut sorted: Vec<&FileSum> = files.iter().collect();
    sorted.sort_by(|a, b| a.path.as_bytes().cmp(b.path.as_bytes()));
    let mut h = Sha256::new();
    for f in sorted {
        h.update(f.path.as_bytes());
        h.update(b"\t");
        h.update(f.sha256.as_bytes());
        h.update(b"\n");
    }
    hex::encode(h.finalize())
}

/// Hashes every file under `addons/folder`. Links are skipped: the app never
/// follows one out of the addons folder, and no release holds one.
pub fn fingerprint_dir(addons: &Path, folder: &str) -> io::Result<(Vec<FileSum>, String)> {
    let mut out = Vec::new();
    walk(&addons.join(folder), folder, &mut out)?;
    let sum = folder_sum(&out);
    Ok((out, sum))
}

fn walk(dir: &Path, rel: &str, out: &mut Vec<FileSum>) -> io::Result<()> {
    for entry in fs::read_dir(dir)? {
        let entry = entry?;
        let name = entry.file_name();
        let name = name
            .to_str()
            .ok_or_else(|| io::Error::new(io::ErrorKind::InvalidData, format!("a file name in {rel} is not text")))?;
        let path = format!("{rel}/{name}");
        let kind = entry.file_type()?;
        if kind.is_symlink() {
            continue;
        }
        if kind.is_dir() {
            walk(&entry.path(), &path, out)?;
        } else if kind.is_file() {
            let (sha256, size) = hash_file(&entry.path())?;
            out.push(FileSum { path, sha256, size });
        }
    }
    Ok(())
}

pub(crate) fn hash_file(p: &Path) -> io::Result<(String, u64)> {
    let mut f = fs::File::open(p)?;
    let mut h = Sha256::new();
    let size = io::copy(&mut f, &mut h)?;
    Ok((hex::encode(h.finalize()), size))
}

/// The SHA-256 of some bytes, in lower-case hex.
pub fn sha256_hex(data: &[u8]) -> String {
    hex::encode(Sha256::digest(data))
}

#[cfg(test)]
mod tests {
    use super::*;

    // Worked out with sha256sum, following the server's addonzip.FolderSum.
    const TOC: &str = "f5ba3f9021c136fb986f99490edd58a144e20d0d4e990f8ce5570cf9d098bf7f";
    const MAIN: &str = "cc42155088fca5730758db72b2a5bca33112a941dfaa2d43098ec422ce4ea213";
    const FOLDER: &str = "94e0cbef0756b47be6d74eb48634450b310ecf410265987613151cd44a07c5cd";

    #[test]
    fn matches_the_server() {
        let d = tempfile::tempdir().unwrap();
        fs::create_dir_all(d.path().join("Kit/Lua")).unwrap();
        fs::write(d.path().join("Kit/toc.xml"), "<Addon/>\n").unwrap();
        fs::write(d.path().join("Kit/Lua/main.lua"), "print(1)\n").unwrap();
        let (files, sum) = fingerprint_dir(d.path(), "Kit").unwrap();
        assert_eq!(sum, FOLDER);
        let mut files = files;
        files.sort_by(|a, b| a.path.cmp(&b.path));
        assert_eq!(files[0], FileSum { path: "Kit/Lua/main.lua".into(), sha256: MAIN.into(), size: 9 });
        assert_eq!(files[1], FileSum { path: "Kit/toc.xml".into(), sha256: TOC.into(), size: 9 });
    }

    #[test]
    fn order_does_not_matter() {
        let a = FileSum { path: "K/a".into(), sha256: "1".into(), size: 1 };
        let b = FileSum { path: "K/B".into(), sha256: "2".into(), size: 1 };
        assert_eq!(folder_sum(&[a.clone(), b.clone()]), folder_sum(&[b, a]));
    }
}
