//! Signed release records (spec 3.5). The app checks every release against the
//! keys built into it, never against a key the server hands out: a server that
//! is taken over must not be able to sign for itself.

use crate::api::Release;
use crate::error::{Error, Result};
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use ed25519_dalek::{Signature, VerifyingKey};

/// What the server signs for each published release.
#[derive(Clone, Debug)]
pub struct Record<'a> {
    pub project: &'a str,
    pub version: &'a str,
    pub channel: &'a str,
    pub sha256: &'a str,
    /// RFC 3339, as the API gives it.
    pub published_at: &'a str,
}

/// A release key built into the app.
pub struct Pinned {
    pub id: &'static str,
    pub key: [u8; 32],
}

/// The release keys this build trusts (spec 3.5). An id is the first 8 bytes of the
/// key's SHA-256. The standby key joins the active one before the first release to
/// players (docs/SIGNING.md).
pub const PINNED: &[Pinned] = &[Pinned {
    id: "e34d641bdb04ad0e",
    key: [
        0xb8, 0x14, 0x36, 0x90, 0xef, 0x48, 0x8a, 0xdf, 0xdb, 0x11, 0xd9, 0x64, 0x87, 0xa4, 0x73, 0x2d, 0xd9, 0x21,
        0x08, 0xa6, 0xc2, 0xa0, 0xe8, 0x79, 0x89, 0x6c, 0x0d, 0xce, 0x6d, 0xe8, 0xc6, 0x6f,
    ],
}];

/// The keys a record may be checked against.
#[derive(Clone, Default)]
pub struct Keys(Vec<(String, VerifyingKey)>);

impl Keys {
    /// The pinned keys, plus in debug builds only one from DRED_APP_DEV_KEY
    /// ("key_id:base64"), for working against a local DRED.
    pub fn trusted() -> Keys {
        let mut k = Keys::default();
        for p in PINNED {
            if let Ok(v) = VerifyingKey::from_bytes(&p.key) {
                k.0.push((p.id.to_string(), v));
            }
        }
        #[cfg(debug_assertions)]
        if let Ok(s) = std::env::var("DRED_APP_DEV_KEY") {
            if let Some((id, b64)) = s.split_once(':') {
                let _ = k.add(id, b64);
            }
        }
        k
    }

    /// Adds a key given as base64, as GET /api/v1/key shows it.
    pub fn add(&mut self, id: &str, b64: &str) -> Result<()> {
        let raw = B64.decode(b64).map_err(|_| Error::Unsafe("a key that is not base64".into()))?;
        let raw: [u8; 32] = raw.try_into().map_err(|_| Error::Unsafe("a key of the wrong length".into()))?;
        let v = VerifyingKey::from_bytes(&raw).map_err(|_| Error::Unsafe("not an Ed25519 key".into()))?;
        self.0.push((id.to_string(), v));
        Ok(())
    }

    pub fn is_empty(&self) -> bool {
        self.0.is_empty()
    }

    /// Checks a release's signature over the file it names. The file itself is
    /// checked against that hash when it is downloaded.
    pub fn check(&self, r: &Release) -> Result<()> {
        let unsigned = || Error::Unsafe(format!("{} {} is not signed", r.project, r.version));
        let (file, sig) = (r.file.as_ref().ok_or_else(unsigned)?, r.signed.as_ref().ok_or_else(unsigned)?);
        let rec = Record {
            project: &r.project,
            version: &r.version,
            channel: &r.channel,
            sha256: &file.sha256,
            published_at: &r.published_at,
        };
        self.verify(&rec, &sig.key_id, &sig.signature)
    }

    /// Checks a record's signature (base64) by the key it names, failing closed.
    pub fn verify(&self, r: &Record, key_id: &str, signature: &str) -> Result<()> {
        let bad = || Error::Unsafe(format!("{} {} is not signed by a key this app trusts", r.project, r.version));
        let key = self.0.iter().find(|(id, _)| id == key_id).map(|(_, k)| k).ok_or_else(bad)?;
        let sig = B64.decode(signature).map_err(|_| bad())?;
        let sig = Signature::from_slice(&sig).map_err(|_| bad())?;
        key.verify_strict(canonical(r)?.as_bytes(), &sig).map_err(|_| bad())
    }
}

/// The exact bytes signed: JSON with the keys sorted, no spaces, the time in UTC
/// to the second, strings escaped as Go's encoding/json escapes them.
pub fn canonical(r: &Record) -> Result<String> {
    let at = utc_second(r.published_at)
        .ok_or_else(|| Error::Unsafe(format!("a release time the app cannot read: {:?}", r.published_at)))?;
    let mut s = String::from("{");
    for (i, (k, v)) in [
        ("channel", r.channel),
        ("project", r.project),
        ("published_at", at.as_str()),
        ("sha256", r.sha256),
        ("version", r.version),
    ]
    .iter()
    .enumerate()
    {
        if i > 0 {
            s.push(',');
        }
        push_json(&mut s, k);
        s.push(':');
        push_json(&mut s, v);
    }
    s.push('}');
    Ok(s)
}

fn push_json(s: &mut String, v: &str) {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    s.push('"');
    for c in v.chars() {
        match c {
            '"' => s.push_str("\\\""),
            '\\' => s.push_str("\\\\"),
            '\u{8}' => s.push_str("\\b"),
            '\u{c}' => s.push_str("\\f"),
            '\n' => s.push_str("\\n"),
            '\r' => s.push_str("\\r"),
            '\t' => s.push_str("\\t"),
            '<' | '>' | '&' | '\u{0}'..='\u{1f}' => {
                let b = c as u8;
                s.push_str("\\u00");
                s.push(HEX[(b >> 4) as usize] as char);
                s.push(HEX[(b & 0xf) as usize] as char);
            }
            '\u{2028}' => s.push_str("\\u2028"),
            '\u{2029}' => s.push_str("\\u2029"),
            c => s.push(c),
        }
    }
    s.push('"');
}

/// Reads an RFC 3339 time and gives it back in UTC, to the second, as
/// "YYYY-MM-DDTHH:MM:SSZ" (a fraction is dropped, as Go's Truncate does).
pub fn utc_second(t: &str) -> Option<String> {
    let b = t.as_bytes();
    if b.len() < 20 || b[4] != b'-' || b[7] != b'-' || !matches!(b[10], b'T' | b't') || b[13] != b':' || b[16] != b':' {
        return None;
    }
    let num = |from: usize, to: usize| -> Option<i64> {
        let p = t.get(from..to)?;
        if !p.bytes().all(|c| c.is_ascii_digit()) {
            return None;
        }
        p.parse().ok()
    };
    let (y, mo, d) = (num(0, 4)?, num(5, 7)?, num(8, 10)?);
    let (h, mi, sec) = (num(11, 13)?, num(14, 16)?, num(17, 19)?);
    if !(1..=12).contains(&mo) || !(1..=31).contains(&d) || h > 23 || mi > 59 || sec > 59 {
        return None;
    }
    let mut rest = &t[19..];
    if let Some(frac) = rest.strip_prefix('.') {
        let n = frac.bytes().take_while(|c| c.is_ascii_digit()).count();
        if n == 0 {
            return None;
        }
        rest = &frac[n..];
    }
    let offset = match rest {
        "Z" | "z" => 0,
        _ if rest.len() == 6 && rest.as_bytes()[3] == b':' => {
            let sign = match rest.as_bytes()[0] {
                b'+' => 1,
                b'-' => -1,
                _ => return None,
            };
            let oh: i64 = rest.get(1..3)?.parse().ok()?;
            let om: i64 = rest.get(4..6)?.parse().ok()?;
            if oh > 23 || om > 59 {
                return None;
            }
            sign * (oh * 3600 + om * 60)
        }
        _ => return None,
    };
    let secs = days_from_civil(y, mo, d) * 86400 + h * 3600 + mi * 60 + sec - offset;
    let (days, tod) = (secs.div_euclid(86400), secs.rem_euclid(86400));
    let (y, mo, d) = civil_from_days(days);
    Some(format!("{y:04}-{mo:02}-{d:02}T{:02}:{:02}:{:02}Z", tod / 3600, tod % 3600 / 60, tod % 60))
}

// Days since 1970-01-01 for a proleptic Gregorian date, and back
// (H. Hinnant's algorithms).
fn days_from_civil(y: i64, m: i64, d: i64) -> i64 {
    let y = if m <= 2 { y - 1 } else { y };
    let era = y.div_euclid(400);
    let yoe = y - era * 400;
    let doy = (153 * (if m > 2 { m - 3 } else { m + 9 }) + 2) / 5 + d - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    era * 146097 + doe - 719468
}

fn civil_from_days(z: i64) -> (i64, i64, i64) {
    let z = z + 719468;
    let era = z.div_euclid(146097);
    let doe = z - era * 146097;
    let yoe = (doe - doe / 1460 + doe / 36524 - doe / 146096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = doy - (153 * mp + 2) / 5 + 1;
    let m = if mp < 10 { mp + 3 } else { mp - 9 };
    (yoe + era * 400 + i64::from(m <= 2), m, d)
}

#[cfg(test)]
mod tests {
    use super::*;

    // Made with openssl over the canonical record below.
    const PUB: &str = "5o0p6H6bnSAs6RxPCwwQJnSGuyLXjApGGmoUJg6iwMQ=";
    const SIG: &str = "j99h8KXDEJZK5W9ispouJAUNwTI1VIfGZT5Z85raToC3t07DC6Ic28lFsslFkYunTnR4HK2VeUzrL23/pZYXCg==";

    fn sha() -> String {
        "ab".repeat(32)
    }

    fn record<'a>(sha: &'a str, at: &'a str) -> Record<'a> {
        Record { project: "field-kit", version: "1.1.15", channel: "release", sha256: sha, published_at: at }
    }

    #[test]
    fn canonical_form() {
        let s = sha();
        assert_eq!(
            canonical(&record(&s, "2026-12-18T10:00:00Z")).unwrap(),
            format!(
                r#"{{"channel":"release","project":"field-kit","published_at":"2026-12-18T10:00:00Z","sha256":"{s}","version":"1.1.15"}}"#
            )
        );
        let mut out = String::new();
        push_json(&mut out, "a<b>&\"\\\n\u{1}\u{2028}é");
        assert_eq!(out, r#""a\u003cb\u003e\u0026\"\\\n\u0001\u2028é""#);
    }

    #[test]
    fn times() {
        assert_eq!(utc_second("2026-12-18T10:00:00Z").unwrap(), "2026-12-18T10:00:00Z");
        assert_eq!(utc_second("2026-12-18T10:00:00.999999Z").unwrap(), "2026-12-18T10:00:00Z");
        assert_eq!(utc_second("2026-12-18T02:00:00-08:00").unwrap(), "2026-12-18T10:00:00Z");
        assert_eq!(utc_second("2027-01-01T00:30:00+01:00").unwrap(), "2026-12-31T23:30:00Z");
        assert_eq!(utc_second("2024-02-29T23:00:00-02:00").unwrap(), "2024-03-01T01:00:00Z");
        for bad in ["", "2026-12-18", "2026-12-18T10:00:00", "2026-13-01T00:00:00Z", "2026-12-18T10:00:00+0800"] {
            assert_eq!(utc_second(bad), None, "{bad}");
        }
    }

    #[test]
    fn pinned_keys() {
        use sha2::{Digest, Sha256};
        for p in PINNED {
            assert_eq!(p.id, hex::encode(&Sha256::digest(p.key)[..8]));
            VerifyingKey::from_bytes(&p.key).unwrap();
        }
        // A release on dred.bezgelor.com, signed with the active key.
        let tapthat = Record {
            project: "tapthat",
            version: "1.0.0",
            channel: "release",
            sha256: "a50eb1e3f6b651cf4f0e3c44cd055ad654fad0f081d5eb041df74b24930bc3db",
            published_at: "2026-12-19T22:01:55Z",
        };
        let sig = "b9DUMIy1KM2jwysCCYiQ6JdErbttPHG9mfeL6Ygm8twLFdgXpgFpmP1M5xsbQgr0kqxPEeItgWXGjPL6j8DyCg==";
        Keys::trusted().verify(&tapthat, "e34d641bdb04ad0e", sig).unwrap();
    }

    #[test]
    fn verifies() {
        let mut k = Keys::default();
        k.add("k1", PUB).unwrap();
        let s = sha();
        k.verify(&record(&s, "2026-12-18T10:00:00Z"), "k1", SIG).unwrap();
        // The same instant written another way still checks.
        k.verify(&record(&s, "2026-12-18T11:00:00.5+01:00"), "k1", SIG).unwrap();
        // Anything changed does not.
        assert!(k.verify(&record(&s, "2026-12-18T10:00:01Z"), "k1", SIG).is_err());
        let other = "cd".repeat(32);
        assert!(k.verify(&record(&other, "2026-12-18T10:00:00Z"), "k1", SIG).is_err());
        assert!(k.verify(&record(&s, "2026-12-18T10:00:00Z"), "k2", SIG).is_err());
        assert!(k.verify(&record(&s, "2026-12-18T10:00:00Z"), "k1", "AAAA").is_err());
        assert!(Keys::default().verify(&record(&s, "2026-12-18T10:00:00Z"), "k1", SIG).is_err());
    }
}
