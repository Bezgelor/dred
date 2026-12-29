# Testing the DRED plugin host

The 0.2.4 test branch adds runtime declarations to host API 2. A new server that uses the existing controls and protocol can ship as a reviewed plugin and signed runtime. A new host capability still needs a desktop change.

A clean profile starts with no server installed. See the [Bezgelor guide](LOCAL-SERVER.md) and the [NexusForever build and test guide](../scripts/nexus-forever/README.md).

## Try the catalogue

For Linux, put a debug build of `dred-app` with the embedded UI and the Go `dred` binary in the same directory. Set `DRED_PREVIEW_BIN` to that directory and run `scripts/preview-plugins.sh`. The launcher also works alongside those binaries without the variable. It needs Bash, curl, Python 3, dbus-run-session and the [desktop libraries](../app/README.md#building).

The launcher starts a catalogue on loopback with a temporary SQLite database, signing key, empty Addons folder and DRED profile. Closing the app deletes the temporary profile. Leave the game folders set to their preview defaults.

1. Open **Browse → Show → DRED Plugins** or use the project page the launcher opens. Choose **Install**. Cancel once and check that no new icon appears.
2. Choose **Install and enable**. Bezgelor Server appears below Addons. The overview offers **Get server helper** until a native helper is available. Installation alone starts no server.
3. Open **Bezgelor Server → Developer**. No service starts. With a runtime installed, choose **Check status** to see supported tools. Cancel test world creation before confirming it on a second attempt.
4. Disable the plugin and check that its rail entry disappears. Enable it and verify that Developer is present and no test restarts. Removing the extension preserves saved worlds.
5. Start DRED with `--no-plugins` to suppress all extensions for a session.

For a persistent test catalogue, start the release signer as described in [SIGNING.md](SIGNING.md). Run `dred migrate -config dred.json` followed by `dred publish-plugin -config dred.json -owner local:kaihanga scripts/plugins/bezgelor-server.json`. Supply a reviewed manifest as the final argument. Repeating it for identical bytes does nothing. Running migrations alone never lists a plugin. Use a debug client with the corresponding test public key. Keep production signing material off development machines.

### Preview with the real Linux server

On Linux x86-64, build the two proof packages following the instructions in
`deploy/linux/README.md` in the Bezgelor checkout. Set `DRED_PREVIEW_BIN` to
the directory containing the two debug binaries. From the DRED checkout, run

```bash
scripts/preview-plugins.sh --test-runtime "$proof/base.bin" "$proof/new.bin"
```

Use only trusted builds. The preview uses Node to sign the selected files
with a temporary key in memory and serve them on loopback. It labels them
0.1.0 and 0.1.1. This tests the installation path with local software.
It does not authenticate the origin of the builds.

Select a private copy of the game's Client64 directory in Settings. Install
and enable Bezgelor Server, download the first package and set up a test world.
Use a throwaway login. Stop the server, run the printed touch command and
check for updates in Bezgelor Server settings. Cancel once, then accept the
offer and check that the login still works. Closing the preview removes the
temporary profile including both worlds. Game files and an explicitly
configured Wine prefix live outside that profile.

## Catalogue contract

The project kind is `plugin`. Release JSON includes `min_dred`. Existing search, project, releases and download endpoints are shared. App compatibility is checked before fetching the archive. The download endpoint requires a compatible `dred-app/x.y.z` user agent and returns 426 without counting rejected requests. This is a compatibility check. Trust comes from the pinned release signature and file digest.

Version 2 accepts a signed ZIP up to 64 KiB containing only `plugin.json`. See the [actual manifest](../scripts/plugins/bezgelor-server.json). DRED compares the manifest identity, release version, minimum app version and platform to the selected release. It rejects unrecognised service capabilities and any plugin dependencies in this first version. Permissions, version and views are bound to the signed ZIP through its digest. The catalogue uploader cannot publish plugins.

The package supplies the display name, byline, source link and sidebar icon. The icon is a base64 PNG or ICO data URL inside the signed manifest. Use an empty string for a letter. Rendering needs no external request, even after a restart.

Each entry in `views` supplies a stable ID, tab label, scope and ordered `body`. Group text and controls in panels and rows. Bind service buttons to typed operations with `op`. Use `when` to show controls for particular states or capabilities. For example, a plugin can add a help tab with this entry.

```json
{"id":"help","label":"Help","scope":"personal","body":[{"type":"text","label":"Open Settings to change your folders."}]}
```

The host renders plain text and controls. It checks service, protocol, operation, enabled state and permissions before native work. A plugin can change its screens, name or icon in a new signed release. A new native capability needs a host implementation. Keep the project ID, plugin ID and service stable across updates.

DRED stores the original signed package and settings under its per-user plugins directory. Offline loading rechecks the signature and package. An update or rollback goes through review again. Rollback needs the previous version to remain published. A known withdrawal disables the installed copy across restarts. Manual **Update all** asks before each plugin. Background checks leave plugin updates for the player to review.

## Adding another server

Start with the [NexusForever manifest](../scripts/plugins/nexus-forever.json). Choose a unique project, plugin ID and service. Declare `hostApi` 2, `protocol` 1, `minDred` 0.2.4 or later, and only the targets you tested. For example, a project named `demo-world` would include these fields.

```json
{
  "service": "org.example.world",
  "runtime": {
    "feed": "https://dred.bezgelor.com/runtimes/demo-world",
    "publicKey": "<base64 of the 32-byte Ed25519 public key>",
    "executable": "demo-local",
    "clientOnPlay": true
  }
}
```

- Use the exact project ID for the final feed segment. Put public files in `<data_dir>/runtimes/published/<project>/<target>/`. Keep private staging directories outside `published`. A project never selects a local path or an arbitrary download origin.
- Use lowercase ASCII letters, digits and interior hyphens for the executable basename. DRED adds the Windows extension and supplies the arguments. The per-user storage path is `plugin-worlds/project-<project>`. Removing the plugin leaves this directory in place.
- Set `clientOnPlay` when the helper needs the selected client directory on Play. Request `runtime.manage`, plus `client.readSelected` for setup or passing the client directory, `launcher.local` for play, `world.backup` for backup, restore or runtime upgrades, and `account.reveal` for showing the account file. Declare only the operations the helper supports. In particular, add `check_updates` only after testing the helper's stopped-world migration and recovery path.
- Use the test scope and `testWorld.manage` for developer tools. Selected builds require `build.runSelected` and report access requires `report.export`. The host checks the signed controls and permissions on every request. The native helper runs with the player's operating system rights. Review its source and packages accordingly.
- Sign the plugin through the existing administrator publication command. Independently confirm the runtime key with the maintainer. For new projects set `DRED_RUNTIME_PLUGIN` to the reviewed JSON path and `DRED_RUNTIME_PUBLIC_KEY` to the confirmed pin before running the staging command below. Leave `DRED_RUNTIME_SERVICE` unset. The signer includes the project ID in each runtime offer. The app verifies this ID even when two offers use the same key.
- Test with throwaway keys on an isolated profile. A debug app can use `DRED_DEV_RUNTIME_BASE=http://127.0.0.1:PORT` to serve new projects under `/<project>/<target>/`. The desktop walkthrough exercises this against a third plugin. Check activation, launch, update, refusal of undeclared actions and removal before promotion.

Keep the service, key, executable, feed and launch policy stable across plugin updates. The host rejects a change to the binding. Key rotation requires a separate migration plan for already installed worlds.

### Servers on a Mac

DRED accepts the target `macos-aarch64` and the website serves it. No server has a Mac package yet, so both current plugins are refused there with that reason. `runtime-release.mjs` does not stage Mac packages. macOS runs an arm64 executable only if it is signed, ad hoc at least. Sign it before measuring its size and SHA-256.

### Compatibility with existing worlds

[Compatibility profiles](../app/core/src/local/legacy.json) preserve the two original identities, directories, signing pins and feed paths. These packages predate the project field in signed offers. The existing feeds remain in `runtimes/bezgelor` and `runtimes/nexus-forever`. Their [earlier plugin releases](../scripts/plugins/legacy/) remain useful as offline upgrade and rollback fixtures. New projects need no profile entry.

## Native service handoff

The [Bezgelor package](https://github.com/Bezgelor/bezgelor/issues/3561)
runs the local database, server and launcher. Developer is present from
installation. Check status reads the current state. Create test world needs
confirmation and the selected client. It provisions an independent login
and database. Stop the current world before using the other one. Backups
belong to the personal world and snapshots belong to the disposable world.
The previous world remains available as a recovery point after a restore.

Local service checks probe the health, auth, realm and world listeners.
A successful probe tells you that the port accepts a connection. Only
a game protocol test can establish that a character can log in. The
simulated helper in the desktop walk additionally offers scenario, build
comparison and character actions that the native package does not implement.

Debug previews for the two original feeds can override the key and HTTP loopback address with `DRED_DEV_RUNTIME_PUBLIC_KEY` and `DRED_DEV_RUNTIME_FEED` for Bezgelor, or `DRED_DEV_NEXUS_PUBLIC_KEY` and `DRED_DEV_NEXUS_FEED` for NexusForever.

For each target, serve three objects below the feed root and target directory, for example `linux-x86_64/`.

- `manifest.json` contains project (new feeds), protocol 1, version, target, min_dred, client_build 16042, helper_size and helper_sha256. See [Distribution](../app/core/src/local.rs).
- `manifest.sig` is a raw 64-byte Ed25519 signature over the exact JSON bytes.
- The hex digest names the helper executable. DRED verifies it in staging before activation and again before execution. In the Windows and Linux proofs, the executable includes the server payload. Its digest covers both the supervisor and the archive.

DRED launches the helper with `--control-stdio` only after an explicit action. The pipe uses newline-delimited JSON, a monotonically increasing request number, protocol 1, world (`personal` or `disposable`), a tagged action and an optional host-selected path. Each response must match the request and protocol, fit in 128 KiB and arrive within 15 seconds. Long operations return a changing stage and accept status requests. Each world advertises its own next actions. The host checks these, plugin status, the last selected build digest and scenario preview ID. An EOF requests shutdown. The helper must enforce its own world isolation, session permissions and safe shutdown.

The built-in report preview uses typed run results, platform, versions, timings and a validated digest. Free-form helper messages and logs stay out of the Markdown export. The full design also calls for CI build selection, richer comparisons, optional redacted logs, JSON export and recovery after repeated service failures. Those are still open.

## Publishing a runtime

The catalogue plugin and runtime have independent versions. Use the catalogue
command above for the plugin. Use the following procedure for server releases
when provisioning a new feed.

1. Build clean packages for `windows-x86_64` and `linux-x86_64` from the reviewed
   source. Set `BEZGELOR_SERVER_VERSION` when compiling the supervisor. Use
   the same version in that platform's manifest. Exclude test fixtures, player
   files, local accounts and extracted game data.
2. Finalize the executable before measuring its size and SHA-256. Have the
   release signer sign the exact manifest bytes with a dedicated runtime key.
   Keep the private key separate from the download host, developer builds,
   catalogue keys and Praeco. The desktop trusts one key per native service.
   Keep the public pin stable. Provide a tested recovery
   procedure before enabling public distribution.
3. Stage the digest-named package first. Publish the manifest and signature
   together under the target directory. Serve directly over HTTPS without
   redirects. Cache immutable packages by digest and revalidate the manifest
   and signature. Keep the previous package available during upgrades.
4. Install the reviewed plugin on a compatible desktop build. Exercise
   install, launch, shutdown, update and a failed update in a disposable
   profile on each target. Verify that a bad signature or hash leaves the
   current world usable. Only then promote the tested files to the stable feed.

### NexusForever Windows staging

Use the NexusForever public pin from the reviewed plugin and its
matching encrypted key. The Windows preview uses version 0.1.1 and requires
DRED 0.2.3. After approval, stage the Windows executable on the signing
machine with the passphrase supplied through standard input.

```sh
DRED_RUNTIME_SERVICE=nexus-forever DRED_NEXUS_PUBLIC_KEY="$NEXUS_PIN" \
  node scripts/runtime-release.mjs "$NEXUS_KEY" 0.1.1 - nexus-local.exe new-directory
```

The dash leaves Linux out of this offer. The Linux development archive
requires host software and has no approved production package. Use the
separate `/runtimes/nexus-forever/windows-x86_64/` path. Test the production
signature and a clean install in an isolated environment before publishing.
Never put the private desktop, its test keys or its profile on the feed.
Do not advertise runtime upgrades until migration and recovery pass.

### Checklist for each Bezgelor release

- [ ] Merge the exact release tag into a fresh branch from the last tested
  packaging commit. Record both SHAs. Set the supervisor version on Windows
  and Linux, update the workflow branch and pin the previous feed digests.
  Leave the catalogue plugin version alone for a server-only change.
- [ ] Compare migrations, client extraction and bundled tables. Drop only
  the staged worlds’ `data/.cache` before migration. Test the old files and
  credentials survive. Plan re-extraction if the required client data changed.
- [ ] Run the native builds and upgrade checks on GitHub. On each platform
  exercise a fresh login, a stopped previous world with a character and
  inventory, a failed update followed by login to the old world, then a
  successful update. Check the migration, a changed list and world entry.
  Record separately whether the graphical game was tested.
- [ ] Verify both artifact digests, source SHA and package contents. Match the
  executable hashes from the upgrade checks. Sign only those binaries using
  the staging command below. Keep the previous signed offers and downloads.
- [ ] Verify each new digest URL before switching both offers as described
  below. From outside the host, fetch each manifest, signature and complete
  package. Check the pinned signature, target, version, size and SHA-256.
- [ ] On a failed check, switch both offers back and repeat external checks.
  This stops further upgrades. Installed worlds need a forward fix or their
  own pre-upgrade copy. Never start an old server against a migrated database.

### Staging an approved release

Use an encrypted Ed25519 PKCS#8 private key on an offline signing machine.
Store a backup separately and verify it against the same public key using
a throwaway staging directory. The command reads the passphrase on stdin.
Supply the public pin independently from the app's release configuration.
Use a new output directory for each run. Substitute the reviewed version
and final binaries for the examples. Use an increasing three-part package
version (major.minor.patch), independent of the upstream source tag.
Embed the same package version in both helpers and record the exact
upstream revision with the build artifacts.

```sh
export DRED_RUNTIME_PUBLIC_KEY="$REVIEWED_PUBLIC_PIN"
read -rs -p 'Runtime signing passphrase ' passphrase
printf '%s' "$passphrase" | node scripts/runtime-release.mjs \
    "$KEY_FILE" "$RUNTIME_VERSION" "$LINUX_PACKAGE" "$WINDOWS_PACKAGE" "$NEW_DIRECTORY"
unset passphrase
```

The signer checks the executable family and architecture. It cannot
identify test fixtures or verify the compiled-in version. Only use
reviewed builds of the corresponding server version with no fixture code.
Test with `node --test scripts/runtime-release.test.mjs`.

Compare the public pin against the saved offline copy. The release host
needs only the signed manifests, signatures and packages. The Praeco
updater has its own key.

Before the first release, restore the encrypted backup in a private temporary
directory. Sign a fresh random challenge with the restored key and verify
the signature against the original public key. Keep the recovery copy on
separate storage and the passphrase in a password manager. Never sign a
test package with the production key.

The website reads `<data_dir>/runtimes/bezgelor/<target>/`.
Only the digest filenames at that level and the two manifest files in
`active/` are public. Keep keys outside the data directory.
Copy the signed package into its target directory first. Store the two
manifest files together in a fresh version directory under that target.
Use a relative `active` symlink and rename a new link over it to change
offers atomically. Keep the prior version directory to reverse a promotion.
If the offer changes between requests, signature verification can fail.
Check again before proceeding. The client rechecks the exact offer the
player reviewed before installing.

A server upgrade copies both current worlds. Recovery points stay with
the previous installation to preserve schema compatibility.

An update to the server repository alone cannot trigger an install. DRED
compares the installed version with the version in the signed feed. Removing
an offer stops new upgrades. A fix for an installed release needs a higher
version and a compatible migration.

## Checks

Run the Go lint, test, build and end-to-end targets. In `app/`, run `npm ci`, `npm run build`, `cargo test --locked --workspace`, then `node e2e/run.mjs` on an isolated test machine. The Windows and Linux desktop walks serve throwaway signed helpers on loopback and exercises the control pipe. Its test responses demonstrate the UI and protocol only. Real gameplay, native packaging and recovery still require the [per-target release checks](LOCAL-SERVER.md#release-checklist-for-every-target).
