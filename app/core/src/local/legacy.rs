// Previously released, signed packages predate runtime declarations. Keep the
// exact old identities, trust roots and world locations for offline installs.
use super::Server;
use base64::{engine::general_purpose::STANDARD as B64, Engine};

impl Server {
    pub(crate) fn legacy_account(&self) -> bool {
        self.project.is_none() && self.client_on_play
    }
}

pub(super) fn reserved(project: &str, service: &str) -> bool {
    matches!(project, "bezgelor-server" | "nexus-forever")
        || matches!(service, "com.bezgelor.local" | "com.nexusforever.local")
}

pub(super) fn resolve(project: &str, id: &str, service: &str) -> Option<Server> {
    let (dir, executable, client_on_play, key, feed) = match (project, id, service) {
        ("bezgelor-server", "com.bezgelor.bezgelor-server", "com.bezgelor.local") => (
            "local-server",
            "bezgelor-local",
            false,
            option_env!("DRED_RUNTIME_PUBLIC_KEY"),
            option_env!("DRED_RUNTIME_FEED"),
        ),
        ("nexus-forever", "com.bezgelor.nexus-forever", "com.nexusforever.local") => {
            ("nexus-forever", "nexus-local", true, option_env!("DRED_NEXUS_PUBLIC_KEY"), option_env!("DRED_NEXUS_FEED"))
        }
        _ => return None,
    };
    #[cfg(debug_assertions)]
    let (key, feed) = {
        let prefix = if client_on_play { "DRED_DEV_NEXUS" } else { "DRED_DEV_RUNTIME" };
        (
            std::env::var(format!("{prefix}_PUBLIC_KEY")).ok().or_else(|| key.map(String::from)),
            std::env::var(format!("{prefix}_FEED")).ok().or_else(|| feed.map(String::from)),
        )
    };
    #[cfg(not(debug_assertions))]
    let feed = feed.map(String::from);
    Some(Server {
        project: None,
        directory: dir.into(),
        executable: executable.into(),
        client_on_play,
        key: key.and_then(|s| B64.decode(s).ok()?.try_into().ok()),
        feed: feed
            .filter(|s| s.starts_with("https://") || cfg!(debug_assertions) && s.starts_with("http://127.0.0.1:")),
    })
}
