//! The only recipe. Use local templates, including their original start and boost costs.
use super::*;
use lzma_rust2::LzmaReader;

const ROW: usize = 112;
const SIZE: usize = 43344;
const TEMPLATES: [usize; 9] = [480, 352, 553, 479, 482, 351, 354, 552, 555];

pub(super) fn decode(data: &[u8]) -> Result<Vec<u8>> {
    let dict = u32::from_le_bytes(data[1..5].try_into().unwrap());
    check(dict <= 1 << 23)?;
    let reader = LzmaReader::new_with_props(&data[5..], SIZE as u64, data[0], dict, None)?;
    let mut out = Vec::with_capacity(SIZE);
    reader.take(SIZE as u64 + 1).read_to_end(&mut out)?;
    check(out.len() == SIZE)?;
    Ok(out)
}

pub(super) fn expand(stock: &[u8]) -> Result<Vec<u8>> {
    // Only called after checking the exact table fingerprint.
    let start = 96 + u64::from_le_bytes(stock[64..72].try_into().unwrap()) as usize;
    check(start <= stock.len() - 350 * ROW)?;
    let mut out = stock[..start + 350 * ROW].to_vec();
    let mut index = [-1i32; 709];
    for (pos, row) in stock[start..out.len()].as_chunks::<ROW>().0.iter().enumerate() {
        let id = u32::from_le_bytes(row[..4].try_into().unwrap()) as usize;
        check(id < 700 && index[id] == -1)?;
        index[id] = pos as i32;
    }
    for (i, id) in TEMPLATES.into_iter().enumerate() {
        check(index[id] >= 0)?;
        let base = start + index[id] as usize * ROW;
        let at = out.len();
        out.extend_from_slice(&stock[base..base + ROW]);
        out[at..at + 4].copy_from_slice(&(700 + i as u32).to_le_bytes());
        let race: u32 = if i < 3 { 13 } else { 5 };
        out[at + 8..at + 12].copy_from_slice(&race.to_le_bytes());
        index[700 + i] = 350 + i as i32;
    }
    for (at, val) in [(48, 359), (56, 359 * ROW), (72, index.len()), (80, out.len() - 96)] {
        out[at..at + 8].copy_from_slice(&(val as u64).to_le_bytes());
    }
    out.extend(index.into_iter().flat_map(i32::to_le_bytes));
    out.resize(out.len().next_multiple_of(16), 0);
    Ok(out)
}
