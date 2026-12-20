//! An addon's saved settings (spec 6.1). WildStar keeps them beside the addons
//! folder, in AddonSaveData/<account>/[<realm>/<character>/], one file per
//! addon and level: "<Addon>_<number>_<Level>.xml". An addon's name is its
//! folder's name: DRED takes no release where the two differ.

use crate::error::Result;
use crate::state;
use std::fs;
use std::path::{Path, PathBuf};

/// Where the game keeps saved settings, given the addons folder.
pub fn save_dir(addons: &Path) -> Option<PathBuf> {
    addons.parent().map(|p| p.join("AddonSaveData"))
}

/// Whether a settings file is the addon's, and not that of one whose name
/// only starts the same way.
fn belongs(file: &str, addon: &str) -> bool {
    let Some((head, rest)) = file.split_at_checked(addon.len()) else { return false };
    let Some(rest) = rest.strip_prefix('_') else { return false };
    let Some((number, level)) = rest.split_once('_') else { return false };
    let Some((level, ext)) = level.split_once('.') else { return false };
    head.eq_ignore_ascii_case(addon)
        && !number.is_empty()
        && number.bytes().all(|b| b.is_ascii_digit())
        && !level.is_empty()
        && level.bytes().all(|b| b.is_ascii_alphabetic())
        && ext.eq_ignore_ascii_case("xml")
}

/// Copies the settings files of `addons` from one tree to the same places in
/// another, replacing what is there, and returns how many. A tree that does
/// not exist holds none. Links inside it are not followed.
pub fn copy(from: &Path, to: &Path, addons: &[String]) -> Result<usize> {
    let entries = match fs::read_dir(from) {
        Ok(d) => d,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(0),
        Err(e) => return Err(e.into()),
    };
    let mut n = 0;
    for e in entries {
        let e = e?;
        let (kind, dest) = (e.file_type()?, to.join(e.file_name()));
        if kind.is_dir() {
            n += copy(&e.path(), &dest, addons)?;
        } else if kind.is_file() && e.file_name().to_str().is_some_and(|f| addons.iter().any(|a| belongs(f, a))) {
            fs::create_dir_all(to)?;
            // Whole or not at all: the game must never find half a file.
            let tmp = dest.with_extension("dred-tmp");
            if let Err(e) = fs::copy(e.path(), &tmp).and_then(|_| state::rename(&tmp, &dest)) {
                let _ = fs::remove_file(&tmp);
                return Err(e.into());
            }
            n += 1;
        }
    }
    Ok(n)
}

/// Deletes the settings files of `addons` below `dir`, and returns how many.
pub fn delete(dir: &Path, addons: &[String]) -> Result<usize> {
    let entries = match fs::read_dir(dir) {
        Ok(d) => d,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(0),
        Err(e) => return Err(e.into()),
    };
    let mut n = 0;
    for e in entries {
        let e = e?;
        let kind = e.file_type()?;
        if kind.is_dir() {
            n += delete(&e.path(), addons)?;
        } else if kind.is_file() && e.file_name().to_str().is_some_and(|f| addons.iter().any(|a| belongs(f, a))) {
            fs::remove_file(e.path())?;
            n += 1;
        }
    }
    Ok(n)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn whose_file() {
        assert!(belongs("Kit_0_Acct.xml", "Kit"));
        assert!(belongs("kit_12_Char.xml", "Kit"));
        assert!(belongs("My_Kit_0_Gen.xml", "My_Kit"));
        for other in [
            "KitPlus_0_Acct.xml",
            "Kit_Plus_0_Acct.xml",
            "Kit_1_0_Char.xml",
            "Kit.xml",
            "Kit_0_Acct.txt",
            "Ki",
            "Kit__Acct.xml",
        ] {
            assert!(!belongs(other, "Kit"), "{other}");
        }
        assert!(belongs("Kit_1_0_Char.xml", "Kit_1"));
        assert!(!belongs("é_0_Acct.xml", "K"), "a name cut inside a letter");
    }

    #[test]
    fn copies_only_its_own() {
        let d = tempfile::tempdir().unwrap();
        let (from, to) = (d.path().join("from"), d.path().join("to"));
        fs::create_dir_all(from.join("acct/Realm/Someone")).unwrap();
        fs::write(from.join("acct/Kit_0_Acct.xml"), "a").unwrap();
        fs::write(from.join("acct/Realm/Someone/Kit_2_Char.xml"), "c").unwrap();
        fs::write(from.join("acct/Other_0_Acct.xml"), "o").unwrap();
        assert_eq!(copy(&from, &to, &["Kit".into()]).unwrap(), 2);
        assert_eq!(fs::read_to_string(to.join("acct/Realm/Someone/Kit_2_Char.xml")).unwrap(), "c");
        assert_eq!(fs::read_dir(to.join("acct")).unwrap().count(), 2);
        assert_eq!(copy(&d.path().join("none"), &to, &["Kit".into()]).unwrap(), 0);
    }
}
