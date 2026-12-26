# Testing the DRED plugin host

The 0.2.0 development build implements the first version of the [plugin design](PLUGINS.md). [Local Server](LOCAL-SERVER.md) is the first catalogue entry. The desktop extension and the native Bezgelor server have separate installation steps. A clean DRED profile has neither.

## Try the catalogue

For Linux, put a debug build of `dred-app` with the embedded UI and the Go `dred` binary in the same directory. Set `DRED_PREVIEW_BIN` to that directory and run `scripts/preview-plugins.sh`. The launcher also works alongside those binaries without the variable. It needs Bash, curl, Python 3, dbus-run-session and the [desktop libraries](../app/README.md#building).

The launcher starts a catalogue on loopback with a temporary SQLite database, signing key, empty Addons folder and DRED profile. Closing the app deletes the temporary profile. Leave the game folders set to their preview defaults.

1. Open **Browse → Show → DRED Plugins** or use the project page the launcher opens. Choose **Install**. Cancel once and check that no new icon appears.
2. Choose **Install and enable**. Local Server appears below Addons. The overview says **Package required** until a native helper is available. Installation alone starts no server.
3. In **Settings → Plugins**, enable **Developer mode** and review the additional access. The plugin's Settings tab controls the same option. Turning it off removes Developer and revokes its commands.
4. Disable the plugin and check that its rail entry disappears. Enable it and verify Developer stays off. Remove it from My Addons. Saved worlds are independent of the extension.
5. Start DRED with `--no-plugins` to suppress all extensions for a session.

For a persistent test catalogue, start the release signer as described in [SIGNING.md](SIGNING.md). Run `dred migrate -config dred.json` followed by `dred publish-plugin -config dred.json`. This command publishes only the reviewed manifest compiled into the binary. Repeating it for identical bytes does nothing. Running migrations alone never lists a plugin. Use a debug client with the corresponding test public key. Keep production signing material off development machines.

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
and enable Local Server, download the first package and set up a test world.
Use a throwaway login. Stop the server, run the printed touch command and
check for updates in Local Server settings. Cancel once, then accept the
offer and check that the login still works. Closing the preview removes the
temporary profile including both worlds. Game files and an explicitly
configured Wine prefix live outside that profile.

## Catalogue contract

The project kind is `plugin`. Release JSON includes `min_dred`. Existing search, project, releases and download endpoints are shared. App compatibility is checked before fetching the archive. The download endpoint requires a compatible `dred-app/x.y.z` user agent and returns 426 without counting rejected requests. This is a compatibility check. Trust comes from the pinned release signature and file digest.

Version 1 accepts a signed ZIP up to 64 KiB containing only `plugin.json`. See the [actual manifest](../internal/plugins/local-server.json). DRED compares the manifest identity, release version, minimum app version and platform to the selected release. It rejects unrecognised service capabilities and any plugin dependencies in this first version. Permissions, version and views are bound to the signed ZIP through its digest. The catalogue uploader cannot publish plugins.

DRED stores the original signed package and settings under its per-user plugins directory. Offline loading rechecks the signature and package. An update or rollback goes through review again and clears optional grants. Rollback needs the previous version to remain published. A known withdrawal disables the installed copy across restarts. Manual **Update all** asks before each plugin. Background checks leave plugin updates for the player to review.

## Native service handoff

The production helper and packages are tracked in [Bezgelor #3561](https://github.com/jrimmer/bezgelor/issues/3561). The desktop currently supports a signed bootstrap executable. The native implementation must manage the server payload, PostgreSQL, local extraction, account setup, launch, backups, recovery and game-specific tests. These are integration requirements. The included test process cannot run a world.

A distribution build can pin `DRED_RUNTIME_FEED` (HTTPS base URL) and `DRED_RUNTIME_PUBLIC_KEY` (base64 Ed25519 public key) **at compile time**. Without a pin and a feed DRED offers no download. No plugin can supply either value. Debug builds can use `DRED_DEV_RUNTIME_FEED` on HTTP loopback and `DRED_DEV_RUNTIME_PUBLIC_KEY` at runtime.

For each target, serve three objects below the feed root and target directory, for example `linux-x86_64/`.

- `manifest.json` contains protocol 1, version, target, min_dred, client_build 16042, helper_size and helper_sha256. See [Distribution](../app/core/src/local.rs).
- `manifest.sig` is a raw 64-byte Ed25519 signature over the exact JSON bytes.
- The hex digest names the helper executable. DRED verifies it in staging before activation and again before execution. In the Windows and Linux proofs, the executable includes the server payload. Its digest covers both the supervisor and the archive.

DRED launches the helper with `--control-stdio` only after an explicit action. The pipe uses newline-delimited JSON, a monotonically increasing request number, protocol 1, world (`personal` or `disposable`), a tagged action and an optional host-selected path. Each response must match the request and protocol, fit in 128 KiB and arrive within 15 seconds. Long operations return a changing stage and accept status requests. Each world advertises its own next actions. The host checks these, developer grants, the last selected build digest and scenario preview ID. An EOF requests shutdown. The helper must enforce its own world isolation, session permissions and safe shutdown.

The built-in report preview uses typed run results, platform, versions, timings and a validated digest. Free-form helper messages and logs stay out of the Markdown export. The full design also calls for CI build selection, richer comparisons, optional redacted logs, JSON export and recovery after repeated service failures. Those are still open.

## Publishing a runtime

The catalogue plugin and runtime have independent versions. Use the catalogue
command above for the plugin. Use the following procedure for server releases
once release signing and hosting are provisioned.

1. Build clean packages for `windows-x86_64` and `linux-x86_64` from the reviewed
   source. Set `BEZGELOR_SERVER_VERSION` when compiling the supervisor. Use
   the same version in that platform's manifest. Exclude test fixtures, player
   files, local accounts and extracted game data.
2. Finalize the executable before measuring its size and SHA-256. Have the
   release signer sign the exact manifest bytes with a dedicated runtime key.
   Keep the private key separate from the download host, developer builds,
   catalogue keys and Praeco. The current client trusts one runtime key.
   A replacement key requires a desktop update. Provide a tested recovery
   procedure before enabling public distribution.
3. Stage the digest-named package first. Publish the manifest and signature
   together under the target directory. Serve directly over HTTPS without
   redirects. Cache immutable packages by digest and revalidate the manifest
   and signature. Keep the previous package available during upgrades.
4. Build the desktop release with the public key and feed URL above. Exercise
   install, launch, shutdown, update and a failed update in a disposable
   profile on each target. Verify that a bad signature or hash leaves the
   current world usable. Only then promote the tested files to the stable feed.

An update to the server repository alone cannot trigger an install. DRED
compares the installed version with the version in the signed feed. Removing
an offer stops new upgrades. A fix for an installed release needs a higher
version and a compatible migration.

## Checks

Run the Go lint, test, build and end-to-end targets. In `app/`, run `npm ci`, `npm run build`, `cargo test --locked --workspace`, then `node e2e/run.mjs` on an isolated test machine. The Linux desktop walk serves a throwaway signed helper on loopback and exercises the control pipe. Its test responses demonstrate the UI and protocol only. Real gameplay, native packaging and recovery still require the [per-target release checks](LOCAL-SERVER.md#release-checklist-for-every-target).
