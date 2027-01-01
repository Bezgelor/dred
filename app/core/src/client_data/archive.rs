//! Build 16042 has a stable set of packed files, but the KCAP allocator
//! can place them and the two directories differently on each installation.
use super::{layout::read, File, FileCheck, Result, FILES};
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
fn capacity(file: &mut File, at: u64, file_check: FileCheck<'_>) -> Result<u64> {
    let len = file_check.len;
    file_check
        .require(at >= 576 && at.is_multiple_of(16) && at <= len - 8, format_args!("block offset {at} or alignment"))?;
    let cap = word(&read(file, at - 8, 8)?);
    file_check.require(
        cap > 0 && cap.is_multiple_of(16) && cap <= len - at - 8,
        format_args!("allocation size {cap} at {at}"),
    )?;
    file_check.require(word(&read(file, at + cap, 8)?) == cap, format_args!("allocation end tag at block {at}"))?;
    Ok(cap)
}

// A free KCAP allocation has two matching negative capacity tags. The
// header counts both tags as free bytes. Never read or reuse its contents.
fn free_run(file: &mut File, mut pos: u64, end: u64, budget: &mut usize, check: FileCheck<'_>) -> Result<()> {
    while pos < end {
        check.require(*budget > 0 && end - pos >= 32, format_args!("unexpected free block at {pos}"))?;
        *budget -= 1;
        let tag = i64::from_le_bytes(read(file, pos, 8)?.try_into().unwrap());
        let cap = tag.unsigned_abs();
        check.require(
            tag < 0 && cap.is_multiple_of(16) && cap <= end - pos - 16,
            format_args!("free block at {pos}, invalid capacity tag {tag} before {end}"),
        )?;
        let footer = pos + 8 + cap;
        check.require(
            read(file, footer, 8)? == tag.to_le_bytes(),
            format_args!("free block at {pos}, mismatched end tag at {footer}"),
        )?;
        pos = footer + 8;
    }
    Ok(())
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
        Self::inspect(file, count, digest, |_| {})
    }

    // Report only fields we actually reached, even on an unsupported layout.
    pub fn inspect(
        file: &mut File,
        count: u32,
        digest: &str,
        mut note: impl FnMut(std::fmt::Arguments<'_>),
    ) -> Result<Self> {
        let len = file.metadata()?.len();
        let file_check = FileCheck { name: FILES[0], len };
        file_check.require(len >= 560, "truncated KCAP header (need 560 bytes)")?;
        let header = read(file, 0, 560)?;
        // Report fixed-size metadata before refusing an unfamiliar layout.
        // Never include the reserved header area or follow an unverified offset.
        let magic = hex::encode(&header[..4]);
        let version = u32::from_le_bytes(header[4..8].try_into().unwrap());
        let free = word(&header[528..]);
        let blocks_at = word(&header[536..]);
        let info_block = word(&header[552..]);
        note(format_args!("KCAP magic {magic}, version {version}, free bytes {free}, info block {info_block}"));
        note(format_args!(
            "Declared {} bytes, blocks at {blocks_at}, count {}",
            word(&header[520..]),
            word(&header[544..])
        ));
        file_check
            .require(&header[..4] == b"KCAP", format_args!("KCAP magic at byte 0: got {magic}, expected 4b434150"))?;
        file_check.require(version == 1, format_args!("KCAP version at byte 4: got {version}, expected 1"))?;
        file_check.require(
            free == 0 || (free >= 32 && free.is_multiple_of(16) && free <= len - 560),
            format_args!("KCAP free space at byte 528: invalid size {free} bytes"),
        )?;
        file_check
            .require(info_block == 1, format_args!("KCAP info block at byte 552: got {info_block}, expected 1"))?;
        // Always read the original prefix. DRED changes the two counts
        // and EOF, possibly only partially during an interrupted write.
        let n = count as usize + 3;
        let blocks_capacity = capacity(file, blocks_at, file_check)?;
        file_check.require(
            blocks_capacity >= (n + 16) as u64 * 16,
            format_args!("block directory capacity at {blocks_at}"),
        )?;
        note(format_args!("Block capacity {blocks_capacity} bytes"));
        let blocks = read(file, blocks_at, n * 16)?;
        let slots = blocks.as_chunks::<16>().0;
        file_check.require(
            slots[0] == [0; 16] && word(&slots[1][8..]) == 16,
            format_args!("reserved block entries at {blocks_at}"),
        )?;
        let info_at = word(&slots[1]);
        file_check
            .require(capacity(file, info_at, file_check)? == 16, format_args!("archive info capacity at {info_at}"))?;
        let info = read(file, info_at, 16)?;
        file_check.require(
            &info[..8] == b"CRAA\x02\0\0\0" && info[12..] == 2u32.to_le_bytes(),
            format_args!("CRAA header at {info_at}"),
        )?;
        let hashes_at = word(&slots[2]);
        note(format_args!("Hashes at {hashes_at}, entries {}", u32::from_le_bytes(info[8..12].try_into().unwrap())));
        let hashes_capacity = capacity(file, hashes_at, file_check)?;
        file_check.require(
            hashes_capacity == word(&slots[2][8..]) && hashes_capacity >= (u64::from(count) + 16) * 32,
            format_args!("hash directory capacity at {hashes_at}"),
        )?;
        note(format_args!("Hash capacity {hashes_capacity} bytes"));
        let hashes = read(file, hashes_at, count as usize * 32)?;
        let actual = catalog_digest(&hashes);
        file_check.digest(
            format_args!("sorted catalogue ({count} entries, blocks at {blocks_at}, hashes at {hashes_at})"),
            &actual,
            digest,
        )?;

        note(format_args!("Original catalogue SHA-256 {actual}"));
        // Each original payload must occur once. Include both directories
        // in the physical walk so their spare slots cannot alias file data.
        let mut seen = vec![false; n];
        let mut spans = Vec::with_capacity(n);
        spans.extend([(blocks_at, blocks_capacity), (info_at, 16), (hashes_at, hashes_capacity)]);
        for h in hashes.as_chunks::<32>().0 {
            let id = u32::from_le_bytes(h[..4].try_into().unwrap()) as usize;
            file_check.require((3..n).contains(&id) && !seen[id], format_args!("invalid or duplicate block {id}"))?;
            seen[id] = true;
            let at = word(&slots[id]);
            let size = word(&h[24..]);
            file_check.require(
                size > 0 && size == word(&slots[id][8..]) && at.is_multiple_of(16) && at < len && size <= len - at,
                format_args!("block {id} offset {at} or size {size}"),
            )?;
            spans.push((at, size));
        }
        spans.sort_unstable();
        // Walk from the first tag. Only gaps between known live allocations
        // can be free. Bound the number of reads independently of file size.
        let mut budget = spans.len() + 1;
        let mut remaining = free;
        let mut cursor = 568;
        for (i, &(at, used)) in spans.iter().enumerate() {
            file_check.require(at >= cursor + 8, format_args!("overlapping allocation at {at}"))?;
            let gap = at - 8 - cursor;
            file_check.require(gap <= remaining, format_args!("undeclared free space before block {at}"))?;
            free_run(file, cursor, at - 8, &mut budget, file_check)?;
            remaining -= gap;

            // A tight pair has no room for a free block. Read both live
            // tags at every gap boundary, padded allocation and final slot.
            let rounded = used.next_multiple_of(16);
            let tight = spans.get(i + 1).is_some_and(|&(next, _)| next == at + rounded + 16);
            let cap = if gap == 0 && tight { rounded } else { capacity(file, at, file_check)? };
            file_check.require(cap == rounded || cap == rounded + 16, format_args!("allocation padding at {at}"))?;
            cursor = at + cap + 8;
        }
        // Trailing free blocks still belong to the original archive. Do
        // not use the mutable EOF field, even during interrupted recovery.
        file_check.require(
            remaining <= len - cursor,
            format_args!("KCAP free space at byte 528: {remaining} bytes missing after {cursor}"),
        )?;
        let size = cursor + remaining;
        free_run(file, cursor, size, &mut budget, file_check)?;
        if free > 0 {
            let blocks = spans.len() + 1 - budget;
            note(format_args!("Verified {free} free bytes in {blocks} block{}", if blocks == 1 { "" } else { "s" }));
        }
        file_check.require(len - size <= 134_217_728, format_args!("unexpected trailing data after {size}"))?;
        Ok(Self { size, blocks_at, hashes_at, count_at: info_at + 8, blocks, hashes })
    }
}
