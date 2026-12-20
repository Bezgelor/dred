# The DRED app

The desktop app of spec section 6: it finds WildStar's addons folder, adopts the addons already in it, and installs,
updates, rolls back and removes addons from a DRED server. Tauri 2, with the core in Rust and a plain TypeScript UI.

| Folder | What it holds |
|---|---|
| `core/` | `dred-core`: every file operation and server call, with its tests. No GUI. |
| `src-tauri/` | The Tauri shell: commands that pass the UI's requests to the core, and the folder picker. |
| `src/` | The UI's TypeScript, compiled into `ui/js/`. |
| `ui/` | The page and its styles. |
| `release.mjs` | Signs the built installers and writes the update feed (docs/SIGNING.md). |

## Building

You need Rust, Node with npm, and Tauri's system libraries (on Linux, webkit2gtk-4.1, libsoup3 and gtk3).

```sh
npm install                 # TypeScript, for the UI
npm run build               # src/*.ts into ui/js/
cargo test -p dred-core     # the core's tests; needs no GUI libraries
cargo build --release --features custom-protocol -p dred-app
```

Installers for Linux, after `npm install`:

```sh
npm run tauri build -- --bundles deb         # no downloads beyond the crates
npm run tauri build -- --bundles appimage    # also fetches AppRun, linuxdeploy and the AppImage runtime
```

On Windows, `npx tauri build --bundles nsis` is set up to make a per-user installer; it has not been tried yet. The
CircleCI job in `.circleci/config.yml` builds it, installs it and starts the app. It runs only when a pipeline is
started by hand with the parameter `windows` set to true. `linux` does the same for the AppImage, on Ubuntu 22.04: an
AppImage needs at least the glibc of the system it was built on, so one built on a newer system leaves players out.

The app can only update itself on Linux when it runs from the AppImage.

The app trusts only the release keys built into it (`core/src/record.rs`). A debug build also takes one key from
`DRED_APP_DEV_KEY` (`key_id:base64`, as `GET /api/v1/key` shows it), for working against a local DRED.

The app updates itself with files signed by the key in `src-tauri/src/update.rs`. A debug build takes a key and a feed
from `DRED_APP_DEV_UPDATE_KEY` and `DRED_APP_DEV_UPDATE_FEED` instead. `cargo test -p dred-app` checks what it
refuses; it needs the GUI libraries.

## Not yet in it

Native mods (with the player's consent screen), an installer for macOS, the launcher and client set-up of
spec 6.4, and code signing.
