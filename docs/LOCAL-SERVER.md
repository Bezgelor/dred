# DRED Local Server

**Design proposal · 25 December 2026**

**Decision** — Kaihanga chose native packages for Windows, Linux and macOS. The first release described below is a proposal. No packages ship with this document.

A player with a copy of WildStar can create a private Bezgelor world, start it, play, stop it and come back to the same characters tomorrow. After setup, that whole sequence must work offline. An addon author can use the same world to test a change without touching a public realm.

[Open the interactive mockup](mocks/local-server.html) from a checkout. Use **Preview** to switch between Running, Stopped, First visit and Port conflict. The selector is a design tool. All versions, times and resource figures are illustrative. No buttons launch software or change files.

![Local Server in DRED with Bezgelor running, one player online, Play and Stop server controls, the last backup and recent activity](mocks/local-server.png)

## Scope

One world per operating system user, accessible only on that computer. Local Server is optional. Opening DRED, managing addons and browsing projects do not install, start or update Bezgelor. DRED still works without a server profile. The catalogue service never hosts the player's world.

This extends [DRED's launcher and profile design](SPEC.md#64-one-app-launcher-client-set-up-addon-manager-decision-4). The module manages a separately installed official server release. It does not load third-party Mix modules into DRED. LAN hosting, public hosting, multiple worlds, gameplay tuning, arbitrary packages and importing a live realm are outside this release.

## Player experience

Put a server icon immediately below Addons on the left rail, with **Local Server** as its tooltip and accessible name. Keep Activity and Settings at the bottom. Remember the selected addon view when switching back. Give Local Server its own heading, **This computer only** indicator and tabs. The app footer continues to describe the DRED catalogue connection and app version.

### First visit

1. **Check this computer.** Reuse DRED's selected game folder. Locate the client's Patch directory and check build 16042. Offer **Choose game folder** if needed. Show the native package version, download size, peak space needed on each affected volume, available memory and required ports. Give a specific remedy for each failed check. Do not change the client, system services or firewall.
2. **Install local server.** Explain that this downloads executable software, extracts data from the player's own files and creates an independent world. On confirmation, fetch and verify the package, unpack it, extract tables and terrain locally, prepare the database, migrate and seed one playable realm. Show the current step, progress where measurable and a safe Cancel action. Resume completed, verified steps after interruption.
3. **Create your local account.** Explain that public characters and credentials stay on the public server. Ask for the local login and a new password. A one-time local bootstrap creates a verified game account with the local administrator role. No email delivery, public sign-in or DRED account is required. Keep the portal's two-step requirement for admin pages and guide the player through enrolment. Never enable a development mailbox or automatic admin rights for other players.
4. **Start server.** Show progress until login, realm, world and portal respond. Then offer **Play**. Launch with the local profile for this session only. Leave the player's usual public launcher settings untouched.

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

**Settings** shows the installation and save locations, network scope, update availability, client folder and removal options. **Backups** lists timestamp, reason, size, server version and verification status with actions to create, restore or delete a backup. **Logs** shows timestamped local events and a redacted export of the last 24 hours. Summarise major actions in DRED Activity. A failed player action gets an OK dialog with a remedy. Background failures stay in the log and leave a visible state on this screen.

At 1180 × 760 the primary actions and latest backup should be visible without scrolling. At the 900 × 600 minimum, retain the controls and scroll the content vertically. Use text alongside status colours, keyboard focus, accessible labels and announced progress.

## Responsibilities and native packages

| Component | Owns |
|---|---|
| Bezgelor | Versioned native archives, server runtime, database tools, extractor, local-only configuration, account bootstrap, health reporting and clean shutdown |
| DRED desktop | Platform selection, user consent, verification, staging, progress, process supervision, backup policy, recovery UI, logs and launching the game |
| DRED website | Existing app distribution and release notes. No access to local saves, accounts or extracted data |

Each package contains a production Elixir release including Erlang/OTP, a private PostgreSQL 16 distribution with backup and restore tools, a packaged Python runtime and extraction tools, a native management executable, notices and a link to the matching source. It must run from a writable user directory with no system-wide runtime, database, Docker, VM, administrator elevation or development tools. Bezgelor owns a standalone command-line path through the same management executable.

| Host target | Server packaging to prove | Starting the player's client |
|---|---|---|
| Windows x86-64 | Native Windows release scripts, runtime libraries and per-user PostgreSQL processes | WildStar64.exe directly |
| Linux x86-64 | Document a tested glibc baseline and library dependencies. Support executable per-user storage alongside the DRED AppImage | Selected Proton environment and prefix |
| macOS arm64 and x86-64 | Native builds for each CPU, signed and notarized with nested executables and libraries. DRED also needs a Mac build and distribution path | Selected Wine environment and prefix |

Only the game client uses Proton or Wine. A successful server boot alone does not establish that a player can launch and log in on that platform.

The existing [self-hosting guide](https://github.com/jrimmer/bezgelor/blob/08c8ebcb501fbd8713e6b8424f083c747e1e31f5/docs/community/self-hosting/README.md) describes setup from source. The [release definition](https://github.com/jrimmer/bezgelor/blob/08c8ebcb501fbd8713e6b8424f083c747e1e31f5/mix.exs) currently targets Unix launch scripts. Reuse the [migration and seed functions](https://github.com/jrimmer/bezgelor/blob/08c8ebcb501fbd8713e6b8424f083c747e1e31f5/apps/bezgelor_db/lib/bezgelor_db/release.ex). The packaged local profile and management interface below are new work.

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
3. **Integrate DRED.** Add the rail entry, setup flow, local-only launcher profile, status, backups, updates and recovery. Expose the feature on a target only after its complete player journey passes.

### Release checklist for every target

- [ ] Clean machine, standard user, own build 16042, no development tools, Docker or preinstalled database. No server files arrive until the player chooses Install.
- [ ] Reject wrong client build, missing files, unsupported OS/CPU, insufficient space, tampered archives, unsafe paths and port conflicts with actionable messages. Leave existing software and saves untouched.
- [ ] Test cancellation and recovery during download, extraction, database initialization, first account creation and startup. Repeated clicks cannot create a second world or a second administrator.
- [ ] Verify loopback bindings on IPv4 and IPv6 and confirm a second computer cannot connect. Check exported logs for credentials and private paths.
- [ ] Play with a local account, create a character, quit and restart offline, then log back in. Verify the character and public launcher settings are unchanged. Verify addon management still works with Local Server stopped or absent.
- [ ] Verify manual backup while playing, clean shutdown, crash recovery, upgrade, failed migration, interrupted activation, corrupted backup refusal, successful restore and reinstall with saves retained.
- [ ] Test the real game on every target. Record OS, CPU, package version and client launch method. Separate automated smoke tests from a witnessed login and a persistent character.
