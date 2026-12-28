use super::patch::{generate_patch, preview_patch, Patch};
use serde_json::json;

// Minimal independent two-column TBL with two rows, IDs 1 and 3.
pub(super) fn colors() -> Vec<u8> {
    let mut out = vec![0; 224];
    out[..4].copy_from_slice(b"LBTD");
    for (pos, n) in [
        (8, 7),
        (24, 8),
        (32, 2),
        (40, 16),
        (48, 2),
        (56, 16),
        (64, 96),
        (72, 4),
        (80, 112),
        (112, 3),
        (128, 3),
        (136, 4),
        (144, 6),
        (152, 3),
    ] {
        out[pos..pos + 8].copy_from_slice(&(n as u64).to_le_bytes());
    }
    for (pos, s) in [(96, "Colors"), (160, "ID\0red")] {
        for (i, c) in s.bytes().enumerate() {
            out[pos + 2 * i] = c;
        }
    }
    for (i, n) in [1i32, 88, 3, 99, -1, 0, -1, 1].into_iter().enumerate() {
        out[192 + i * 4..196 + i * 4].copy_from_slice(&n.to_le_bytes());
    }
    out
}
#[test]
fn generate_and_reapply() {
    let stock = colors();
    let patch: Patch = serde_json::from_value(json!({"format":2,"build":16042,"table":"Colors.tbl","changes":[
    {"operation":"update","id":1,"set":{"red":120}},
    {"operation":"delete","id":3},
    {"operation":"clone","source":1,"id":5,"set":{"red":101}}
    ]}))
    .unwrap();
    let edited = patch.apply(&stock).unwrap();
    assert_eq!(&edited[192..208], &[1, 0, 0, 0, 120, 0, 0, 0, 5, 0, 0, 0, 101, 0, 0, 0]);
    let generated: Patch = serde_json::from_slice(&generate_patch(&stock, &edited).unwrap()).unwrap();
    assert_eq!(generated.apply(&stock).unwrap(), edited);
    assert!(generate_patch(&stock, &stock).is_err());
    let mut wrong = stock.clone();
    wrong[196] = 1;
    assert!(generated.apply(&wrong).is_err());
    for i in 0..stock.len() {
        assert!(generate_patch(&stock[..i], &edited).is_err());
    }
}

#[test]
fn reject_invalid_rows_and_fields() {
    let stock = colors();
    for op in [
        json!({"operation":"delete","id":2}),
        json!({"operation":"update","id":1,"set":{"unknown":9}}),
        json!({"operation":"update","id":1,"set":{"ID":9}}),
        json!({"operation":"update","id":1,"set":{"red":-1}}),
        json!({"operation":"update","id":1,"set":{"red":4294967296u64}}),
        json!({"operation":"update","id":1,"set":{"red":"green"}}),
        json!({"operation":"add","id":1,"set":{"red":5}}),
        json!({"operation":"clone","id":7,"source":8}),
        json!({"operation":"clone","id":7,"source":3,"offset":1}),
    ] {
        let p = json!({"format":2,"build":16042,"table":"Colors.tbl","changes":[op]});
        assert!(preview_patch(&stock, &serde_json::to_vec(&p).unwrap()).is_err(), "{p}");
    }
    for i in [8, 24, 32, 40, 48, 56, 64, 72, 80, 112, 120, 128, 136, 144, 152, 192, 208] {
        let mut corrupt = stock.clone();
        corrupt[i..i + 8].fill(255);
        assert!(generate_patch(&corrupt, &stock).is_err());
    }
}

// Includes a wide field following a Boolean, padding and a shared string pool.
fn mixed() -> Vec<u8> {
    let mut t = vec![0; 368];
    t[..4].copy_from_slice(b"LBTD");
    for (i, n) in [(8, 6u64), (24, 32), (32, 5), (40, 16), (48, 1), (56, 40), (64, 208), (72, 2), (80, 256)] {
        t[i..i + 8].copy_from_slice(&n.to_le_bytes());
    }
    for (i, c) in "Mixed".bytes().enumerate() {
        t[96 + 2 * i] = c;
    }
    let mut name = 0usize;
    for (i, (s, k)) in [("ID", 3), ("v", 4), ("ok", 11), ("big", 20), ("text", 130)].into_iter().enumerate() {
        let f = 112 + 24 * i;
        t[f] = (s.len() + 1) as u8;
        t[f + 8] = name as u8;
        t[f + 16] = k;
        for c in s.bytes().chain([0]) {
            t[240 + name] = c;
            name += 2;
        }
    }
    t[304] = 1;
    t[328] = 32;
    t[336] = b'a';
    t[352..356].fill(255);
    t
}

#[test]
fn mixed_fields_and_relocated_strings_round_trip() {
    let stock = mixed();
    let p = json!({"format":2,"build":16042,"table":"Mixed.tbl","changes":[
        {"operation":"update","id":1,"set":{"v":1.25,"ok":true,"big":u64::MAX}},
        {"operation":"add","id":2,"set":{"v":-1.5,"ok":false,"big":20,"text":"Été"}},
        {"operation":"clone","id":3,"source":1}
    ]});
    let edited = preview_patch(&stock, &serde_json::to_vec(&p).unwrap()).unwrap();
    assert_eq!(edited[328], 96);
    assert_eq!(edited[360], 104);
    assert_eq!(edited[392], 96);
    assert_eq!(&edited[320..328], &[255; 8]);
    assert_eq!(edited[400], b'a');
    let patch = generate_patch(&stock, &edited).unwrap();
    assert_eq!(preview_patch(&stock, &patch).unwrap(), edited);
}
