//! The backup name is also the transaction state. Only the recovery state
//! accepts a partial write, and it can only move back to stock.
use super::*;
use std::io::Cursor;
use zip::{write::SimpleFileOptions, ZipArchive, ZipWriter};

type Times = [SystemTime; 3];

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

pub(super) fn read_package(path: &Path) -> Result<Bundle> {
    let file = lock(path, false)?;
    check(file.metadata()?.len() < 140_000_000)?;
    let mut zip = ZipArchive::new(&*file)?;
    let mut buf = Vec::new();
    zip.by_name("release.json")?.take(1_048_576).read_to_end(&mut buf)?;
    check(buf.len() < 1_048_576)?;
    let b: Bundle = serde_json::from_slice(&buf)?;
    check((1..=16).contains(&b.items.len()) && b.records.len() <= 16)?;
    Ok(b)
}

impl Plan {
    fn journal(&self, times: Times) -> Result<Vec<u8>> {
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

    fn verify_journal(&self, path: &Path) -> Result<Times> {
        let file = lock(path, false)?;
        check(file.metadata()?.len() < 140_000_000)?;
        let mut zip = ZipArchive::new(&*file)?;
        let mut entry = |name: &str| -> Result<Vec<u8>> {
            let mut buf = Vec::new();
            zip.by_name(name)?
                .take(if name == "original-tables" { self.original.len() as u64 + 1 } else { 1_048_576 })
                .read_to_end(&mut buf)?;
            Ok(buf)
        };
        check(entry("release.json")? == self.package)?;
        check(entry("original-tables")? == self.original)?;
        let mut records = self.size.to_le_bytes().to_vec();
        for edit in &self.edits {
            records.extend_from_slice(&edit.old);
        }
        check(entry("records")? == records)?;
        Ok(serde_json::from_slice(&entry("times.json")?)?)
    }

    fn save(&self, dir: &Path, files: &[LockedFile; 3], target: Status) -> Result<Times> {
        let times =
            [files[0].metadata()?.modified()?, files[1].metadata()?.modified()?, files[2].metadata()?.modified()?];
        let bytes = self.journal(times)?;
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

    fn validate(&self, files: &mut [LockedFile; 3], state: Status) -> Result<()> {
        let archive = &mut files[0];
        let len = archive.metadata()?.len();
        check((self.size..=self.size + self.tail.len() as u64).contains(&len))?;
        let n = (len - self.size) as usize;
        check(match state {
            Status::Enabled => n == self.tail.len(),
            Status::Interrupted => true,
            _ => n == 0,
        })?;
        check(read(archive, self.size, n)? == self.tail[..n])?;
        for e in &self.edits {
            let current = read(&mut files[e.file], e.at, e.old.len())?;
            check(match state {
                Status::Enabled => current == e.new,
                Status::Interrupted => current.iter().enumerate().all(|(i, b)| *b == e.old[i] || *b == e.new[i]),
                _ => current == e.old,
            })?;
        }
        Ok(())
    }

    fn write(&self, files: &mut [LockedFile; 3], enable: bool, times: Times) -> Result<()> {
        if enable {
            files[0].seek(SeekFrom::Start(self.size))?;
            files[0].write_all(&self.tail)?;
            files[0].sync_all()?;
        }
        for e in &self.edits {
            let file = &mut files[e.file];
            file.seek(SeekFrom::Start(e.at))?;
            file.write_all(if enable { &e.new } else { &e.old })?;
        }
        if !enable {
            files[0].sync_all()?;
            files[0].set_len(self.size)?;
        }
        for (i, file) in files.iter().enumerate() {
            if !enable {
                file.set_modified(times[i])?;
            } else if i == 1 {
                file.set_modified(self.index_time)?;
            }
            file.sync_all()?;
        }
        self.validate(files, if enable { Status::Enabled } else { Status::Disabled })?;
        if enable {
            check(files[1].metadata()?.modified()? == self.index_time)?;
        }
        Ok(())
    }

    // Replace the journal atomically while the files are stock. An interrupted
    // update always leaves one complete backup and never enables a disabled mod.
    pub(super) fn update(&self, dir: &Path, files: &mut [LockedFile; 3], state: Status, next: &Plan) -> Result<()> {
        check(matches!(state, Status::Enabled | Status::Disabled))?;
        self.validate(files, state)?;
        self.verify_journal(&backup(dir, state))?;
        if state == Status::Enabled {
            self.apply(dir, files, state, Action::Disable)?;
        }
        next.validate(files, Status::Disabled)?;
        next.save(dir, files, Status::Disabled)?;
        if !next.tail.is_empty() {
            next.apply(dir, files, Status::Disabled, Action::Enable)?;
        }
        Ok(())
    }

    pub(super) fn apply(&self, dir: &Path, files: &mut [LockedFile; 3], state: Status, action: Action) -> Result<()> {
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
        if let Err(e) = self.write(files, target == Enabled, times) {
            if target == Enabled
                && self.validate(files, Interrupted).is_ok()
                && self.write(files, false, times).is_ok()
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
