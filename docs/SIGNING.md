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

The unit is `deploy/dred-signer.service`: no network, and no writing outside its own folder. [HOSTING.md](HOSTING.md)
installs it. DRED's `signer_socket` is `/run/dred-signer/sock`.

## Building them into the app

1. Both public keys go into `PINNED` in `app/core/src/record.rs`, under their key ids. The active key is in, for test
   builds; the standby goes in before any build is given to players.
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
`KEY` in `app/src-tauri/src/update.rs` (key ID `FDB8BB76B867A660` from 0.1.2). Tauri's tools make it in minisign format.

* It is made and used on the computer that makes the releases, behind a passphrase, with one encrypted backup kept
  apart. It is never put on the DRED host or given to the build runners.
* From 0.1.1, DRED uses Praeco to check stable GitHub releases at `Bezgelor/dred`. It verifies
  the installer's SHA-256 and checks the publisher signature against both the file and the version.
  Starting with 0.2.2, DRED requires the installer's `.sha256` file before staging the download.
  When a release includes a Packslip bundle, Praeco also verifies that proof.
  The publisher signature remains mandatory. After accepting a bundle, Praeco expects the same
  repository and signing workflow on later releases.
* Version 0.1.2 starts a new update key. Players on 0.1.0 or 0.1.1 must download the new version
  once from `/get`. Keep the legacy `/app/latest.json` absent (HTTP 204). Use the platform-qualified
  filenames from `release.mjs` for every subsequent release. This keeps 0.1.1 from offering updates
  that require the new key. Never attach the original Tauri bundle names to these GitHub releases.
* The app trusts one update key at a time. To change it, sign one last release with the old key that carries the new
  one. If the key is lost, installed apps cannot be updated and players must download the app again; if it leaks,
  withdraw affected releases and the feed and have players download a clean build with a fresh key.

To create a new key in `app/` after `npm install`, choose a fresh path. Save the passphrase in a password
manager. Keep a copy of the encrypted key and its public key offline on a separate device. Before releasing,
sign a test file with the backup and verify the signature against the public key embedded in the app.

```sh
npm run tauri signer generate -- -w ~/dred-update-NEW.key    # copy the .pub text into KEY
```

To release a version, tag its commit on `main` and run the **Mac release** workflow on the tag (below).
Download its `mac-release` artifact. Then, from the tagged commit:

```sh
npm run tauri build -- --bundles appimage         # can be done on another machine
(
  export TAURI_SIGNING_PRIVATE_KEY_PATH=~/dred-update-0.1.2.key
  IFS= read -rs TAURI_SIGNING_PRIVATE_KEY_PASSWORD || exit 1
  export TAURI_SIGNING_PRIVATE_KEY_PASSWORD
  node release.mjs notes.txt out DRED_1.2.3_amd64.AppImage DRED_1.2.3_x64-setup.exe \
    DRED_1.2.3_aarch64.dmg DRED_1.2.3_aarch64.app.tar.gz
)
```

Apply Windows code signing before running `release.mjs`, as it changes the installer.

### The Mac downloads

`.github/workflows/mac-release.yml` builds the tag on GitHub, signs it with Developer ID, has Apple notarize it and
makes the disk image and the update archive. It then checks that a Developer ID build in `/Applications` updates
itself to the new one. It publishes nothing and never sees the update key, so its files reach installed apps only
after `release.mjs`.

The Apple credentials are secrets of the GitHub environment `mac-release`, never of the repository. The environment
takes jobs from `main` only, and each run waits for an approval. The job that compiles the app has no access to them.

| Secret | What it is |
|---|---|
| `MAC_CERTIFICATE_P12` | The Developer ID Application certificate and its private key, exported as `.p12`, in base64 |
| `MAC_CERTIFICATE_PASSWORD` | The password chosen for that export |
| `NOTARY_KEY` | The text of the App Store Connect team API key, `AuthKey_….p8` |
| `NOTARY_KEY_ID`, `NOTARY_ISSUER_ID` | Shown beside the key in App Store Connect |

Create the certificate with Apple's **G2** intermediate. Those from the older one all expire by 1 February 2027.
An app that was signed and timestamped before its certificate expired keeps working.

If these secrets leak, revoke the API key in App Store Connect and ask Apple to revoke the certificate. Revoking it
can stop copies signed with it from opening. The leak alone cannot update installed apps: they want the update key.

### On your own Mac instead

`mac-sign.mjs` makes the same two files without GitHub. Use a fresh checkout of the release commit, native Node 24, Rust 1.95.0 and Xcode.
In Keychain, check for a Developer ID Application identity with its private key. From the checkout run
`node app/mac-sign.mjs`. Select the identity if prompted. The first run uses Apple's interactive
`notarytool store-credentials DRED-notary` to save an Apple Account, team ID and app-specific password
in Keychain. Enter credentials only in Apple's prompts.

1. Press Return at the API key path prompt to sign in with your Apple Account.
2. Enter the account email and the Team ID under Membership details in your
   [developer account](https://developer.apple.com/account/).
3. At [account.apple.com](https://account.apple.com/), open **Sign-In and Security → App-Specific Passwords**.
   Generate a password named `DRED-notary`. Apple requires two-factor authentication for this option.
4. Paste the generated password into the waiting Terminal prompt and press Return. Terminal hides
   the input. Your usual account password won't work here.

If you change your Apple Account password, Apple revokes existing
[app-specific passwords](https://support.apple.com/en-us/102654). Generate a new one and run
`xcrun notarytool store-credentials DRED-notary` again.

The script checks the identity, timestamp and hardened runtime, submits the app for notarization and
staples the ticket before building both downloads. It signs and notarizes the disk image separately.
On success Finder opens the folder containing the disk image and the verified update archive.
Try the downloaded image on another Mac with Gatekeeper enabled. Drag DRED to Applications,
open it, and follow a website Install link. Keep both files together for the release step.
The **Desktop app** workflow signs ad hoc and never needs Apple credentials.

Give the script all the files together. macOS has two: players download the disk image, and
an installed app updates from the `.app.tar.gz`, which goes on the GitHub release only. It checks each signature against the embedded key.
Use the same files from `out/` for both destinations.

1. Create a draft GitHub release on the build commit with a tag such as `v0.1.2`. Attach each installer,
   its `.sig` and its `.sha256` file. Include the release notes and publish only once every set is complete.
2. On the DRED host, copy the installers to `<data_dir>/app/`, then replace `downloads.json` last.
   This selects the downloads and desktop release notes. Keep old files available for clients already downloading.

The desktop CI jobs test both paths against a loopback server with a disposable signing key.
They install over the published 0.1.0 files on isolated machines; the Mac job has no such file
and upgrades a stand-in. A test harness supplies the old
version and test URLs to the updater libraries. The shipped app never accepts these overrides.

## Still to build

* **Windows.** The publisher's update signature does not provide an Authenticode identity for SmartScreen.

## Decided (2026-12-19)

1. **The standby's two copies:** Kaihanga keeps one, and one person they trust keeps the other in another place. That
   person is not given the passphrase, so a copy alone signs nothing; the passphrase is kept apart from both.
2. **The host that runs the service:** DRED's own host, in a separate account, as described above. This does not
   survive someone becoming root there; the standby key and the "release an app that no longer trusts the key" steps
   are the recovery. A second machine or a hardware token can replace it later without changing the app.
