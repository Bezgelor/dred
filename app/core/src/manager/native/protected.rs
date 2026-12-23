//! A shell operation can stop between files, including when a player declines
//! a second prompt. Verify the result on disk before recording a new version.
use super::*;

type Move = (PathBuf, PathBuf);

fn matches(path: &Path, digest: &str) -> bool {
    fs::symlink_metadata(path).is_ok_and(|m| m.is_file()) && hash_file(path).is_ok_and(|(h, _)| h == digest)
}

pub(super) fn commit(
    client: &Path,
    moves: &[Move],
    scratch: &mut Option<Scratch>,
    mut transfer: impl FnMut(&Path, &[Move]) -> Result<()>,
) -> Result<()> {
    let mut old = HashSet::new();
    let mut hashes = Vec::new();
    for (from, to) in moves {
        if !fs::symlink_metadata(from)?.is_file() || (to.try_exists()? && !old.contains(to)) {
            return Err(Error::Refused(format!(
                "Check {} before trying again. DRED won’t overwrite other files.",
                to.display()
            )));
        }
        if from.starts_with(client) {
            old.insert(from.clone());
        }
        hashes.push(hash_file(from)?.0);
    }
    let error = match transfer(client, moves) {
        Ok(())
            if moves.iter().zip(&hashes).all(|((from, to), h)| {
                matches(to, h) && (!from.starts_with(client) || !from.exists() || moves.iter().any(|(_, p)| p == from))
            }) =>
        {
            return Ok(())
        }
        Ok(()) => Error::Refused("Windows did not finish the file operation.".into()),
        Err(e) => e,
    };

    // Reverse only completed steps. Incoming files were copied, so put any
    // partial install in a separate empty folder, never over the staged source.
    let mut undo = Vec::new();
    let mut vacated = HashSet::new();
    for (i, ((from, to), h)) in moves.iter().zip(&hashes).enumerate().rev() {
        if !matches(to, h) {
            continue;
        }
        if !from.starts_with(client) {
            // When replacing an identical file the old one may still be in place.
            if moves.iter().any(|(src, dst)| src == to && !dst.exists()) {
                continue;
            }
            if let Some(s) = scratch.as_ref() {
                undo.push((to.clone(), s.0.join(format!("discard-{i}"))));
                vacated.insert(to);
            }
        } else if !from.exists() || vacated.contains(from) {
            undo.push((to.clone(), from.clone()));
        }
    }
    if !undo.is_empty() {
        let _ = transfer(client, &undo);
    }
    for ((from, to), h) in moves.iter().zip(&hashes) {
        if (from.starts_with(client) && !matches(from, h))
            || (!old.contains(to) && to.starts_with(client) && to.exists())
        {
            if let Some(s) = scratch.take() {
                let err = stranded(error, &s.0);
                std::mem::forget(s);
                return Err(err);
            }
            return Err(Error::Refused(format!("{error} Check {} before trying again.", client.display())));
        }
    }
    Err(error)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_collision_stops_before_requesting_approval() {
        let root = tempfile::tempdir().unwrap();
        let client = root.path().join("Client64");
        fs::create_dir(&client).unwrap();
        let stage = Scratch::new(root.path(), "test").unwrap();
        let dll = client.join("version.dll");
        let new = stage.0.join("new");
        fs::write(&dll, "manual").unwrap();
        fs::write(&new, "new").unwrap();
        let moves = [(new, dll.clone())];
        let result = commit(&client, &moves, &mut Some(stage), |_, _| panic!("asked for approval"));
        assert!(result.is_err());
        assert_eq!(fs::read(&dll).unwrap(), b"manual");
    }

    #[test]
    fn a_cancelled_restore_keeps_the_only_copy() {
        let root = tempfile::tempdir().unwrap();
        let client = root.path().join("Client64");
        fs::create_dir(&client).unwrap();
        let stage = Scratch::new(root.path(), "test").unwrap();
        let old = stage.0.join("old");
        let dll = client.join("version.dll");
        fs::write(&dll, "original").unwrap();
        let moves = [(dll.clone(), old.clone())];
        let error = commit(&client, &moves, &mut Some(stage), |_, files| {
            if files[0].0 == dll {
                fs::rename(&dll, &old)?;
            }
            Err(Error::Refused("cancelled".into()))
        })
        .unwrap_err();
        assert!(error.to_string().contains(&old.parent().unwrap().display().to_string()));
        assert_eq!(fs::read(&old).unwrap(), b"original");
    }

    #[test]
    fn cancellation_between_files_restores_the_old_copy() {
        for stop in 0..=3 {
            let root = tempfile::tempdir().unwrap();
            let client = root.path().join("Client64");
            fs::create_dir(&client).unwrap();
            let stage = Scratch::new(root.path(), "test").unwrap();
            let dll = client.join("version.dll");
            let notice = client.join("notice.txt");
            let new = stage.0.join("new");
            let text = stage.0.join("text");
            fs::write(&dll, "old").unwrap();
            fs::write(&new, "new").unwrap();
            fs::write(&text, "license").unwrap();
            let moves = [(dll.clone(), stage.0.join("old")), (new, dll.clone()), (text, notice.clone())];
            let mut first = true;
            let result = commit(&client, &moves, &mut Some(stage), |client, batch| {
                for (i, (from, to)) in batch.iter().enumerate() {
                    if first && i == stop {
                        first = false;
                        return Err(Error::Refused("cancelled".into()));
                    }
                    assert!(!to.exists());
                    if from.starts_with(client) {
                        fs::rename(from, to)?;
                    } else {
                        fs::copy(from, to)?;
                    }
                }
                Ok(())
            });
            assert_eq!(result.is_ok(), stop == 3);
            assert_eq!(fs::read_to_string(&dll).unwrap(), if stop == 3 { "new" } else { "old" });
            assert_eq!(notice.exists(), stop == 3);
        }
    }
}
