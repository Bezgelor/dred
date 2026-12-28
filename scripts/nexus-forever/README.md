# NexusForever Server for DRED

The beta runs a private world on a single-user Windows or Debian 13
x86-64 computer. Use DRED 0.2.3 or later. Keep the login file, logs and
generated game data private. Stop other WildStar servers before starting.

Install NexusForever Server from Browse, select Get NexusForever and set up
a new world using an English 16042 client. Windows includes the services.
On Debian install Python 3, MariaDB Server and RabbitMQ Server. Install
Wine for Launch WildStar. See [source and notices](SOURCES.txt).
Back up and restore while stopped. Automatic server upgrades and migration
between versions are unavailable. The beta keeps separate data from the
private preview and from Bezgelor.

## Windows test build

[Windows test instructions](TEST-WINDOWS.md) cover the graphical check.
Use the private build of DRED 0.2.3. Do not install a preview over the
normal desktop. The launcher and the preview use separate test keys.

The [Windows workflow](../../.github/workflows/nexus-preview.yml) provides
the pinned input revisions. It runs the source preparation on Windows so
each .NET host can stop through its normal application lifetime without
a console. It builds the map generator, services and seven script modules.
Starting at the repository root, use the same clean staging tree as CI.

```powershell
$root = Join-Path $env:RUNNER_TEMP 'Private World/runtime'
New-Item -ItemType Directory $root
./scripts/nexus-forever/package-windows.ps1 -Stage $env:RUNNER_TEMP -OutputFile "$root/nexus-local.exe"
```

The helper bundles Python, .NET, MariaDB, Erlang and RabbitMQ. Nothing is
registered as a machine service. It unpacks the control process first, then
the service files on setup or start. The launcher owns a Windows job so an
unexpected exit closes its child processes. Game assets come only from the
selected installation.

The broker uses Erlang and its port mapper. To keep firewall decisions
associated with the same paths, the supervisor creates a fresh `services`
directory in the private profile and removes it on clean shutdown. If
anything is already there, it uses a separate temporary folder. Never
grant remote access for local play. The Windows checks verify loopback
bindings and broker connections from the group and character services.

Ordinary runs leave binaries on the disposable worker. For a private
graphical check, add a temporary **public** recipient certificate as
`scripts/nexus-forever/preview-recipient.crt` and include
`[private desktop]` in the test commit. Decrypt the two CMS artifacts
locally with the corresponding temporary transport key. Remove the
certificate after retrieving the files. Keep every private key out of CI.

Download `PrivatePreview.exe` from the same workflow's `preview-launcher`
artifact. Check all three hashes against the build jobs, then run

```sh
node scripts/nexus-forever/private-kit.mjs preview.exe nexus-local.exe NEW_FOLDER
python3 scripts/nexus-forever/portable.py PrivatePreview.exe NEW_FOLDER DRED-NexusForever-Preview-0.1.1.exe
```

The first command stages the plugin and runtime with disposable signing keys.
The second packages the desktop, notices, test public keys and signed downloads.
Give the tester just `DRED-NexusForever-Preview-0.1.1.exe`. The launcher serves the
catalogue on loopback so the tester installs through DRED. Keep the staging
directory and any used profiles private.

## Linux helper build

Use a trusted checkout of each repository. The build checks the revision
recorded by Git so that mismatched archives fail early. This check does
not authenticate the contents of a downloaded archive.

Use Git, gzip, tar, Python 3, MinGW-w64 (`x86_64-w64-mingw32-gcc`), the .NET 11.0.101 SDK with the 11.0.1 shared
runtimes and NuGet access on a disposable Linux builder. Run as an ordinary
user. Starting at the DRED repository root, with the upstream repositories
in sibling directories, run

```sh
git -C ../NexusForever archive --format=tar.gz a5befcbc474887e510721c5a7ca878f13e877925 > /tmp/server.tar.gz
git -C ../NexusForever.WorldDatabase archive --format=tar.gz 693c527017be4586a229a9b79c954fe7026e9070 > /tmp/world.tar.gz
bash scripts/nexus-forever/build-linux.sh /tmp/server.tar.gz /tmp/world.tar.gz /tmp/nexus-local
python3 -B scripts/nexus-forever/test_server.py
python3 -B scripts/nexus-forever/test_backups.py
```

The build applies the changes in [prepare_source.py](prepare_source.py)
to a temporary source tree. It disables the unauthenticated web console,
serializes message processing to avoid duplicate character records and
keeps the script manager available during shutdown. It also guards world
entry on both platforms. The client receives initial quest state on entry
and movement updates once it has loaded the world. The map generator uses
[ClientArchive.cs](ClientArchive.cs) to read stored and LZMA assets with
SharpCompress 0.48.0. The output includes the server, scripts, migration
files and .NET runtime. No game installation is needed to build it.

## Try it through DRED on Linux

Use a throwaway Debian desktop session with at least 8 GiB RAM and several
GiB free for setup. Install Python 3, MariaDB server and client, RabbitMQ
server, Wine, Node.js with `zlib.crc32`, and [DRED's desktop build dependencies](../../app/README.md).
The helper uses the installed binaries to launch separate unprivileged
instances on loopback. System services need no account or password changes.
Use a trusted installation of WildStar build 16042 with English data.
Set `WILDSTAR_PREFIX` to use an existing Wine prefix.
The game directory must contain both `Client64/WildStar64.exe` and `Patch/`.

Close all other DRED instances. In a disposable session, build the debug
desktop and start a local test catalogue with a fresh signing key in memory.

```sh
cd app
npm ci
npm run build
cargo build --locked --features custom-protocol -p dred-app
cd ..
node scripts/nexus-forever/preview.mjs app/target/debug/dred-app /tmp/nexus-local /path/to/WildStar/Client64
```

1. In **Browse**, install **NexusForever Server** and accept the permissions.
   Other catalogue entries are simulated. Leave the selected folders unchanged.
2. Select **Get NexusForever**, **Install helper**, **Check status**, then
   **Set up world**. Setup extracts 384 tables, English text and four maps,
   then imports 71 world migrations. Allow several minutes.
3. Select **Start server**. Wait for **running**, then use **Show local login file**
   to locate `Account.txt`. Choose **Launch WildStar** and use those local
   credentials. Never reuse the password or share the file.
4. Check world entry with the graphical client as described below.
   Stop the world before closing DRED. The preview script prints the new
   profile directory and leaves it in place for inspection. Each invocation
   creates a new test account, world and signing key.

### Check world entry with WildStar 16042

Create a Novice character and enter The Nexus Virtuality. Wait for the
action bar, move off the starting platform, then switch characters and
select the same character again. Confirm the world loads and movement
still works. Repeat after stopping and starting the server. A character
record alone can survive a client crash during loading.

If the client rejects a network message, check the private WorldServer
trace for that login. Before `ServerChangeWorld`, look for an unexpected
`ServerMovementControlRemove` (1593) or `ServerQuestStateChange` (860).
While loading, check for `ServerEntityCommand` (1592) broadcasts before
`ClientEnteredWorld`. Confirm that the server replies with
`ServerPlayerEnteredWorld`.

### Back up and restore

Stop the server and choose **Back up now** under **World backups**.
DRED saves a private copy of the database, login, maps and tables. The list
shows the date, time and size of each copy. Keep these files private.

Choose **Restore** beside a backup and confirm. DRED checks the saved files
and creates a safety copy of the current world before switching. To undo the
restore, choose that safety copy. Allow free space for two full copies.
Use this preview with the same server and database versions throughout.

Inspect private logs under the printed profile's
`.local/share/dred/nexus-forever/log-*`. A port conflict, failed import or
incomplete client should stop setup. Do not rely on this preview to migrate
a real world. See the [release checklist](../../docs/PLUGINS.md#before-public-distribution).
