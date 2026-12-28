//! A deliberately narrow writer. All offsets and lengths come from a verified build.
//! Neither a catalog entry nor an on-disk recovery file can supply write addresses.
use super::*;
use crate::fingerprint::sha256_hex;
use sha1::{Digest, Sha1};

#[derive(Clone, Copy)]
pub(super) struct Layout<'a> {
    pub size: u64,
    pub blocks: u64,
    pub block_count: u64,
    pub hashes: u64,
    pub count: u32,
    pub index_len: usize,
    pub db: usize,
    pub parent_len: usize,
    pub parent_entry: usize,
    pub block_digest: &'a str,
    pub hash_digest: &'a str,
    pub index_digest: &'a str,
    pub parent_digest: &'a str,
}

pub(super) const BUILD: Layout = Layout {
    size: 13_112_843_192,
    blocks: 5_225_838_464,
    block_count: 115006,
    hashes: 5_227_935_632,
    count: 115003,
    index_len: 12_435_112,
    db: 8_582_912,
    parent_len: 1128,
    parent_entry: 792,
    block_digest: "45abd7728899af7887fc429eadd20b986093d0f115956a01261e89e66c5db5cb",
    hash_digest: "c9e7760d99ece458d9696b1189db34e6d71fb5f2002ab8071f7773b2a46884ba",
    index_digest: "7a6a756e7f78a57cc623f45fe3d5452dfc5b3eee86b21270c3ee5174bded402e",
    parent_digest: "807597da25251241f7e43b0696801fc1c0c439d6295540538e4ab546283e4ccb",
};

pub(super) fn read(file: &mut File, at: u64, len: usize) -> Result<Vec<u8>> {
    file.seek(SeekFrom::Start(at))?;
    let mut data = vec![0; len];
    file.read_exact(&mut data)?;
    Ok(data)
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
    pub edits: Vec<Edit>,
    pub index_time: SystemTime,
}

impl Layout<'_> {
    // The verified build has a flat DB directory. Names start immediately
    // after its fixed-width file entries. No user-supplied path is opened.
    fn entry(&self, index: &[u8], name: &str) -> Result<usize> {
        let dir = &index[self.db..];
        check(dir[..4] == [0; 4])?;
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

    pub fn plan(
        &self,
        files: &mut [File; 3],
        bundle: &Bundle,
        keys: &Keys,
        restore: &[(usize, Vec<u8>)],
    ) -> Result<Plan> {
        use std::collections::{BTreeMap, BTreeSet};
        check((1..=16).contains(&bundle.items.len()))?;
        let mut projects = BTreeSet::new();
        let mut groups = BTreeMap::<String, Vec<_>>::new();
        let mut owners = BTreeMap::new();
        for item in &bundle.items {
            let p = &item.package;
            let patch = p.verify(keys)?;
            check(projects.insert(&p.release.project))?;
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
        let [archive, index, parent] = files;
        check(
            (self.size..=self.size + 134_217_728).contains(&archive.metadata()?.len())
                && index.metadata()?.len() == self.index_len as u64
                && parent.metadata()?.len() == self.parent_len as u64,
        )?;
        let header = read(archive, 0, 640)?;
        check(
            &header[..8] == b"KCAP\x01\0\0\0"
                && header[0x210..0x218] == [0; 8]
                && header[0x218..0x220] == self.blocks.to_le_bytes()
                && header[0x228..0x230] == 1u64.to_le_bytes()
                && &header[624..632] == b"CRAA\x02\0\0\0"
                && header[636..640] == 2u32.to_le_bytes(),
        )?;
        let blocks_len = self.block_count as usize * 16;
        let hashes_len = self.count as usize * 32;
        let blocks = read(archive, self.blocks, blocks_len)?;
        let hashes = read(archive, self.hashes, hashes_len)?;
        check(sha256_hex(&blocks) == self.block_digest && sha256_hex(&hashes) == self.hash_digest)?;
        let mut data = read(index, 0, self.index_len)?;
        for (at, bytes) in restore {
            check(bytes.len() == 48 && *at <= data.len() - 48)?;
            data[*at..*at + 48].copy_from_slice(bytes);
        }
        check(sha256_hex(&data) == self.index_digest)?;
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
            check(entry[4..8] == 5u32.to_le_bytes() && size <= MAX_TABLE as u64 && packed_len <= MAX_TABLE as u64)?;
            let slot = hashes.chunks_exact(32).find(|h| h[4..24] == entry[32..52]).ok_or_else(changed)?;
            let block = u32::from_le_bytes(slot[..4].try_into().unwrap()) as usize;
            check(block < self.block_count as usize && slot[24..] == entry[24..32])?;
            let loc = &blocks[block * 16..block * 16 + 16];
            check(loc[8..] == entry[24..32])?;
            let offset = u64::from_le_bytes(loc[..8].try_into().unwrap());
            let packed = read(archive, offset, packed_len as usize)?;
            check(Sha1::digest(&packed)[..] == entry[32..52])?;
            let stock = table::decode(&packed, size as usize)?;
            let digest = sha256_hex(&stock);
            let mut active = Vec::new();
            for (enabled, p) in patches {
                if !p.sha256.is_empty() && p.sha256 != digest {
                    return Err(Error::Refused(format!("{name} does not match the original table used by this mod.")));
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
            let mut block = (self.size + tail.len() as u64 + 8).to_le_bytes().to_vec();
            block.extend(len.to_le_bytes());
            tail.extend(len.to_le_bytes());
            tail.extend(&expanded);
            tail.extend(len.to_le_bytes());
            edit(0, self.blocks + blocks_len as u64 + n * 16, vec![0; 16], block);
            let key = Sha1::digest(&expanded);
            let mut hash = ((self.block_count + n) as u32).to_le_bytes().to_vec();
            hash.extend(key);
            hash.extend(len.to_le_bytes());
            edit(0, self.hashes + hashes_len as u64 + n * 32, vec![0; 32], hash);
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
        }
        let package = serde_json::to_vec(&Saved { items: &bundle.items, records })?;
        check(package.len() < 1_048_576)?;
        edit(0, 0x208, self.size.to_le_bytes().to_vec(), (self.size + tail.len() as u64).to_le_bytes().to_vec());
        edit(0, 0x220, self.block_count.to_le_bytes().to_vec(), (self.block_count + n).to_le_bytes().to_vec());
        edit(0, 632, self.count.to_le_bytes().to_vec(), (self.count + n as u32).to_le_bytes().to_vec());
        let mut directory = read(parent, 0, self.parent_len)?;
        let at = self.parent_entry;
        directory[at + 32..at + 52].copy_from_slice(&old_key);
        check(sha256_hex(&directory) == self.parent_digest)?;
        let ticks = u64::from_le_bytes(directory[at + 8..at + 16].try_into().unwrap());
        let index_time = SystemTime::UNIX_EPOCH + std::time::Duration::from_nanos((ticks - 116444736000000000) * 100);
        edit(2, (at + 32) as u64, old_key.to_vec(), Sha1::digest(&data).to_vec());
        Ok(Plan { package, size: self.size, original, tail, edits, index_time })
    }
}
