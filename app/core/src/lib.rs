//! The DRED app's core (spec 6). It does every file operation; the Tauri shell
//! only passes the UI's requests in and the results out.
//!
//! Its rules (spec 6.3): it writes only inside the addons folder it was given and
//! its own data folder, never runs anything it downloads, and checks the signed
//! release record and the file hash before it extracts anything.

pub mod api;
pub mod archive;
mod download;
pub mod error;
pub mod fingerprint;
pub mod folders;
pub mod local;
pub mod manager;
pub mod plugins;
pub mod record;
pub mod settings;
pub mod state;
pub mod toc;
pub mod version;

pub use error::{Error, Result};
