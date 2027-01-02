# DRED: specification (2026-12-14)

Status: **all decisions settled; nothing is built until it is approved.** Scope set by Kaihanga (2026-12-14): a
catalogue, hosted uploads and a desktop manager app; the git forge was brought forward to phase 1b on 2026-12-17
(decision 10), and DRED was made a standalone product on 2026-12-17 (decisions 11 and 12). Companion documents: the modules
design (`docs/plans/2026-12-14-modules-design.md`, section 3.11) and the player bots spec
(`docs/plans/2026-12-14-player-bots-spec.md`). Code references are to
this repository as of 2026-12-14.

## 0. The answer in one page

**DRED (dred.bezgelor.com) is where players and server owners find, install and keep up to date everything made
for Bezgelor:** client UI addons (Lua and XML, like the Field Kit) and server modules (Mix apps, as in the modules
design), and native client mods (section 1.4). It is the WildStar counterpart of CurseForge, built small, in three
phases, with its own forge so an author can build and publish entirely on Bezgelor:

| Phase | What | What it commits us to |
|---|---|---|
| **1. Catalogue and hosted files** | A page per project, versions with release, beta and alpha channels, typed dependencies, the client API version, search, download counts, a public read API; authors upload addon zips and module source; an automated check pipeline and a moderation queue | Storage and bandwidth (small), a moderator's time, upload terms and a takedown process, our name on what we host |
| **2. The DRED app** | A desktop manager for Windows, Linux and Steam Deck (Proton) and macOS: finds the WildStar addon folder, installs, updates and removes addons, keeps channels and dependencies, adopts addons already installed by hand | A second product on three systems, code-signing certificates, a signed update channel: the app is the real attack surface |
| **Forge (with phase 1b)** | Source hosting, issues and CI at git.dred.bezgelor.com, linked to DRED accounts; a tag builds, signs and publishes the release to DRED (decision 10, section 7) | Running a forge well: spam and abuse control, backups, CI runners; GitHub, Codeberg and Forgejo imports stay for authors who prefer them |

**Not planned:** author rewards or money, ads, comments and ratings (later at most), per-game generalisation.

**How it fits Bezgelor:** DRED is a standalone product (decision 11): it runs without Bezgelor, has its own accounts,
and a Bezgelor server is one sign-in provider it can trust over OpenID Connect (OIDC), as a site would trust any
identity provider. The Field Kit becomes its first listing. Server modules never run from DRED:
installing one stays a build step (`mix bezgelor.module.add dred:<id>@<version>`), as the modules design settled.

**The security line, in one sentence:** a WildStar UI addon is sandboxed game Lua and can do no more than a player
can, so the danger is not the addons, it is a hijacked update or a manager app that writes where it should not;
both are designed against here (sections 5 and 6).

### Decisions

Settled by Kaihanga (2026-12-14):

* **Decision 1, Where:** DRED is on its own subdomain, dred.bezgelor.com, and offers Bezgelor sign-in. Revised by
  decision 11: it is a separate service, not a part of the portal (section 3.1).
* **Decision 2, The old WildStar addons:** mirrored where their licence allows it; the rest are linked to their
  original pages, not copied (3.7).
* **Decision 3, The app's technology:** Tauri 2 (6.2); Wails was considered on 2026-12-17 and not chosen (6.2).
* **Decision 4, One app:** the launcher, the client set-up and the addon manager are one app, built later in phase 2
  (6.4).
* **Decision 5, Code signing:** certificates bought before the first public app release (6.3).
* **Decision 6, Malware scanning:** on demand for each upload, a few scans at a time, the upload waiting for the
  result; no resident scanner (3.4).
* **Decision 7, Moderation:** a `dred.moderate` role, with Kaihanga its only member for now (3.1).

* **Decision 8, The client in the app:** the app finds, checks and repairs the player's **own** copy of the client
  (the file list and hashes of a known-good 16042 install, a re-check after each patch) and never downloads it.

Settled by Kaihanga (2026-12-17):

* **Decision 9, Native client mods:** DRED carries native client mods in full (section 1.4), as a separate class with
  stricter rules: source required, built and signed by DRED from a tagged commit, a person reviews every release,
  explicit consent to install, installed and updated by the app. Amended by Kaihanga (2026-12-17): a native mod
  whose author does not build on DRED may be listed for discovery only, a link to the author's own page that DRED
  neither builds, hosts nor installs (section 1.4.1). Section 1.4 also allows staff to import reviewed upstream binaries for hidden shared components.
* **Decision 10, The forge comes forward:** git.dred.bezgelor.com is built with phase 1b, not deferred to a later phase,
  so an author can host, build, sign and publish end to end on Bezgelor (section 7). Old WildStar addons stay as
  decision 2 says (mirrored where their licence allows, linked otherwise): that limit is legal, not a choice.
* **Decision 11, DRED is standalone:** it is independently distributable and does not need Bezgelor to work. Its
  own accounts, storage, build and signing pipeline, and catalogue run on their own; anyone can host a DRED for
  another game or server. Bezgelor is integrated the way an identity provider is: OIDC sign-in, nothing more is
  required (3.1). Bezgelor-only features (the server module install, the `bezgelor` version field) are optional
  and off when no Bezgelor server is configured.
* **Decision 12, The server is Go:** the DRED server is written in Go and ships as one binary with the Forgejo forge
  as a companion service (a separate process behind the same front door, not linked into it; whether Forgejo can
  be embedded in-process is settled at build time), configured by file and environment variables. The app stays
  Tauri 2 (Rust core, web UI), because its signed updater is the most exposed part of the product.
* **Decision 13, Two ways to host a project** (Kaihanga, 2026-12-17): **linked**, to a repository on GitHub (or
  another outside forge), with a limited feature set: DRED takes releases from its tags and links to its issues,
  and the author keeps their repository, issues and CI where they are; or **on the forge**, git.dred.bezgelor.com
  (section 7), with the richer set: builds DRED manages, releases cut from signed tags, and issues and CI beside
  the source. Authors already shipping through Discord and GitHub can list a project without moving it (section 7.1).

* **Decision 14, DRED plugins** (Kaihanga, 2026-12-25). Optional desktop features are installable project kinds.
  Local Server is the first plugin. Check the DRED version on install. The Developer tab is visible and its tools start on request (1.5).

---

## 1. What DRED holds

### 1.1 Client UI addons

What the client loads (read from the client, `docs/research/2026-10-22-addon-channel.md`):

* A third-party addon is a folder `%APPDATA%\NCSOFT\WildStar\Addons\<Name>\` with a `toc.xml`: one or more
  `<Addon>` elements (`APIVersion`, `Name`, `Author`, `Version`) whose children (`Script`, `Form`,
  `SpriteXMLFile`, `ReplaceAddon`) name the files to load, in order.
* The client's API version is **16** (`Apollo.GetAPIVersion()`); an addon declaring another is "out of date" and
  loads only if the player allows it. No signature or allowlist is checked: the loader reads whatever folder it
  finds.
* Load settings live in `%APPDATA%\NCSOFT\WildStar\Addons.xml`; dependencies between addons are not declared in
  `toc.xml` but resolved in Lua at run time (`Apollo.GetPackage`).

So DRED needs **one more file**, a sidecar manifest, for what `toc.xml` cannot say:

```json
// dred.json, at the root of the addon folder (optional: DRED fills what it can from toc.xml)
{
  "id": "bezgelor-field-kit",           // the project's DRED id, stable forever
  "version": "1.1.14",                  // strict MAJOR.MINOR.PATCH; must match toc.xml Version
  "channel": "release",                 // release | beta | alpha
  "license": "AGPL-3.0-only",           // SPDX, required
  "dependencies": [
    {"id": "gemini-lib", "version": "2.3.0", "type": "required"}   // required | optional | embedded | incompatible
  ],
  "bezgelor": ">= 1.2.0"                // optional: the server versions it needs (addons that talk to the server)
}
```

The relation types follow CurseForge's (required, optional, embedded library, incompatible) so tooling ideas carry
over; versions are pinned exactly, as Thunderstore does, and the app resolves "latest compatible" itself. No
version ranges and no solver: the catalogue will be small.

### 1.2 Server modules

*A Bezgelor feature, off in a DRED that is not configured for a Bezgelor server (decision 11); another game's DRED
could carry its own server-side package type the same way.*

A module is a Mix app (modules design, section 3). Its DRED page is **generated from its manifest**
(`use Bezgelor.Module`: id, summary, version, hook API, the server versions it was tested with, settings and their
defaults, the hooks it uses), so the page cannot claim what the code does not declare. A release is the **source
of a tagged commit** (uploaded as a tarball, or fetched from a public repository by tag) with its SHA-256. DRED runs
a **compatibility job** for each release: build and test it against the current Bezgelor release, then show a badge
(works with 1.3.x, fails, untested). That badge is the answer to AzerothCore's modules quietly rotting.

Server modules are never downloaded by the desktop app or run by DRED. In a Bezgelor checkout,
`mix bezgelor.module.add dred:<id>@<version>` fetches the tagged source, verifies its SHA-256 against DRED,
installs it under `apps/bezgelor_mod_<id>` and registers it in `config/modules.exs`. The directory name
matches the module's Mix app name so the registry can depend on it with `in_umbrella: true`. The server
owner reviews the source, builds the server and deploys it.

### 1.3 Not in scope

Client patches, game data and anything extracted from the client: never hosted (`CONTENT.md`). Executables of any
kind in addon uploads. Server builds. Native client mods are not addon uploads; they have their own class, section 1.4.

#### Client Data projects on the test branch

Authors choose **New Project → Client Data** and submit a version, channel and
[structured JSON patch](CLIENT-DATA.md). The local `dred-tbl` tool compares two extracted
build 16042 tables and verifies that the patch reproduces the edited rows. Format 2 names
the table, row IDs and fields. It supports adding, cloning, editing and deleting rows.
The catalogue checks the patch syntax and rebuilds the package. Staff review and signing
apply to every release. Original game files stay local.

[Format 1 character creation recipes](../app/e2e/fixtures/expanded-race-class-choices.json)
still assign IDs starting at 700 in list order. Updates preserve previous mappings.
Authors must list compatible servers in Overview. The server must recognise the same
template IDs, races, classes, sexes and start options. DRED leaves the server alone.

In DRED 0.2.4, choose **Browse → Client Data**. Close WildStar and the launcher before
confirming a change. The desktop verifies signed releases and the local build, resolves
the table and fields from the original installation, and refuses conflicting edits to the
same row. The changes affect every launch from that folder.

**My Addons → Client Data** lists each installed project and its table. **Disable** and
**Remove** keep other enabled projects active. **Restore original** after an interrupted
change restores stock files and disables all projects. These controls work offline.
Existing characters stay on their server and may still require the modified client.

### 1.4 Native client mods (decision 9)

Some community projects change the client itself rather than its UI: for example a `version.dll` placed next to
the client executable, which the game loads at start and which replaces part of the renderer (shadows, ambient
occlusion) and reads its own settings file. These are not addons:

* **They run native code with the player's full rights.** A UI addon is sandboxed game Lua (section 5); a native mod
  can read files, open sockets and start processes. A hijacked release is malware on every machine that updates.
* **They live in the client folder**, not the addon folder, and may replace or shadow a file the game loads.
* **They cannot cheat beyond what the server allows**: the server never trusts the client, so a mod can change what
  a player sees, not what the server accepts.

Rules for the class:

1. **Source required, under an open licence** (SPDX in the manifest). No binary-only uploads.
2. **DRED builds the release** from a tagged commit of a public repository, in an isolated build job with a pinned
   toolchain, and signs the result (section 3.5). Authors never upload binaries. The build log and the source hash
   are published with the release, so anyone can rebuild and compare. The exception for shared components is below.
3. **A person reviews every release**, diff against the previous one, before it is published (the `dred.moderate`
   role). A malware scan runs as for uploads (decision 6), but for native code it proves little; the review is the
   control.
4. **The manifest declares every file the mod installs** in the client folder (name, SHA-256) and the client build it
   targets (16042). The app installs only those files, refuses a release that would overwrite a client file it does
   not own, and keeps a backup of anything it moves aside.
5. **Install needs explicit consent** each time a native mod is added with the source or upstream release identified, and the app labels each one **Native mod**.
6. **Uninstall restores the folder** exactly (the mod's files removed, anything moved aside put back), and the app can
   disable a mod without removing it (rename aside) for troubleshooting.
7. **Settings files the mod writes** (for example a `settings.ini`) are the player's: kept across updates, removed
   only on request.
8. **Withdrawal is fast:** a withdrawn native release is pulled from the feed, and the app offers to remove or roll
   back an installed copy on its next check.

**Shared components** (2027-01-01). Staff may package selected x64 DLLs from a public upstream release for a
registered shared component. Each import pins the repository, stable tag, asset, archive SHA-256, individual
DLL hashes and installation paths. The review queue identifies the publisher for manual checks of the source,
licence and files. DRED applies its usual native scan and review process and signs the repackaged ZIP before
distribution. These components stay out of Browse and cannot become standalone projects. The component owner
sets platform support and conflict checks. Recommending authors choose a subset of those platforms, explanatory
text and a default selection. Players can decline and manage components independently. See the
[import and setup guide](OPTIONAL-COMPONENTS.md).

**In the app** (amended by Kaihanga, 2026-12-21), native mods share Browse, Discover and My Addons with
addons. My Addons also shows withdrawals, even when a search hides the affected mod.
The app finds the folder holding `WildStar64.exe` or the player picks it. Discovery includes folders directly on
the Desktop and their `Client64` subfolders. DRED rejects either game location as an Addons folder, including
locations saved by earlier app versions.

The consent screen names every file, and the core refuses any file the player did not agree to, so an update
that adds one asks again. An existing file outside DRED's control stops installation. DRED leaves it in place
as required by rule 6. Settings files (`.ini`, `.cfg`, `.conf`, `.json`, `.toml`) the player changed stay through
updates, rollback and removal. Switching a mod off renames its other files to `NAME.dred-off`. A file that is missing or
changed is shown, as an antivirus may take one. A withdrawn version is flagged on the next check, with buttons to switch
it off, roll back or remove it. Under Wine and Proton the game loads a mod's `version.dll` only with
`WINEDLLOVERRIDES="version=n,b"`; the app shows that line and does not set it.

Opening a native mod's page or choosing Install checks for an existing copy. A DLL name alone cannot identify a
mod. When all declared files including a DLL match a published release for this client, DRED offers to manage
that exact version with the player's consent. It verifies the file list against the signed archive and rechecks
the selected client and local files before recording ownership. Adoption changes no game files. Unrecognised or
partial copies stay untouched, with the conflict shown in the app. An ordinary update cannot downgrade a mod.

For a single-DLL project DRED also compares a hand-installed DLL to the fingerprint of the GitHub release.
The server verifies GitHub’s zip digest before recording this fingerprint and keeps the original checksum
if an asset is replaced. The app identifies a newer GitHub copy even while DRED’s build is pending. Management
requires a signed, published DRED release of that same version and client build, with the DLL at the same path
inside its verified archive. The consent screen identifies the GitHub build and its separate checksum.
DRED records only the existing DLL. Future updates come from DRED, and additional files require consent.

#### 1.4.1 Discovery-only listings (decision 9, amended 2026-12-17)

An author who ships a native mod through their own channels (Discord, a GitHub release) can still be found on
DRED, but DRED vouches for nothing it did not build:

* **Marked as such:** a "Not built or checked by DRED" badge on the listing and wherever it appears, and the page
  says what that means (native code, the player's full rights, no review, no signature).
* **No download from DRED:** no file is hosted and there is no download button; the listing links to the author's
  page, which the player leaves DRED to reach.
* **Never installed or updated by the app,** and absent from the app's feed.
* **Out of the default results:** search and browse show discovery listings only when asked ("include unbuilt
  native mods").
* **Reports and takedowns apply** as for any listing (3.7), and a moderator approves each new listing.
* **Upgrade path:** the page offers the author the build on DRED (linked or on the forge, section 7.1); the first
  release DRED builds, reviews and signs replaces the badge, and the listing keeps its id.

#### 1.4.2 How DRED builds them (Kaihanga, 2026-12-18)

DRED owns a short list of **recipes**; the author's repository needs no DRED file. A moderator sets a native
project's build on its edit page: the recipe, the client build it targets, and the files it installs, one a line as
`build/version.dll -> version.dll` (a path in the built tree, then its name in the client folder). The first recipe,
`meson-mingw64`, cross-compiles for 64-bit Windows on the Linux runners with Meson, Ninja and MinGW-w64 (DRED's own
cross file), runs the project's tests (Wine is in the image for those that need it) and requires `meson.build` to
declare the tag's version. This is how the first candidate mod already builds its own releases, so no Windows
runner is needed for it. DRED packs the declared files alone, under their client-folder names, in a zip with fixed
timestamps, and records each file's name, SHA-256 and size with the release (API: `client_build`, `files`). Every
release is held for a person; the review queue links the forge's diff from the last published release's tag, or the
whole source for a first release, and lists the files with their hashes.

**Built (2026-12-18)** for native projects kept on the forge, with the scan queue applying as for uploads, and for
mirrors (7.1): on a discovery listing's build settings a moderator gives its source repository (public, on a host in
`forge.mirror_hosts`, by default github.com and codeberg.org), and DRED makes a read-only pull mirror on the forge;
the listing stops being a discovery listing and keeps its id. The hourly GitHub check, a release webhook or
a moderator’s "Build tag" can request a build. The hourly check queues the newest stable version and reports
failures to staff. DRED syncs the mirror, waits for the tag and checks it is on the default branch. The build
runs as the person who saved the recipe, set up the webhook or pressed the button, respectively.
A mirror's tags are not held to the signed-tag rule, which the forge can
only check for keys on its own accounts; the moderator's link and the review of every release stand in for it.
An optional native dispatcher accepts a job on stdin for a separate runner such as GitHub Actions. Without a runner,
staff see the pending tag in the review queue and an administrator starts the job by hand.

### 1.5 DRED plugins (decision 14)

[Plugins](PLUGINS.md) extend the desktop app. Add **DRED Plugins** to catalogue sections and kind filters.
Reuse the existing project, search, release, install and update flows. Check the release’s minimum DRED version
on install or update. Store plugins under DRED’s user data. Only enabled plugins contribute rail entries.
The first is [Local Server](LOCAL-SERVER.md), which manages a separately distributed native Bezgelor package.
The [Developer tab](LOCAL-SERVER.md#developer) is always present. Its tools wait for an explicit action.

---

## 2. Prior art, briefly

Research notes, 2026-12-14; sources in section 11.

### 2.1 What the big sites do

* **CurseForge** (Overwolf): files carry a release type (release, beta, alpha), game-version tags and typed
  relations (embedded library, optional, required, tool, incompatible). Uploads pass automated checks (ESET and
  ClamAV antivirus, a ban on executables, duplicate files, keyword checks), then manual review of new, reported and
  changed projects. Installed addons are recognised by file fingerprints (MurmurHash2 over the file with whitespace
  removed). A public API needs a key; in 2021-22 Overwolf restricted it, which ended the Ajour and CurseBreaker
  managers and refused WowUp a key for a while.
* **Wago Addons**: uploads by API key or the BigWigs packager; its API is paid for third parties.
* **WowUp** (GPL, Electron): one manager over several providers, including **GitHub releases** (a tagged release with
  a zip attached).
* **Thunderstore and r2modman**: a zip with `manifest.json` (name, strict SemVer, description, exact-pin
  dependencies like `Author-Name-1.2.3`); the manager installs dependencies, keeps profiles.
* **Nexus Mods and Vortex**: every upload is virus-scanned, with VirusTotal reports on file pages.
* **WoWInterface, ESOUI and Minion**: classic hosting with a Java manager; no search API for third parties.

### 2.2 What went wrong elsewhere

* **Hosted source rotted.** CurseForge and WowAce hosted SVN, Git and Mercurial repositories, tickets and wikis per
  project; from 2016 the packager built from GitHub instead, and after the move to Overwolf (November 2020) the
  remaining repositories went stale and authors moved to GitHub with the BigWigs packager. The lesson taken here:
  a forge rots when the release path does not run through it. DRED's forge is the build and signing path itself
  (section 7), and DRED still imports GitHub, Codeberg and Forgejo releases by tag.
* **Hijacked updates, not hostile addons.** Fractureiser (CurseForge Minecraft, June 2023: fake accounts and a
  compromised author pushed infostealer updates, about 6,500 downloads) and Downfall (Steam, December 2023: a
  developer's accounts were taken and a stealer pushed through the update channel for an hour) were both stolen
  author credentials. Defence: 2-step verification to publish, project-scoped tokens, holding a release from a new
  token or address for review, and signed release manifests.
* **Closed APIs cost goodwill.** The 2021-22 CurseForge API restrictions broke the community's managers. DRED's
  read API is open, without a key.
* **In-game abuse by "addons".** The WoW WeakAuras gold thefts (2021) were import strings using in-game API calls
  to buy and mail. A UI addon can do whatever a player can do; DRED's review looks for exactly that (trading, mail,
  market calls, chat spam).

### 2.3 WildStar's own history

CurseForge still serves its WildStar section: 769 projects in 23 categories, downloads working, nothing archived,
most last updated in 2014 or 2015. Other addons are scattered on GitHub (ForgeUI and others). **Nobody keeps a
curated, licence-checked archive.** Most old projects carry no licence or All Rights Reserved, so mirroring them
needs the author's permission; DRED mirrors only what the licence allows (decision 2).

---

## 3. The site (phase 1)

### 3.1 Accounts, roles and where it runs

* **Its own accounts, with OIDC providers (decisions 1 and 11).** DRED keeps its own users, roles, audit log and
  2-step verification (TOTP), so it works with no Bezgelor installed. Sign-in is OpenID Connect against any
  configured provider: a Bezgelor server (the portal gains an OIDC provider endpoint: discovery document, JWKS,
  authorisation and token endpoints, PKCE; it hands over an opaque account id and a verified
  email, nothing else), GitHub, or a local password. An OIDC sign-in counts only when the provider says the email is
  verified. Accounts are keyed on provider plus subject, so signing in
  with two providers is an explicit link, never an automatic merge on email. A provider that hands over no name (a
  Bezgelor account has only an email, which is never shown) leads to a page that asks for a public name, once,
  before anything else. Publishing still requires 2-step
  verification, enforced by DRED.
* **A separate service on its own subdomain:** the Go server (decision 12) with its own database (SQLite or
  PostgreSQL) and storage. It shares no database, session or code with
  `bezgelor_portal`; the only link is the OIDC trust and the open read API. dred.bezgelor.com has
  a machine of its own, with its own PostgreSQL on it (Kaihanga, 2026-12-19, in place of sharing Bezgelor's): it takes
  files from strangers and holds the signing key, so trouble there stays there, and neither goes down with the other.
  [HOSTING.md](HOSTING.md) has the setup. A server owner can run DRED beside
  their server or use the shared one at dred.bezgelor.com.
* **Permissions** (DRED's own roles, with tiers and an audit log, mirroring the portal's model):
  `dred.publish` (every verified account with 2-step verification), `dred.moderate` (review queue, holds, hiding;
  a role whose only member is Kaihanga for now, decision 7),
  `dred.admin` (delete, ban an author, change a project's owner). Moderation actions are audited
  (DRED's own audit log).
* **Mail** comes from DRED's own mailer (a configured SMTP or API sender; `noreply@bezgelor.com` on the shared
  instance): release approved or held, report received, a dependency was withdrawn.

### 3.2 Projects and releases

* **Project:** id (stable, URL-safe), kind (addon, module, native mod or plugin), name, summary, description (Markdown, sanitised),
  categories, owners (one or more accounts), licence (SPDX, required), links (source, issues, Discord), a picture (one
  square, cut from the middle of the upload and scaled down to 256 pixels), screenshots
  (re-encoded on upload to PNG or JPEG, size-limited; the re-encoding is what strips metadata), state (draft, listed, hidden, archived).
* **Release:** version (strict SemVer, unique per project), channel (release, beta, alpha), the minimum DRED version for plugins, the client API
  version(s) an addon declares (from `toc.xml`), the Bezgelor versions it needs (if any), dependencies (from
  `dred.json`), changelog, the file (SHA-256, size), state (checking, held, published, withdrawn), who uploaded it,
  from which token and address. The server clears upload and staff audit address fields at 90 days, on startup
  and hourly. An address absent from the remaining upload history counts as new for review.
* **Download counts** per release and per day (no personal data kept: a count, not a log of who).
* **Withdrawn, not deleted.** A release pulled for a fault stays visible as withdrawn with the reason; the app
  offers the previous version. Deletion is for law and malware only.

### 3.3 Uploading

Three ways, one pipeline:

1. **The web form** (LiveView upload): a zip for an addon, a tarball for a module.
2. **The upload API** with a **project-scoped token** (created in the project's settings, shown once, revocable,
   limited to one project): `POST /api/v1/projects/:id/releases`, for scripts and CI.
3. **From a GitHub (or Codeberg, or Forgejo) release:** the author links a repository; a webhook (or a manual
   "import release") fetches the release's zip by tag. Authors keep their existing packagers.

### 3.4 The check pipeline

Every upload runs these, in order, in a job that never runs the uploaded content:

| Check | Addons | Modules |
|---|---|---|
| Size limit (addons 20 MB, modules 10 MB, pictures and screenshots 5 MB each) | yes | yes |
| Archive safety: no absolute paths, `..`, drive letters, symlinks, hard links or alternate data streams; every file inside an addon folder; no names that differ only in case; entry count and expanded size limits (zip bombs) | yes | yes |
| Extension allowlist: `.lua`, `.xml`, `.tga`, `.png`, `.dds`, `.ttf`, `.wav` (validated mono or stereo integer PCM), `.txt`, `.md`, `.json`; anything else refuses the upload | yes | source files only (`.ex`, `.exs`, `.eex`, `.heex`, `.md`, `.json`, migrations); no `.beam`, no native code, no `@on_load`, no NIF or port |
| Manifest: `toc.xml` parses, its `Name` matches the folder, its `Version` matches `dred.json` and the release; `APIVersion` recorded. A zip may hold several addon folders (an interface pack), at most 50, each with its own `toc.xml` that is also for the main folder's `APIVersion`; the main folder is the one with `dred.json`, or else the one whose name begins all the others', and its `toc.xml` gives the release its version | yes | `use Bezgelor.Module` manifest extracted with a parser, not by compiling |
| Dependencies exist and are published | yes | yes (hex dependencies listed for review) |
| Duplicate: the same file hash as another project's release | flag | flag |
| Antivirus (ClamAV, on demand, decision 6) | yes | yes |
| Review flags: calls a reviewer should look at (addons: market, mail, trade, chat send, `ReplaceAddon` of a stock addon; modules: `damage_dealt` hook, `mint/3`, `:os`, `File`, `System`, `Port`, network calls) | listed for the reviewer | listed for the reviewer |
| Compatibility build and tests against the current Bezgelor release, in an isolated build container | no | yes, after review |

**Scanning (decision 6).** Each upload is scanned on demand (`clamscan` with the current signatures) by a small
pool of workers, two at a time by default, so memory stays bounded; the upload stays `checking`, and the author sees
its place in the queue, until the result is in. No scanner stays resident between uploads. The signature database is
refreshed daily.

**Who is reviewed by a person:** a project's first release; every release of a project whose author is new (fewer
than three approved releases); a release uploaded from a new token or address; any release with review flags of
the risky kind; every server module release (they are code an owner will run). Other addon releases from
established authors publish when the checks pass, and a moderator can still hold or withdraw them later. Holding
times are shown to the author; the queue reuses the pattern of the admin ideas and bugs pages (paged list,
statuses, audited transitions).

**Built (2026-12-17).** With `open_uploads` on, any account with 2-step verification creates projects and uploads
to its own; staff publish at once. A release is held for the queue when it is a project's first, when its author has
fewer than three approved releases, or (for an established author) from a new address. The queue (`/staff/queue`)
approves or rejects, a rejection needing a reason the author sees; a release rejected before it was published is
never public. Project owners and moderators can withdraw a published release with a public reason. Authors accept the upload terms
(`/terms`) once before their first release. Project-scoped upload tokens (shown once, kept as a hash, revocable, ten
working per project) publish through `POST /api/v1/projects/:id/releases` with the same checks and hold rule, as the account that made
them. Reports and copyright claims (3.7) are built: a report or claim form on every project, reports in the
moderators' queue closed with a kept note, and hide or list again from the project page. The extension allowlist is
enforced for every upload (staff too), with a few extensionless names such as LICENSE let through, and a file that
begins like a program (ELF, Mach-O, Windows, a shell script) is refused whatever its name. Four review flags
(marketplace, mail, trade, sends chat) are found by looking for the game API's names in the Lua (`MarketplaceLib`,
`MailSystemLib`, `TradeLib`, `ChatSystemLib.Command`; Kaihanga accepted them on 2026-12-18) and a flagged release is
held for a person. The virus scan runs a
configured command (clamscan reading the file on standard input is the intent) from a queue, as 3.4 sets out: with a
scan command configured, an upload is stored as `checking` and the request returns; a worker takes releases oldest
first, two at a time, and the release page shows its place in the queue. The result decides: a clean file is
published (or, when the hold rules apply, held for a person); a flagged one is removed as malware, the record kept
and the author told; one the scanner cannot check (the command missing, timing out or failing) is held for a person.
The queue is the database, so a restart loses nothing. Approving a held release scans its file again first: a flagged
file is removed then, and with the scanner not answering nothing is approved. Mail to authors is built (SMTP from
the standard library, STARTTLS required unless told otherwise, a verified address only): a release held, approved,
rejected, withdrawn or deleted, a report filed on a project, and (to the owners of every project whose published
release depends on that exact version) a dependency withdrawn or deleted. Deletion is built as 3.2 sets it out: an
admin, for law or malware only, typing the version to confirm; the file goes, the record stays marked deleted with
its public reason, and neither the version nor the same file is taken again. The claim form names the designated agent for copyright claims (Kaihanga, by
default with a project mailbox) from the configuration (`claims_agent`).

### 3.5 Signing

Each published release gets a **signed release record**: project, version, channel, file SHA-256, published at,
signed with DRED's Ed25519 key. The app refuses a file whose hash does not match a record it can verify. This
protects against a tampered mirror, CDN or network path. It does not protect against a compromise of the DRED
server itself (an attacker there can sign); for that, the signing key is kept out of the web application's reach
(a small signing service on the host, or a hardware token), and the release history is published so a forged
release is visible.

**Built (2026-12-17).** `dred signer serve` is the small signing service: it holds the key (mode 600 file, refused if
others can read it), answers on a unix socket only, signs well-formed records only, refuses to sign a different
file for a project version it has already signed, and logs every signature. DRED asks it when a release is
published (a held release when a moderator approves it, so the signed time is the publish time) and stores the
signature; if the service is down publishing pauses rather than going out unsigned. The key is at
`/api/v1/key`, and a release's signature in its `signed` field. What the service cannot do is tell a real release
from one a compromised web process asks it to sign: the log is what an operator compares with the catalogue.

How the keys are made, kept and replaced is planned in [SIGNING.md](SIGNING.md) (proposed, not yet carried out).

### 3.6 Catalogue features

Search (name, summary, author, category), filters (kind, category, author, API version, channel), sort (updated, downloads,
newest, name, author, and best match for a search), project page (description, screenshots, versions with changelogs, dependencies and dependents, licence,
a box about its author with their most downloaded other projects: the credited author when one is named, as whoever
lists a project need not have made it, otherwise its owners;
links, owners, compatibility badge for modules; an **Install** button that opens an addon in the desktop app, 6.5,
shown once this DRED offers the app, 6.3), author page, "works with this server" for addons that talk to the
server (the Field Kit's `bezgelor` field), and an **open read API** (JSON, no key, cached): projects, releases,
files, signed records, fingerprints. Rate-limited per address, never per key.

The landing page opens with a low gallery (the most downloaded projects that have a screenshot), then two shelves of
cards, recently updated and most downloaded, each leading to the full list. There are no paid places.

### 3.7 Reports and takedowns

* **Report** button on every project and release (malware, stolen work, broken, abuse); reports land in the
  moderation queue.
* **Upload terms** (accepted when publishing): the author has the right to publish, grants DRED a licence to host
  and distribute under the project's licence, and that nothing in it is extracted from the game client.
* **Takedowns:** a copyright claim form and a designated agent (for the United States, a DMCA agent registered with
  the Copyright Office, a small fee); counter-notice handled as the law sets out. Forks allowed by an open licence
  are not takedowns.
* **Old WildStar addons** (decision 2, settled): an "Archive" category. A project whose licence allows
  redistribution (an open licence on its page or in its files) is mirrored, with its author, licence and original
  page credited and removal on request; a project without such a licence (none, or All Rights Reserved) is listed
  as a link to its original page and not copied. Its author can claim the listing and publish it properly.

### 3.8 Storage and delivery

Files are written once under a content-addressed path (`<sha256>.zip`) on the server's disk (a configured
data directory), backed up with the database, and served by the front web server with long cache headers and
`X-Checksum-Sha256`, as `/downloads/field-kit.zip` is today. The whole WildStar catalogue would fit in a
few gigabytes. Object storage (S3-compatible) can replace the disk later behind the same paths.

---

## 4. The Field Kit, first listing

*This section is Bezgelor's own integration, not part of DRED itself (decision 11).*

The Field Kit (`addons/BezgelorFieldKit/`, version 1.1.14, API version 16) is built into a zip by the portal today
(`BezgelorPortal.FieldKit`, served at `/downloads/field-kit.zip` with its SHA-256) and installed by hand
(`docs/players/field-kit.md`). With DRED: each release is published to DRED as well (a release step, signed record
and all), `/downloads/field-kit.zip` keeps working, and players with the app get updates without unzipping
anything. Its existing "needs an update" signal from the server (`Link.lua` hello) can point at the DRED page.

---

## 5. Security model

| Threat | What stops it |
|---|---|
| A hostile UI addon | Game Lua cannot touch files, processes or the network; it can do what a player can (trade, mail, market, chat). Review flags for those calls, reports, withdrawal, and the server's own validation (an addon cannot do what the server refuses a player) |
| A hostile server module | Never runs from DRED; every module release is reviewed by a person and built in isolation; the owner reads and builds it; the modules design's rule that code is never uploaded to a running server |
| A stolen author account or token | 2-step verification to publish; tokens scoped to one project; new token or address holds the release for review; mail to every owner on every release; one-click withdraw |
| A tampered download (mirror, network) | Signed release records, verified by the app before extraction, failing closed |
| A malicious archive (path traversal, zip bomb) | Archive checks at upload and again in the app |
| A compromised DRED server | Signing key outside the web application; published release history; backups; the app pins DRED's public key |
| A hostile or hijacked app update | Code-signed app, signed update feed, verification failing closed, never over plain HTTP |
| A hostile or hijacked native client mod (section 1.4) | Source required; DRED signs tagged source builds or reviewed upstream component packages, authors never upload binaries; a person reviews every release diff; explicit consent to install; declared file list; fast withdrawal. Native code has the player's full rights, so this is the class with the most to lose |

**The forge stays on its own origin** (Kaihanga, 2026-12-17): git.dred.bezgelor.com, never a path or port under
dred.bezgelor.com. Repository content (READMEs, rendered files, attachments, issue text) is written by authors, and on
a separate host it can never read or ride DRED's sign-in cookies or post to DRED as a signed-in user; SSH clones use
port 22 on that name. A self-hosted DRED follows the same pattern: the forge at `git.<DRED's host>`, with no cookie
set for the parent domain.

A separate host cannot read DRED's cookies, but as a subdomain it could still set cookies for DRED's host (cookie
tossing: a planted session, or a planted CSRF token). So every DRED cookie (session, CSRF, sign-in state) carries the
`__Host-` prefix over https: Secure, `Path=/`, no `Domain`, which browsers refuse to let any other host set or
overwrite, and DRED reads only the prefixed names. A local trial over plain http (an http `base_url`) keeps the bare
names, which browsers would not store with the prefix.

What the WildStar client's Lua sandbox allows was read only in part (no file, process or socket access is known
from Carbine's API and the community's documentation); **to confirm against the client before phase 1 opens to
third-party authors.**

---

## 6. The DRED app (phase 2)

### 6.1 What it does

* **Finds the addon folder:** `%APPDATA%\NCSOFT\WildStar\Addons` on Windows; inside the Proton prefix on Linux and
  Steam Deck (`<steamapps>/compatdata/<appid>/pfx/drive_c/users/steamuser/AppData/Roaming/NCSOFT/WildStar/Addons`,
  and the prefix `bezgelor-linux.sh` creates); the prefix `bezgelor-macos.sh` creates and the Wine or CrossOver bottle on macOS; or a folder the player picks.
* **Adopts what is there:** hashes each installed addon's files and matches them against DRED's fingerprints
  (SHA-256 per file, combined per folder), so addons installed by hand become managed.
  Built on the server (2026-12-18): every addon release lists its files (path under the addons folder such as
  `BezgelorFieldKit/toc.xml`, SHA-256, size) in its API record, with `folder_sha256`, the SHA-256 of one line per
  file, `path<TAB>sha256<LF>`, sorted by path (folders are not files; paths keep their case). Releases stored before
  this are fingerprinted at start. A release with several addon folders has one fingerprint over them all, so a
  hand-installed copy of it cannot be recognised automatically. When a player installs an addon that would replace
  unmanaged folders, DRED lists the folders and asks first. Approval covers that game copy, release and set of
  folders only. DRED backs up the original folders and matching saved settings under the usual backup limit.
  Restoring the original returns it to unmanaged status. Automatic updates never take over folders.
  `POST /api/v1/fingerprints` with `{"folders": [...]}` (at most 500) answers which
  published releases of public projects have those fingerprints; nothing about the asker is kept.
* **Installs, updates, removes**, per addon: channel choice (release, beta, alpha), required dependencies installed
  with it, incompatible ones refused, "update all", and a backup of the addon folder (and its saved settings) before
  each update, with one-click rollback. The client keeps saved settings beside the addons folder, in
  `AddonSaveData/<account>/` and `AddonSaveData/<account>/<realm>/<character>/`, as `<Addon>_<number>_<Level>.xml`
  (seen in a real install, 2026-12-19, for the account and character levels). An update copies the addon's own and
  leaves them in place; a rollback puts the copies back over the current ones. Removing an addon leaves them.
  A player can also install any published version from the addon's page. An addon rolled back, or put at a version
  older than its channel's newest, is **kept there**: "update all" passes it over until the player asks for updates
  again. The channel can be changed at any time. That changes no file: an addon newer than its new channel's newest
  stays as it is until a newer release passes it. Neither a rollback nor another addon's requirement changes it.
* **Shows** what changed (beside a waiting update, the changelog of every release it brings, newest first), what is out of date for the client's API version (read from each folder's
  `toc.xml`, for addons the app does not manage too), and what the server says about addons that talk to it.

### 6.2 How it is built (decision 3, settled)

**Tauri 2** (Rust core, web UI). The core does every file operation; the UI reuses DRED's styles. Its updater
verifies Ed25519 signatures on updates and cannot be configured to skip that check. Checked 2026-12-17: Tauri 2 has
been stable since 2024 (v3 is in alpha and is not used). Wails was weighed because the server is Go: v3.0.0 only
shipped on 2026-10-26, it has a much smaller user base, and we could not confirm a built-in signed updater, which
would mean writing the part of the product an attacker most wants. Reopen the choice if Wails gains a signed
updater with an audit. The app speaks only HTTP to the server, so a Go server and a Rust app cost nothing extra.

**WS Launcher (Kaihanga, 2026-12-18).** A community launcher, ws-launcher (AGPL-3.0-only, Rust, egui), launches the
client well on Windows and through Proton on Linux. The app reuses it as a library under its Tauri UI, not as a
fork of the whole program, and keeps decision 8: none of its client download (the CDN mirror and installer) is
used. Checked 2026-12-18 against its first public commit: the crate meant for reuse, `wslauncher-core`, holds the
config, archive reader, layout and the CDN download, and says it has no process code; the launching itself (the
command line, the Windows start, the Proton manager and its play path, about 5,500 lines) is in the program's own
crate. So the launching code goes into the shared crate upstream, offered to its author, before phase 2b depends
on it; copying it into the app with credit is the fallback. Its code is reviewed like any dependency the app ships
(it was one squashed commit, untested on real Windows). None of it is in DRED yet. DRED's own code is BSD-3-Clause
(Kaihanga, 2026-12-19) and may be used inside an AGPL-3.0 work, so it stays so; an app that ships WS Launcher's code
is, as a whole, under the AGPL-3.0, unless its author offers it under another licence too. Changes Kaihanga makes for
WS Launcher may be dual-licensed or relicensed as its author needs.

### 6.3 Rules the app keeps

* Writes only inside the addon folder it was given (and its own data folder), and, on a rollback, the addon's own
  files in `AddonSaveData` beside it; never needs administrator rights;
  never runs anything it downloads; no install scripts. The one exception (decision 9): a native
  mod's declared files, written into the client folder after the player's consent (section 1.4). The app itself
  still never runs them; the game loads them.
* Verifies the signed release record and the file hash before extracting; re-checks archive safety itself.
* Updates itself only with files signed by its own update key, which is not a release key (docs/SIGNING.md), and
  code-signed on Windows and macOS (decision 5: certificates bought before the first public release), failing closed.
  The signature covers the version, so an old file cannot be offered as a new one. DRED 0.1.0 checks `/app/latest.json` on
  dred.bezgelor.com. Leave that endpoint empty after the key change in 0.1.2. Players on 0.1.0 and 0.1.1
  need one manual download from `/get`. From 0.1.1 Praeco checks stable releases of `Bezgelor/dred` on GitHub. The app asks before
  it installs and waits for any addon change to finish. The website's header always offers "Get the app", a page
  with the installers the feed names, the visitor's system first. Before the first feed it offers the newest installers
  in the folder, and with none it says the app is not ready. On Linux only the AppImage updates itself: a package
  belongs to the system.
* Sends nothing about the player beyond the download request (no account needed to download; signing in only to
  follow projects or publish).

### 6.4 One app: launcher, client set-up, addon manager (decision 4)

Settled: one app, built later in phase 2. Today players get three separate things: a Windows launcher script
(`tools/Bezgelor Launcher.bat`, `/downloads/bezgelor-launcher.bat`: starts the client with `/auth` and `/patcher`
pointing at Bezgelor and fixes the patch index's file times), a Linux installer (`/downloads/bezgelor-linux.sh`:
Proton-GE through umu-launcher, finds the client, makes the prefix) and the Field Kit zip. The app replaces all three:

* **Launch:** start the client against the chosen realm with the right arguments, after the patch-index fix; on
  Linux and Steam Deck through Proton, as the installer does today.
* **Client set-up:** find the player's copy, check it against the file list and hashes of a known-good install,
  report what is missing or changed, repair the patch index. It does not download the client (decision 8).
* **Addons:** everything in 6.1.
* **News:** the realm's status and login notices, and release notes, from the portal's API. Launching, client
  set-up and news are the app's **Bezgelor profile** (decision 11): the app ships with it, and a profile is a small
  signed configuration (the game, the server's addresses, the file list of a known-good client, the news source), so
  the same app can serve another game or server and works as a plain addon manager with no profile.

### 6.5 Look and feel

Static mocks of four screens are in `docs/mocks/` (open the HTML files in a browser): `installed.html`,
`browse.html`, `project.html` and `native-mod-consent.html`. They use sample data and are a direction, not final
design. The structure follows the CurseForge app (checked 2026-12-17 from its help pages and store screenshots); the
styling is DRED's own.

* **Structure (from CurseForge, whose app most players know; Kaihanga's screenshots, 2026-12-19):** a narrow icon rail
  (addons, enabled plugin entries, then activity and settings at the bottom); on top a search field, which searches Browse, over the tabs **My
  Addons**, **Discover** and **Browse**. My Addons and Browse are tables with a name, one action, and facts in columns.
  Less common actions are in a "⋮" menu. An addon's page has a head with its facts and main button, then Overview,
  Gallery (when there are screenshots), Changelog and Versions. Back appears on the project page.
  For unmanaged addons the menu opens the folder or, after confirmation, moves it to a backup beside Addons.
  Activity shows where to find the backup. DRED plugins share the catalogue and installed list (1.5).
  Left out: stars, groups and sync, which need accounts in the app or something new on the server, and comments: an
  addon's page sends players to its Discord instead (Kaihanga, 2026-12-19).
  A website "Install" button opens the app through a `dred://install/<project id>` link. The link only shows that
  addon's page, in the running app if there is one (a second start hands it over and exits); installing stays a click.
  A link whose id is not a project id is ignored. A player who has not chosen an addons folder does that first. The
  app registers the scheme for the player each time it starts, as an AppImage has no installer to do it. Web addresses on an addon's page open in the
  system browser, https and http only.
* **First launch** (Kaihanga, 2026-12-21) welcomes the player, asks for the Addons folder and optional client
  folder, offers the update interval and automatic installation choices, then points to Settings for more.
  A link from the website waits until setup is finished.
* **Activity** shows the 40 most recent entries with the local date and time on the left, newest first.
  **Export log** saves the last 24 hours across launches as a text file with UTC timestamps, including automatic
  failures. Players choose where to save it and can review any local paths before sharing it. The footer shows
  the connection, server and app version only.
* **Failures** of actions the player starts also appear in a dialog with an OK button. If WildStar has a native
  mod open, the dialog asks the player to close the game and try again. Automatic updates log failures quietly
  and check again at the next refresh. DRED does not queue the update or watch for the game to close.
* **Discover** opens for players with nothing installed. Everyone else starts at My Addons. Its banner shows
  popular projects the player does not have. Below it are recently updated and most downloaded projects, each
  with "View all", and their categories. Discover and the default Browse filter include published addons for the
  client's API and native mods for the client build. There are no paid places. Staff picks come later.
  An addon without a picture (3.2) shows its first letter.
* **What DRED adds:** a trust marker on every row and version (signed, reviewed by a person, runs outside the sandbox,
  unmanaged), an update badge on the rail, a "Made for my game version" filter on by default, dependencies
  installed with the addon, a visible signature, backup and write sequence during updates, and roll back.
* **Identity:** DRED is the Chua research arm of the Dominion in the game's lore, so the look is industrial and
  workshop-like, not decorative: gunmetal and steel greys, one safety-orange accent for the primary action and the
  active tab, a hazard-stripe edge under the title bar, riveted square cards, condensed capital headings, and one set
  of square-cap line icons. No brass, no serif, no game art, no ads. The exception is the logo (Kaihanga's, 2026-12-19),
  red and brass: at the top left of the app it hangs out of the title bar, over what is below it, leaning 10 degrees to the left, on
  the website too. It is still until the mouse is over it; then its gears turn, its smoke drifts and its flask glows.
  Bezgelor's own logo, inside the title bar at the top right of both, links to the Bezgelor site. It is grey and dim until
  the mouse is over it; then it takes its colours, its gear turns, its smoke drifts and its flask bubbles.
* **Settings** (Kaihanga, 2026-12-19, after CurseForge's, for one game): the folders; how often to check for updates
  (every hour, 6 hours, day, or only at the start); installing updates automatically, off at first, with a switch of
  its own for native mods (one that adds a file still asks); the channel new installs take; how many earlier versions
  to keep (1 to 10); and whether removing an addon deletes its saved settings. All of it works only while the app is open.
* **Minimize to tray** is off by default. When enabled, minimizing leaves the app running and checking for
  updates. The tray menu offers Show DRED and Quit. Opening DRED again or following an install link brings the
  window back. Closing the window still quits.
* **The website's landing page** opens with Featured (Kaihanga, 2026-12-19): the most downloaded projects that have a
  picture, one at a time in front with its neighbours dimmed behind it. It moves on every 6 seconds, waits under the
  mouse, has a stop button, and stays still for those who ask their system for less motion.
* **The website's header** shows the signed-in person's avatar in place of "Sign in": the first letter of their
  name until Bezgelor accounts have pictures to send.
* **Native mods** (decision 9) get a consent screen: a plain statement that the mod runs outside the game's sandbox,
  how it was built (source, tag, commit, signature), that a person read it, the exact files it places, a note that
  originals are backed up, and an unticked box that must be ticked before Install is enabled. An update that changes
  the file list asks again.
* **Not decided:** a light theme, the final icon art, the app's name in the title bar, and keyboard and screen reader
  behaviour (to be specified with phase 2a).

---

## 7. The forge (with phase 1b, decision 10)

**git.dred.bezgelor.com**, a Forgejo instance, signed in with DRED (Bezgelor) accounts, on its own hostname so
authors' repository content never shares an origin with DRED's sign-in (section 5; Kaihanga, 2026-12-17). It is where an author can keep a
project's source, issues and CI, and where DRED's own build jobs run.

* **Repositories are created with a DRED project**, not by open sign-up: a new project (or an approved request)
  gets its repository; personal scratch repositories are not offered. That is the main spam control.
* **The release path runs through it:** a signed tag on the project's default branch starts the forge's CI, which
  builds the release in an isolated runner with a pinned toolchain (addon zip, module source tarball, or a native
  mod's binary, section 1.4), records the source hash and build log, and hands the result to DRED's signing step
  (3.5) and, for native mods, to the review queue. Authors never upload built files.
* For addons built on DRED’s forge, DRED saves the first available notes when the build finishes.
  It checks the published release description for the tag, then the signed tag message, then the matching
  version section (for example, `## [1.2.3] - 2027-01-01`) in `CHANGELOG.md` at the built commit.
  If the tag moved, only the file is considered. If an author uploads a ZIP manually or through the API for a
  forge-hosted addon, their own notes win. With an empty changelog, DRED checks the listed project’s tag
  (`v1.2.3` or `1.2.3`) and uses forge notes only if all uploaded files match that commit. The final fallback
  is the matching section of `CHANGELOG.md` in the ZIP’s main addon folder.
* **Outside forges stay first-class** (the linked mode of section 7.1): a project on GitHub, Codeberg or another Forgejo is mirrored read-only into
  git.dred.bezgelor.com by tag, and the same CI builds it. Staff can also import pinned upstream components under section 1.4. Release zips imported from GitHub (3.3) remain for UI addons only.
* **Runners:** isolated, ephemeral, no network after fetching declared dependencies, no secrets; the signing key
  never reaches a runner (3.5). Windows builds for native mods cross-compile on Linux with a pinned toolchain (the
  `meson-mingw64` recipe, 1.4.2; runners labelled `forge.native_label`, default `dred-native`). The runners themselves (rootless
  Podman on the forge's host, and the native toolchain image) wait until the app runs (Kaihanga, 2026-12-18); until
  then the build path is tested with the job played by the test run.
* **Native mods build on GitHub Actions** (Kaihanga, 2026-12-27; on CircleCI before that). For mirrored native mods,
  DRED dispatches the job on main and records the workflow run ID. The job presents a GitHub
  OIDC identity to DRED. After checking its signature, validity, repository, workflow, branch and run,
  DRED issues a credential for that build alone. No credential travels as a workflow input.
  The job fetches tagged source and sends the result back. The mod runs in a container without
  network access or credentials. The toolchain base and package date are pinned. GitHub is trusted
  to build the binary. The signing key stays off the runner and every native release requires human review.
* **Operations:** 2-step verification as for DRED; daily backups on the same schedule as DRED's (on the shared instance, encrypted, to another machine: HOSTING.md);
  rate limits and the moderation queue for issues and comments; abandoned repositories archived, never deleted.

### 7.1 Linked and forge projects (decision 13)

Every project is one of two kinds of host. DRED drives the forge through Forgejo's API and webhooks (repositories,
releases, issues, Actions), and reads an outside forge the same way as far as that forge's API allows; DRED does
not rebuild an issue tracker or CI of its own.

| | Linked (GitHub or another outside forge) | On the forge (git.dred.bezgelor.com) |
|---|---|---|
| Source, issues, CI | stay where the author has them | in the project's forge repository, created with the DRED project |
| Releases | a release or tag there becomes a DRED release (webhook, or "import release"); UI addons may bring the release zip (3.3) | a signed tag starts a build DRED manages; the result is signed and published |
| Builds DRED runs | only where the class requires one: native mods (1.4) and server modules (1.2) are mirrored read-only by tag and built on the forge's runners | every release |
| Issues on the DRED page | a link to the tracker, with the open count where its API gives one | the open count and the newest issues; "Report a problem" files one |
| Announcements | DRED's release announcement (for example the Bezgelor Discord bot) | the same |

A linked project can move to the forge later (its history imported by Forgejo's migration), keeping its DRED id,
releases and download counts.

---

## 8. Phases and build order

1. **Phase 1a, catalogue:** the Go service, its schemas, OIDC sign-in (with the Bezgelor provider endpoint in the portal),
   project and release pages, search, the read API, the Field Kit as first listing, upload by web form for staff only.
2. **Phase 1b, open uploads:** upload terms, the check pipeline, the moderation queue, tokens and the upload API,
   GitHub release import, signed records, reports and takedowns.
3. **Phase 1c, server modules:** manifest extraction, the compatibility build job, `mix bezgelor.module.add`
   (with the modules work).
4. **Phase 2a, the app:** folder discovery, adoption, install, update, remove, channels, dependencies, backups,
   signed updates; Windows first, then Linux and Steam Deck, then macOS.
5. **Phase 2b:** the app as launcher and client set-up (decision 4); the scripts it replaces stay downloadable
   for a release.
6. **The forge (decision 10)** is built with phase 1b: Forgejo at git.dred.bezgelor.com, DRED sign-in, project
   repositories, the tag-to-release CI and runners, mirrors of outside repositories. Phase 1b's uploads become
   builds from source wherever the project has source.

Native client mods (section 1.4, decision 9): the DRED build job, signing and the native-mod review were built with
phase 1b. The app's install, consent and uninstall came forward (Kaihanga,
2026-12-19, for a first tester). Mirrored native builds now start automatically when a dispatcher is
configured. The DRED host holds the GitHub credential used for dispatch.

Later, after phase 2 and not yet specified: the app helping a player run their own Bezgelor server for testing and
development (with server modules from DRED, section 1.2), so that improving the server is as easy to start as
installing an addon. To be scoped with the modules work.

---

## 9. What is not measured or checked

* The WildStar client's Lua sandbox limits (section 5).
* How many people would publish: the WildStar section of CurseForge shows past interest, not present.
* How long an on-demand scan takes on the server (it loads the signatures each time), and so the right pool size.
* Code-signing costs are typical prices, not quotes.

---

## 10. Settled elsewhere that this spec follows

* Server modules are installed from source as a build step; code is never uploaded to a running server (modules
  design, section 4).
* The player portal lists a realm's active modules and links to their DRED pages (modules design, 3.9). This is
  the portal reading DRED's open read API, so it also works against a self-hosted DRED.

---

## 11. Sources

CurseForge: [REST API](https://docs.curseforge.com/rest-api/), [moderation](https://docs.curseforge.com/docs/capabilities/moderation/overview),
[Fractureiser incident report](https://blog.curseforge.com/safeguarding-our-community-curseforge-fighting-malware-incident-report/),
[WildStar section](https://www.curseforge.com/wildstar/search). The 2021-22 API changes:
[MMO-Champion](https://www.mmo-champion.com/content/10197-Ajour-and-CurseBreaker-Addon-Managers-No-Longer-Maintained),
[Wowhead](https://www.wowhead.com/news/the-end-of-ajour-overwolf-announces-new-api-roadmap-to-restrict-third-party-324892),
[official API launch](https://www.mmo-champion.com/content/10587-CurseForge-Official-API-Standalone-Client-Now-Live).
Hosted repositories and the packager: [WoWInterface thread](https://wowinterface.com/forums/archive/index.php/t-58439.html),
[BigWigs packager](https://github.com/BigWigsMods/packager). Others: [WowUp](https://github.com/WowUp/WowUp),
[Wago docs](https://docs.wago.io), [Thunderstore packages](https://wiki.thunderstore.io/mods/creating-a-package),
[Downfall](https://www.bleepingcomputer.com/news/security/game-mod-on-steam-breached-to-push-password-stealing-malware/),
[Zip Slip](https://security.snyk.io/research/zip-slip-vulnerability),
[electron-updater signature bypass](https://blog.doyensec.com/2020/02/24/electron-updater-update-signature-bypass.html),
[WildStar addon loading](https://addonstudio.org/wiki/WildStar:AddOn_loading_process).

Bezgelor: `docs/research/2026-10-22-addon-channel.md` (the client's addon loader, API version 16, `Addons.xml`),
`addons/BezgelorFieldKit/`, `apps/bezgelor_portal/lib/bezgelor_portal/field_kit.ex`,
`apps/bezgelor_portal/lib/bezgelor_portal_web/controllers/download_controller.ex`, `docs/players/field-kit.md`,
`apps/bezgelor_db/lib/bezgelor_db/authorization/registry.ex`, `apps/bezgelor_db/lib/bezgelor_db/two_factor.ex`,
`deploy/caddy-site.tmpl`, `apps/bezgelor_portal/lib/bezgelor_portal/notifier.ex`, `CONTENT.md`, `LICENSE`.
