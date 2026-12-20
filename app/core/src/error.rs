use std::fmt;

/// Everything the core can fail with, as text the UI can show a player.
#[derive(Debug)]
pub enum Error {
    Io(std::io::Error),
    Http(String),
    /// The server answered with an error status and message.
    Server(u16, String),
    /// A release failed a check: hash, signature, archive safety.
    Unsafe(String),
    /// The request cannot be done as asked (a folder taken, nothing to roll back to).
    Refused(String),
    Json(serde_json::Error),
}

pub type Result<T> = std::result::Result<T, Error>;

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Io(e) if crate::state::in_use(e) => {
                write!(f, "{e}. If WildStar is running, close it and try again")
            }
            Error::Io(e) => write!(f, "{e}"),
            Error::Http(e) => write!(f, "could not reach the server: {e}"),
            Error::Server(code, msg) => write!(f, "the server said {code}: {msg}"),
            Error::Unsafe(msg) => write!(f, "refused, failed a check: {msg}"),
            Error::Refused(msg) => write!(f, "{msg}"),
            Error::Json(e) => write!(f, "unreadable data: {e}"),
        }
    }
}

impl std::error::Error for Error {}

impl From<std::io::Error> for Error {
    fn from(e: std::io::Error) -> Self {
        Error::Io(e)
    }
}

impl From<serde_json::Error> for Error {
    fn from(e: serde_json::Error) -> Self {
        Error::Json(e)
    }
}

impl From<reqwest::Error> for Error {
    fn from(e: reqwest::Error) -> Self {
        // Without the URL: it can hold nothing secret today, but errors are shown.
        Error::Http(e.without_url().to_string())
    }
}

impl From<zip::result::ZipError> for Error {
    fn from(e: zip::result::ZipError) -> Self {
        Error::Unsafe(format!("not a readable zip: {e}"))
    }
}
