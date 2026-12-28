// Frozen compatibility records for installed plugins and runtime signatures
// issued before the project field existed. Never add new plugins to this file.
use super::{Engine, RuntimeSpec, Server, B64};
use serde::Deserialize;
use std::{collections::HashMap, sync::LazyLock};

#[derive(Deserialize)]
struct Profile {
    id: String,
    service: String,
    runtime: RuntimeSpec,
    directory: String,
    debug: String,
}

static PROFILES: LazyLock<HashMap<String, Profile>> = LazyLock::new(|| {
    serde_json::from_str(include_str!("legacy.json")).expect("invalid bundled compatibility profiles")
});

impl Server {
    pub(crate) fn legacy_account(&self) -> bool {
        self.project.is_none() && self.client_on_play
    }
}
pub(super) fn reserved(project: &str, service: &str) -> bool {
    PROFILES.contains_key(project)
        || PROFILES.values().any(|p| p.service == service || p.runtime.feed.rsplit('/').next() == Some(project))
}

pub(super) fn resolve(project: &str, id: &str, service: &str, spec: Option<&RuntimeSpec>) -> Option<Server> {
    let old = PROFILES.get(project)?;
    if id != old.id || service != old.service || spec.is_some_and(|s| s != &old.runtime) {
        return None;
    }
    let spec = spec.unwrap_or(&old.runtime);
    let mut server = Server {
        project: None,
        directory: old.directory.clone().into(),
        executable: spec.executable.clone(),
        client_on_play: spec.client_on_play,
        key: Some(B64.decode(&spec.public_key).ok()?.try_into().ok()?),
        feed: Some(spec.feed.clone()),
    };
    if cfg!(debug_assertions) {
        let prefix = format!("DRED_DEV_{}", old.debug);
        if let Ok(key) = std::env::var(format!("{prefix}_PUBLIC_KEY")) {
            server.key = B64.decode(key).ok().and_then(|k| k.try_into().ok());
        }
        if let Ok(feed) = std::env::var(format!("{prefix}_FEED")) {
            server.feed = feed.starts_with("http://127.0.0.1:").then_some(feed);
        }
    }
    Some(server)
}
