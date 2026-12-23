# DRED

DRED is a catalogue and update service for WildStar addons and native client mods. The
[desktop app](app/README.md) runs on Windows and Linux. Players can browse the catalogue,
install addons, update them and roll back a version.

The standalone Go server includes a website, a public read API, accounts and moderation.
It uses SQLite by default, supports PostgreSQL and stores files on disk by content hash.
It runs independently of Bezgelor. Operators can enable scanning, release signing and
integration with GitHub and Forgejo.

See the [specification](docs/SPEC.md), [dependencies](docs/DEPENDENCIES.md),
[hosting guide](docs/HOSTING.md) and [signing guide](docs/SIGNING.md).

## Build and test

You need Go 1.26 or newer. It builds without cgo.

```sh
make lint    # gofmt check + go vet
make test    # all tests
make build   # bin/dred and bin/oidcstub
make e2e     # the real binaries and a real forge, end to end
```

`make e2e` starts the forge (Forgejo, fetched once by `scripts/forgejo-fetch.sh` and checked against a pinned
SHA-256; set `FORGEJO` to use one already on disk) beside DRED. DRED and its forge pass or fail together.

The PostgreSQL store's tests skip unless `DRED_TEST_POSTGRES` names a database where they may create and drop
schemas, for example `DRED_TEST_POSTGRES=postgres://postgres:postgres@127.0.0.1:5432/postgres make test`.

## Try it locally

The repository ships a stub OpenID Connect provider for local testing. It lets anyone sign in as anyone, so never
expose it.

```sh
make stub                       # terminal 1: provider at http://127.0.0.1:9000
make run                        # terminal 2: DRED at http://localhost:8080 (uses dred.example.json)
bin/dred seed-fieldkit -config dred.example.json   # list the Field Kit (a fixture zip)
```

Open http://localhost:8080, choose **Sign in**, then **Local stub** and **Kaihanga (1001)**. `dred.example.json` names
`stub:1001` as an administrator, so that account can create projects (**New project**), upload releases (on a
project's page) and read the **Audit** log. **Test Player (1002)** signs in without any role.

Staff pages first ask you to turn on 2-step verification. Add the key to any authenticator app, or let the stub
stand in for one: `bin/oidcstub -totp KEY` prints the current code.

To add a password account and make it staff:

```sh
bin/dred user add-local -config dred.example.json kaihanga   # type the password (12+ characters)
bin/dred role grant -config dred.example.json local:kaihanga dred.moderate
```

[docs/HOSTING.md](docs/HOSTING.md) sets up a real server, from an empty machine to nightly backups.

## Configuration

Settings come from a JSON file (`-config FILE` or `$DRED_CONFIG`), and environment variables override them. Keep
secrets in the environment.

| Setting | Environment | Default | Meaning |
|---|---|---|---|
| `listen` | `DRED_LISTEN` | `127.0.0.1:8080` | Listen address |
| `base_url` | `DRED_BASE_URL` | `http://localhost:8080` | Public origin. Redirect URIs use it, and an `https` origin makes cookies Secure |
| `data_dir` | `DRED_DATA_DIR` | `data` | Holds `dred.db`, `files/` and, for the desktop app's installers and updates, `app/` |
| `database` | `DRED_DATABASE` | `<data_dir>/dred.db` | SQLite file |
| `postgres` | `DRED_POSTGRES` | none | PostgreSQL URL; when set, DRED uses it instead of the SQLite file. Keep it in the environment, since it may hold a password |
| `site_name` | `DRED_SITE_NAME` | `DRED` | Name shown on pages |
| `providers` | `DRED_PROVIDER_<NAME>_CLIENT_ID`, `_CLIENT_SECRET`, `_ISSUER` | none | Sign-in providers, see below |
| `local_passwords` | `DRED_LOCAL_PASSWORDS` | `false` | Allow local password accounts |
| `open_uploads` | `DRED_OPEN_UPLOADS` | `false` | Let any account with 2-step verification create projects and upload; releases from new authors are held for the moderation queue. Off: staff only |
| `claims_agent.name`, `claims_agent.email` | `DRED_CLAIMS_AGENT`, `DRED_CLAIMS_EMAIL` | none | The designated agent for copyright claims, shown on the claim form; both or neither |
| `admins` | `DRED_ADMINS` (comma separated) | none | `provider:subject` accounts that receive `dred.admin` when they sign in |
| `bezgelor.enabled` | `DRED_BEZGELOR` | `false` | Bezgelor-only features: server modules and the `bezgelor` version field |
| `trust_proxy` | `DRED_TRUST_PROXY` | `false` | Read the client address from `X-Forwarded-For`, as set by the front proxy |
| `rate_per_minute` | `DRED_RATE_PER_MINUTE` | `120` | Per-address limit for the API and downloads |
| `mail.smtp`, `mail.from` | `DRED_SMTP`, `DRED_MAIL_FROM` | empty | An SMTP server (`host:port`) and the sender address; set, authors are mailed when a release is held, approved, rejected or withdrawn and when a report is filed on their project. Also `mail.username`, `mail.password`, `mail.tls` (`starttls` by default, `implicit`, or `none` for a local trial); env `DRED_SMTP_USER`, `DRED_SMTP_PASSWORD`, `DRED_SMTP_TLS`. Only an address a sign-in provider vouched for is mailed |
| `scan_command` | `DRED_SCAN_COMMAND` | empty | The antivirus command, the file on its standard input (`clamscan --no-summary -`); exit 0 clean, 1 infected. Two run at a time. A file it flags is refused, and one it cannot check waits for a moderator |
| `signer_socket` | `DRED_SIGNER_SOCKET` | empty | Unix socket of the signing service; set, every release is published with a signed record and publishing stops if the service is down |
| `max_upload_mb` | `DRED_MAX_UPLOAD_MB` | `20` | Largest upload |
| `github.api` | `DRED_GITHUB_API` | `https://api.github.com` | Where linked GitHub repositories are read |
| `github.token` | `DRED_GITHUB_TOKEN` | none | Optional read-only token, for GitHub's higher rate limit |
| `announce.moderation_webhook` | `DRED_MODERATION_WEBHOOK` | none | Discord webhook for a private staff channel. Keep the URL in the service environment. |
| `announce.discord_webhook` | `DRED_DISCORD_WEBHOOK` | none | A Discord channel webhook; each release of a public project is announced there |

A provider looks like this:

```json
{"name": "bezgelor", "label": "Bezgelor", "type": "oidc", "issuer": "https://portal.example.org", "client_id": "dred"}
{"name": "github", "label": "GitHub", "type": "github", "client_id": "..."}
```

Register `<base_url>/auth/<name>/callback` as the redirect URI with each provider. For OIDC, DRED reads the
provider's discovery document and requires its `issuer` to match the configured one. It uses the authorisation
code flow with PKCE (S256) and checks the ID token's signature (RS256), issuer, audience (and `azp`), expiry and nonce.
The client id and secret go to the token endpoint in HTTP Basic. The token must say `"email_verified": true`, or nobody
is signed in and no account is made or linked, so the provider has to support the `email` scope. `scopes` sets what DRED
asks for; without it, `openid profile email`.

For GitHub, register an OAuth app with the site’s base URL and the callback above. For a provider named
`github`, set `DRED_PROVIDER_GITHUB_CLIENT_ID` and `DRED_PROVIDER_GITHUB_CLIENT_SECRET` on the server.
DRED requests no additional scopes and uses the numeric GitHub ID. New users choose a public DRED name.

A provider's `name` stands for its issuer in every account. Never point a name at another issuer: give the new one a
name of its own.

### PostgreSQL

DRED needs a database and a login role of its own, and never shares either with another program. As a superuser:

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

The roles are

- `dred.publish`
- `dred.moderate`: this role or `dred.admin` is required to create projects and upload when open uploads are off
- `dred.admin`

Staff need 2-step verification (TOTP, `/account/2fa`) for every staff page: creating projects, uploading and the
audit log. Any account can turn it on. After that, each sign-in stops after the provider and asks for a code from
the authenticator app, or for one of the ten recovery codes shown when it was turned on. Each recovery code works
once, and a code is never accepted twice.

Sign-ins, 2-step codes, refused sign-ins, account creation, role changes, project creation and releases are all written to the
audit log (`/staff/audit`).

### Open uploads, the review queue and the upload API

The **Queue** badge counts releases waiting for staff review. Every native build that becomes a release needs a
moderator's approval. With `DRED_MODERATION_WEBHOOK` configured, DRED checks the queue once a minute and at
startup. It sends the project, version, reason, review link and available source comparison to a private Discord
channel. Failed builds and six-hour timeouts also trigger an alert. While releases are waiting, staff get one
daily reminder. DRED records successful posts in the database and retries failed requests on the next check.
Use a separate channel and webhook for public announcements. Keep both webhook URLs private.

With `open_uploads` on, any account with 2-step verification can create projects and upload to its own.
For ordinary addon uploads, staff bypass the author history checks. Everyone else is held for the moderators (`/staff/queue`) when the release is a project's first, when the
author has fewer than three approved releases, or when an established author uploads from a new address. A
moderator approves it or rejects it with a reason the author sees, and can later withdraw a published release with
a public reason. Authors accept the upload terms (`/terms`) once.

A project's **Upload tokens** page makes tokens for scripts and CI. A token is for one project, is shown once and
revocable, and publishes as the account that made it, through the same checks and hold rule:

    curl -H "Authorization: Bearer $DRED_TOKEN" -F file=@MyAddon-1.2.0.zip \
         https://dred.example/api/v1/projects/my-addon/releases

The reply is JSON with the release's `version` and `state` (`published`, or `held` with a `hold_reason`). A raw zip
body works too, with `channel`, `version` and `changelog` in the query string.

A project's owners (and staff) change its name, credit, texts, links, categories and state from its **Edit** page;
the id and kind never change. Non-staff authors can own up to ten projects, including drafts. New projects
from these authors are visible only to owners and staff until a moderator approves the first release.
Further submissions still need that review if earlier ones are pending or rejected. Once approved, the
project is listed automatically and owners can list, draft or archive it. Only moderators can hide a project
or restore a hidden one.

### Admin actions

An admin (`dred.admin`) can ban an account from its author page (`/u/<number>`), with a reason for the audit log.
A banned account is signed out everywhere, cannot sign in, and its tokens and webhooks stop publishing; its page
is visible to admins only, who can lift the ban. An admin cannot ban themselves or another admin. From a project's
page an admin adds or removes owners by account number (a project keeps at least one). Deleting a release for
law or malware is not built; withdrawing one is.

### Reports, claims and hiding

Every project and release page has **Report a problem** (harmful, stolen work, broken, abuse, other), and the
project page has a **Copyright claim** form that takes the claimant's name and email, what is claimed, the two
statements and a typed signature. Anyone can send either; an address is held to a handful of reports in a few
minutes. They land under the review queue (`/staff/queue#reports`), where a moderator closes each with a note that
is kept. Only moderators see a claimant's name and email. A moderator can hide a project, and list it again, from
its page, with a reason that goes to the audit log. Nothing is taken down automatically.

### Signed release records

Each published release can carry an Ed25519 signature over its record (project, version, channel, file SHA-256 and
publish time), so the app can refuse a file a mirror or network path has changed. The key lives in a process of
its own, away from the web application:

    dred signer init  -key /var/lib/dred-signer/key          # prints the key id and public key
    dred signer serve -key /var/lib/dred-signer/key -socket /run/dred-signer/sock -log /var/lib/dred-signer/signed.log

and `signer_socket` points DRED at that socket (mode 660: give the web account the group, nobody else). The service
signs only well-formed records, refuses a different file for a version it has signed, and logs everything it
signs; compare that log with the catalogue to spot a forged release. The public key is at `/api/v1/key` and each
release's signature in the API's `signed` field. A DRED with no signer publishes unsigned releases. `dred sign-again`
lists the published releases the current key has not signed, from before a signer or before a change of key, and
signs them with `-yes`; restart DRED after changing the key.
[docs/SIGNING.md](docs/SIGNING.md) is the plan for keeping the key, and for losing it.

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
A build already recorded for that tag stays put. An administrator can retry failed builds with
`dred build-native`. The resulting release still waits for a person to read the changes and approve it.

DRED can also identify a manually installed GitHub DLL. For a single-DLL recipe and one release zip with a
GitHub SHA-256 digest, it checks the archive in memory and stores the DLL checksum and size. It downloads at
most three new archives per project per pass, each at most 32 MiB. The project API exposes those fingerprints
under `upstream`. The app compares them locally. No GitHub binary is served as a DRED release.

### Dispatching mirrored native builds to CircleCI

DRED can start native builds on CircleCI from a linked GitHub project. The server sends
the build ID, recipe, version and expected filenames as public pipeline parameters. The
CircleCI API credential stays on the DRED host.

1. Install `ci/native/dispatch.py` with Python 3 on the host. Set `DRED_CIRCLE_TOKEN` in the
   dispatcher's environment. It needs permission to trigger the project on `main`.
2. In the server's `forge` settings, configure the command and trusted CircleCI identity.
   Replace the example IDs with your CircleCI organization and project UUIDs.

   ```json
   {
     "native_command": ["/usr/local/bin/dred-dispatch", "gh/your-org/dred"],
     "circleci": {
       "org_id": "00000000-0000-0000-0000-000000000001",
       "project_id": "00000000-0000-0000-0000-000000000002",
       "source": "github.com/your-org/dred"
     }
   }
   ```

3. Set the native job's fixed `DRED_URL` in `.circleci/config.yml` to the HTTPS origin of your DRED.
   Protect `main` and keep the native job alone in its pipeline. A build of a fork, a different
   branch or a different configuration repository must never represent the trusted builder.
4. Trigger a pipeline on `main` with `native=true` and the string `build="0"` to test OIDC.
   This verifies the job identity without issuing a build credential or creating a release.

The dispatcher returns the pipeline run ID. DRED checks [CircleCI's V3 identity](https://circleci.com/docs/guides/permissions-authentication/openid-connect-tokens/),
including the issuer, audience, project, checkout and configuration sources and refs.
Only the matching run can exchange its identity for a credential for the queued build.
SSH reruns are refused. Each attempt can be claimed once, and starting a new attempt
invalidates the previous credential. The native job builds in an isolated container.
A moderator reviews the result before DRED signs it.

When upgrading, let current jobs finish and update the server, dispatcher, configuration and
workflow together. Keep credentials out of [pipeline parameters](https://circleci.com/docs/guides/orchestrate/pipeline-variables/).
The native command takes priority over Forgejo runners for mirrored mods.

### Importing a list of addons

`dred import -owner PROVIDER:SUBJECT LIST.json` checks a list of addons, each with its zip, and with `-yes` lists them
under that account and publishes them. They go through the same checks, scan and signing as an upload, and what is there
already is left alone, so it can be run again, for instance to add pictures later. It is for bringing openly licensed work of others into the catalogue:
give `author` the maker's name and say in the description who made it.

```json
[{"id": "some-addon", "name": "Some Addon", "author": "Its Maker", "license": "MIT", "summary": "...",
  "description": "Made by Its Maker, not by us. ...", "source_url": "https://...", "categories": ["ui"],
  "zip": "some-addon.zip", "channel": "beta", "changelog": "...", "forge": true,
  "icon": "some-addon.png", "screenshots": [{"file": "window.png", "caption": "..."}]}]
```

A native client mod (docs/SPEC.md, 1.4) is listed the same way, but without a zip, for DRED builds it. `native` says how;
its source is mirrored onto the forge, and nothing is released until a tag is built and a person has approved it:

```json
[{"id": "some-mod", "name": "Some Mod", "author": "Its Maker", "license": "MIT", "summary": "...",
  "description": "Made by Its Maker, not by us. ...", "source_url": "https://...",
  "native": {"source": "https://github.com/owner/name", "recipe": "meson-mingw64", "client_build": 16042,
             "files": ["build/version.dll -> version.dll", "LICENSE -> some-mod/LICENSE.txt"]}}]
```

### Building a native mod by hand

An administrator can start or retry a build with
`dred build-native -owner PROVIDER:SUBJECT PROJECT TAG`. This syncs the mirror and checks the tag.
With CircleCI configured, run it with access to the same dispatcher credentials as the service.
It submits the job and reports the build ID. Without CircleCI, it prints private runner inputs,
including the build token. Keep those inputs private. The token expires after six hours or when
the job finishes, whichever comes first.

### Projects on the forge

With `forge` configured (`url` on a host name of its own, an administrator's `token` in `DRED_FORGE_TOKEN`, and the
`org` that holds the repositories, `projects` by default), the new-project form offers to keep the source on the
forge (spec 7.1). The repository is made with the project, at `<forge>/<org>/<project id>`, private while the
project is a draft or hidden and public while it is listed or archived.

The forge signs people in with DRED: DRED is its OpenID provider, for one client (`forge`) with a fixed redirect.
Add the source in Forgejo once DRED is running, then give DRED its secret and id:

```sh
forgejo admin auth add-oauth --name DRED --provider openidConnect --key forge --secret "$SECRET" \
  --skip-local-2fa --auto-discover-url https://dred.example.org/.well-known/openid-configuration
forgejo admin auth list   # the DRED source's ID is forge.source_id
```

with `forge.client_secret` (`DRED_FORGE_CLIENT_SECRET`, 32 characters or more) and `forge.source_id`. In Forgejo's
`app.ini`, turn off its own registration and account linking (`[service] DISABLE_REGISTRATION = true`,
`[oauth2_client] ENABLE_AUTO_REGISTRATION = false`, `ACCOUNT_LINKING = disabled`): DRED makes every forge account.
Signing in to the forge needs 2-step verification on DRED and a handle, chosen once at `/account/handle`. Owners
are collaborators (write) on their projects' repositories, former owners are removed, and a ban stops forge
sign-in. The forge gets no real email address. The sign-in key is `forge-signin.pem` in the data directory, made on
first start (mode 600); it signs forge sign-ins only, never releases. Not built yet: builds from signed tags.

### Native client mods

A native client mod is listed for discovery only, until DRED builds them (spec 1.4.1). The listing links to the
author's page and carries a "Not built or checked by DRED" warning. Nothing is hosted, and browse and the API
leave it out unless asked for (`discovery=1`, or the native kind).

## Read API

The read API is JSON, needs no key, is limited per address and is cached for 60 seconds. It shows only listed and
archived projects.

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

## Licence

DRED is under the [BSD 3-Clause License](LICENSE): use it, change it and share it, and keep the copyright notice.
The libraries it uses have their own licences, and so does each addon a DRED site lists.

**Name and logos.** The licence covers the code. It gives no right to the DRED and Bezgelor names and logos as the
identity of something else. If you run your own copy or publish a changed one, say that it is built on DRED, but give
it a name and a logo of its own, so that nobody takes it for this project or thinks we stand behind it.

DRED is an unofficial fan project, not affiliated with or endorsed by NCSOFT or Carbine Studios. WildStar is a
trademark of NCSOFT.
