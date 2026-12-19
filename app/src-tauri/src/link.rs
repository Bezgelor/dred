//! The addresses the app is asked to open. A `dred://install/<id>` link comes
//! from the website's Install button; a web address comes from an addon's page.
//! Both are text from outside, so each is checked before it is used.

/// The addon a `dred://install/<id>` link names. The id has the shape the server
/// gives project ids (lowercase letters, digits and hyphens), anything else is no link.
pub fn project_of(link: &str) -> Option<String> {
    let id = link.strip_prefix("dred://install/")?.trim_end_matches('/');
    let edge = |c: Option<&u8>| c.is_some_and(|b| b.is_ascii_lowercase() || b.is_ascii_digit());
    let ok = id.len() <= 64
        && edge(id.as_bytes().first())
        && edge(id.as_bytes().last())
        && id.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-');
    ok.then(|| id.to_string())
}

/// A web address the system browser may be sent to: https or http only, with a
/// host, so a `file:` or program-handler link on an addon's page opens nothing.
pub fn web_address(link: &str) -> Option<&str> {
    let rest = link.strip_prefix("https://").or_else(|| link.strip_prefix("http://"))?;
    let host = rest.split(['/', '?', '#']).next().unwrap_or("");
    let plain = !host.is_empty() && !link.chars().any(|c| c.is_control() || c.is_whitespace());
    plain.then_some(link)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn install_links_name_a_project() {
        assert_eq!(project_of("dred://install/treasure-ledger"), Some("treasure-ledger".into()));
        assert_eq!(project_of("dred://install/treasure-ledger/"), Some("treasure-ledger".into()));
        assert_eq!(project_of("dred://install/a"), Some("a".into()));
    }

    #[test]
    fn other_links_are_refused() {
        for bad in [
            "dred://install/",
            "dred://install/-x",
            "dred://install/x-",
            "dred://install/Upper",
            "dred://install/../etc",
            "dred://install/a/b",
            "dred://install/a?x=1",
            "dred://remove/a",
            "https://install/a",
            "dred:install/a",
            "",
        ] {
            assert_eq!(project_of(bad), None, "{bad}");
        }
        assert_eq!(project_of(&format!("dred://install/{}", "a".repeat(65))), None);
        assert!(project_of(&format!("dred://install/{}", "a".repeat(64))).is_some());
    }

    #[test]
    fn only_web_addresses_open_in_the_browser() {
        assert_eq!(web_address("https://codeberg.org/x/y?z=1#a"), Some("https://codeberg.org/x/y?z=1#a"));
        assert_eq!(web_address("http://example.org"), Some("http://example.org"));
        for bad in [
            "file:///etc/passwd",
            "javascript:alert(1)",
            "https://",
            "https:///x",
            "https://a b",
            "https://a\n.b",
            "ms-msdt:x",
            "//x.org",
            "",
        ] {
            assert_eq!(web_address(bad), None, "{bad}");
        }
    }
}
