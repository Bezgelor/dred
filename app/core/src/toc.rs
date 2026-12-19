//! The game API versions an addon's toc.xml declares. The client calls an addon
//! declaring another version than its own "out of date", and loads it only if the
//! player allows that (spec 1.1). This only informs the player, so a file it
//! cannot read is passed over, never refused.

/// The API version of the WildStar client (`Apollo.GetAPIVersion()`).
pub const CLIENT_API: i64 = 16;

/// The APIVersion of every `<Addon>` element, in order. One without a readable
/// version is left out.
pub fn api_versions(toc: &str) -> Vec<i64> {
    let mut out = Vec::new();
    let mut rest = toc;
    while let Some(at) = rest.find('<') {
        rest = &rest[at..];
        if let Some(comment) = rest.strip_prefix("<!--") {
            let Some(end) = comment.find("-->") else { break };
            rest = &comment[end + 3..];
            continue;
        }
        rest = &rest[1..];
        let Some(mut attrs) = rest.strip_prefix("Addon").filter(|a| a.starts_with(char::is_whitespace)) else {
            continue;
        };
        while let Some((name, value, after)) = attribute(attrs) {
            if name == "APIVersion" {
                out.extend(value.trim().parse::<i64>());
            }
            attrs = after;
        }
        rest = attrs;
    }
    out
}

/// The next `name="value"` of a tag and what follows it, or None at the tag's end.
fn attribute(s: &str) -> Option<(&str, &str, &str)> {
    let s = s.trim_start();
    if s.starts_with(['>', '/']) {
        return None;
    }
    let (name, after) = s.split_once('=')?;
    let after = after.trim_start();
    let quote = after.chars().next().filter(|c| matches!(c, '"' | '\''))?;
    let (value, rest) = after[1..].split_once(quote)?;
    Some((name.trim_end(), value, rest))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_every_addon_element() {
        let one =
            r#"<?xml version="1.0"?><Addon Author="a > b" APIVersion="16" Name="Kit"><Script Name="Kit.lua"/></Addon>"#;
        assert_eq!(api_versions(one), vec![16]);
        let two = "<Addons APIVersion='3'><!-- <Addon APIVersion='1'/> -->\n<Addon\n  Name = 'A' APIVersion = '12' />\
                   <Addon Name='B' APIVersion='16'></Addon></Addons>";
        assert_eq!(api_versions(two), vec![12, 16]);
    }

    #[test]
    fn passes_over_what_it_cannot_read() {
        for bad in [
            "",
            "x",
            "<",
            "<Addon",
            "<Addon Name='Kit'/>",
            "<Addon APIVersion='new'/>",
            "<Addon APIVersion=16>",
            "<!-- <Addon",
        ] {
            assert!(api_versions(bad).is_empty(), "{bad}");
        }
    }
}
