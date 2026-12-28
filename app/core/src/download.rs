//! A transfer lives for one install attempt. Keep its prefix private in memory
//! and return nothing until the complete object matches the reviewed digest.
use crate::{api::MAX_DOWNLOAD, fingerprint::sha256_hex, Error, Result};
use reqwest::{header, Client, StatusCode};
use std::time::Duration;

const ATTEMPTS: usize = 4;
const STALL: Duration = Duration::from_secs(30);
const HELP: &str = "See Activity → Export log (last 24 hours).";

pub(crate) fn client() -> reqwest::ClientBuilder {
    Client::builder()
        .user_agent(concat!("dred-app/", env!("CARGO_PKG_VERSION")))
        .connect_timeout(Duration::from_secs(15))
        .read_timeout(STALL)
        .no_gzip()
        .no_brotli()
        .no_deflate()
        .no_zstd()
}

fn invalid(reason: &str) -> Error {
    Error::Unsafe(format!("{reason}. This file wasn't installed. {HELP}"))
}

struct Transfer {
    bytes: Vec<u8>,
    etag: Option<header::HeaderValue>,
}

enum Outcome {
    Finished,
    Interrupted(String),
}

impl Transfer {
    async fn attempt(&mut self, http: &Client, url: &str, size: u64) -> Result<Outcome> {
        let offset = self.bytes.len() as u64;
        let mut request = http.get(url).header(header::ACCEPT_ENCODING, "identity");
        if offset > 0 {
            request = request.header(header::RANGE, format!("bytes={offset}-"));
            if let Some(tag) = &self.etag {
                request = request.header(header::IF_RANGE, tag);
            }
        }
        let mut response = match request.send().await {
            Ok(r) => r,
            Err(e) if e.is_timeout() => return Ok(Outcome::Interrupted("The server took too long to answer".into())),
            Err(_) => return Ok(Outcome::Interrupted("Could not connect to the download server".into())),
        };
        let headers = response.headers();
        let tag = headers.get(header::ETAG).filter(|t| t.as_bytes().starts_with(b"\""));
        match response.status() {
            StatusCode::OK => {
                // A host may ignore Range, or If-Range may no longer match.
                // A full response always replaces the prefix.
                if headers.contains_key(header::CONTENT_RANGE) {
                    return Err(invalid("Unexpected range on a full download"));
                }
                self.bytes.clear();
                self.etag = tag.cloned();
            }
            StatusCode::PARTIAL_CONTENT if offset > 0 => {
                let expected = format!("bytes {offset}-{}/{size}", size - 1);
                let mut ranges = headers.get_all(header::CONTENT_RANGE).iter();
                if ranges.next().and_then(|r| r.to_str().ok()) != Some(expected.as_str()) || ranges.next().is_some() {
                    return Err(invalid("The server resumed at the wrong position or changed the file size"));
                }
                // Digest-addressed hosts need not send a validator. In that
                // case the pinned whole-file hash is the identity check.
                if self.etag.is_some() && self.etag.as_ref() != tag {
                    return Err(invalid("The file changed while downloading"));
                }
            }
            status if matches!(status.as_u16(), 408 | 500 | 502 | 503 | 504) => {
                return Ok(Outcome::Interrupted(format!("The server returned HTTP {}", status.as_u16())));
            }
            status => return Err(invalid(&format!("Unexpected download response (HTTP {})", status.as_u16()))),
        }
        if headers.get_all(header::CONTENT_ENCODING).iter().any(|h| h != "identity") {
            return Err(invalid("Unexpected download encoding"));
        }
        let remaining = size - self.bytes.len() as u64;
        if let Some(len) = response.content_length().filter(|&len| len != remaining) {
            let how = if len > remaining { "larger" } else { "smaller" };
            return Err(invalid(&format!("The download is {how} than expected ({len} bytes instead of {remaining})")));
        }
        loop {
            match response.chunk().await {
                Ok(Some(chunk)) => {
                    if chunk.len() as u64 > size - self.bytes.len() as u64 {
                        return Err(invalid("The file is larger than expected"));
                    }
                    self.bytes.extend_from_slice(&chunk);
                }
                Ok(None) if self.bytes.len() as u64 == size => return Ok(Outcome::Finished),
                Err(e) if e.is_timeout() => return Ok(Outcome::Interrupted("The download stalled".into())),
                _ => return Ok(Outcome::Interrupted("The connection closed early".into())),
            }
        }
    }
}

pub(crate) async fn fetch(http: &Client, url: &str, size: u64, sha256: &str) -> Result<Vec<u8>> {
    if !(1..=MAX_DOWNLOAD).contains(&size) || sha256.len() != 64 || !sha256.bytes().all(|b| b.is_ascii_hexdigit()) {
        return Err(invalid("Missing or invalid file size or hash"));
    }
    let mut transfer = Transfer { bytes: Vec::with_capacity(size as usize), etag: None };
    for attempt in 1..=ATTEMPTS {
        let reason = match transfer.attempt(http, url, size).await? {
            Outcome::Finished => {
                if sha256_hex(&transfer.bytes) != sha256 {
                    return Err(invalid("The file failed its SHA-256 hash check"));
                }
                return Ok(transfer.bytes);
            }
            Outcome::Interrupted(reason) => reason,
        };
        let count = transfer.bytes.len() as u64;
        if attempt == ATTEMPTS {
            return Err(Error::Refused(format!(
                "{reason}. Download stopped at {:.1} of {:.1} MB after {attempt} attempts. Check your connection and try again. {HELP}",
                count as f64 / 1e6, size as f64 / 1e6
            )));
        }
        // No suffix to request if framing failed after the last byte.
        if count == size {
            transfer.bytes.clear();
        }
        tokio::time::sleep(Duration::from_millis(250 << (attempt - 1))).await;
    }
    unreachable!()
}
