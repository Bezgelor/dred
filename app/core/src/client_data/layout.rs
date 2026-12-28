//! A deliberately narrow writer. All offsets and lengths come from a verified build.
//! Neither a catalog entry nor an on-disk recovery file can supply write addresses.
use super::*;
use crate::fingerprint::sha256_hex;
use sha1::{Digest, Sha1};

#[derive(Clone, Copy)]
pub(super) struct Layout<'a> {
    pub revision: u32,
    pub previous: &'a [Layout<'a>],
    pub expand: fn(&[u8]) -> Result<Vec<u8>>,
    pub size: u64,
    pub blocks: u64,
    pub block_count: u64,
    pub hashes: u64,
    pub count: u32,
    pub compressed: u64,
    pub packed_len: usize,
    pub index_len: usize,
    pub entry: usize,
    pub parent_len: usize,
    pub parent_entry: usize,
    pub block_digest: &'a str,
    pub hash_digest: &'a str,
    pub packed_digest: &'a str,
    pub index_digest: &'a str,
    pub parent_digest: &'a str,
    pub stock_digest: &'a str,
    pub result_digest: &'a str,
}

pub(super) const BUILD: Layout = Layout {
    revision: 1,
    previous: &[],
    expand: table::expand,
    size: 13_112_843_192,
    blocks: 5_225_838_464,
    block_count: 115006,
    hashes: 5_227_935_632,
    count: 115003,
    compressed: 10_731_428_288,
    packed_len: 2843,
    index_len: 12_435_112,
    entry: 8_584_488,
    parent_len: 1128,
    parent_entry: 792,
    block_digest: "45abd7728899af7887fc429eadd20b986093d0f115956a01261e89e66c5db5cb",
    hash_digest: "c9e7760d99ece458d9696b1189db34e6d71fb5f2002ab8071f7773b2a46884ba",
    packed_digest: "5d3cac2ddea7e68affb212b899c5f76b33cfe38b028da3292fad76b8a3b22ad1",
    index_digest: "7a6a756e7f78a57cc623f45fe3d5452dfc5b3eee86b21270c3ee5174bded402e",
    parent_digest: "807597da25251241f7e43b0696801fc1c0c439d6295540538e4ab546283e4ccb",
    stock_digest: "b33f1268724f356340422e377f300a2c95db751c4c40725681772f4adb9ff983",
    result_digest: "bd984ff8ea8fe65ff9e72a25f8fab0f9d0205e68c001b0a43915963015b1eee7",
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
    pub revision: u32,
    pub size: u64,
    pub original: Vec<u8>,
    pub tail: Vec<u8>,
    pub edits: Vec<Edit>,
    pub index_time: SystemTime,
}

impl Layout<'_> {
    pub fn plan(&self, files: &mut [File; 3]) -> Result<Plan> {
        let [archive, index, parent] = files;
        check(
            (self.size..=self.size + 65536).contains(&archive.metadata()?.len())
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
        check(
            sha256_hex(&read(archive, self.blocks, blocks_len)?) == self.block_digest
                && sha256_hex(&read(archive, self.hashes, hashes_len)?) == self.hash_digest,
        )?;
        let packed = read(archive, self.compressed, self.packed_len)?;
        check(sha256_hex(&packed) == self.packed_digest)?;
        let original = table::decode(&packed)?;
        check(sha256_hex(&original) == self.stock_digest)?;
        let expanded = (self.expand)(&original)?;
        check(sha256_hex(&expanded) == self.result_digest)?;
        let len = expanded.len() as u64;
        let mut tail = len.to_le_bytes().to_vec();
        tail.extend_from_slice(&expanded);
        tail.extend(len.to_le_bytes());

        let mut edits = Vec::new();
        let mut edit = |file, at, old: Vec<u8>, new: Vec<u8>| {
            debug_assert_eq!(old.len(), new.len());
            edits.push(Edit { file, at, old, new });
        };
        let mut block = (self.size + 8).to_le_bytes().to_vec();
        block.extend(len.to_le_bytes());
        edit(0, self.blocks + blocks_len as u64, vec![0; 16], block);
        // SHA-1 is WildStar's on-disk content key. All trust checks above use SHA-256.
        let key = Sha1::digest(&expanded);
        let mut hash = (self.block_count as u32).to_le_bytes().to_vec();
        hash.extend(key);
        hash.extend(len.to_le_bytes());
        edit(0, self.hashes + hashes_len as u64, vec![0; 32], hash);
        edit(0, 0x208, self.size.to_le_bytes().to_vec(), (self.size + tail.len() as u64).to_le_bytes().to_vec());
        edit(0, 0x220, self.block_count.to_le_bytes().to_vec(), (self.block_count + 1).to_le_bytes().to_vec());
        edit(0, 632, self.count.to_le_bytes().to_vec(), (self.count + 1).to_le_bytes().to_vec());

        // Reconstruct the known original in memory even during recovery. Validate
        // everything outside the edits here, then validate the edited bytes too.
        let mut data = read(index, 0, self.index_len)?;
        let at = self.entry;
        data[at + 4..at + 8].copy_from_slice(&5u32.to_le_bytes());
        data[at + 16..at + 24].copy_from_slice(&(original.len() as u64).to_le_bytes());
        data[at + 24..at + 32].copy_from_slice(&(self.packed_len as u64).to_le_bytes());
        data[at + 32..at + 52].copy_from_slice(&Sha1::digest(&packed));
        check(sha256_hex(&data) == self.index_digest)?;
        let old_key = Sha1::digest(&data);
        let old = data[at + 4..at + 52].to_vec();
        data[at + 4..at + 8].copy_from_slice(&1u32.to_le_bytes());
        data[at + 16..at + 24].copy_from_slice(&len.to_le_bytes());
        data[at + 24..at + 32].copy_from_slice(&len.to_le_bytes());
        data[at + 32..at + 52].copy_from_slice(&key);
        edit(1, (at + 4) as u64, old, data[at + 4..at + 52].to_vec());

        let mut directory = read(parent, 0, self.parent_len)?;
        let at = self.parent_entry;
        directory[at + 32..at + 52].copy_from_slice(&old_key);
        check(sha256_hex(&directory) == self.parent_digest)?;
        let ticks = u64::from_le_bytes(directory[at + 8..at + 16].try_into().unwrap());
        let index_time = SystemTime::UNIX_EPOCH + std::time::Duration::from_nanos((ticks - 116444736000000000) * 100);
        edit(2, (at + 32) as u64, old_key.to_vec(), Sha1::digest(&data).to_vec());
        Ok(Plan { revision: self.revision, size: self.size, original, tail, edits, index_time })
    }
}
