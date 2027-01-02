# The DRED app

The desktop app of spec section 6: it finds WildStar's addons folder, adopts the addons already in it, and installs,
updates, rolls back and removes addons from a DRED server, and native mods in the client folder. Tauri 2, with the core in Rust and a plain TypeScript UI.

| Folder | What it holds |
|---|---|
| `core/` | `dred-core`: every file operation and server call, with its tests. No GUI. |
| `src-tauri/` | The Tauri shell: commands that pass the UI's requests to the core, and the folder picker. |
| `src/` | The UI's TypeScript, compiled into `ui/js/`. |
| `ui/` | The page and its styles. |
| `e2e/` | Presses the real app's buttons, on Linux and Windows. |
| `notices.mjs` | Writes `src-tauri/licences.txt`, shown under Settings. Run it after a change to `Cargo.lock` or Marked. |
| `release.mjs` | Signs the built installers and writes the update feed (docs/SIGNING.md). |

For the optional Local Server extension, see [testing the plugin host](../docs/PLUGIN-HOST.md).

## Building

You need Rust 1.93 or newer, Node with npm, and Tauri's system libraries (on Linux, webkit2gtk-4.1, libsoup3, gtk3 and libayatana-appindicator3).

**Settings → Window → Minimize to tray** starts off. Turn it on to keep DRED running when minimized.
Use Show DRED in the tray menu or open DRED again to restore it. Closing the window or choosing Quit exits.
On Linux, DRED needs `gdbus` and a panel that displays AppIndicators to minimize to the tray.

### Protected WildStar folders on Windows

Run DRED normally. If Windows protects the selected game folder, the wizard and Settings
show a warning. Regular addons still go into the player's Addons folder. Start native mod
updates yourself from **My Addons**. Background checks leave them pending and record why
in Activity. Windows may ask for approval more than once, including when creating a folder
or restoring files after a cancelled operation.

WSMod normally creates `Client64\wsmod` on first launch. Releases through 0.3.2 also put
their licence and notices there. New builds use `Client64\WSMod-docs` for those files.
When updating, check the new paths and approve the change. Your settings stay in `wsmod`.

After installing WSMod, choose **Allow file creation** if prompted so the game can create
and rotate its settings. You can choose **Later** and return to **Settings → Client folder →
Allow WSMod settings**. This grants your Windows account permission to create files directly
in `Client64\wsmod`. It leaves the permissions on `Client64`, existing files and subfolders
unchanged. The permission remains on the folder while it exists, including after removal
of the mod. Existing read-only settings may still need attention from an administrator.

### Build commands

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

On Windows, `npx tauri build --bundles nsis` makes a per-user installer. The GitHub Actions workflow in `.github/workflows/desktop.yml`
builds it, installs it and tries the app (below). It runs only when someone starts **Desktop app** by hand with
`windows` ticked. `linux` does the same for the AppImage, on Ubuntu 22.04: an
AppImage needs at least the glibc of the system it was built on, so one built on a newer system leaves players out.

On a Mac with Apple silicon and Xcode's command line tools:

```sh
npx tauri build --bundles app,dmg    # the disk image players download
node mac-archive.mjs                 # the .app.tar.gz an installed app updates from; checks the code signature
```

The build is signed ad hoc unless you give it an Apple certificate (docs/SIGNING.md). Without one, macOS makes the player allow the app.
Releases come from the **Mac release** workflow, signed with Developer ID and notarized. Tick
`macos` in the **Desktop app** workflow to build and try it. The app updates itself from any folder the player can write to, but not from the
disk image, nor when macOS runs it from a temporary copy because it was not moved after the download.
On macOS DRED finds the prefix `bezgelor-macos.sh` makes, CrossOver bottles and `~/.wine`. It does not look for
game folders on the Desktop there, as macOS would ask the player for permission.

The app can only update itself on Linux when it runs from the AppImage.

The app trusts only the release keys built into it (`core/src/record.rs`). A debug build also takes one key from
`DRED_APP_DEV_KEY` (`key_id:base64`, as `GET /api/v1/key` shows it), for working against a local DRED.

The Windows installer, Linux AppImage and Mac app use Praeco to check stable releases of `Bezgelor/dred`
on GitHub. The player chooses **Update and restart**. The app verifies the version and installer
with the publisher key in `src-tauri/src/update.rs`. A package installed by a Linux distribution
remains under the package manager's control.

Run `cargo test -p dred-app` with the GUI libraries installed for the updater tests.
`e2e/upgrade.mjs` runs separately in disposable GitHub Actions jobs because it replaces installed files.
See [Signing](../docs/SIGNING.md#the-apps-own-updates) for the release procedure.

## Checking a Client Data installation

Close WildStar and its launcher. In **Settings → Client folder**, choose the
`Client64` folder you play from, then select **Verify installation**. You can
also use **View diagnostics** and **Copy diagnostics** after a failed Client
Data change. Keep any existing backup in place.

DRED reads the archive layout and catalogue, both indexes, the character
creation table, tables used by installed Client Data mods and the DRED backup
if present. It checks only the data needed for these changes. It leaves game
files untouched. The report contains file names, sizes, checksums and check
results. It omits local paths and file contents. Review it before sharing it
in a support thread. DRED sends nothing automatically.

## Interrupted downloads

Addons, native mods, plugins, server packages and DRED installers use the same transfer code.
The connection has 15 seconds to open. Each successful read resets a 30-second timer.
There are at most four attempts, including the first. A retry requests the missing suffix
and checks its position and total length. A full response starts over. DRED keeps partial
bytes in memory only during that operation. It checks the complete length and SHA-256
before handing the file to the existing signature and installation checks.
For a failed transfer, **Activity → Export log** saves the last 24 hours.

Run these tests from `app/` on each x86-64 target. The slow runs serve test-signed files
the size of the 1.2.11 packages over loopback. They use temporary directories and never
start the downloaded helper. Set `$env:DRED_TEST_MBPS = "2"` or `"5"` in PowerShell.

```sh
cargo test --locked -p dred-core --test download -- --include-ignored
DRED_TEST_MBPS=2 cargo test --locked -p dred-core --test slow -- --ignored --nocapture
DRED_TEST_MBPS=5 cargo test --locked -p dred-core --test slow -- --ignored --nocapture
```

### First install on 0.2.1

If **Get server** times out, a faster connection or a copy from another computer running
the same OS and architecture works. Install the plugin normally on the destination.
On the faster computer use **Get server** in a fresh profile, then quit DRED on both
computers. Copy only the resulting `runtime` directory to the same location on the destination.

* Windows uses `%APPDATA%\dred\local-server\runtime`.
* Linux uses `${XDG_DATA_HOME:-$HOME/.local/share}/dred/local-server/runtime`. Preserve the
  executable permission on `bezgelor-local`.

The directory should contain just `manifest.json`, `manifest.sig` and `bezgelor-local`
(`.exe` on Windows). Leave the rest of the profile behind. Use this only for a first
install with no existing runtime or world. Restart DRED. It checks the signed manifest
and the helper before launching. Use the normal upgrade flow for existing worlds.

## Trying the whole app

`e2e/run.mjs` starts the real app on an empty player's computer, presses its buttons and checks the files it leaves.
Pictures of the screens go to `target/e2e/*/shots/`. It needs Node 22.4 or newer; on Linux also Xvfb, D-Bus and ImageMagick.

```sh
xvfb-run -a -s "-screen 0 1180x760x24" dbus-run-session -- node e2e/run.mjs    # every screen, against a stand-in server
node e2e/run.mjs --live                                                        # a first visit to dred.bezgelor.com
node e2e/run.mjs --installed EXE                                               # the same with the installed app, on Windows
```

The first two use a debug build with the walk added to a copy of the UI. The last drives the release build as players get
it, through the WebView2 debugging port. `--live` and `--installed` install an addon and WSMod from the real site, so each
run counts as a download of both. On Windows it replaces DRED's data and the Addons folder, so it runs only where `CI` is set.
Nothing here starts WildStar: whether an addon loads in the game still takes a person.

## Not yet in it

An app for Intel Macs, Local Server on macOS, the launcher and client set-up of spec 6.4, and code signing on Windows.
