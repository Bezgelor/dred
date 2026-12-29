//! Build 16042 has a stable set of packed files, but the KCAP allocator
//! can place them and the two directories differently on each installation.
use super::{check, layout::read, File, Result};
use crate::fingerprint::sha256_hex;

pub(super) struct Directory {
    pub size: u64,
    pub blocks_at: u64,
    pub hashes_at: u64,
    pub count_at: u64,
    pub blocks: Vec<u8>,
    pub hashes: Vec<u8>,
}

fn word(bytes: &[u8]) -> u64 {
    u64::from_le_bytes(bytes[..8].try_into().unwrap())
}

// Never allocate a buffer or compute a write address from an unchecked field.
fn capacity(file: &mut File, at: u64, len: u64) -> Result<u64> {
    check(at >= 576 && at.is_multiple_of(16) && at <= len - 8)?;
    let cap = word(&read(file, at - 8, 8)?);
    check(cap > 0 && cap.is_multiple_of(16) && cap <= len - at - 8)?;
    check(word(&read(file, at + cap, 8)?) == cap)?;
    Ok(cap)
}

// Bind the complete set of (packed SHA-1, packed length) pairs to this
// build, independently of block numbers, directory order and padding.
pub(super) fn catalog_digest(hashes: &[u8]) -> String {
    let mut entries: Vec<[u8; 28]> = hashes.as_chunks::<32>().0.iter().map(|h| h[4..].try_into().unwrap()).collect();
    entries.sort_unstable();
    sha256_hex(entries.as_flattened())
}

impl Directory {
    pub fn load(file: &mut File, count: u32, digest: &str) -> Result<Self> {
        let len = file.metadata()?.len();
        let header = read(file, 0, 560)?;
        check(&header[..8] == b"KCAP\x01\0\0\0" && word(&header[528..]) == 0 && word(&header[552..]) == 1)?;
        let blocks_at = word(&header[536..]);
        // Always read the original prefix. DRED changes the two counts
        // and EOF, possibly only partially during an interrupted write.
        let n = count as usize + 3;
        let blocks_capacity = capacity(file, blocks_at, len)?;
        check(blocks_capacity >= (n + 16) as u64 * 16)?;
        let blocks = read(file, blocks_at, n * 16)?;
        let slots = blocks.as_chunks::<16>().0;
        check(slots[0] == [0; 16] && word(&slots[1][8..]) == 16)?;
        let info_at = word(&slots[1]);
        check(capacity(file, info_at, len)? == 16)?;
        let info = read(file, info_at, 16)?;
        check(&info[..8] == b"CRAA\x02\0\0\0" && info[12..] == 2u32.to_le_bytes())?;
        let hashes_at = word(&slots[2]);
        let hashes_capacity = capacity(file, hashes_at, len)?;
        check(hashes_capacity == word(&slots[2][8..]) && hashes_capacity >= (u64::from(count) + 16) * 32)?;
        let hashes = read(file, hashes_at, count as usize * 32)?;
        check(catalog_digest(&hashes) == digest)?;

        // Each original payload must occur once. Include both directories
        // in the physical walk so their spare slots cannot alias file data.
        let mut seen = vec![false; n];
        let mut spans = Vec::with_capacity(n);
        spans.extend([(blocks_at, blocks_capacity), (info_at, 16), (hashes_at, hashes_capacity)]);
        for h in hashes.as_chunks::<32>().0 {
            let id = u32::from_le_bytes(h[..4].try_into().unwrap()) as usize;
            check((3..n).contains(&id) && !seen[id])?;
            seen[id] = true;
            let at = word(&slots[id]);
            let size = word(&h[24..]);
            check(size > 0 && size == word(&slots[id][8..]) && at.is_multiple_of(16) && at < len && size <= len - at)?;
            spans.push((at, size));
        }
        spans.sort_unstable();
        check(spans[0].0 == 576)?;
        for pair in spans.windows(2) {
            let (at, size) = pair[0];
            let next = pair[1].0;
            // A reused slot can have one extra unit of padding. Verify
            // both tags for such a slot instead of assuming an empty gap.
            check(next >= at + 16)?;
            let allocated = next - at - 16;
            let rounded = size.next_multiple_of(16);
            check(allocated == rounded || (allocated == rounded + 16 && capacity(file, at, len)? == allocated))?;
        }
        let (last, used) = spans[n - 1];
        let cap = capacity(file, last, len)?;
        check(cap == used.next_multiple_of(16) || cap == used.next_multiple_of(16) + 16)?;
        // The last original allocation ends before any appended DRED
        // payload. Plan::validate checks the header, actual EOF and tail
        // against that boundary and the requested transaction state.
        let size = last + cap + 8;
        check(len - size <= 134_217_728)?;
        Ok(Self { size, blocks_at, hashes_at, count_at: info_at + 8, blocks, hashes })
    }
}
