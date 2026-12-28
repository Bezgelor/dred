//! The signed archive travels with the local backup. Disabling, restoring
//! and removing a release must work while the catalogue is offline.
use super::*;
use crate::api::{Client, Release};
use crate::fingerprint::sha256_hex;
use crate::record::Keys;
use crate::version::Version;
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use std::io::Cursor;

const MAX: u64 = 16 * 1024;

#[derive(Clone, Copy, Deserialize, Eq, PartialEq)]
#[serde(deny_unknown_fields)]
pub(super) struct Change {
    pub template: usize,
    pub race: u32,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Recipe {
    format: u32,
    build: u32,
    changes: Vec<Change>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Manifest {
    project: String,
    version: String,
    recipe: Recipe,
}

#[derive(Serialize, Deserialize)]
pub struct Package {
    pub(super) name: String,
    pub(super) release: Release,
    pub(super) bytes: String,
}

fn invalid() -> Error {
    Error::Refused("This Client Data release is invalid or requires a newer version of DRED.".into())
}

fn preflight<'a>(r: &'a Release, keys: &Keys) -> Result<&'a crate::api::FileRef> {
    if r.state != "published"
        || !matches!(r.channel.as_str(), "release" | "beta" | "alpha")
        || Version::parse(&r.version).is_none()
        || r.client_build != 16042
        || Version::parse(&r.min_dred).ok_or_else(invalid)? > Version::parse(env!("CARGO_PKG_VERSION")).unwrap()
        || !r.dependencies.is_empty()
        || !r.files.is_empty()
    {
        return Err(invalid());
    }
    keys.check(r)?;
    r.file.as_ref().filter(|f| f.size <= MAX).ok_or_else(invalid)
}

impl Package {
    pub async fn download(api: &Client, keys: &Keys, id: &str, version: &str) -> Result<Self> {
        let p = api.project(id).await?;
        if p.id != id || p.kind != "client-data" || p.discovery {
            return Err(invalid());
        }
        let release = api.release(id, version).await?;
        if release.project != id || release.version != version {
            return Err(invalid());
        }
        let file = preflight(&release, keys)?;
        let bytes = B64.encode(api.download(file).await?);
        // The signed record and file reference suffice for offline validation.
        let release = Release {
            project: release.project,
            version: release.version,
            channel: release.channel,
            state: release.state,
            client_build: release.client_build,
            min_dred: release.min_dred,
            signed: release.signed,
            published_at: release.published_at,
            file: release.file,
            ..Default::default()
        };
        Ok(Self { name: p.name, release, bytes })
    }

    pub(super) fn verify(&self, keys: &Keys) -> Result<Vec<Change>> {
        let f = preflight(&self.release, keys)?;
        let data = B64.decode(&self.bytes).map_err(|_| invalid())?;
        if data.len() as u64 != f.size || sha256_hex(&data) != f.sha256 {
            return Err(invalid());
        }
        let mut zip = zip::ZipArchive::new(Cursor::new(data))?;
        if zip.len() != 1 {
            return Err(invalid());
        }
        let entry = zip.by_index(0)?;
        if entry.name() != "client-data.json" || !entry.is_file() || entry.is_symlink() || entry.size() > MAX {
            return Err(invalid());
        }
        let mut buf = Vec::new();
        entry.take(MAX + 1).read_to_end(&mut buf)?;
        if buf.len() as u64 > MAX {
            return Err(invalid());
        }
        let m: Manifest = serde_json::from_slice(&buf).map_err(|_| invalid())?;
        let changes = m.recipe.changes;
        if m.project != self.release.project
            || m.version != self.release.version
            || m.recipe.format != 1
            || m.recipe.build != 16042
            || !(1..=64).contains(&changes.len())
            || changes.iter().enumerate().any(|(i, c)| {
                !(1..700).contains(&c.template)
                    || !matches!(c.race, 1 | 3 | 4 | 5 | 12 | 13 | 16)
                    || changes[..i].contains(c)
            })
        {
            return Err(invalid());
        }
        Ok(changes)
    }
}
