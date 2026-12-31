//! English XETL dictionaries for build 16042. The original compressed
//! resource stays in its slot. Only the verified directory links change.
use super::*;
use crate::fingerprint::sha256_hex;
use layout::Edit;
use sha1::{Digest, Sha1};
use std::collections::HashMap;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub(super) struct Dictionary {
    format: u32,
    build: u32,
    pub strings: HashMap<u32, String>,
}

impl Dictionary {
    pub fn validate(&self) -> Result<()> {
        check(self.format == 3 && self.build == 16042 && (1..=539251).contains(&self.strings.len()))?;
        check(
            self.strings
                .iter()
                .all(|(&id, s)| (1..=771979).contains(&id) && s.len() <= 65536 && !s.contains(['\0', '\u{fffd}'])),
        )
    }
}

#[derive(Serialize, Deserialize)]
pub(super) struct Record {
    entry: Vec<u8>,
    pub skipped: usize,
}

pub(super) struct Append {
    pub size: u64,
    pub tail: Vec<u8>,
    pub index_time: SystemTime,
}

// The English archive is a sparse KCAP with free blocks. Pin the supported
// allocation, including its free list header and occupied directory slots.
// Do not apply the compact ClientData.archive layout assumptions here.
#[derive(Clone, Copy)]
pub(super) struct Profile<'a> {
    pub size: u64,
    pub blocks: u64,
    pub block_count: u32,
    pub hashes: u64,
    pub hash_count: u32,
    pub packed_at: u64,
    pub index_len: usize,
    pub entry: usize,
    pub parent: usize,
    pub header_digest: &'a str,
    pub blocks_digest: &'a str,
    pub hashes_digest: &'a str,
    pub index_digest: &'a str,
    pub packed_digest: &'a str,
}

pub(super) const ENGLISH: Profile = Profile {
    size: 1358878952,
    blocks: 845171184,
    block_count: 26518,
    hashes: 845695488,
    hash_count: 26515,
    packed_at: 166416,
    index_len: 2030264,
    entry: 2030176,
    parent: 904,
    header_digest: "7fe6070c4bc9c318d54aac6efe46f526d302d7fdea8b7d792b6ccaff270d408a",
    blocks_digest: "f86c2a8a24deb20dfdbe02d03ccb16fe9690053b42b5c7d3a8e6f09bfa0ff2a0",
    hashes_digest: "29f6a6576bc79b776033cd15626f8d34be636ba0f268f18e47c52991ce2832ee",
    index_digest: "374099f63405f80038088c67b59d7655011d1fdf63b079f5c7e119d2a607c084",
    packed_digest: "3e1ddce57fa0ecc875118ab8d5742e2bc947f422a4bab3552058c47f2588245c",
};

fn number(bytes: &[u8], offset: usize) -> u64 {
    u64::from_le_bytes(bytes[offset..offset + 8].try_into().unwrap())
}

impl Profile<'_> {
    pub fn plan(
        &self,
        files: &mut [LockedFile],
        parent: &mut [u8],
        old: Option<&Record>,
        dictionary: Option<(bool, Dictionary)>,
        edits: &mut Vec<Edit>,
    ) -> Result<(Option<Append>, Option<Record>)> {
        let [archive, index] = files else { return Err(changed()) };
        let ic = FileCheck { name: EN_FILES[1], len: index.metadata()?.len() };
        ic.require(ic.len == self.index_len as u64, "English index length")?;
        let mut data = read(index, 0, self.index_len)?;
        let at = self.entry;
        if let Some(old) = old {
            check(old.entry.len() == 48)?;
            data[at + 4..at + 52].copy_from_slice(&old.entry);
        }
        ic.digest("original English index", &sha256_hex(&data), self.index_digest)?;
        let link = self.parent + 32;
        let original_key = Sha1::digest(&data);
        parent[link..link + 20].copy_from_slice(&original_key);
        // The old plan checks the current link even when removing this pack.
        let Some((enabled, d)) = dictionary else { return Ok((None, None)) };
        let ac = FileCheck { name: EN_FILES[0], len: archive.metadata()?.len() };
        let mut header = read(archive, 0, 640)?;
        let blocks = self.block_count as u64;
        // Check spare slots on first install before even temporarily
        // disabling an unrelated table patch in the shared journal.
        if old.is_none() {
            ac.require(ac.len == self.size, format_args!("English archive length, expected {}", self.size))?;
            ac.digest("English header", &sha256_hex(&header), self.header_digest)?;
            ac.compare("unused block slot", &read(archive, self.blocks + blocks * 16, 16)?, &[0; 16])?;
            ac.compare(
                "unused hash slot",
                &read(archive, self.hashes + u64::from(self.hash_count) * 32, 32)?,
                &[0; 32],
            )?;
        }
        let mut edit = |file, at, old: Vec<u8>, new: Vec<u8>| {
            let new = if enabled { new } else { old.clone() };
            edits.push(Edit { file, at, old, new });
        };
        // Every normalized byte is checked against the exact expected edit
        // by Plan::validate before any file in the transaction can be written.
        header[520..528].copy_from_slice(&self.size.to_le_bytes());
        header[544..552].copy_from_slice(&blocks.to_le_bytes());
        header[632..636].copy_from_slice(&self.hash_count.to_le_bytes());
        ac.digest("original English header", &sha256_hex(&header), self.header_digest)?;
        let block_len = blocks as usize * 16;
        let hash_len = self.hash_count as usize * 32;
        ac.digest("English block directory", &sha256_hex(&read(archive, self.blocks, block_len)?), self.blocks_digest)?;
        ac.digest(
            "English resource directory",
            &sha256_hex(&read(archive, self.hashes, hash_len)?),
            self.hashes_digest,
        )?;
        let entry = &data[at..at + 56];
        let packed = read(archive, self.packed_at, number(entry, 24) as usize)?;
        ac.digest("compressed English text", &sha256_hex(&packed), self.packed_digest)?;
        let stock = table::decode(&packed, number(entry, 16) as usize)?;
        let (translated, skipped) = translate(&stock, d.strings)?;
        let len = translated.len() as u64;
        let key = Sha1::digest(&translated);
        let mut tail = Vec::new();
        if enabled {
            tail.extend(len.to_le_bytes());
            tail.extend(translated);
            tail.extend(len.to_le_bytes());
        }
        let mut block = (self.size + 8).to_le_bytes().to_vec();
        block.extend(len.to_le_bytes());
        let mut hash = self.block_count.to_le_bytes().to_vec();
        hash.extend(key);
        hash.extend(len.to_le_bytes());
        edit(3, self.blocks + block_len as u64, vec![0; 16], block);
        edit(3, self.hashes + hash_len as u64, vec![0; 32], hash);
        edit(3, 520, self.size.to_le_bytes().to_vec(), (self.size + tail.len() as u64).to_le_bytes().to_vec());
        edit(3, 544, blocks.to_le_bytes().to_vec(), (blocks + 1).to_le_bytes().to_vec());
        edit(3, 632, self.hash_count.to_le_bytes().to_vec(), (self.hash_count + 1).to_le_bytes().to_vec());
        let record = Record { entry: entry[4..52].to_vec(), skipped };
        data[at + 4..at + 8].copy_from_slice(&1u32.to_le_bytes());
        data[at + 16..at + 24].copy_from_slice(&len.to_le_bytes());
        data[at + 24..at + 32].copy_from_slice(&len.to_le_bytes());
        data[at + 32..at + 52].copy_from_slice(&key);
        edit(4, (at + 4) as u64, record.entry.clone(), data[at + 4..at + 52].to_vec());
        edit(2, link as u64, original_key.to_vec(), Sha1::digest(&data).to_vec());
        let ticks = number(parent, self.parent + 8);
        let index_time = SystemTime::UNIX_EPOCH + std::time::Duration::from_nanos((ticks - 116444736000000000) * 100);
        Ok((Some(Append { size: self.size, tail, index_time }), Some(record)))
    }
}

// Preserve positional printf arguments in order and WildStar substitutions
// (which may move in a translation) as a multiset, including repetitions.
fn tokens(text: &str) -> (Vec<&str>, Vec<&str>) {
    let (mut positional, mut named) = (Vec::new(), Vec::new());
    let mut rest = text;
    while let Some(at) = rest.find(['$', '%']) {
        rest = &rest[at..];
        let end = if rest.starts_with("$(") {
            rest.find(')').map_or(rest.len(), |i| i + 1)
        } else if let Some(name) = rest.strip_prefix('$') {
            1 + name.bytes().take_while(|c| c.is_ascii_alphanumeric() || *c == b'_').count()
        } else {
            let spec = 1 + rest[1..].bytes().take_while(|b| b"0123456789$.*+#-hlzjt".contains(b)).count();
            if rest.as_bytes().get(spec).is_some_and(|b| b"sdifFucxXgoepnaEG%".contains(b)) {
                positional.push(&rest[..=spec]);
                spec + 1
            } else {
                1
            }
        };
        if end > 1 && rest.starts_with('$') {
            named.push(&rest[..end]);
        }
        rest = &rest[end..];
    }
    named.sort_unstable();
    (positional, named)
}

// Stock bytes are from the pinned compressed resource. Never use an offset
// from the dictionary. Rebuild shared UTF-16 strings in original ID order.
fn translate(stock: &[u8], mut strings: HashMap<u32, String>) -> Result<(Vec<u8>, usize)> {
    check(stock.len() >= 160 && &stock[..4] == b"XETL")?;
    let count = number(stock, 64) as usize;
    let pool = 96 + number(stock, 88) as usize;
    check(count <= 539251 && pool >= 160 + count * 8 && pool + number(stock, 80) as usize * 2 <= stock.len())?;
    let mut out = stock[..pool].to_vec();
    out.extend([0, 0]);
    let mut offsets = HashMap::from([(String::new(), 0u32)]);
    let mut skipped = 0;
    let total = strings.len();
    for at in (160..160 + count * 8).step_by(8) {
        let id = u32::from_le_bytes(stock[at..at + 4].try_into().unwrap());
        let offset = u32::from_le_bytes(stock[at + 4..at + 8].try_into().unwrap());
        let mut words = stock[pool + offset as usize * 2..].as_chunks::<2>().0.iter().copied().map(u16::from_le_bytes);
        let src =
            String::from_utf16(&words.by_ref().take_while(|&c| c != 0).collect::<Vec<_>>()).map_err(|_| changed())?;
        let value = match strings.remove(&id) {
            Some(s) if tokens(&s) == tokens(&src) => s,
            Some(_) => {
                skipped += 1;
                src
            }
            None => src,
        };
        let off = offsets.entry(value).or_insert_with_key(|value| {
            let n = ((out.len() - pool) / 2) as u32;
            out.extend(value.encode_utf16().chain([0]).flat_map(u16::to_le_bytes));
            n
        });
        out[at + 4..at + 8].copy_from_slice(&off.to_le_bytes());
        check(out.len() <= MAX_TABLE)?;
    }
    if let Some(id) = strings.keys().min() {
        return Err(Error::Refused(format!("Language string {id} does not exist in WildStar 16042.")));
    }
    if skipped == total {
        return Err(Error::Refused("No compatible translations. Keep the original formatting placeholders.".into()));
    }
    let len = ((out.len() - pool) / 2) as u64;
    out[80..88].copy_from_slice(&len.to_le_bytes());
    out.resize(out.len().next_multiple_of(16), 0);
    Ok((out, skipped))
}
