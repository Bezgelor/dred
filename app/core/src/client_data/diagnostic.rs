//! Identify the bytes DRED actually checked. Never put a local path, archive
//! contents or text from an untrusted backup in the support log.
use super::{Error, Result};
use crate::fingerprint::sha256_hex;
use std::fmt::Display;

#[derive(Clone, Copy)]
pub(super) struct FileCheck<'a> {
    pub name: &'a str,
    pub len: u64,
}

impl<'a> FileCheck<'a> {
    pub fn for_path(path: &'a std::path::Path, len: u64) -> Self {
        // All leaves are DRED constants, even when the parent is user-selected.
        Self { name: path.file_name().and_then(|n| n.to_str()).unwrap_or("Client Data"), len }
    }

    pub fn failed(self, detail: impl Display) -> Error {
        Error::Refused(format!(
            "DRED couldn’t verify {} for WildStar 16042. Keep your backup and see Activity for details.\nClient Data check: {} ({} bytes), {detail}",
            self.name, self.name, self.len
        ))
    }

    pub fn require(self, ok: bool, detail: impl Display) -> Result<()> {
        if ok {
            Ok(())
        } else {
            Err(self.failed(detail))
        }
    }

    pub fn digest(self, scope: impl Display, actual: &str, expected: &str) -> Result<()> {
        self.require(
            actual.eq_ignore_ascii_case(expected),
            format_args!("{scope}, actual SHA-256 {actual}, expected SHA-256 {expected}"),
        )
    }

    pub fn compare(self, scope: impl Display, actual: &[u8], expected: &[u8]) -> Result<()> {
        if actual != expected {
            return Err(self.failed(format_args!(
                "{scope}, actual SHA-256 {}, expected SHA-256 {}",
                sha256_hex(actual),
                sha256_hex(expected)
            )));
        }
        Ok(())
    }
}
