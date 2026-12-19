//! Release versions: MAJOR.MINOR.PATCH, as the server accepts them.

use std::cmp::Ordering;
use std::fmt;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub struct Version(pub u32, pub u32, pub u32);

impl Version {
    /// Parses "1.2.3" the way the server does: three numbers, no leading zeros.
    pub fn parse(s: &str) -> Option<Version> {
        let mut n = [0u32; 3];
        let mut parts = s.split('.');
        for slot in &mut n {
            let p = parts.next()?;
            if p.is_empty() || p.len() > 9 || (p.len() > 1 && p.starts_with('0')) {
                return None;
            }
            if !p.bytes().all(|b| b.is_ascii_digit()) {
                return None;
            }
            *slot = p.parse().ok()?;
        }
        if parts.next().is_some() {
            return None;
        }
        Some(Version(n[0], n[1], n[2]))
    }
}

impl Ord for Version {
    fn cmp(&self, o: &Self) -> Ordering {
        (self.0, self.1, self.2).cmp(&(o.0, o.1, o.2))
    }
}

impl PartialOrd for Version {
    fn partial_cmp(&self, o: &Self) -> Option<Ordering> {
        Some(self.cmp(o))
    }
}

impl fmt::Display for Version {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}.{}.{}", self.0, self.1, self.2)
    }
}

/// Every channel an addon can be followed on, the steadiest first.
pub const CHANNELS: [&str; 3] = ["release", "beta", "alpha"];

/// The channels a player on `channel` takes releases from: release takes
/// release only, beta takes beta and release, alpha takes all three.
pub fn accepts(channel: &str) -> &'static [&'static str] {
    match channel {
        "alpha" => &["release", "beta", "alpha"],
        "beta" => &["release", "beta"],
        _ => &["release"],
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parse_and_order() {
        assert_eq!(Version::parse("1.10.0"), Some(Version(1, 10, 0)));
        assert!(Version::parse("1.2.10").unwrap() > Version::parse("1.2.9").unwrap());
        for bad in ["", "1.2", "1.2.3.4", "01.2.3", "1.x.3", "1.2.-3", "1.2.3-beta"] {
            assert_eq!(Version::parse(bad), None, "{bad}");
        }
    }

    #[test]
    fn channels() {
        assert_eq!(accepts("release"), &["release"]);
        assert_eq!(accepts("beta"), &["release", "beta"]);
        assert_eq!(accepts("anything"), &["release"]);
    }
}
