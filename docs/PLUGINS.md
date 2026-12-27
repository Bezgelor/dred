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
  "targets": ["windows-x86_64", "linux-x86_64", "macos-arm64", "macos-x86_64"],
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
Use these proposed identities for DRED-maintained integrations.

| Identity | Bezgelor | NexusForever |
|---|---|---|
| Catalogue project | `bezgelor-server` | `nexus-forever` |
| Plugin ID | `com.bezgelor.bezgelor-server` | `com.bezgelor.nexus-forever` |
| Service ID | `com.bezgelor.local` | `com.nexusforever.local` |
| Runtime feed path | `/runtimes/bezgelor/` | `/runtimes/nexus-forever/` |

Only Bezgelor ships in the first host. Set the new listing's minimum DRED
version to the first build containing its adapter. Installing NexusForever
must work on a clean profile without the Bezgelor plugin installed.

### Shared controls and separate data

Reuse the signed catalogue, enable and removal controls, version checks,
status display, recovery point interface, update confirmation, report
export and supervised control pipe. Render the same server tabs for each
plugin, with actions drawn from that service's capabilities. Opening
Developer must leave both servers idle.

Bind each approved project, plugin and service together in the host.
Select the pinned key, feed, executable name, protocol and data root
from that binding. Reject a manifest mixing identifiers from different
rows. Keep running processes, pending offers, view state and reports
keyed by plugin. Preserve the existing Bezgelor directory on upgrade.
Use one lock per world plus a shared reservation for conflicting game
ports. Explain which world to stop if both plugins need the same ports.
Never stop another world automatically.

### Linux runtime proof

The tested [game_rework revision](https://github.com/NexusForever/NexusForever/tree/a5befcbc474887e510721c5a7ca878f13e877925)
targets .NET 11 and WildStar build 16042. Pair it with the tested
[world database](https://github.com/NexusForever/NexusForever.WorldDatabase/tree/693c527017be4586a229a9b79c954fe7026e9070).
The older server at `f9bb26e` accepted a login but failed 46 of 71 world
imports. The migration process can exit successfully after individual SQL
failures. Verify the applied files before starting a realm.

On Debian 13 x86-64, .NET 11.0.1, MariaDB 11.8.9 and RabbitMQ 4.0.5 ran
on loopback in an isolated VM. Seven compiled script modules loaded with
dynamic scripts disabled. All 71 migrations applied, populating 78,397
entities. Game tables, English text and four base maps came from a local
client. A protocol client signed in, created a veteran using creation
entry 338 and entered world 426. After restarting all nine application
services it found the same character and rejoined. The graphical client,
Windows and the DRED adapter still need testing.

Before packaging, address these findings from the proof.

- Wait for realm discovery. The authentication server returned result 18
  while the world port was already listening.
- Check for duplicate inserts into the character query database during
  first login. Confirm that a new character becomes searchable.
- Handle shutdown failures. The world host logged a fatal disposal error
  after reporting a successful stop. Block replacement until the process
  exits cleanly and a restore test verifies the save.
- Measure memory on real clients. A 5 GiB Linux VM had less than 100 MiB
  available after world entry and later stopped responding. An 8 GiB VM
  completed restart and re-entry with over 4 GiB available. Review the
  map generator's SharpCompress dependency before shipping any extraction tool.

### Packaging checks

Bundle a private database and broker independently of system services.
Measure the complete package including .NET against the current 256 MiB
limit. Check redistribution terms for each component. Extract game assets
from the player's installation and exclude them from the package.

Keep setup, account creation, client launch, backups and migrations specific
to that stack. Never share credentials, saves or PostgreSQL with Bezgelor.
On Windows and Linux, test both installation orders and restart offline.
Swap the two offers and verify rejection even for equal version numbers.
Upgrade, disable and remove one plugin while the other has a saved world.
Verify that the untouched world still accepts its original login and
retains its characters.
