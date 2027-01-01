//! DRED's public API (spec 4), as much of it as the app reads.

use crate::error::{Error, Result};
use crate::toc::CLIENT_API;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;

/// The largest release file the app will download.
pub const MAX_DOWNLOAD: u64 = 256 << 20;

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Project {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub component: Option<ComponentRules>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub components: Vec<ComponentOffer>,
    pub id: String,
    pub kind: String,
    pub name: String,
    pub author: String,
    /// The address of its picture, a small square; empty if it has none.
    pub icon: String,
    pub summary: String,
    pub description: String,
    pub license: String,
    pub categories: Vec<String>,
    pub state: String,
    pub downloads: i64,
    pub latest: HashMap<String, String>,
    pub discovery: bool,
    pub external_url: String,
    pub links: Links,
    pub screenshots: Vec<Screenshot>,
    pub upstream: Vec<UpstreamDLL>,
    pub updated_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
#[serde(default)]
pub struct ComponentRules {
    pub windows: bool,
    pub linux: bool,
    pub conflicts: Vec<String>,
    pub windows_note: String,
    pub linux_note: String,
}

impl ComponentRules {
    pub fn supports(&self, os: &str) -> bool {
        match os {
            "windows" => self.windows,
            "linux" => self.linux,
            _ => false,
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ComponentOffer {
    pub id: String,
    pub name: String,
    pub rules: ComponentRules,
    pub preselected: bool,
    pub description: String,
}

/// A fingerprint of the author's binary, separate from DRED's signed files.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct UpstreamDLL {
    pub version: String,
    pub name: String,
    pub sha256: String,
    pub size: u64,
    pub client_build: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Screenshot {
    pub url: String,
    pub caption: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Links {
    pub page: String,
    pub source: String,
    pub issues: String,
    pub discord: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ProjectList {
    pub projects: Vec<Project>,
    pub total: i64,
    pub page: i64,
    pub per_page: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Release {
    // Omit false to preserve pre-language-pack offline journal bytes.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub language_pack: bool,
    pub min_dred: String,
    pub project: String,
    pub version: String,
    pub channel: String,
    pub state: String,
    pub api_versions: Vec<i64>,
    pub dependencies: Vec<Dependency>,
    pub changelog: String,
    pub withdrawn_reason: String,
    /// The Bezgelor server version it needs, if any.
    pub bezgelor: String,
    pub downloads: i64,
    pub build: Option<Build>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub upstream_package: Option<UpstreamPackage>,
    pub file: Option<FileRef>,
    pub published_at: String,
    pub signed: Option<Signature>,
    pub folder_sha256: String,
    /// For a native mod: the client build it targets.
    pub client_build: i64,
    /// Paths under Addons, or the client folder for a native mod.
    pub files: Vec<ReleaseFile>,
}

/// One file in a release.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct ReleaseFile {
    pub name: String,
    pub sha256: String,
    pub size: u64,
}

/// Staff-selected binaries from an upstream release, packaged without recompiling.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct UpstreamPackage {
    pub repository: String,
    pub release_url: String,
    pub archive_sha256: String,
}

/// How DRED built it from source, when it did.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Build {
    pub tag: String,
    pub commit: String,
    pub commit_url: String,
    pub log_url: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Dependency {
    pub id: String,
    pub version: String,
    #[serde(rename = "type")]
    pub kind: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct FileRef {
    pub name: String,
    pub size: u64,
    pub sha256: String,
    pub url: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Signature {
    pub key_id: String,
    pub signature: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Match {
    pub folder_sha256: String,
    pub project: String,
    pub version: String,
    pub url: String,
}

/// What to look for in the catalogue; empty fields ask for everything.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Search {
    pub q: String,
    pub category: String,
    /// "updated" (the server's default), "downloads" or "name".
    pub sort: String,
    /// "addon" or "native"; empty for both.
    pub kind: String,
    /// Only projects with a version made for the client's API version.
    pub fits_client: bool,
    pub page: i64,
}

#[derive(Deserialize)]
struct ReleaseList {
    releases: Vec<Release>,
}

#[derive(Deserialize)]
struct Matches {
    matches: Vec<Match>,
}

#[derive(Deserialize)]
struct ErrorBody {
    error: String,
}

/// A client for one DRED server. Cheap to clone.
#[derive(Clone)]
pub struct Client {
    base: String,
    http: reqwest::Client,
    files: reqwest::Client,
}

impl Client {
    pub fn new(base: &str) -> Result<Client> {
        let base = base.trim_end_matches('/').to_string();
        if !(base.starts_with("https://") || base.starts_with("http://")) {
            return Err(Error::Refused(format!("{base} is not a web address")));
        }
        let http = reqwest::Client::builder()
            .user_agent(concat!("dred-app/", env!("CARGO_PKG_VERSION")))
            .https_only(base.starts_with("https://"))
            .connect_timeout(std::time::Duration::from_secs(15))
            .timeout(std::time::Duration::from_secs(300))
            .build()?;
        let files = crate::download::client().https_only(base.starts_with("https://")).build()?;
        Ok(Client { base, http, files })
    }

    pub fn base(&self) -> &str {
        &self.base
    }

    async fn get<T: serde::de::DeserializeOwned>(&self, path: &str, query: &[(&str, String)]) -> Result<T> {
        let r = self.http.get(format!("{}{path}", self.base)).query(query).send().await?;
        decode(r).await
    }

    /// A page of the catalogue.
    pub async fn projects(&self, s: &Search) -> Result<ProjectList> {
        let mut query = vec![("page", s.page.max(1).to_string())];
        for (name, value) in [("q", &s.q), ("category", &s.category), ("sort", &s.sort), ("kind", &s.kind)] {
            if !value.is_empty() {
                query.push((name, value.clone()));
            }
        }
        if s.fits_client {
            query.push(("api", CLIENT_API.to_string()));
        }
        self.get("/api/v1/projects", &query).await
    }

    pub async fn project(&self, id: &str) -> Result<Project> {
        self.get(&format!("/api/v1/projects/{}", path_part(id)?), &[]).await
    }

    pub async fn releases(&self, id: &str) -> Result<Vec<Release>> {
        let l: ReleaseList = self.get(&format!("/api/v1/projects/{}/releases", path_part(id)?), &[]).await?;
        Ok(l.releases)
    }

    pub async fn release(&self, id: &str, version: &str) -> Result<Release> {
        self.get(&format!("/api/v1/projects/{}/releases/{}", path_part(id)?, path_part(version)?), &[]).await
    }

    /// Which published releases have these folder fingerprints (at most 500 a call).
    pub async fn fingerprints(&self, folders: &[String]) -> Result<Vec<Match>> {
        let mut out = Vec::new();
        for chunk in folders.chunks(500) {
            let r = self
                .http
                .post(format!("{}/api/v1/fingerprints", self.base))
                .json(&serde_json::json!({ "folders": chunk }))
                .send()
                .await?;
            let m: Matches = decode(r).await?;
            out.extend(m.matches);
        }
        Ok(out)
    }

    /// Downloads a release file, refusing anything larger than it claims or
    /// than MAX_DOWNLOAD. The caller also checks its signed record.
    pub async fn download(&self, f: &FileRef) -> Result<Vec<u8>> {
        if f.size > MAX_DOWNLOAD {
            return Err(Error::Refused(format!("{} is larger than the app downloads", f.name)));
        }
        if self.base.starts_with("https://") && !f.url.starts_with("https://") {
            return Err(Error::Unsafe(format!("{} is not served over https", f.name)));
        }
        crate::download::fetch(&self.files, &f.url, f.size, &f.sha256).await
    }
}

async fn decode<T: serde::de::DeserializeOwned>(r: reqwest::Response) -> Result<T> {
    let status = r.status();
    let body = r.bytes().await?;
    if !status.is_success() {
        let msg = serde_json::from_slice::<ErrorBody>(&body).map(|e| e.error).unwrap_or_else(|_| status.to_string());
        return Err(Error::Server(status.as_u16(), msg));
    }
    Ok(serde_json::from_slice(&body)?)
}

/// A project id or version as one URL path part. They are plain names on
/// DRED; anything else is refused rather than escaped.
fn path_part(s: &str) -> Result<&str> {
    if !s.is_empty()
        && s.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_' | b'.'))
        && s != "."
        && s != ".."
    {
        Ok(s)
    } else {
        Err(Error::Refused(format!("{s:?} is not a project name")))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_a_release() {
        let j = r#"{"project":"kit","version":"1.1.15","channel":"release","state":"published","api_versions":[16],
            "dependencies":[{"id":"lib","version":"1.0.0","type":"required"}],
            "file":{"name":"kit-1.1.15.zip","size":3,"sha256":"aa","url":"https://x/f"},
            "published_at":"2026-12-18T10:00:00Z","downloads":4,"signed":{"key_id":"k1","signature":"c2ln"},
            "files":[{"name":"Kit/toc.xml","sha256":"bb","size":1}],"folder_sha256":"cc"}"#;
        let r: Release = serde_json::from_str(j).unwrap();
        assert_eq!(r.dependencies[0].kind, "required");
        assert_eq!(r.signed.unwrap().key_id, "k1");
        assert_eq!(r.folder_sha256, "cc");
    }

    #[test]
    fn path_parts() {
        assert!(path_part("field-kit").is_ok());
        assert!(path_part("1.2.3").is_ok());
        for bad in ["", "..", "a/b", "a?b", "a b"] {
            assert!(path_part(bad).is_err(), "{bad}");
        }
    }
}
