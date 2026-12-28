use super::*;
use lzma_rust2::LzmaReader;

pub(super) fn decode(data: &[u8], size: usize) -> Result<Vec<u8>> {
    check(data.len() >= 5 && size <= MAX_TABLE)?;
    let dict = u32::from_le_bytes(data[1..5].try_into().unwrap());
    check(dict <= 1 << 23)?;
    let reader = LzmaReader::new_with_props(&data[5..], size as u64, data[0], dict, None)?;
    let mut out = Vec::with_capacity(size);
    reader.take(size as u64 + 1).read_to_end(&mut out)?;
    check(out.len() == size)?;
    Ok(out)
}
