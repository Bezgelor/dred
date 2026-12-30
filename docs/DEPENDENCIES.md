# Dependencies

DRED keeps to the Go standard library and as few well-known libraries as possible. Anything beyond a SQLite driver,
an OIDC/JWT library and a migration tool needs Kaihanga's approval first. The PostgreSQL driver was approved on
2026-12-17. Kaihanga approved Goldmark on 2026-12-27.

## Direct

| Module | Version | Why | Instead of |
|---|---|---|---|
| `github.com/yuin/goldmark` | v1.8.8 | Renders Markdown in project overviews and release changelogs. Raw HTML stays disabled, images show only their captions and links use HTTP or HTTPS. | A custom Markdown parser |
| `modernc.org/sqlite` | v1.60.1 | The SQLite driver (`database/sql`), the default database. Pure Go, so the binary builds with `CGO_ENABLED=0` and cross-compiles. | `mattn/go-sqlite3`, which needs cgo and a C compiler |
| `github.com/jackc/pgx/v5` | v5.10.0 | The PostgreSQL driver, through its `database/sql` adapter (`pgx/v5/stdlib`). Pure Go. Used when `postgres` is configured. | `lib/pq`, which is in maintenance mode and points users to pgx |
| `github.com/go-jose/go-jose/v4` | v4.1.4 | Checks OIDC ID tokens: JWS signature verification (RS256), JWKS parsing, standard claim checks. Also signs tokens in the test stub provider. | Hand-written JWT checks, which are easy to get subtly wrong |

## Indirect

These come with `modernc.org/sqlite`: `modernc.org/libc`, `modernc.org/mathutil`, `modernc.org/memory`,
`golang.org/x/sys`, `github.com/dustin/go-humanize`, `github.com/google/uuid`, `github.com/mattn/go-isatty`,
`github.com/ncruces/go-strftime`, `github.com/remyoudompheng/bigfft`. These come with `jackc/pgx`:
`github.com/jackc/pgpassfile`, `github.com/jackc/pgservicefile`, `github.com/jackc/puddle/v2`, `golang.org/x/sync`,
`golang.org/x/text`. `go.sum` pins them all.

## Written here instead of taken as a dependency

* **Migrations:** a small runner in `internal/sqlstore` applies each store's embedded `migrations/NNNN_*.sql` files
  in order, each in a transaction (under an advisory lock on PostgreSQL), recorded in `schema_migrations`. No
  migration tool was needed.
* **The OIDC client flow** (discovery, authorisation URL, PKCE S256, token exchange): standard library HTTP, with
  go-jose only for the token checks. `coreos/go-oidc` and `golang.org/x/oauth2` were not needed.
* **GitHub sign-in:** standard library HTTP (GitHub is OAuth 2, not OIDC, for users).
* **Passwords:** PBKDF2-HMAC-SHA256, 600,000 iterations, from the standard library's `crypto/pbkdf2` (Go 1.24+).
* **Rate limiting, CSRF, sessions, templates, the content-addressed store:** standard library.

## Not added yet: decisions for later phases

* **WebP re-encoding of screenshots** (spec 3.2): decided 2026-12-17 to re-encode to PNG or JPEG with the
  standard library instead, so no dependency is needed.

## Optional GitHub Actions dispatcher

The example `ci/native/dispatch.py` uses only the Python 3 standard library to send the native build parameters
to GitHub Actions. Only hosts using this example need Python for dispatch. The Go service and the Forgejo runner
continue to run without it.

## Windows file operations

The desktop core uses the same `windows` 0.62 bindings as Tauri for the Windows Shell file
operations and for requesting file creation rights in WSMod's settings folder. It uses the
system copy of `icacls.exe` for that separate, optional permission change.

## Desktop updates

The Rust app pins [Praeco](https://github.com/jrimmer/praeco) to a commit with Windows NSIS
and macOS application support. It checks GitHub releases, verifies publisher signatures and handles
replacement of the installer, AppImage or Mac application. The default signed feature also verifies
Packslip bundles when present.
DRED uses Praeco's verification and install APIs around the same `reqwest` download as the
catalogue and server packages. Tokio's timer, already used by `reqwest`, paces retries without
blocking the UI. No additional runtime is started.
`tauri-plugin-updater` stays a test dependency to exercise the upgrade from 0.1.0.
The tests use `sha2` for checksums and `blake2` to build minisign fixtures.

## Desktop Client Data

Kaihanga approved both Rust libraries for the first local table recipe.

* `lzma-rust2` 0.15 reads a size-limited LZMA stream from the player's WildStar archive. Only the standard library feature is enabled.
* `sha1` 0.10 computes the record keys required by WildStar's index format. DRED checks the original against pinned SHA-256 digests, verifies the signed recipe and reads back the result byte for byte.

## Desktop project descriptions

The desktop app uses Marked 18.4.5 to parse Markdown in project Overviews.
DRED builds the display from tokens, omits embedded HTML blocks, shows image
captions and sends HTTP and HTTPS links to the system browser on click.
Approved by the owner on 2026-12-28.

## Lua syntax checks

The website uses the system Lua 5.1 compiler (Debian package `lua5.1`).
Install it on the web host and enable `check_lua` or `DRED_CHECK_LUA=true`.
DRED sends each source file to `luac5.1 -p -` on standard input. It does
not run addon code. A missing compiler or timeout holds up submission until
the check can run. Other installations can leave the setting off.
