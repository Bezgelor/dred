//! The signed archive travels with the local backup. Disabling, restoring
//! and removing a release must work while the catalogue is offline.
use super::*;
use crate::api::{Client, Release};
use crate::fingerprint::sha256_hex;
use crate::record::Keys;
use crate::version::Version;
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use std::io::Cursor;

const MAX_TABLE_PACKAGE: u64 = 24 * 1024;
const MAX_ZIP: u64 = 16 << 20;
const MAX_MANIFEST: u64 = 48 << 20;

pub(super) enum Verified {
    Table(patch::Patch),
    Language(language::Dictionary),
}

#[derive(Deserialize)]
#[serde(untagged)]
enum RecipeBody {
    Legacy(Recipe),
    Table(patch::Patch),
}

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
struct Manifest<T> {
    project: String,
    version: String,
    recipe: T,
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
    r.file.as_ref().filter(|f| f.size <= MAX_ZIP).ok_or_else(invalid)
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

    pub(super) fn verify(&self, keys: &Keys) -> Result<Verified> {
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
        if entry.name() != "client-data.json" || !entry.is_file() || entry.is_symlink() || entry.size() > MAX_MANIFEST {
            return Err(invalid());
        }
        let mut buf = Vec::new();
        entry.take(MAX_MANIFEST + 1).read_to_end(&mut buf)?;
        if buf.len() as u64 > MAX_MANIFEST {
            return Err(invalid());
        }
        if let Ok(m) = serde_json::from_slice::<Manifest<language::Dictionary>>(&buf) {
            if m.project != self.release.project || m.version != self.release.version {
                return Err(invalid());
            }
            m.recipe.validate()?;
            return Ok(Verified::Language(m.recipe));
        }
        if f.size > MAX_TABLE_PACKAGE || buf.len() as u64 > MAX_TABLE_PACKAGE {
            return Err(invalid());
        }
        let m: Manifest<RecipeBody> = serde_json::from_slice(&buf).map_err(|_| invalid())?;

        if m.project != self.release.project || m.version != self.release.version {
            return Err(invalid());
        }
        let recipe = match m.recipe {
            RecipeBody::Table(p) => {
                p.validate()?;
                return Ok(Verified::Table(p));
            }
            RecipeBody::Legacy(r) => r,
        };
        let changes = recipe.changes;
        if recipe.format != 1
            || recipe.build != 16042
            || !(1..=64).contains(&changes.len())
            || changes.iter().enumerate().any(|(i, c)| {
                !(1..700).contains(&c.template)
                    || !matches!(c.race, 1 | 3 | 4 | 5 | 12 | 13 | 16)
                    || changes[..i].contains(c)
            })
        {
            return Err(invalid());
        }
        Ok(Verified::Table(patch::Patch {
            format: 2,
            build: 16042,
            table: "CharacterCreation.tbl".into(),
            sha256: String::new(),
            changes: changes
                .into_iter()
                .enumerate()
                .map(|(i, c)| patch::Change {
                    operation: "clone".into(),
                    id: 700 + i as u32,
                    source: Some(c.template as u32),
                    set: [("raceId".into(), c.race.into())].into(),
                })
                .collect(),
        }))
    }
}
