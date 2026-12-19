# DRED's release keys: the plan

How the keys that sign releases (spec 3.5) are made, kept, checked and replaced. Kaihanga settled the plan on
2026-12-19 (the choices are at the end). **The keys have not been made, and the app trusts none yet.**

## What the key does

The app installs a release only if its record is signed by a key built into the app. Whoever holds that key can make
the app accept any file, provided they can also get it to players: through DRED itself, its storage, or the network
path. So the key must not leak, and losing it must not stop releases.

## Two keys from the first release

| Key | Where it is | What it is for |
|---|---|---|
| **Active** | Only on the host that runs the signing service, in its own account. Never copied off it | Signs every release |
| **Standby** | Never on a server. Two encrypted copies on separate media, in two places | Takes over if the active key is lost or leaks |

The app ships trusting both. That is the point of the plan: an app already on players' machines accepts the standby's
signatures the day it is needed, so losing the active key costs no app update. And the active key needs no backup,
which removes the likeliest way for it to leak.

The tradeoff: the standby is a second key that could be stolen, and it must be found, and its passphrase known, years
from now. The yearly check below is for that.

These keys sign addon releases only. The app's own updates are signed with a different key, not kept on the DRED host,
so that taking over DRED never lets anyone replace the app. See "The app's own updates" below.

## Making them

**The active key**, on the DRED host. The service gets an account that nothing else uses; the web application's account
joins its group, to reach the socket:

```sh
sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin dred-signer
sudo usermod -aG dred-signer WEB_ACCOUNT
sudo install -d -o dred-signer -g dred-signer -m 700 /var/lib/dred-signer
sudo -u dred-signer dred signer init -key /var/lib/dred-signer/key
```

`init` prints the key id and the public key, never the private one, and will not overwrite a key file. Leave
`/var/lib/dred-signer` out of the host's backups and snapshots where they can be read elsewhere, except for
`signed.log`, which should be backed up: it is the record of everything signed.

**The standby key**, on a computer that is offline and stays so until the last step is done (a live USB system will do):

```sh
cd /dev/shm                                      # memory, not the disk
dred signer init -key standby.key
age -p -o standby.key.age standby.key            # a long passphrase, from the password manager
age -d standby.key.age | cmp - standby.key       # it opens again
shred -u standby.key
```

Copy `standby.key.age` to two USB sticks, and write down the printed key id and public key. The passphrase is kept
apart from the sticks.

## Running the service

A unit to start from (not yet run on a host):

```ini
[Service]
User=dred-signer
Group=dred-signer
RuntimeDirectory=dred-signer
RuntimeDirectoryMode=0750
ExecStart=/usr/local/bin/dred signer serve -key /var/lib/dred-signer/key -socket /run/dred-signer/sock -log /var/lib/dred-signer/signed.log
Restart=on-failure
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=/var/lib/dred-signer
ProtectHome=yes
PrivateTmp=yes
PrivateNetwork=yes
RestrictAddressFamilies=AF_UNIX

[Install]
WantedBy=multi-user.target
```

DRED's `signer_socket` is `/run/dred-signer/sock`.

## Building them into the app

1. Both public keys go into `PINNED` in `app/core/src/record.rs`, under their key ids, in one commit.
2. Someone other than its author compares the ids and keys in that commit with what `init` printed, not with
   `/api/v1/key`: the server's word is what the pinned keys exist to check. A key id is the first 8 bytes of the public
   key's SHA-256, so it can be worked out again from the key.
3. Publish a test addon on DRED and install it with a release build of the app. Then, against a local DRED whose service
   holds the standby key, do the same once, so that key is proved before it is needed.

## When something goes wrong

**The active key is lost** (the host died). Put the standby on the new host as the service's key, with `signed.log`
from its backup, and start it. Installed apps accept it at once, and releases signed earlier stay good. Make a new
standby and pin it in the next app release.

**The active key leaked, or may have.**

1. Stop the signing service. Publishing pauses.
2. Compare `signed.log`, and what DRED is serving, with the catalogue's history. A stolen key leaves nothing in the log.
3. Start the service with the standby key and the old `signed.log`, and restart DRED. `dred sign-again` then lists
   every published release the new key has not signed; `dred sign-again -yes` signs them. It refuses a release whose
   stored file is not the one its record names, and the service refuses one whose file is not the one in its log, so
   look into each refusal. A version the log has never seen is signed as the catalogue gives it: that is what step 2
   checks.
4. Release an app that trusts the standby and a new standby, and no longer the leaked key. Until a player has that app,
   theirs still accepts the leaked key, so tell players.

Step 3 comes before step 4, or the new app would refuse the whole catalogue.

**The standby leaked or cannot be found.** Make another, and release an app that trusts the new one in its place.

**Nothing went wrong.** Keys are not replaced on a schedule: each change needs every player to update. Once a year, open
both copies of the standby offline, check the key id, and write down the date.

## The app's own updates

The **update key** signs new versions of the app. The app holds one, in
`KEY` in `app/src-tauri/src/update.rs`, and it is empty until the key is made, so no build updates itself yet. It is a
minisign key, as Tauri's tools make it.

* It is made and used on the computer that makes the releases, behind a passphrase, with one encrypted backup kept
  apart. It is never put on the DRED host or given to the build runners.
* DRED only hands the files out. They go into `<data_dir>/app/`: the feed, `latest.json`, and the files it names,
  served at `/app/`. With no feed there, DRED answers that nothing is newer.
* Someone who controls DRED can withhold an update, and nothing more: the app refuses a file signed with another key, a
  changed file, a signature that names no version, and an old file announced under a new number.
* The app trusts one update key at a time. To change it, sign one last release with the old key that carries the new
  one. If the key is lost, installed apps cannot be updated and players must download the app again; if it leaks,
  do the same at once, and take the feed down first.

To make the key, once, in `app/` after `npm install`; it asks for the passphrase:

```sh
npm run tauri signer generate -- -w ~/dred-update.key    # the text of ~/dred-update.key.pub goes into KEY
```

To release a version, from the commit it was built from:

```sh
npm run tauri build -- --bundles appimage         # can be done on another machine
export TAURI_SIGNING_PRIVATE_KEY_PATH=~/dred-update.key
read -rs TAURI_SIGNING_PRIVATE_KEY_PASSWORD && export TAURI_SIGNING_PRIVATE_KEY_PASSWORD
node release.mjs notes.txt out DRED_1.2.3_amd64.AppImage DRED_1.2.3_x64-setup.exe
```

`release.mjs` signs each file for its version, checks the signature against the key built into the app, and writes the
files and `latest.json` to `out`. Copy the installers to `<data_dir>/app/` first and `latest.json` last. Give it every
system's installer at once: a feed that leaves one out offers that system no update. A Windows installer's own code
signature goes on before this step, as it changes the file.

## Still to build

* **Windows.** The app is set up for a per-user installer, but none has been built or run on Windows yet.
* **macOS.** Nothing makes its installer or update files yet, so there "release an app that no longer trusts the key"
  means asking players to download it.

## Decided (2026-12-19)

1. **The standby's two copies:** Kaihanga keeps one, and one person they trust keeps the other in another place. That
   person is not given the passphrase, so a copy alone signs nothing; the passphrase is kept apart from both.
2. **The host that runs the service:** DRED's own host, in a separate account, as described above. This does not
   survive someone becoming root there; the standby key and the "release an app that no longer trusts the key" steps
   are the recovery. A second machine or a hardware token can replace it later without changing the app.
