# DRED server reference

[Local setup](#try-it-locally) · [Configuration](#configuration) · [Publishing](#open-uploads-the-review-queue-and-the-upload-api) · [GitHub](#linked-github-projects) · [Read API](#read-api) · [Code layout](#layout)

Run the commands below from the repository root. For production, see the [hosting guide](HOSTING.md).

## Build and test

The Go server builds without cgo. Use Go 1.26 or newer and Make.

```sh
make lint    # gofmt check + go vet
make test    # all tests
make build   # bin/dred and bin/oidcstub
make e2e     # the real binaries and a real forge, end to end
```

`make e2e` starts Forgejo alongside DRED. [The fetch script](../scripts/forgejo-fetch.sh) downloads
Forgejo once and verifies its SHA-256. Set `FORGEJO` to use an existing binary.

The PostgreSQL store's tests skip unless `DRED_TEST_POSTGRES` names a database where they may create and drop
schemas, for example `DRED_TEST_POSTGRES=postgres://postgres:postgres@127.0.0.1:5432/postgres make test`.

## Try it locally

After `make build`, start the OpenID Connect stub and DRED in separate terminals.
The stub lets anyone sign in as a test user. Keep it on localhost.

```sh
make stub  # Terminal 1
make run   # Terminal 2
```

To add a sample listing, run this in a third terminal.

```sh
bin/dred seed-fieldkit -config dred.example.json
```

Open [the local site](http://localhost:8080) and choose **Sign in** → **Bezgelor (local stub)**.
The [example configuration](../dred.example.json) makes **Kaihanga (1001)** an administrator.
Use **Test Player (1002)** to see the catalogue without staff permissions.

Staff pages first ask you to turn on two-step verification. Add the key to an authenticator app,
or run `bin/oidcstub -totp KEY` to print a code for a local test account.

To try a password account with moderator permissions, run the following commands.

```sh
bin/dred user add-local -config dred.example.json kaihanga   # Enter at least 12 characters
bin/dred role grant -config dred.example.json local:kaihanga dred.moderate
```

## Configuration

Settings come from a JSON file (`-config FILE` or `$DRED_CONFIG`), and environment variables override them. Keep
secrets in the environment.

| Setting | Environment | Default | Meaning |
|---|---|---|---|
| `listen` | `DRED_LISTEN` | `127.0.0.1:8080` | Listen address |
| `base_url` | `DRED_BASE_URL` | `http://localhost:8080` | Public origin. Redirect URIs use it, and an `https` origin makes cookies Secure |
| `data_dir` | `DRED_DATA_DIR` | `data` | Holds `dred.db`, `files/` and, for the desktop app's installers and updates, `app/` |
| `database` | `DRED_DATABASE` | `<data_dir>/dred.db` | SQLite file |
| `postgres` | `DRED_POSTGRES` | none | Set a PostgreSQL URL to use PostgreSQL instead of SQLite. Keep it in the environment, since it may hold a password |
| `site_name` | `DRED_SITE_NAME` | `DRED` | Name shown on pages |
| `providers` | `DRED_PROVIDER_<NAME>_CLIENT_ID`, `_CLIENT_SECRET`, `_ISSUER` | none | Sign-in providers, see below |
| `local_passwords` | `DRED_LOCAL_PASSWORDS` | `false` | Allow local password accounts |
| `open_uploads` | `DRED_OPEN_UPLOADS` | `false` | Enable publishing for accounts with two-step verification. New authors’ releases go to moderation. Only staff can publish when disabled. |
| `claims_agent.name`, `claims_agent.email` | `DRED_CLAIMS_AGENT`, `DRED_CLAIMS_EMAIL` | none | The designated agent for copyright claims, shown on the claim form. Set both fields or neither. |
| `admins` | `DRED_ADMINS` (comma separated) | none | `provider:subject` accounts that receive `dred.admin` when they sign in |
| `bezgelor.enabled` | `DRED_BEZGELOR` | `false` | Bezgelor-only features: server modules and the `bezgelor` version field |
| `trust_proxy` | `DRED_TRUST_PROXY` | `false` | Read the client address from `X-Forwarded-For`, as set by the front proxy |
| `rate_per_minute` | `DRED_RATE_PER_MINUTE` | `120` | Per-address limit for the API and downloads |
| `mail.smtp`, `mail.from` | `DRED_SMTP`, `DRED_MAIL_FROM` | empty | An SMTP server (`host:port`) and the sender address. DRED emails authors when a release is held, approved, rejected or withdrawn and when a report is filed on their project. Also `mail.username`, `mail.password`, `mail.tls` (`starttls` by default, `implicit`, or `none` for a local trial). Environment variables include `DRED_SMTP_USER`, `DRED_SMTP_PASSWORD`, `DRED_SMTP_TLS`. Only verified addresses receive mail. |
| `scan_command` | `DRED_SCAN_COMMAND` | empty | The antivirus command, which receives the file on standard input (`clamscan --no-summary -`). Exit code 0 means clean and 1 means infected. Two run at a time. A file it flags is refused, and one it cannot check waits for a moderator |
| `signer_socket` | `DRED_SIGNER_SOCKET` | empty | Unix socket of the signing service. When set, every release needs a signed record and publishing stops if the service is down. |
| `max_upload_mb` | `DRED_MAX_UPLOAD_MB` | `20` | Largest upload |
| `github.api` | `DRED_GITHUB_API` | `https://api.github.com` | Where linked GitHub repositories are read |
| `github.token` | `DRED_GITHUB_TOKEN` | none | Optional read-only token, for GitHub's higher rate limit |
| `announce.moderation_webhook` | `DRED_MODERATION_WEBHOOK` | none | Discord webhook for a private staff channel. Keep the URL in the service environment. |
| `announce.discord_webhook` | `DRED_DISCORD_WEBHOOK` | none | Discord webhook for announcements of public releases |

### Sign-in providers

This example configures two entries in the `providers` array.

```json
[
  {"name": "bezgelor", "label": "Bezgelor", "type": "oidc", "issuer": "https://portal.example.org", "client_id": "dred"},
  {"name": "github", "label": "GitHub", "type": "github", "client_id": "..."}
]
```

Register `<base_url>/auth/<name>/callback` as the redirect URI with each provider. For OIDC, DRED reads the
provider's discovery document and requires its `issuer` to match the configured one. It uses the authorisation
code flow with PKCE (S256) and checks the ID token's signature (RS256), issuer, audience (and `azp`), expiry and nonce.
The client id and secret go to the token endpoint in HTTP Basic. The token must say `"email_verified": true`, or nobody
is signed in and no account is made or linked, so the provider has to support the `email` scope. `scopes` sets what DRED
asks for. The default is `openid profile email`.

For GitHub, register an OAuth app with the site’s base URL and the callback above. For a provider named
`github`, set `DRED_PROVIDER_GITHUB_CLIENT_ID` and `DRED_PROVIDER_GITHUB_CLIENT_SECRET` on the server.
DRED requests no additional scopes and uses the numeric GitHub ID. New users choose a public DRED name.

A provider's `name` stands for its issuer in every account. Never point a name at another issuer: give the new one a
name of its own.

### PostgreSQL

DRED needs a database and a login role of its own, and never shares either with another program. Run these statements as a PostgreSQL superuser.

```sql
CREATE ROLE dred LOGIN PASSWORD '...';
CREATE DATABASE dred OWNER dred;
REVOKE ALL ON DATABASE dred FROM PUBLIC;
```

Then set `DRED_POSTGRES=postgres://dred:...@127.0.0.1:5432/dred` and run `dred migrate`. On the same machine,
`postgres:///dred?host=/run/postgresql` uses the local socket and needs no password when DRED's system account has the
role's name. Migrations run in a
transaction under an advisory lock, so two servers starting together take turns.

### Accounts and roles

An account is keyed on provider plus subject. Email is recorded, and follows the
provider at each sign-in, but is never used to find or merge accounts. To add a sign-in method,
sign in to your existing DRED account, choose **Link** on the account page and authenticate with the
other provider. If you previously stopped at **Choose your name**, this retires the empty signup and
ends its sessions. Your original account keeps its projects, roles and two-step verification.
Completed accounts stay separate.

The available roles are `dred.publish`, `dred.unlimited_drafts`, `dred.moderate` and `dred.admin`. When uploads are closed,
only moderators and administrators can create projects and publish releases.

Staff need 2-step verification (TOTP, `/account/2fa`) for every staff page: creating projects, uploading and the
audit log. Any account can turn it on. After that, each sign-in stops after the provider and asks for a code from
the authenticator app, or for one of the ten recovery codes shown when it was turned on. Each recovery code works
once, and a code is never accepted twice.

The audit log (`/staff/audit`) records sign-in attempts, two-step verification events, account creation,
role changes, project creation and releases.

### Open uploads, the review queue and the upload API

The **Queue** badge counts releases waiting for staff review. Every native build that becomes a release needs a
moderator's approval. With `DRED_MODERATION_WEBHOOK` configured, DRED checks the queue once a minute and at
startup. It sends the project, version, reason, review link and available source comparison to a private Discord
channel. After a moderator approves a release, DRED posts the project, version and release link to the same
channel. Automatic publication and rejection do not send approval notices. Failed builds and six-hour timeouts
also trigger an alert. While releases are waiting, staff get one
daily reminder. DRED records successful posts in the database and retries failed requests on the next check.
Use a separate channel and webhook for public announcements. Keep both webhook URLs private.

With `open_uploads` on, any account with 2-step verification can create projects and upload to its own.
For ordinary addon uploads, staff bypass the author history checks. Everyone else is held for the moderators (`/staff/queue`) when the release is a project's first, when the
author has fewer than three approved releases, or when an established author uploads from a new address. A
moderator approves it or rejects it with a reason the author sees, and can later withdraw a published release with
a public reason. Authors accept the upload terms (`/terms`) once.

A project's **Upload tokens** page makes tokens for scripts and CI. A token is for one project, is shown once and
revocable, and publishes as the account that made it, under the usual review rules. This example uploads a ZIP.

    curl -H "Authorization: Bearer $DRED_TOKEN" -F file=@MyAddon-1.2.0.zip \
         https://dred.example/api/v1/projects/my-addon/releases

The JSON response gives the release’s `version` and `state` (`checking`, `held` or `published`). A raw zip
body works too, with `channel`, `version` and `changelog` in the query string.

A project's owners (and staff) change its name, credit, texts, links, categories and state from its **Edit** page.
The ID and kind never change. Authors can own up to ten projects awaiting first publication.
Each first publication frees one slot, even if the project is later archived or hidden.
There is no limit on approved projects. Administrators can choose **Lift project limit** on
an author's profile and later restore it. Both actions require a reason for the audit log.
This grants or revokes only `dred.unlimited_drafts`. Review and two-step verification still apply.
Staff remain exempt. New projects
from these authors are visible only to owners and staff until a moderator approves the first release.
Further submissions still need that review if earlier ones are pending or rejected. Once approved, the
project is listed automatically and owners can list, draft or archive it. Only moderators can hide a project
or restore a hidden one.

### Archive or restore an addon

On a listed addon, owners and staff can open **Edit**, enter an optional public reason (up to 500 characters)
and choose **Archive addon**. The project and version pages stay public. Browse hides archived addons unless
you choose **Include archived addons**. Direct downloads and new releases stop, including uploads by token,
GitHub imports and builds from tags. The source repository on DRED becomes read-only. External repositories
are unchanged. DRED leaves installed copies alone and sends no player notification.

Use **Edit → Restore addon** to allow changes to the hosted source and offer the published versions again.
Withdrawn versions stay withdrawn. If DRED cannot confirm a change on the forge, it leaves the listing as
it was and reports the error. The archive reason can be edited while the addon is archived.

### Admin actions

An admin (`dred.admin`) can ban an account from its author page (`/u/<number>`), with a reason for the audit log.
A banned account is signed out everywhere, cannot sign in, and its tokens and webhooks stop publishing. Only admins
can see its page and lift the ban. An admin cannot ban themselves or another admin. From a project's
page an admin adds or removes owners by account number (a project keeps at least one).
Administrators can delete a release file for legal reasons or malware. DRED keeps the version and the reason for removal. Moderators can withdraw a release with a reason.

### Reports, claims and hiding

Every project and release page has **Report a problem** (harmful, stolen work, broken, abuse, other), and the
project page has a **Copyright claim** form that takes the claimant's name and email, what is claimed, the two
statements and a typed signature. Anyone can send either form. DRED limits how many reports each
address can submit in a few minutes. They land under the review queue (`/staff/queue#reports`), where a moderator closes each with a note that
is kept. Only moderators see a claimant's name and email. A moderator can hide a project, and list it again, from
its page, with a reason that goes to the audit log. Nothing is taken down automatically.

### Signed release records

Each published release can carry an Ed25519 signature over its record (project, version, channel, file SHA-256 and
publish time), so the app can refuse a file a mirror or network path has changed. The key lives in a process of
its own. Run these commands as the signing service account.

    dred signer init  -key /var/lib/dred-signer/key          # prints the key id and public key
    dred signer serve -key /var/lib/dred-signer/key -socket /run/dred-signer/sock -log /var/lib/dred-signer/signed.log

Set `signer_socket` to the socket path. Use mode 660 and grant group access only to the web account. The service
signs only well-formed records, refuses a different file for a version it has signed, and logs everything it
signs. Compare that log with the catalogue to spot a forged release. The public key is at `/api/v1/key` and each
release's signature in the API's `signed` field. A DRED with no signer publishes unsigned releases. `dred sign-again`
lists the published releases the current key has not signed, from before a signer or before a change of key, and
signs them with `-yes`. Restart DRED after changing the key.
See the [signing guide](SIGNING.md) for key storage and recovery.

### Linked GitHub projects

A project can be linked to a public GitHub repository (spec 7.1, the linked mode): source, issues and CI stay on
GitHub. Staff link it and import releases from the project's **Import from GitHub** page. Each import picks a
release's zip, which goes through the same checks as an upload. The tag must match the version in `toc.xml`
(`v1.2.3` is 1.2.3), the release notes become the changelog, and a pre-release goes on the beta channel. The
project page links the repository and its issues.

For automatic imports, set up a webhook on the same page and add it to the repository: the payload URL, the
secret, content type `application/json`, the Releases event. A release published on GitHub with one zip is then
imported at once, as the account that set the webhook up (which must still own the project, or be staff, with 2-step
verification on). GitHub shows DRED's answer under the webhook's recent deliveries.

### Checking GitHub for new releases

At startup and every hour, DRED checks listed GitHub projects. It compares stable version tags numerically among
the latest 30 releases, skipping drafts, prereleases and test tags. The staff review queue shows the newest
outstanding version, failed checks, failed builds and jobs past their six-hour deadline. Addons link to the
existing import page. A webhook can still import an addon immediately.

For mirrored native mods the check queues the latest stable tag. A configured runner starts the build as the
account that saved the build settings, subject to the same permissions and two-step check as a webhook.
A build already recorded for that tag stays put. Administrators can retry a failed GitHub Actions build
from the staff queue without owning the listing. Listing ownership grants no write access to a mirror.
The resulting release still waits for a person to read the changes and approve it.

DRED can also identify a manually installed GitHub DLL. For a single-DLL recipe and one release zip with a
GitHub SHA-256 digest, it checks the archive in memory and stores the DLL checksum and size. It downloads at
most three new archives per project per pass, each at most 32 MiB. The project API exposes those fingerprints
under `upstream`. The app compares them locally. No GitHub binary is served as a DRED release.

### Dispatching mirrored native builds to GitHub Actions

DRED can start native builds on GitHub Actions, in the repository that holds DRED's own source. The server
sends the build ID, recipe, version and expected filenames as public workflow inputs. The GitHub
credential stays on the DRED host.

1. Install `ci/native/dispatch.py` with Python 3 on the host. Set `DRED_ACTIONS_TOKEN` in the
   dispatcher's environment. Use a fine-grained token limited to that repository, with **Actions: read and write**.
   Keep it separate from the read-only `DRED_GITHUB_TOKEN`.
2. In the server's `forge` settings, configure the command and the trusted repository.
   `gh api repos/your-org/dred --jq .id` prints the repository ID. Write the name as GitHub does, capitals included.

   ```json
   {
     "native_command": ["/usr/local/bin/dred-dispatch", "your-org/dred"],
     "actions": {
       "repository": "your-org/dred",
       "repository_id": 123456789
     }
   }
   ```

3. Set the fixed `DRED_URL` in `.github/workflows/native-mod.yml` to `base_url`, with no slash at the end.
   Protect `main`: whoever can change that file there can change how mods are built.
4. Run the **Native mod** workflow on `main` with `build` left at `0` to test OIDC.
   This verifies the job identity without issuing a build credential or creating a release.

The dispatcher returns the workflow run ID. DRED checks [GitHub's OIDC identity](https://docs.github.com/en/actions/reference/security/oidc),
including the issuer, audience, repository, workflow file, branch, event and runner. Forks, other branches,
other workflows and self-hosted runners are refused. Only the matching run can exchange its identity for a
credential for the queued build. Each attempt can be claimed once, and starting a new attempt
invalidates the previous credential. The native job builds in an isolated container.
A moderator reviews the result before DRED signs it.

When upgrading, let current jobs finish and update the server, dispatcher, configuration and
workflow together. A server that still has the old `forge.circleci` setting refuses to start.
Keep credentials out of workflow inputs, which are public.
The native command takes priority over Forgejo runners for mirrored mods.

### Importing a list of addons

`dred import -owner PROVIDER:SUBJECT LIST.json` checks a list of addons, each with its zip, and with `-yes` lists them
under that account and publishes them. They go through the same checks, scan and signing as an upload, and what is there
already is left alone, so it can be run again, for instance to add pictures later. It is for bringing openly licensed work of others into the catalogue.
Give `author` the maker's name and say in the description who made it.

```json
[{"id": "some-addon", "name": "Some Addon", "author": "Its Maker", "license": "MIT", "summary": "...",
  "description": "Made by Its Maker, not by us. ...", "source_url": "https://...", "categories": ["ui"],
  "zip": "some-addon.zip", "channel": "beta", "changelog": "...", "forge": true,
  "icon": "some-addon.png", "screenshots": [{"file": "window.png", "caption": "..."}]}]
```

For a native client mod, supply a `native` build recipe in place of the ZIP. DRED mirrors the source
onto the forge. A moderator must approve the resulting build before publication.

```json
[{"id": "some-mod", "name": "Some Mod", "author": "Its Maker", "license": "MIT", "summary": "...",
  "description": "Made by Its Maker, not by us. ...", "source_url": "https://...",
  "native": {"source": "https://github.com/owner/name", "recipe": "meson-mingw64", "client_build": 16042,
             "files": ["build/version.dll -> version.dll", "LICENSE -> some-mod-docs/LICENSE.txt"]}}]
```

Keep documentation out of folders the mod creates at runtime. For WSMod, use
`LICENSE -> WSMod-docs/LICENSE.txt` and
`THIRD_PARTY_NOTICES.txt -> WSMod-docs/THIRD_PARTY_NOTICES.txt`. This lets WSMod
create `Client64\wsmod` at first launch under the player's account. Changing these
paths affects future builds only. Players upgrading from the old layout confirm the
new paths in DRED before installation.

### Building a native mod by hand

An administrator can start or retry a build with
`dred build-native -owner PROVIDER:SUBJECT PROJECT TAG`. Name a project owner or administrator
as the account responsible for the build. This syncs the mirror and checks the tag.
With GitHub Actions configured, run it with access to the same dispatcher credentials as the service.
It submits the job and reports the build ID. Without it, the command prints private runner inputs,
including the build token. Keep those inputs private. The token expires after six hours or when
the job finishes, whichever comes first.

### Projects on the forge

With `forge` configured (`url` on a host name of its own, an administrator's `token` in `DRED_FORGE_TOKEN`, and the
`org` that holds the repositories, `projects` by default), the new-project form offers to keep the source on the
forge (spec 7.1). The repository is made with the project, at `<forge>/<org>/<project id>`, private while the
project is a draft or hidden and public while it is listed or archived.

DRED is the forge’s OpenID Connect provider, with one client (`forge`) and a fixed redirect.
Once DRED is running, register the sign-in source in Forgejo.

```sh
forgejo admin auth add-oauth --name DRED --provider openidConnect --key forge --secret "$SECRET" \
  --skip-local-2fa --auto-discover-url https://dred.example.org/.well-known/openid-configuration
forgejo admin auth list   # the DRED source's ID is forge.source_id
```

Set `forge.client_secret` (`DRED_FORGE_CLIENT_SECRET`, 32 characters or more) and `forge.source_id`. In Forgejo's
`app.ini`, turn off its own registration and account linking (`[service] DISABLE_REGISTRATION = true`,
`[oauth2_client] ENABLE_AUTO_REGISTRATION = false`, `ACCOUNT_LINKING = disabled`): DRED makes every forge account.
Signing in to the forge needs 2-step verification on DRED and a handle, chosen once at `/account/handle`. Owners
are collaborators (write) on their projects' repositories, former owners are removed, and a ban stops forge
sign-in. The forge gets no real email address. The sign-in key is `forge-signin.pem` in the data directory, made on
first start (mode 600). It signs only forge sign-ins. When forge builds are enabled, DRED checks
the signature on an author’s tag and verifies the commit is on the default branch before starting a build.

#### Connect Git

On a draft or listed project hosted on the forge, the owner can choose **Connect Git**.
The page gives commands for that forge’s HTTPS origin. It uses Git Credential Manager on Windows
and git-credential-oauth on Linux and macOS. Both are public OAuth clients that Forgejo registers
by default. If you change Forgejo’s `[oauth2] DEFAULT_APPLICATIONS`, keep `git-credential-manager`
and `git-credential-oauth` enabled. No client secret goes into Git configuration.

The helper opens the browser when Git first needs credentials. Sign in to the forge through DRED,
then approve the helper. This grants access across the user’s forge account. To limit access to one
repository, create a token for that repository under **Settings → Applications** on the forge.
See [Forgejo’s Git authentication guide](https://forgejo.org/docs/v15.0/user/authentication/oauth2-provider/#git-authentication).

### Native client mods

Native mods run with the player’s permissions. DRED builds them from source and requires a moderator
to review every release before publication. For a project hosted on GitHub, see
[automatic release checks](#checking-github-for-new-releases) and
[GitHub Actions builds](#dispatching-mirrored-native-builds-to-github-actions).

A discovery-only listing links to the author’s page and carries a “Not built or checked by DRED” warning.
DRED hosts no downloads for that listing. Include discovery listings in browse and API results with
`discovery=1` or `kind=native`.

## Read API

The read API is JSON, needs no key, is limited per address and is cached for 60 seconds. It shows only listed and
archived projects. Project searches omit archived addons unless you specify `archived=1`. Channel and
API filters require an available release. The archived addon record includes `state` and any `archive_reason`.
It offers no latest version. The release list is empty and a request for a specific public version returns
HTTP 410 while archived. Its history remains on the website.

```text
GET /api/v1/projects?q=&kind=&category=&channel=&api=&sort=updated|downloads|new|name|author|relevance&page=
GET /api/v1/projects/{id}
GET /api/v1/projects/{id}/releases
GET /api/v1/projects/{id}/releases/{version}
```

The app's game version filter (`api=16`) finds addons for API 16 and native mods published for WildStar
build 16042. Use `kind=addon` or `kind=native` to limit results to one kind.

A published release includes its file: name, size, SHA-256 and download URL. A download sends the
`X-Checksum-Sha256` header and adds one to its release's count for the day. DRED keeps only those counts, with no
record of who downloaded what.

## Layout

```text
cmd/dred            the server and admin commands
cmd/oidcstub        the stub OIDC provider for local tests (and -totp, a stand-in authenticator)
internal/catalog    domain types and the Store interface
internal/sqlstore   the SQL behind the Store, shared by both databases
internal/sqlitestore  SQLite: opening, driver details, migrations
internal/pgstore    PostgreSQL: opening, driver details, migrations
internal/storetest  the behaviour table every Store must pass
internal/auth       OIDC, GitHub, passwords, PKCE
internal/totp       2-step codes (RFC 6238) and recovery codes
internal/github     reads a linked repository's releases
internal/web        pages, sign-in, staff forms, API (templates and CSS embedded)
internal/addonzip   reads toc.xml and dred.json from an addon zip
internal/blob       content-addressed file store
internal/signing    signed release records: the format, the signing service and its client
internal/fieldkit   the Field Kit listing and its fixture zip
internal/ratelimit  per-address token bucket
internal/config     file and environment configuration
```

## Website and desktop release notes

The website and desktop app have independent versions. Prepend each release
to `releaseHistory` in `internal/web/notes.go` with its YYYY-MM-DD date.
Keep both products together in reverse publication order, including releases
on the same day. When staging a desktop release, place it where it will go
when the installers go live. The page only shows desktop versions through
the version available on `/get`.

For website releases, bump the patch number for fixes and the minor number
for new features. The first Website entry supplies the footer version.
Anyone can link to a release using a URL such as
`/release-notes#website-0.1.0`.
