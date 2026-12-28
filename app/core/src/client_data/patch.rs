//! A format 2 patch names fields. Only the local TBL schema maps them to bytes.
use super::*;
use crate::fingerprint::sha256_hex;
use serde_json::Value;
use std::collections::{BTreeMap, BTreeSet};

pub const MAX_PATCH: usize = 16 * 1024;
pub const MAX_TABLE: usize = 64 * 1024 * 1024;
const MAX_ID: usize = 2_000_000;
const CHARACTER: &str = "CharacterCreation.tbl";
type Values = BTreeMap<String, Value>;

#[derive(Serialize, Deserialize, Clone, PartialEq)]
#[serde(deny_unknown_fields)]
pub(super) struct Patch {
    pub format: u32,
    pub build: u32,
    pub table: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub sha256: String,
    pub changes: Vec<Change>,
}

#[derive(Serialize, Deserialize, Clone, PartialEq)]
#[serde(deny_unknown_fields)]
pub(super) struct Change {
    pub operation: String,
    pub id: u32,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub source: Option<u32>,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub set: Values,
}

fn invalid() -> Error {
    Error::Refused(
        "Unsupported or damaged TBL. Use an original build 16042 table and preserve its schema and ID lookup.".into(),
    )
}
fn require(ok: bool) -> Result<()> {
    if ok {
        Ok(())
    } else {
        Err(invalid())
    }
}
fn word(data: &[u8], at: usize) -> u32 {
    u32::from_le_bytes(data[at..at + 4].try_into().unwrap())
}
fn wide(data: &[u8], at: usize) -> u64 {
    u64::from_le_bytes(data[at..at + 8].try_into().unwrap())
}
fn size(data: &[u8], at: usize) -> Result<usize> {
    let n = wide(data, at);
    require(n <= MAX_TABLE as u64)?;
    Ok(n as usize)
}
fn text(data: &[u8], at: usize, len: usize) -> Result<String> {
    require(len > 0 && len <= 257 && at + len * 2 <= data.len())?;
    let units = data[at..at + len * 2].as_chunks::<2>().0.iter().copied().map(u16::from_le_bytes).collect::<Vec<_>>();
    Ok(String::from_utf16(&units).map_err(|_| invalid())?.trim_end_matches('\0').into())
}

#[derive(PartialEq)]
struct Column {
    name: String,
    kind: u16,
    at: usize,
}
struct Table<'a> {
    data: &'a [u8],
    name: String,
    cols: Vec<Column>,
    start: usize,
    stride: usize,
    count: usize,
    bytes: usize,
    rows: BTreeMap<u32, usize>,
}
impl<'a> Table<'a> {
    fn parse(data: &'a [u8]) -> Result<Self> {
        require((96..=MAX_TABLE).contains(&data.len()) && &data[..8] == b"LBTD\0\0\0\0")?;
        let stride = size(data, 24)?;
        let n = size(data, 32)?;
        let fields = 96 + size(data, 40)?;
        let count = size(data, 48)?;
        let bytes = size(data, 56)?;
        let start = 96 + size(data, 64)?;
        let ids = size(data, 72)?;
        let lookup = 96 + size(data, 80)?;
        let base = (fields + n * 24).next_multiple_of(16);
        require(
            (1..=1024).contains(&n)
                && (4..=65536).contains(&stride)
                && count <= ids
                && ids <= MAX_ID
                && fields >= 96
                && base <= start
                && count * stride <= bytes
                && (start + bytes).next_multiple_of(16) == lookup
                && lookup + ids * 4 <= data.len()
                && data.len() < lookup + ids * 4 + 16,
        )?;
        let name = text(&data[..fields], 96, size(data, 8)?)? + ".tbl";
        let mut cols = vec![];
        let mut names = BTreeSet::new();
        let mut at = 0usize;
        for i in 0..n {
            let f = fields + 24 * i;
            let col = text(&data[..start], base + size(data, f + 8)?, size(data, f)?)?;
            require(!col.is_empty() && names.insert(col.clone()))?;
            let kind = u16::from_le_bytes(data[f + 16..f + 18].try_into().unwrap());
            let width = match kind {
                3 | 4 | 11 => 4,
                20 | 130 => 8,
                _ => return Err(invalid()),
            };
            at = at.next_multiple_of(width);
            cols.push(Column { name: col, kind, at });
            at += width;
        }
        require(at <= stride && cols[0].kind == 3 && cols[0].name.eq_ignore_ascii_case("id"))?;
        let mut rows = BTreeMap::new();
        for i in 0..count {
            let row = start + i * stride;
            let id = word(data, row);
            require(
                (id as usize) < ids
                    && word(data, lookup + 4 * id as usize) == i as u32
                    && rows.insert(id, row).is_none(),
            )?;
        }
        for i in 0..ids {
            let pos = word(data, lookup + i * 4);
            require(
                pos == u32::MAX || ((pos as usize) < count && word(data, start + pos as usize * stride) == i as u32),
            )?;
        }
        Ok(Self { data, name, cols, start, stride, count, bytes, rows })
    }
    fn value(&self, row: usize, c: &Column) -> Result<Value> {
        let at = row + c.at;
        let n = word(self.data, at);
        Ok(match c.kind {
            3 => n.into(),
            4 => {
                let v = f32::from_bits(n);
                require(v.is_finite())?;
                v.into()
            }
            11 => {
                require(n <= 1)?;
                (n == 1).into()
            }
            20 => wide(self.data, at).into(),
            130 => {
                let p = size(self.data, at)?;
                require(p >= self.count * self.stride && p < self.bytes && p.is_multiple_of(2))?;
                let s = &self.data[self.start + p..self.start + self.bytes];
                let len = s.as_chunks::<2>().0.iter().take(257).position(|pair| *pair == [0, 0]).ok_or_else(invalid)?;
                text(s, 0, len + 1)?.into()
            }
            _ => return Err(invalid()),
        })
    }
    fn diff(&self, source: usize, other: &Table, target: usize) -> Result<Values> {
        let mut set = Values::new();
        for c in &self.cols[1..] {
            let v = other.value(target, c)?;
            if self.value(source, c)? != v {
                set.insert(c.name.clone(), v);
            }
        }
        Ok(set)
    }
}

impl Patch {
    pub fn validate(&self) -> Result<()> {
        let stem = self.table.strip_suffix(".tbl").ok_or_else(invalid)?;
        require(
            self.format == 2
                && self.build == 16042
                && (1..=96).contains(&stem.len())
                && stem.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'_')
                && (self.sha256.is_empty()
                    || (self.sha256.len() == 64 && self.sha256.bytes().all(|c| c.is_ascii_hexdigit())))
                && (1..=64).contains(&self.changes.len()),
        )?;
        let mut ids = BTreeSet::new();
        for c in &self.changes {
            require((c.id as usize) < MAX_ID && ids.insert(c.id) && c.set.len() <= 256)?;
            require(match c.operation.as_str() {
                "delete" => c.source.is_none() && c.set.is_empty(),
                "update" | "add" => c.source.is_none() && !c.set.is_empty(),
                "clone" => c.source.is_some_and(|s| s != c.id && (s as usize) < MAX_ID),
                _ => false,
            })?;
            for (key, v) in &c.set {
                require(
                    !key.is_empty()
                        && !key.eq_ignore_ascii_case("id")
                        && key.len() <= 128
                        && !key.contains(char::is_control)
                        && (v.is_number()
                            || v.is_boolean()
                            || v.as_str().is_some_and(|s| s.len() <= 256 && !s.contains(char::is_control))),
                )?;
            }
            // Keep existing character IDs, costs and starting items protected.
            if self.table.eq_ignore_ascii_case(CHARACTER)
                && !(self.table == CHARACTER
                    && (700..764).contains(&c.id)
                    && c.source.is_some_and(|id| (1..700).contains(&id))
                    && c.set.len() == 1
                    && matches!(c.set.get("raceId").and_then(Value::as_u64), Some(1 | 3 | 4 | 5 | 12 | 13 | 16)))
            {
                return Err(Error::Refused(format!("Character creation row {} must clone a stock template into IDs 700–763 and change only raceId to a playable race.",c.id)));
            }
        }
        Ok(())
    }

    pub fn apply(&self, stock: &[u8]) -> Result<Vec<u8>> {
        self.validate()?;
        if !self.sha256.is_empty() && !self.sha256.eq_ignore_ascii_case(&sha256_hex(stock)) {
            return Err(Error::Refused(format!("{} does not match the original table used by this mod.", self.table)));
        }
        self.write(stock)
    }

    fn write(&self, stock: &[u8]) -> Result<Vec<u8>> {
        let t = Table::parse(stock)?;
        if self.table != t.name {
            return Err(Error::Refused(format!(
                "This patch is for {}, but the selected table is {}.",
                self.table, t.name
            )));
        }
        let mut rows =
            (0..t.count).map(|i| t.start + i * t.stride).map(|at| (word(stock, at), Some(at))).collect::<Vec<_>>();
        let mut edits = BTreeMap::new();
        for c in &self.changes {
            if let Some(key) = c.set.keys().find(|key| !t.cols.iter().any(|col| &col.name == *key)) {
                return Err(Error::Refused(format!("{} has no field named {key}. Check row {}.", self.table, c.id)));
            }
            match c.operation.as_str() {
                "delete" | "update" => require(t.rows.contains_key(&c.id))?,
                _ => {
                    require(!t.rows.contains_key(&c.id))?;
                    let src = match c.source {
                        Some(id) => Some(*t.rows.get(&id).ok_or_else(invalid)?),
                        None => None,
                    };
                    rows.push((c.id, src));
                }
            }
            edits.insert(c.id, c);
        }
        rows.retain(|(id, _)| edits.get(id).is_none_or(|e| e.operation != "delete"));
        let count = rows.len();
        let max = rows.iter().map(|(id, _)| *id as usize).max().ok_or_else(invalid)? + 1;
        let mut lookup = vec![u32::MAX; max];
        let mut out = stock[..t.start].to_vec();
        // String pointers are relative to the first row, not the file. Retain
        // the original pool and relocate references when row counts change.
        let mut pool = stock[t.start + t.count * t.stride..t.start + t.bytes].to_vec();
        for (i, (id, src)) in rows.into_iter().enumerate() {
            lookup[id as usize] = i as u32;
            let mut row = src.map_or_else(|| vec![0; t.stride], |p| stock[p..p + t.stride].to_vec());
            row[..4].copy_from_slice(&id.to_le_bytes());
            let mut used = 0;
            for c in &t.cols[1..] {
                let dst = &mut row[c.at..];
                if let Some(v) = edits.get(&id).and_then(|op| op.set.get(&c.name)) {
                    used += 1;
                    match c.kind {
                        3 => dst[..4].copy_from_slice(
                            &v.as_u64().and_then(|n| u32::try_from(n).ok()).ok_or_else(invalid)?.to_le_bytes(),
                        ),
                        4 => {
                            let f = v.as_f64().ok_or_else(invalid)? as f32;
                            require(f.is_finite())?;
                            dst[..4].copy_from_slice(&f.to_le_bytes())
                        }
                        11 => dst[..4].copy_from_slice(&u32::from(v.as_bool().ok_or_else(invalid)?).to_le_bytes()),
                        20 => dst[..8].copy_from_slice(&v.as_u64().ok_or_else(invalid)?.to_le_bytes()),
                        130 => {
                            dst[..8].copy_from_slice(&((count * t.stride + pool.len()) as u64).to_le_bytes());
                            for unit in v.as_str().ok_or_else(invalid)?.encode_utf16().chain([0]) {
                                pool.extend(unit.to_le_bytes());
                            }
                        }
                        _ => return Err(invalid()),
                    }
                } else if src.is_none() {
                    return Err(invalid());
                } else if c.kind == 130 {
                    let ptr = size(dst, 0)?;
                    require(ptr >= t.count * t.stride && ptr < t.bytes)?;
                    dst[..8].copy_from_slice(&((ptr - t.count * t.stride + count * t.stride) as u64).to_le_bytes());
                }
            }
            require(edits.get(&id).is_none_or(|c| c.set.len() == used))?;
            out.extend(row);
        }
        out.extend(pool);
        let bytes = out.len() - t.start;
        out.resize(out.len().next_multiple_of(16), 0);
        let offset = out.len() - 96;
        for (at, n) in [(48, count), (56, bytes), (72, max), (80, offset)] {
            out[at..at + 8].copy_from_slice(&(n as u64).to_le_bytes());
        }
        for pos in lookup {
            out.extend(pos.to_le_bytes());
        }
        out.resize(out.len().next_multiple_of(16), 0);
        require(out.len() <= MAX_TABLE)?;
        Table::parse(&out)?;
        Ok(out)
    }
}

// Each package has already passed its own limits and the combined set has
// unique target rows. Clone sources always refer to the unmodified table.
pub(super) fn apply_all(patches: Vec<Patch>, stock: &[u8]) -> Result<Vec<u8>> {
    let mut iter = patches.into_iter();
    let mut combined = iter.next().ok_or_else(invalid)?;
    for other in iter {
        combined.changes.extend(other.changes);
    }
    combined.write(stock)
}

/// Generate a reviewed data-only diff, then prove it reproduces all rows.
pub fn generate_patch(original: &[u8], modified: &[u8]) -> Result<Vec<u8>> {
    let a = Table::parse(original)?;
    let b = Table::parse(modified)?;
    if a.name != b.name || a.cols != b.cols || a.stride != b.stride {
        return Err(Error::Refused("Choose two copies of the same table with identical columns.".into()));
    }
    let mut changes = Vec::new();
    for (&id, &at) in &a.rows {
        let (operation, set) = if let Some(&p) = b.rows.get(&id) {
            let diff = a.diff(at, &b, p)?;
            if diff.is_empty() {
                continue;
            }
            ("update", diff)
        } else {
            ("delete", Values::new())
        };
        changes.push(Change { operation: operation.into(), id, source: None, set });
        if changes.len() > 64 {
            return Err(Error::Refused("More than 64 rows changed. Split the patch into smaller projects.".into()));
        }
    }
    for (&id, &at) in &b.rows {
        if a.rows.contains_key(&id) {
            continue;
        }
        // Prefer the smallest delta. Limit search work on large tables.
        let mut best = None;
        for (&src, &p) in a.rows.iter().take(100_000 / a.cols.len()) {
            let set = a.diff(p, &b, at)?;
            if best.as_ref().is_none_or(|(_, prev): &(u32, Values)| set.len() < prev.len()) {
                let exact = set.is_empty();
                best = Some((src, set));
                if exact {
                    break;
                }
            }
        }
        let (source, set) = best.ok_or_else(invalid)?;
        changes.push(Change { operation: "clone".into(), id, source: Some(source), set });
        if changes.len() > 64 {
            return Err(Error::Refused("More than 64 rows changed. Split the patch into smaller projects.".into()));
        }
    }
    if changes.is_empty() {
        return Err(Error::Refused("These tables have identical rows.".into()));
    }
    let patch = Patch { format: 2, build: 16042, table: a.name.clone(), sha256: sha256_hex(original), changes };
    let data = serde_json::to_vec(&patch)?;
    if data.len() > MAX_PATCH {
        return Err(Error::Refused("The patch exceeds 16 KiB. Split the changes into smaller projects.".into()));
    }
    let bytes = preview_patch(original, &data)?;
    let rebuilt = Table::parse(&bytes)?;
    require(rebuilt.rows.len() == b.rows.len())?;
    for (&id, &at) in &b.rows {
        let p = *rebuilt.rows.get(&id).ok_or_else(invalid)?;
        require(rebuilt.diff(p, &b, at)?.is_empty())?;
    }
    Ok(data)
}

/// Preview an authored patch against a detached table. This never accesses
/// an installation or grants an unsigned patch an install path.
pub fn preview_patch(original: &[u8], data: &[u8]) -> Result<Vec<u8>> {
    require(data.len() <= MAX_PATCH)?;
    let patch: Patch = serde_json::from_slice(data)?;
    patch.apply(original)
}
