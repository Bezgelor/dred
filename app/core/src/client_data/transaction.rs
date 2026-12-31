//! The backup name is also the transaction state. Only the recovery state
//! accepts a partial write, and it can only move back to stock.
use super::*;
use std::io::Cursor;
use zip::{write::SimpleFileOptions, ZipArchive, ZipWriter};

type Times = Vec<SystemTime>;

fn sync_dir(dir: &Path) -> Result<()> {
    #[cfg(unix)]
    File::open(dir)?.sync_all()?;
    #[cfg(not(unix))]
    let _ = dir;
    Ok(())
}

fn transition(dir: &Path, from: Status, to: Status) -> Result<()> {
    if from == to {
        return Ok(());
    }
    if to == Status::Absent {
        fs::remove_file(backup(dir, from))?;
    } else {
        check(!backup(dir, to).try_exists()?)?;
        fs::rename(backup(dir, from), backup(dir, to))?;
    }
    sync_dir(dir)
}

fn backup_check<'a>(path: &'a Path, file: &File) -> Result<FileCheck<'a>> {
    let check = FileCheck::for_path(path, file.metadata()?.len());
    check.require(check.len < 160_000_000, "backup size limit")?;
    Ok(check)
}

fn entry(zip: &mut ZipArchive<&File>, check: FileCheck<'_>, name: &str, limit: u64) -> Result<Vec<u8>> {
    let mut buf = Vec::new();
    zip.by_name(name)
        .map_err(|_| check.failed(format_args!("missing or unreadable backup entry {name}")))?
        .take(limit)
        .read_to_end(&mut buf)
        .map_err(|_| check.failed(format_args!("reading backup entry {name}")))?;
    check.require((buf.len() as u64) < limit, format_args!("backup entry {name} size limit"))?;
    Ok(buf)
}

pub(super) fn read_package(path: &Path) -> Result<Bundle> {
    let file = lock(path, false)?;
    let check = backup_check(path, &file)?;
    let mut zip = ZipArchive::new(&*file).map_err(|_| check.failed("backup ZIP directory"))?;
    let buf = entry(&mut zip, check, "release.json", MAX_BACKUP_JSON)?;
    let b: Bundle = serde_json::from_slice(&buf).map_err(|_| check.failed("invalid backup release.json"))?;
    check.require((1..=16).contains(&b.items.len()) && b.records.len() <= 16, "backup record count")?;
    Ok(b)
}

impl Plan {
    fn journal(&self, times: &[SystemTime]) -> Result<Vec<u8>> {
        let mut zip = ZipWriter::new(Cursor::new(Vec::new()));
        let opts = SimpleFileOptions::default().last_modified_time(zip::DateTime::default());
        zip.start_file("original-tables", opts)?;
        zip.write_all(&self.original)?;
        zip.start_file("records", opts)?;
        zip.write_all(&self.size.to_le_bytes())?;
        for edit in &self.edits {
            zip.write_all(&edit.old)?;
        }
        zip.start_file("release.json", opts)?;
        zip.write_all(&self.package)?;
        zip.start_file("times.json", opts)?;
        zip.write_all(&serde_json::to_vec(&times)?)?;
        Ok(zip.finish()?.into_inner())
    }

    pub(super) fn verify_journal(&self, path: &Path) -> Result<Times> {
        let file = lock(path, false)?;
        let check = backup_check(path, &file)?;
        let mut zip = ZipArchive::new(&*file).map_err(|_| check.failed("backup ZIP directory"))?;
        check.compare(
            "backup release.json",
            &entry(&mut zip, check, "release.json", MAX_BACKUP_JSON)?,
            &self.package,
        )?;
        let original = entry(&mut zip, check, "original-tables", self.original.len() as u64 + 1)?;
        check.compare("backup original-tables", &original, &self.original)?;
        let mut records = self.size.to_le_bytes().to_vec();
        for edit in &self.edits {
            records.extend_from_slice(&edit.old);
        }
        check.compare("backup records", &entry(&mut zip, check, "records", 1_048_576)?, &records)?;
        let times: Times = serde_json::from_slice(&entry(&mut zip, check, "times.json", 4096)?)
            .map_err(|_| check.failed("invalid backup times.json"))?;
        check.require(times.len() == self.file_count(), "backup timestamp count")?;
        Ok(times)
    }

    fn file_count(&self) -> usize {
        if self.english.is_some() {
            5
        } else {
            3
        }
    }

    fn archives(&self) -> impl Iterator<Item = (usize, u64, &[u8])> {
        std::iter::once((0, self.size, self.tail.as_slice()))
            .chain(self.english.iter().map(|en| (3, en.size, en.tail.as_slice())))
    }

    fn save(&self, dir: &Path, files: &[LockedFile], target: Status) -> Result<Times> {
        let times =
            files[..self.file_count()].iter().map(|f| f.metadata()?.modified()).collect::<std::io::Result<Times>>()?;
        let bytes = self.journal(&times)?;
        let tmp = dir.join(".dred-client-data-v2.tmp");
        let path = backup(dir, target);
        let mut file = File::create_new(&tmp)?;
        let saved = (|| -> Result<()> {
            file.write_all(&bytes)?;
            file.sync_all()?;
            drop(file);
            check(self.verify_journal(&tmp)? == times && (target == Status::Disabled || !path.try_exists()?))?;
            fs::rename(&tmp, path)?;
            sync_dir(dir)
        })();
        if saved.is_err() {
            let _ = fs::remove_file(tmp);
        }
        saved?;
        Ok(times)
    }

    pub(super) fn validate(&self, files: &mut [LockedFile], state: Status) -> Result<()> {
        for (index, size, tail) in self.archives() {
            let archive = &mut files[index];
            let len = archive.metadata()?.len();
            let check = FileCheck { name: filename(index), len };
            let end = size + tail.len() as u64;
            match state {
                Status::Interrupted => check.require(
                    (size..=end).contains(&len),
                    format_args!("interrupted archive length, expected {} to {end} bytes", size),
                )?,
                _ => {
                    let expected = if state == Status::Enabled { end } else { size };
                    check.require(len == expected, format_args!("archive length, expected {expected} bytes"))?;
                }
            }
            let n = (len - size) as usize;
            check.compare(format_args!("appended data at {}", size), &read(archive, size, n)?, &tail[..n])?;
        }
        for e in &self.edits {
            let file = &mut files[e.file];
            let current = read(file, e.at, e.old.len())?;
            let part = FileCheck { name: filename(e.file), len: file.metadata()?.len() };
            if state == Status::Interrupted {
                // An interrupted write can be any mix of the two records.
                if let Some(i) = current.iter().enumerate().position(|(i, b)| *b != e.old[i] && *b != e.new[i]) {
                    return Err(part.failed(format_args!(
                        "interrupted record at {}, byte {i} differs from both original and installed bytes",
                        e.at
                    )));
                }
            } else {
                let expected = if state == Status::Enabled { &e.new } else { &e.old };
                part.compare(
                    format_args!("{state:?} record at {} ({} bytes)", e.at, current.len()),
                    &current,
                    expected,
                )?;
            }
        }
        Ok(())
    }

    fn write(&self, files: &mut [LockedFile], enable: bool, times: &[SystemTime]) -> Result<()> {
        if enable {
            for (i, size, tail) in self.archives() {
                files[i].seek(SeekFrom::Start(size))?;
                files[i].write_all(tail)?;
                files[i].sync_all()?;
            }
        }
        for e in &self.edits {
            let file = &mut files[e.file];
            file.seek(SeekFrom::Start(e.at))?;
            file.write_all(if enable { &e.new } else { &e.old })?;
        }
        if !enable {
            for (i, size, _) in self.archives() {
                files[i].sync_all()?;
                files[i].set_len(size)?;
            }
        }
        for (i, file) in files[..self.file_count()].iter().enumerate() {
            if !enable {
                file.set_modified(times[i])?;
            } else if i == 1 {
                file.set_modified(self.index_time)?;
            } else if i == 4 {
                let en = self.english.as_ref().ok_or_else(changed)?;
                file.set_modified(en.index_time)?;
            }
            file.sync_all()?;
        }
        self.validate(files, if enable { Status::Enabled } else { Status::Disabled })?;
        if enable {
            if let Some(en) = &self.english {
                let meta = files[4].metadata()?;
                FileCheck { name: EN_FILES[1], len: meta.len() }
                    .require(meta.modified()? == en.index_time, "index modification time")?;
            }
            let meta = files[1].metadata()?;
            FileCheck { name: FILES[1], len: meta.len() }
                .require(meta.modified()? == self.index_time, "index modification time")?;
        }
        Ok(())
    }

    // Replace the journal atomically while the files are stock. An interrupted
    // update always leaves one complete backup and never enables a disabled mod.
    pub(super) fn update(&self, dir: &Path, files: &mut [LockedFile], state: Status, next: &Plan) -> Result<()> {
        check(matches!(state, Status::Enabled | Status::Disabled))?;
        self.validate(files, state)?;
        self.verify_journal(&backup(dir, state))?;
        if state == Status::Enabled {
            self.apply(dir, files, state, Action::Disable)?;
        }
        next.validate(files, Status::Disabled)?;
        next.save(dir, files, Status::Disabled)?;
        if next.archives().any(|(_, _, tail)| !tail.is_empty()) {
            next.apply(dir, files, Status::Disabled, Action::Enable)?;
        }
        Ok(())
    }

    pub(super) fn apply(&self, dir: &Path, files: &mut [LockedFile], state: Status, action: Action) -> Result<()> {
        use Action::*;
        use Status::*;
        let target = match (state, action) {
            (Absent, Install) | (Disabled, Enable) => Enabled,
            (Enabled, Disable) | (Interrupted, Recover) => Disabled,
            (Enabled | Disabled, Remove) => Absent,
            _ => return Err(Error::Refused("Client Data changed. Refresh My Addons and try again.".into())),
        };
        self.validate(files, state)?;
        let times = if state == Absent {
            self.save(dir, files, Interrupted)?
        } else {
            let times = self.verify_journal(&backup(dir, state))?;
            if state == Disabled && target == Absent {
                return transition(dir, state, Absent);
            }
            transition(dir, state, Interrupted)?;
            times
        };
        if let Err(e) = self.write(files, target == Enabled, &times) {
            if target == Enabled
                && self.validate(files, Interrupted).is_ok()
                && self.write(files, false, &times).is_ok()
                && transition(dir, Interrupted, state).is_ok()
            {
                return Err(Error::Refused(format!("Couldn’t enable Client Data. Original files restored. {e}")));
            }
            return Err(Error::Refused(format!(
                "Keep WildStar closed. Choose Restore original in My Addons before playing. {e}"
            )));
        }
        transition(dir, Interrupted, target)
    }
}
