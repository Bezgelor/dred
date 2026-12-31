//! A deliberately narrow writer. Resolve the archive layout before planning any changes.
//! Neither a catalog entry nor an on-disk recovery file can supply write addresses.
use super::*;
use crate::fingerprint::sha256_hex;
use sha1::{Digest, Sha1};

#[derive(Clone, Copy)]
pub(super) struct Layout<'a> {
    pub english: language::Profile<'a>,
    pub count: u32,
    pub index_len: usize,
    pub db: usize,
    pub parent_len: usize,
    pub parent_entry: usize,
    pub catalog_digest: &'a str,
    pub index_digest: &'a str,
    pub parent_digest: &'a str,
}

pub(super) const BUILD: Layout = Layout {
    english: language::ENGLISH,
    count: 115003,
    index_len: 12_435_112,
    db: 8_582_912,
    parent_len: 1128,
    parent_entry: 792,
    catalog_digest: "88bdff5d1d0983c60a17570ad5b997b2f7689ec4d7d28ee228a5e9e357175e3a",
    index_digest: "7a6a756e7f78a57cc623f45fe3d5452dfc5b3eee86b21270c3ee5174bded402e",
    parent_digest: "807597da25251241f7e43b0696801fc1c0c439d6295540538e4ab546283e4ccb",
};

pub(super) fn read(file: &mut File, at: u64, len: usize) -> Result<Vec<u8>> {
    file.seek(SeekFrom::Start(at))?;
    let mut data = vec![0; len];
    file.read_exact(&mut data)?;
    Ok(data)
}

// A repacked stock index can have a different length. Record its fingerprint
// when bounded. An edited index is only comparable after reconstruction.
fn check_index(
    file: &mut File,
    name: &'static str,
    size: usize,
    digest: &str,
    stock: bool,
) -> Result<FileCheck<'static>> {
    let check = FileCheck { name, len: file.metadata()?.len() };
    if check.len != size as u64 {
        let reason = format!("index length, expected {size} bytes");
        if stock && check.len <= BUILD.index_len as u64 * 2 {
            let bytes = read(file, 0, check.len as usize)?;
            return Err(check
                .failed(format_args!("{reason}, actual SHA-256 {}, expected SHA-256 {digest}", sha256_hex(&bytes))));
        }
        return Err(check.failed(reason));
    }
    Ok(check)
}

pub(super) struct Edit {
    pub file: usize,
    pub at: u64,
    pub old: Vec<u8>,
    pub new: Vec<u8>,
}

pub(super) struct Plan {
    pub package: Vec<u8>,
    pub size: u64,
    pub original: Vec<u8>,
    pub tail: Vec<u8>,
    pub english: Option<language::Append>,
    pub edits: Vec<Edit>,
    pub index_time: SystemTime,
}

impl Layout<'_> {
    // The verified build has a flat DB directory. Names start immediately
    // after its fixed-width file entries. No user-supplied path is opened.
    fn entry(&self, index: &[u8], name: &str) -> Result<usize> {
        let dir = &index[self.db..];
        FileCheck { name: FILES[1], len: index.len() as u64 }.require(dir[..4] == [0; 4], "DB directory header")?;
        let count = u32::from_le_bytes(dir[4..8].try_into().unwrap()) as usize;
        let names = &dir[8 + count * 56..];
        for i in 0..count {
            let pos = 8 + i * 56;
            let off = u32::from_le_bytes(dir[pos..pos + 4].try_into().unwrap()) as usize;
            if names[off..].split(|b| *b == 0).next() == Some(name.as_bytes()) {
                return Ok(self.db + pos);
            }
        }
        Err(Error::Refused(format!("{name} is not in the build 16042 DB directory.")))
    }

    pub fn plan(&self, files: &mut [LockedFile], bundle: &Bundle, keys: &Keys) -> Result<Plan> {
        check((1..=16).contains(&bundle.items.len()))?;
        self.build_plan(files, bundle, keys, None)
    }

    // Verification has already walked the archive and may have no installed mods.
    pub(super) fn build_plan(
        &self,
        files: &mut [LockedFile],
        bundle: &Bundle,
        keys: &Keys,
        inspected: Option<archive::Directory>,
    ) -> Result<Plan> {
        use std::collections::{BTreeMap, BTreeSet};
        let mut projects = BTreeSet::new();
        let mut groups = BTreeMap::<String, Vec<_>>::new();
        let mut owners = BTreeMap::new();
        let mut dictionary = None;
        for item in &bundle.items {
            let p = &item.package;
            check(projects.insert(&p.release.project))?;
            let patch = match p.verify(keys)? {
                Verified::Table(patch) => patch,
                Verified::Language(d) => {
                    if dictionary.is_some() {
                        return Err(Error::Refused(
                            "Remove the installed language pack before installing another.".into(),
                        ));
                    }
                    dictionary = Some((item.enabled, d));
                    continue;
                }
            };
            if item.enabled {
                for c in &patch.changes {
                    if let Some(other) = owners.insert((patch.table.clone(), c.id), &p.release.project) {
                        return Err(Error::Refused(format!(
                            "{} and {other} both change row {} of {}. Disable one first.",
                            p.release.project, c.id, patch.table
                        )));
                    }
                }
            }
            groups.entry(patch.table.clone()).or_default().push((item.enabled, patch));
        }
        if inspected.is_some() {
            // Also check the packed character creation table on an unmodified client.
            groups.entry("CharacterCreation.tbl".to_owned()).or_default();
        }
        let [archive, index, parent, rest @ ..] = files else { return Err(changed()) };
        let stock = bundle.records.is_empty();
        let index_check = check_index(index, FILES[1], self.index_len, self.index_digest, stock)?;
        let parent_check = check_index(parent, FILES[2], self.parent_len, self.parent_digest, stock)?;
        let archive_check = FileCheck { name: FILES[0], len: archive.metadata()?.len() };
        let archive::Directory { size: original_size, blocks_at, hashes_at, count_at, blocks, hashes } = match inspected
        {
            Some(directory) => directory,
            None => archive::Directory::load(archive, self.count, self.catalog_digest)?,
        };
        let block_count = (blocks.len() / 16) as u64;
        let mut data = read(index, 0, self.index_len)?;
        for (at, bytes) in &bundle.records {
            index_check.require(bytes.len() == 48 && *at <= data.len() - 48, format_args!("backup record at {at}"))?;
            data[*at..*at + 48].copy_from_slice(bytes);
        }
        let scope = if stock { "stock index" } else { "stock index reconstructed from backup records" };
        index_check.digest(scope, &sha256_hex(&data), self.index_digest)?;
        let old_key = Sha1::digest(&data);
        let mut original = Vec::new();
        let mut tail = Vec::new();
        let mut edits = Vec::new();
        let mut records = Vec::new();
        let mut edit = |file, at, old: Vec<u8>, new: Vec<u8>| {
            debug_assert_eq!(old.len(), new.len());
            edits.push(Edit { file, at, old, new });
        };
        for (name, patches) in groups {
            let at = self.entry(&data, &name)?;
            let entry = &data[at..at + 56];
            let size = u64::from_le_bytes(entry[16..24].try_into().unwrap());
            let packed_len = u64::from_le_bytes(entry[24..32].try_into().unwrap());
            index_check.require(
                entry[4..8] == 5u32.to_le_bytes() && size <= MAX_TABLE as u64 && packed_len <= MAX_TABLE as u64,
                format_args!("{name} compression or size"),
            )?;
            let slot = hashes
                .as_chunks::<32>()
                .0
                .iter()
                .find(|h| h[4..24] == entry[32..52])
                .ok_or_else(|| archive_check.failed(format_args!("{name} missing from catalogue")))?;
            let block = u32::from_le_bytes(slot[..4].try_into().unwrap()) as usize;
            archive_check.require(
                block < block_count as usize && slot[24..] == entry[24..32],
                format_args!("{name} catalogue entry"),
            )?;
            let loc = &blocks[block * 16..block * 16 + 16];
            archive_check.require(loc[8..] == entry[24..32], format_args!("{name} block length"))?;
            let offset = u64::from_le_bytes(loc[..8].try_into().unwrap());
            let packed = read(archive, offset, packed_len as usize)?;
            let packed_hash = Sha1::digest(&packed);
            if packed_hash[..] != entry[32..52] {
                // The game index supplies only SHA-1 for the compressed data.
                return Err(archive_check.failed(format_args!(
                    "packed {name} at {offset}, actual SHA-1 {}, expected SHA-1 {}, actual SHA-256 {}",
                    hex::encode(packed_hash),
                    hex::encode(&entry[32..52]),
                    sha256_hex(&packed)
                )));
            }
            let stock = table::decode(&packed, size as usize)
                .map_err(|_| archive_check.failed(format_args!("decompression of {name} at {offset}")))?;
            let digest = sha256_hex(&stock);
            let mut active = Vec::new();
            for (enabled, p) in patches {
                if !p.sha256.is_empty() {
                    archive_check.digest(
                        format_args!("original {name} ({} bytes)", stock.len()),
                        &digest,
                        &p.sha256,
                    )?;
                }
                if enabled {
                    active.push(p)
                } else {
                    p.apply(&stock)?;
                }
            }
            if active.is_empty() {
                continue;
            }
            let expanded = patch::apply_all(active, &stock)?;
            let len = expanded.len() as u64;
            check(tail.len() + expanded.len() + 16 <= 134_217_728 && original.len() + stock.len() + 8 <= 134_217_728)?;
            original.extend(size.to_le_bytes());
            original.extend(stock);
            let n = records.len() as u64;
            let mut block = (original_size + tail.len() as u64 + 8).to_le_bytes().to_vec();
            block.extend(len.to_le_bytes());
            tail.extend(len.to_le_bytes());
            tail.extend(&expanded);
            tail.extend(len.to_le_bytes());
            edit(0, blocks_at + blocks.len() as u64 + n * 16, vec![0; 16], block);
            let key = Sha1::digest(&expanded);
            let mut hash = ((block_count + n) as u32).to_le_bytes().to_vec();
            hash.extend(key);
            hash.extend(len.to_le_bytes());
            edit(0, hashes_at + hashes.len() as u64 + n * 32, vec![0; 32], hash);
            let old = entry[4..52].to_vec();
            records.push((at + 4, old.clone()));
            data[at + 4..at + 8].copy_from_slice(&1u32.to_le_bytes());
            data[at + 16..at + 24].copy_from_slice(&len.to_le_bytes());
            data[at + 24..at + 32].copy_from_slice(&len.to_le_bytes());
            data[at + 32..at + 52].copy_from_slice(&key);
            edit(1, (at + 4) as u64, old, data[at + 4..at + 52].to_vec());
        }
        let n = records.len() as u64;
        #[derive(Serialize)]
        struct Saved<'a> {
            items: &'a [Item],
            records: Vec<(usize, Vec<u8>)>,
            #[serde(skip_serializing_if = "Option::is_none")]
            language: Option<language::Record>,
        }
        edit(
            0,
            0x208,
            original_size.to_le_bytes().to_vec(),
            (original_size + tail.len() as u64).to_le_bytes().to_vec(),
        );
        edit(0, 0x220, block_count.to_le_bytes().to_vec(), (block_count + n).to_le_bytes().to_vec());
        edit(0, count_at, self.count.to_le_bytes().to_vec(), (self.count + n as u32).to_le_bytes().to_vec());
        let mut directory = read(parent, 0, self.parent_len)?;
        let at = self.parent_entry;
        directory[at + 32..at + 52].copy_from_slice(&old_key);
        edit(2, (at + 32) as u64, old_key.to_vec(), Sha1::digest(&data).to_vec());
        let mut english = None;
        let mut record = None;
        if dictionary.is_some() || bundle.language.is_some() {
            let (append, saved) =
                self.english.plan(rest, &mut directory, bundle.language.as_ref(), dictionary, &mut edits)?;
            english = append;
            record = saved;
        }
        let package = serde_json::to_vec(&Saved { items: &bundle.items, records, language: record })?;
        check(package.len() < MAX_BACKUP_JSON as usize)?;
        parent_check.digest(
            "stock index with the original ClientData link",
            &sha256_hex(&directory),
            self.parent_digest,
        )?;
        let ticks = u64::from_le_bytes(directory[at + 8..at + 16].try_into().unwrap());
        let index_time = SystemTime::UNIX_EPOCH + std::time::Duration::from_nanos((ticks - 116444736000000000) * 100);
        Ok(Plan { package, size: original_size, original, tail, edits, index_time, english })
    }
}
