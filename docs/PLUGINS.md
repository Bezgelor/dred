# DRED plugins

**Proposal · 25 December 2026**

**First plugin** — [Local Server](LOCAL-SERVER.md) for Bezgelor. [DRED tracking issue](https://github.com/Bezgelor/dred/issues/2) · [Bezgelor package work](https://github.com/Bezgelor/bezgelor/issues/3561)

A player who just wants WildStar addons keeps the same app. A player who wants a private world opens **DRED Plugins**, chooses **Local Server**, reviews its permissions and selects **Install and enable**. Its icon appears below Addons. Opening it offers server setup. The Developer tab is always available. Opening it starts no work.

![DRED Plugins catalogue with the Local Server listing](mocks/plugins.png)

[Try the catalogue and settings](mocks/local-server.html) from a checkout. Preview controls and sample values belong to the prototype only.

[Current implementation and test procedure](PLUGIN-HOST.md)

## What the player installs

| Kind | Where it belongs | What it can do |
|---|---|---|
| WildStar addon | Game Addons folder | Run Lua in the game's addon environment |
| Native client mod | Game client folder | Modify the running client under the existing native mod policy |
| Bezgelor server module | A server source build | Extend Bezgelor through its existing build process |
| DRED plugin | DRED's per-user plugin store | Add views, settings and approved tools to the desktop app |

The plugin host, catalogue access, permissions, safe mode, settings, activity log and app updater ship with DRED. Optional features use the host's extension points. Existing addon management remains available without installing plugins or configuring Bezgelor.

**Separate deliveries.** Local Server is a plugin with its own version. Bezgelor distributes its native runtime separately. Installing the plugin alone downloads no server, creates no database and starts no processes. Updating the plugin, the server, DRED or a game addon never silently updates any of the others.

## Catalogue and management

- **One catalogue.** Add `plugin` as a project kind alongside addons and native mods. Reuse project pages, the existing `/api/v1/projects` routes, search, Discover, Browse, screenshots, releases, dependency planning, updates, rollback and removal. **DRED Plugins** is a section and kind filter on the website and in the app. Include plugins in **All** results and label them **DRED Plugin**. The ordinary `dred://install/<project id>` link opens the normal project review. The installed list shows plugin state and options. No separate marketplace or permanent plugin rail is needed.
- **Check DRED at install time.** Let everyone discover the listing. Each release declares a minimum DRED version. When Install, Update, Update all, a dependency or a rollback selects a plugin release, compare the installed app's SemVer against that minimum before downloading or changing anything. Repeat the guard on the plugin download path using the existing `dred-app/<version>` request or an explicit app version so older clients without plugin support cannot install it into the game. A missing or malformed version fails safely. Show “Local Server needs DRED 0.2.0 or newer. You have 0.1.1.” with Update DRED and Cancel. These are sample versions. Let unrelated compatible updates proceed. A client version is compatibility information, never authorization.
- **Installation.** Show publisher, version, source, requirements, footprint and requested access with reasons. Install and enable only after consent. The existing manager dispatches by kind to DRED's plugin store. Never interpret a plugin as a Lua addon, native mod or Mix module. Existing project support and ordinary addon permissions stay unchanged.
- **Options.** Give installed plugins Settings, Enable or Disable, Update, Roll back and Remove through the standard actions. Also expose **Settings → Plugins**. Contributed rail entries go below Addons only while enabled. Disabling Local Server removes its entry. Activity and Settings remain reachable.

## Extension contract

Use one versioned host interface for all plugins. A plugin contributes a manifest, localised text, icons, declarative views and action bindings. DRED renders these through a fixed set of components. The first release accepts reviewed official plugins only. A future publisher path needs its own review policy. The existing public addon uploader cannot submit executable plugins.

Illustrative manifest fields, with sample versions and a subset of the actions, follow.

```json
{
  "kind": "plugin",
  "id": "com.bezgelor.bezgelor-server",
  "version": "1.0.0",
  "hostApi": 2,
  "minDred": "0.2.1",
  "targets": ["windows-x86_64", "linux-x86_64", "macos-aarch64", "macos-x86_64"],
  "views": [{"id":"overview","label":"Overview","scope":"personal","body":[{"type":"status","op":"status","button":"Check status"}]}],
  "name": "Bezgelor Server", "icon": "", "project": "bezgelor-server",
  "permissions": ["client.readSelected", "runtime.manage", "world.backup", "launcher.local"],
  "optionalPermissions": ["testWorld.manage", "build.runSelected", "report.export"],
  "service": "com.bezgelor.local", "protocol": 1
}
```

- **Host boundary.** No plugin JavaScript in the privileged webview, dynamic libraries in the DRED process, shell strings, unrestricted file paths or direct Tauri access. The Rust host registers rail entries, views, settings, notifications and activity by stable ID. It validates typed requests against the signed manifest, current grants and enabled state on every call. Reject duplicate IDs, unsupported schemas and unknown capabilities.
- **Service boundary.** Where native work is required, DRED supervises a separately verified process through a versioned private pipe. The service ID resolves to a reviewed package and permitted operations. Pass scoped directory handles or validated resource IDs. Only the host displays permission prompts and selects paths. Native helpers can run with the user's rights, so keep that warning visible and review each helper version. A process boundary alone does not sandbox native code.
- **Lifecycle.** Resolve and verify → stage → activate → register contributions. Call deactivate before disable, update, removal or quit. Ask before stopping a running world, finish or safely cancel work, revoke grants and remove the plugin's interface. Cancelling keeps the previous state. Never start a world on app startup. Quarantine a repeatedly failing plugin and offer recovery through Installed or a startup option that suppresses all plugins.
- **Storage.** Keep versions, per-user options, grants and data under separate plugin IDs. Keep worlds, snapshots and backups outside the versioned plugin and runtime folders. Disable preserves them. Remove preserves them by default and clears grants. Reinstall offers to reconnect existing data. Erasure requires a separate path-specific confirmation.
- **Updates.** Bind publisher, plugin ID, release version, target, host compatibility, permissions, file sizes and digests in the signed release record. Reuse DRED’s signed release records with the project kind and permissions covered by the signature. Check signatures and paths before staging. Updates require consent for new permissions and must preserve an off switch. Activate atomically, retain the previous compatible version and recover without downgrading a database in place.
- **Trust changes.** A known withdrawal blocks new installs and activation. Stop affected services safely and explain how to recover data. With no network, previously verified, compatible and enabled plugins may still work. Disabling or removing a plugin is always possible offline.

## Acceptance

1. On a clean profile there are no installed plugins, contributed rail icons, server packages, developer grants or background services. Opening Browse or following a link runs nothing.
2. Install Local Server and a minimal second test plugin together. Give the test plugin a read-only view and a setting. Neither needs a hard-coded rail branch. Disable, roll back, crash or remove either without disturbing its neighbour or addon management.
3. Verify unsigned, modified, incompatible, withdrawn and path-escaping bundles are refused. Test denied capabilities, permission changes, failed updates, offline restart and a deep link from an untrusted site.
4. Ensure one plugin cannot read another plugin’s files or settings through the host. Open Developer and verify that the helper stays idle. Reject operations for the wrong world or without a matching capability.
5. Exercise [Local Server's release checklist](LOCAL-SERVER.md#release-checklist-for-every-target) on each supported platform, including disable, reinstall, backup recovery and safe mode. Older clients see the same listings. Test missing, malformed, too old, exactly matching and newer app versions at install time.

## NexusForever as a separate server plugin

NexusForever is a separate catalogue entry with its own plugin ID, service,
version, signing policy, feed, install directory and rail icon. Installing
or removing one server must leave the other server and its data untouched.
The test branch uses these identities for DRED-maintained integrations.

| Identity | Bezgelor | NexusForever |
|---|---|---|
| Catalogue project | `bezgelor-server` | `nexus-forever` |
| Plugin ID | `com.bezgelor.bezgelor-server` | `com.bezgelor.nexus-forever` |
| Service ID | `com.bezgelor.local` | `com.nexusforever.local` |
| Runtime feed path | `/runtimes/bezgelor/` | `/runtimes/nexus-forever/` |

The [NexusForever manifest](../scripts/plugins/nexus-forever.json) on this
branch targets Windows and Linux x86-64 and requires DRED 0.2.4. The
original plugin works on 0.2.3. Both versions use the same runtime
verification key and world directory.
See the [build and test guide](../scripts/nexus-forever/README.md).

### Shared controls and separate data

Both plugins use the signed catalogue, permission prompts, version checks,
installation, updates, removal, tab renderer and supervised control pipe.
The [signed runtime declaration](PLUGIN-HOST.md#adding-another-server)
supplies the key, feed and executable basename. DRED assigns the data root.
The signed view can request actions from its service. It cannot provide
a shell command, redirect an operation to another service or select a local program.
The desktop walkthrough exercises both plugins on Linux and Windows.

NexusForever exposes setup, start, status, local login, stop, backup and restore. Its
helper uses a private MariaDB instance and a private RabbitMQ broker.
It never connects to Bezgelor's PostgreSQL instance. Setup reads the
selected client and generates maps and tables in a staging directory.
The helper moves the world into place after import and clean shutdown.
A world lock prevents a second copy from starting. A busy port stops
startup and leaves the other process alone.

Updates to the signed plugin UI and updates to a saved world's runtime
are separate operations. Both servers support offline recovery points. Only Bezgelor currently
supports runtime upgrades and developer tools. Use disposable characters on the preview.

### Linux test coverage

The tested [game_rework revision](https://github.com/NexusForever/NexusForever/tree/a5befcbc474887e510721c5a7ca878f13e877925)
targets .NET 11 and WildStar build 16042. Pair it with the tested
[world database](https://github.com/NexusForever/NexusForever.WorldDatabase/tree/693c527017be4586a229a9b79c954fe7026e9070).
An earlier combination failed 46 of 71 world imports despite a successful
exit code. The helper now checks the migration log as well as the exit code.

On a Debian 13 x86-64 VM, both the desktop and core tests verified a test signature, installed
the helper and prepared a local world. A protocol client created a veteran
using creation entry 338 and entered world 426. After DRED stopped and
restarted the stack the client found the same character and rejoined.
The graphical client under Wine also entered The Nexus Virtuality, moved
and reconnected after restoring the private test world with the world-entry
fixes. Repeat that check with the packaged Windows build.

### Before public distribution

- Package database and broker dependencies, check redistribution terms,
  supply corresponding source and test the complete package against
  the download size limit. Keep all game data on the player's machine.
- Verify Windows separately. On both platforms test both installation
  orders, restart offline, port conflicts and a graphical client login.
  Measure peak memory during map generation and play.
- Test migrating and restoring backups across server versions before enabling
  runtime upgrades. Verify that removing or updating either plugin
  preserves the other world's credentials and characters.
- Check the published HTTPS feed against the separate signing key. Check cross-service
  substitution with equal version numbers and exercise recovery from
  failed downloads and interrupted upgrades.
