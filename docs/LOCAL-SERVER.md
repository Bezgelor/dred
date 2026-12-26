# DRED Local Server

**Design proposal · 25 December 2026**

**Decision** — Kaihanga chose native packages for Windows, Linux and macOS. Local Server is the first optional [DRED plugin](PLUGINS.md). Find it through the regular catalogue, install it through the existing manager and check DRED compatibility when installing. Developer mode is off by default. The first release described below is a proposal. No packages ship with this document.

A player with a copy of WildStar can create a private Bezgelor world, start it, play, stop it and come back to the same characters tomorrow. After setup, that whole sequence must work offline. An addon author can use the same world to test a change without touching a public realm.

[Open the interactive mockup](mocks/local-server.html) from a checkout. Use **Preview** to switch between Catalogue, Running, Stopped, First visit, Port conflict and Developer. The selector is a design tool. All versions, times and resource figures are illustrative. No buttons launch software or change files.

![Local Server in DRED with Bezgelor running, one player online, Play and Stop server controls, the last backup and recent activity](mocks/local-server.png)

## Scope

One personal world per operating system user plus an opt-in disposable test workspace, accessible only on that computer. Local Server is optional. Opening DRED, managing addons and browsing projects do not install, start or update Bezgelor. DRED still works without a server profile. The catalogue service never hosts the player's world.

This extends [DRED's launcher and profile design](SPEC.md#64-one-app-launcher-client-set-up-addon-manager-decision-4). The module manages a separately installed official server release. It does not load third-party Mix modules into DRED. LAN hosting, public hosting, multiple personal worlds, public gameplay tuning, unreviewed catalogue packages and importing a live realm are outside this release.

## Player experience

Only while the plugin is installed and enabled, put a server icon immediately below Addons on the left rail, with **Local Server** as its tooltip and accessible name. Keep Activity and Settings at the bottom. Remember the selected addon view when switching back. Give Local Server its own heading, **This computer only** indicator and tabs. The app footer continues to describe the DRED catalogue connection and app version.

### Install the plugin

In **Browse → DRED Plugins**, open Local Server and select Install. The [shared manager](PLUGINS.md#catalogue-and-management) checks the installed DRED version, displays permissions and installs the plugin after confirmation. Enabling registers the side panel. The native server is a separate optional download with its own version and consent. No launch, database creation or extraction happens while browsing.

### First visit

1. **Check this computer.** Reuse DRED's selected game folder. Locate the client's Patch directory and check build 16042. Offer **Choose game folder** if needed. Show the native package version, download size, peak space needed on each affected volume, available memory and required ports. Give a specific remedy for each failed check. Do not change the client, system services or firewall.
2. **Install local server.** Explain that this downloads executable software, extracts data from the player's own files and creates an independent world. On confirmation, fetch and verify the package, unpack it, extract tables and terrain locally, prepare the database, migrate and seed one playable realm. Show the current step, progress where measurable and a safe Cancel action. Resume completed, verified steps after interruption.
3. **Create your local account.** Explain that public characters and credentials stay on the public server. Ask for the local login and a new password. A one-time local bootstrap creates a verified game account with the local administrator role. No email delivery, public sign-in or DRED account is required. Keep the portal's two-step requirement for admin pages and guide the player through enrolment. Never enable a development mailbox or automatic admin rights for other players.
4. **Start server.** Show progress until login, realm, world and portal respond. Then offer **Play**. Launch with the local profile for this session only. Leave the player's usual public launcher settings untouched.

### Server updates in the Windows and Linux proofs

Regular update checks look for a newer signed Bezgelor package when the plugin
is enabled and the server is installed. The update count, My Addons and Local
Server show the offer. Local Server settings can check just the server.
**Update all** also asks for confirmation. Automatic addon updates never
replace a server. Stop the world before choosing **Back up and update**.

The signed runtime feed supplies the package version separately from the
catalogue plugin version. DRED rechecks the reviewed manifest, locks the
stopped world and stages a complete new installation. The candidate migrates
and boots a copy of the world. A failed check leaves the original selected.
After success, `local-server/current` selects the new directory. The first
installation stays directly under `local-server`. Later installations live
under `server-*`. Previous copies remain on disk and include private account
data and keys. Automatic pruning and a recovery picker are still pending.
The proof uses a local feed with a test key. No public feed is configured.

### Returning visits

| State | What the player sees | Available action |
|---|---|---|
| Never installed | Requirements, package size and destination | Install local server |
| Installing | Current step and progress | Cancel at a safe boundary |
| Stopped | Version, last backup, saved world | Start server |
| Starting | Starting database, starting world or checking services | Cancel startup |
| Running | Players online, uptime, memory, version and last backup | Play, Stop server, Admin portal |
| Stopping | Saving world, then stopping services | Wait for a clean shutdown |
| Updating or restoring | Current stage and recovery point | Prevent conflicting actions |
| Failed | A plain-language explanation, remedy and timestamp | Retry, view logs or recover |

**Overview** shows the actions above, **Back up now** and recent events. Report unknown measurements as unavailable. Play is enabled only when the local realm is ready and the launcher can target it. An unavailable launcher leaves the server manageable and explains what needs configuring.

**Settings** includes the [Developer mode](#developer-mode) switch, initially off. It also shows the installation and save locations, network scope, update availability, client folder and removal options. **Backups** lists timestamp, reason, size, server version and verification status with actions to create, restore or delete a backup. **Logs** shows timestamped local events and a redacted export of the last 24 hours. Summarise major actions in DRED Activity. A failed player action gets an OK dialog with a remedy. Background failures stay in the log and leave a visible state on this screen.

At 1180 × 760 the primary actions and latest backup should be visible without scrolling. At the 900 × 600 minimum, retain the controls and scroll the content vertically. Use text alongside status colours, keyboard focus, accessible labels and announced progress.

## Developer mode

**Off by default.** Open **Local Server → Settings → Developer mode** or **Settings → Plugins → Local Server**. Both controls use one per-user option. Installing, enabling, updating or rolling back the plugin must never turn it on. The Developer tab, background jobs, test accounts, build selection and test APIs stay absent or inactive until the user opts in. The host and helper enforce this independently of the UI.

Enabling explains the extra tools and offers **Create test world**. It grants no blanket permission to run code. Use one disposable workspace alongside the personal world. Give it a separate ID, database, credentials, logs, saves, snapshots and launch profile. Start only one world at a time. Prompt to save and stop the personal world before switching. The test screen and every destructive dialog identify the selected world and build. Never import a public account, copy personal secrets, connect to a live database or relax the existing server's disposable-world guards.

![Developer tools with build comparison, a scenario, snapshots and test results](mocks/local-server-developer.png)

### A contributor's workflow

1. **Run my build.** Select an already built package from a local checkout or select a branch build from a configured CI source. Resolve a branch to a commit and immutable digest. Show repository, revision, origin, dirty state where known, platform, package and schema compatibility. Offer the developer build command for a source-only checkout. Never silently execute a checkout's scripts. Only run a reviewed or explicitly trusted build after showing its identity and native-code risk. Require new confirmation when content changes. Keep unsigned development artefacts out of the catalogue, normal updates and personal worlds. If the platform cannot isolate an untrusted build, refuse it and explain how to test in a disposable VM. Separate database names alone cannot protect a user from arbitrary native code.
2. **Test characters.** Create one or all twelve class and faction pairs using the existing starter character rules where possible. Show the chosen path, race and level. Use a local test identity with scoped tester permissions. Record generated choices so replay uses the same characters. Repeating setup fills missing characters without duplicating existing ones.
3. **Scenario builder.** Pick a character, level, equipment, location and quest stage. Validate IDs, prerequisites, coordinates and class restrictions with the selected server. Preview the changes and apply through existing server contexts and tester operations. Reject unsupported changes by name. Save a named, versioned scenario with its seed, setup steps and expected result. Imported scenarios contain data only, with no executable scripts or raw console commands.
4. **Snapshots.** Save the test world before the action under investigation. Flush state, record the server, schema and client data versions, then verify the snapshot. **Reset to snapshot** restores a working copy after confirmation. Preserve the source snapshot and the personal world. Explain any restart or incompatible schema instead of promising an instant reset.
5. **Compare builds.** Choose a released baseline and the candidate. Start each from an independent copy of the same snapshot and scenario. Migrate only the candidate copy when safe. If a common snapshot is incompatible, rebuild both from the same scenario or flag the comparison as blocked. Record both commit IDs, input versions, outcomes, timings and differing checks. Never run a downgrade on the original world.
6. **Smoke tests.** Use the headless bot kit over loopback to check readiness, login, realm selection, character selection, world entry, a short gameplay action, clean logout and persistence after restart. Give each step a timeout and a pass, fail, skipped or blocked result. Missing client data blocks gameplay checks. Character selection alone cannot pass gameplay. Allow cancellation and clean up test sessions.
7. **Field Kit.** If installed, load a structured test plan using the server's existing test-plan support. Select a case, run its validated setup, launch the local client and show the case in the Field Kit Testing tab. Collect Pass, Fail or Comment against the case, run and build. Keep manual results separate from automated results. Without Field Kit, preserve headless testing and offer manual instructions. Never install the addon without consent.
8. **Export test report.** Preview Markdown suitable for a PR and an optional machine-readable JSON record. Include the run ID, platform, plugin/runtime/client versions, revisions and digests, scenario and seed, steps, expected and actual results, comparison, timings, failures and skipped tests. Include only selected, redacted logs from this run, bounded to the last 24 hours. Strip tokens, credentials, account identities, addresses, private paths, chat and client data. Exclude saves, raw packets and database dumps. Save locally. Posting to an issue or PR is always a separate user action.

For example, start a quest with a level 12 Exile warrior, save the world just before turning it in and record the expected reward. Reproduce the missing reward on the release. Run the candidate from a fresh copy of that snapshot and compare the two quest outcomes. Attach the reviewed report to the fix.

### Leaving developer mode

If a run is active, offer **Stop test and turn off** or **Cancel**. Stop the test process safely, close the control channel, clear transient approvals, revoke optional capabilities and remove the tab. Keep snapshots and reports until explicitly deleted. Reopen the personal overview without starting it. A failed shutdown blocks the transition and gives a recovery action. Disable, removal, safe mode and restart must never resume a contributor build automatically.

### Helper interface

Negotiate a developer capability set and a short-lived session scoped to the test world and build digest. The official helper validates world identity, its disposable marker and its own database credentials before mutation. Support typed requests for preparing a workspace, seeding characters, validating and applying scenarios, creating and cloning snapshots, running or cancelling checks, loading Field Kit plans and returning sanitised results. A build with an older interface leaves unsupported actions disabled. The plugin orchestrates comparisons and owns the report preview and file picker.

Reuse [starter character rules](https://github.com/jrimmer/bezgelor/blob/24ad1fd34445ed77539c39e4b67cd9bc434f00f5/docs/design/test-world.md), [Field Kit test plans](https://github.com/jrimmer/bezgelor/blob/24ad1fd34445ed77539c39e4b67cd9bc434f00f5/docs/design/field-kit-testing.md) and the [bot kit](https://github.com/jrimmer/bezgelor/tree/24ad1fd34445ed77539c39e4b67cd9bc434f00f5/tools/botkit). The existing public test-world handoff requires a live identity. Local testing needs an independent bootstrap.

## Responsibilities and native packages

| Component | Owns |
|---|---|
| Bezgelor | Versioned native archives, server runtime, database tools, extractor, local-only configuration, account bootstrap, health reporting and clean shutdown |
| DRED desktop | Shared plugin host, installation, version check, permissions, staging, process supervision, app settings and Activity |
| Local Server plugin | Setup, health, helper protocol, server updates, backup policy, recovery, local play and optional contributor workflow |
| DRED website | Shared catalogue and DRED Plugins filter, release metadata and app downloads. No access to local saves, accounts or extracted data |

Each package contains a production Elixir release including Erlang/OTP, a private PostgreSQL 16 distribution with backup and restore tools, a packaged Python runtime and extraction tools, a native management executable, notices and a link to the matching source. It must run from a writable user directory with no system-wide runtime, database, Docker, VM, administrator elevation or development tools. Bezgelor owns a standalone command-line path through the same management executable.

| Host target | Server packaging to prove | Starting the player's client |
|---|---|---|
| Windows x86-64 | Native Windows release scripts, runtime libraries and per-user PostgreSQL processes | WildStar64.exe directly |
| Linux x86-64 | Document a tested glibc baseline and library dependencies. Support executable per-user storage alongside the DRED AppImage | Selected Proton environment and prefix |
| macOS arm64 and x86-64 | Native builds for each CPU, signed and notarized with nested executables and libraries. DRED also needs a Mac build and distribution path | Selected Wine environment and prefix |

Only the game client uses Proton or Wine. A successful server boot alone does not establish that a player can launch and log in on that platform.

The existing [self-hosting guide](https://github.com/jrimmer/bezgelor/blob/08c8ebcb501fbd8713e6b8424f083c747e1e31f5/docs/community/self-hosting/README.md) describes setup from source. The [release definition](https://github.com/jrimmer/bezgelor/blob/08c8ebcb501fbd8713e6b8424f083c747e1e31f5/mix.exs) currently targets Unix launch scripts. Reuse the [migration and seed functions](https://github.com/jrimmer/bezgelor/blob/08c8ebcb501fbd8713e6b8424f083c747e1e31f5/apps/bezgelor_db/lib/bezgelor_db/release.ex). The [Windows proof](https://github.com/jrimmer/bezgelor/actions/runs/51823153987) passed standard-user startup, loopback login and character selection, restart and database restore. It used a seeded character without the game client. The production helper, real-client test and signed distribution remain separate gates.

## Package and process contract

**Delivery.** DRED reads a signed stable manifest for the official Bezgelor profile on explicit setup or update checks. The manifest binds the release version, target OS and CPU, minimum OS and DRED versions, management protocol version, supported client build, PostgreSQL major, extraction format, archive URL, SHA-256, compressed and unpacked sizes, resource estimates and release notes. Use a dedicated pinned server-package signing key independent of DRED app and addon signing. OS code signing is separate. Reject incompatible, untrusted or downgraded offers before execution. Never take executable URLs or commands from addon metadata.

Download to a temporary file, verify the manifest and archive, then extract into a fresh staging directory. Enforce size limits and confine all paths and link targets to staging. Verify platform signatures where applicable. Activate a complete version with an atomic pointer change. Keep the previous working package through recovery. A catalogue outage must not prevent starting an installed world.

**Storage.** Use a dedicated Local Server directory under the OS user's local application data. Separate immutable versioned packages, regenerable client data, private database and settings, backups, logs and temporary work. Never use the game's Addons directory, the DRED executable directory or an existing PostgreSQL installation. Bind each world to a persistent ID. Record package version, schema, database major, extractor version and client fingerprint. Re-extract only when required, and keep the previous dataset until its replacement works.

**Control.** The Tauri frontend calls narrowly scoped Rust commands. Rust starts only a verified helper by absolute path with structured arguments. Use an inherited private pipe for commands, credentials and progress. A versioned message includes a request ID, operation, stage, optional counts, result or stable error code and a player-safe explanation. No arbitrary shell commands, public management port, passwords in arguments or logged secrets. Keep generated credentials in OS-protected user storage. Disable public integrations, outbound mail and external sign-in in the local profile.

| Operation | Expected behaviour |
|---|---|
| Probe | Return compatibility, disk and memory estimates, port conflicts and missing client files without changing anything |
| Prepare and bootstrap | Extract client data, initialize only the owned database, migrate, seed and create the first account once |
| Start and status | Start the private database, then the release. Report service readiness, online count, uptime and memory |
| Stop | Drain sessions, persist world state, stop Bezgelor, then shut down its PostgreSQL instance |
| Backup, restore and upgrade | Operate on the selected world under an exclusive lock and report each recovery checkpoint |

**Local means loopback.** Bind every TCP listener to loopback, including database, game login, realm, world, portal and API. Disable unnecessary services and runtime distribution. Advertise 127.0.0.1 to the game. Setting the advertised address alone is insufficient. Check the game ports 6600, 23115 and 24000 before start and handle a late bind failure. Allocate private database and web ports without taking over another installation. Never kill another process to free a port. Open only the validated local portal address. Pass the local authentication and patcher arguments directly to the game launcher.

**Lifecycle.** Allow one owner and one mutating operation per world. Starting twice returns the current state. Minimizing DRED leaves the world running. Ask before stopping with players connected or quitting DRED during a session. Offer **Cancel** or **Stop server and quit**. On lost control connection, the helper should perform a clean shutdown. On relaunch, reconcile the operation journal, lock and process identity before restarting. Never signal by process name or stale PID alone. On timeout, show the failing stage and keep recovery files. Never silently reset a world.

## Keeping characters safe

- **Manual backup.** Use a consistent PostgreSQL dump and matching server settings. Include accounts, roles, characters and world state. Exclude client files, extracted data, binaries, runtime secrets and logs. Protect backups as private account data. Record the world ID, versions, creation time, size and checksums. Verify completeness and distinguish an integrity check from a successful test restore.
- **Update.** Offer a compatible release with its own notes and disk requirements. With consent, download and verify it, stop the world cleanly and take a mandatory backup with the database available privately. If backup or free-space checks fail, retain the old installation. Restore into a separate database, migrate that copy and run readiness checks before committing the switch. A PostgreSQL major change requires a tested migration path.
- **Recovery.** Keep the original database and package paired until the new world passes checks. If migration or startup fails, stop the candidate and resume the previous pair. After interruption use the journal to recover the last complete pair. Never run old code against a migrated schema.
- **Restore.** Show the selected date and version, explain which progress will be replaced, require confirmation and save the current world first. Validate compatibility and restore into a separate database. Keep the current world intact on any error. Never silently prune the only usable backup.
- **Remove.** Stop services and remove runtime files while preserving worlds and backups by default. Show paths and sizes, and require separate explicit confirmation to erase saves. Never delete WildStar, addons, other databases or the public account.

## Delivery and acceptance

1. **Prove native packaging.** Start with Windows, where the existing release scripts need the most investigation. Prove a standard user can extract, initialize, log in, save a character, stop and resume from a path containing spaces and non-ASCII characters. Repeat on Linux and each Mac target. Record cold setup time, peak disk usage, idle RAM, startup time and shutdown time. Use measured figures for preflight.
2. **Agree the interface with Bezgelor.** Produce signed packages, a compatibility manifest and a versioned helper. Test DRED against a fake helper for all states before integrating the real releases. Keep the helper usable without DRED.
3. **Integrate DRED.** Implement the plugin host and Local Server plugin. Add the rail entry, setup flow, local-only launcher profile, status, backups, updates and recovery. List the project on every target and report platform support accurately. Only offer runtime setup after its complete player journey passes.

### Release checklist for every target

- [ ] Clean machine, standard user, own build 16042, no development tools, Docker or preinstalled database. No server files arrive until the player chooses Install.
- [ ] Reject wrong client build, missing files, unsupported OS/CPU, insufficient space, tampered archives, unsafe paths and port conflicts with actionable messages. Leave existing software and saves untouched.
- [ ] Test cancellation and recovery during download, extraction, database initialization, first account creation and startup. Repeated clicks cannot create a second world or a second administrator.
- [ ] Verify loopback bindings on IPv4 and IPv6 and confirm a second computer cannot connect. Check exported logs for credentials and private paths.
- [ ] Play with a local account, create a character, quit and restart offline, then log back in. Verify the character and public launcher settings are unchanged. Verify addon management still works with Local Server stopped or absent.
- [ ] Verify manual backup while playing, clean shutdown, crash recovery, upgrade, failed migration, interrupted activation, corrupted backup refusal, successful restore and reinstall with saves retained.
- [ ] Test the real game on every target. Record OS, CPU, package version and client launch method. Separate automated smoke tests from a witnessed login and a persistent character.
- [ ] Verify the [plugin acceptance tests](PLUGINS.md#acceptance), including install-time version checks, removal and reinstallation with saved worlds.
- [ ] Check that Developer mode starts off, survives normal settings changes, and denies hidden and direct developer commands while off. Exercise both Cancel and Stop test and turn off.
- [ ] Seed all twelve combinations, apply and replay a scenario, compare two builds from clean copies, run headless and Field Kit checks, inspect the redacted report, and confirm personal and public data never changed.
