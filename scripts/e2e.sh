#!/bin/sh
# End-to-end pass with the real binaries: start the stub OIDC provider, the
# forge (the pinned Forgejo, fetched by scripts/forgejo-fetch.sh unless FORGEJO
# names one) and DRED, seed the Field Kit, sign in through the stub as the
# configured admin, create projects (one on the forge), upload a release,
# download it and read the API. DRED and its forge pass or fail together.
# Needs curl, git, sha256sum, and free ports 127.0.0.1:18080, :19000 and :13000.
# Usage: make build && scripts/e2e.sh
set -eu

BIN=${BIN:-bin}
WORK=$(mktemp -d)
JAR=$WORK/cookies
DRED=http://127.0.0.1:18080
STUB=http://127.0.0.1:19000
# The forge on a host name of its own (spec 5): localhost, where DRED is 127.0.0.1.
FORGE=http://localhost:13000
FORGEJO=${FORGEJO:-$(sh "$(dirname "$0")/forgejo-fetch.sh")}
PIDS=""
cleanup() { for p in $PIDS; do kill "$p" 2>/dev/null || true; done; }
trap cleanup EXIT

fail() { echo "E2E FAIL: $*" >&2; exit 1; }
ok() { echo "ok   $*"; }

# The forge: a fresh Forgejo with an administrator whose token DRED uses.
FJ=$WORK/forgejo
mkdir -p "$FJ/custom/conf"
cat > "$FJ/custom/conf/app.ini" <<EOF
APP_NAME = DRED forge (e2e)
RUN_USER = $(id -un)
WORK_PATH = $FJ
[server]
HTTP_ADDR = 127.0.0.1
HTTP_PORT = 13000
ROOT_URL = $FORGE/
DISABLE_SSH = true
OFFLINE_MODE = true
[database]
DB_TYPE = sqlite3
PATH = $FJ/data/forgejo.db
[repository]
ROOT = $FJ/repos
[security]
INSTALL_LOCK = true
SECRET_KEY = e2e-only-secret-key
[service]
DISABLE_REGISTRATION = true
[oauth2_client]
ENABLE_AUTO_REGISTRATION = false
ACCOUNT_LINKING = disabled
[openid]
ENABLE_OPENID_SIGNIN = false
ENABLE_OPENID_SIGNUP = false
[log]
MODE = file
ROOT_PATH = $FJ/log
LEVEL = Warn
EOF
# Forgejo will not run as root unless its config says so; the test run's container is root.
if [ "$(id -u)" = 0 ]; then sed -i '1i I_AM_BEING_UNSAFE_RUNNING_AS_ROOT = true' "$FJ/custom/conf/app.ini"; fi
fj() { "$FORGEJO" --work-path "$FJ" --config "$FJ/custom/conf/app.ini" "$@"; }
fj migrate >"$WORK/forgejo-migrate.log" 2>&1 || fail "forgejo migrate: $(tail -5 "$WORK/forgejo-migrate.log")"
fj admin user create --username dred-admin --password "e2e-$(date +%s)-pass" --email admin@example.invalid --admin --must-change-password=false >/dev/null || fail "forgejo admin user"
FORGE_TOKEN=$(fj admin user generate-access-token --username dred-admin --token-name dred --scopes all --raw 2>/dev/null | tail -n 1) || fail "forgejo token"
case "$FORGE_TOKEN" in *[!0-9a-f]* | "") fail "forgejo token: not a token";; esac
# Its one sign-in is DRED, added once DRED answers (Forgejo reads its discovery
# then). A fresh forge numbers its first authentication source 1.
FORGE_SECRET=e2e-forge-client-secret-0123456789abcdef
FORGE_SOURCE=1

cat > "$WORK/dred.json" <<EOF
{"listen": "127.0.0.1:18080", "base_url": "$DRED", "data_dir": "$WORK/data", "local_passwords": true,
 "admins": ["stub:1001"], "bezgelor": {"enabled": true}, "signer_socket": "$WORK/signer.sock",
 "forge": {"url": "$FORGE", "token": "$FORGE_TOKEN", "client_secret": "$FORGE_SECRET", "source_id": $FORGE_SOURCE},
 "providers": [{"name": "stub", "label": "Bezgelor", "type": "oidc", "issuer": "$STUB", "client_id": "dred", "client_secret": "dev-secret"}]}
EOF

"$BIN/oidcstub" -addr 127.0.0.1:19000 >"$WORK/stub.log" 2>&1 &
PIDS="$PIDS $!"
"$BIN/dred" signer init -key "$WORK/signer.key" | grep -q "key id" || fail "signer init"
[ "$("$BIN/dred" signer init -key "$WORK/signer.key" 2>&1 | grep -c 'file exists')" = 1 ] || fail "signer init overwrote a key"
"$BIN/dred" signer serve -key "$WORK/signer.key" -socket "$WORK/signer.sock" -log "$WORK/signed.log" >"$WORK/signer.log" 2>&1 &
PIDS="$PIDS $!"
for i in $(seq 50); do [ -S "$WORK/signer.sock" ] && break; sleep 0.1; done
[ -S "$WORK/signer.sock" ] || fail "the signing service did not start: $(cat "$WORK/signer.log")"
ok "signer: key made once, service listening on its socket"
"$BIN/dred" migrate -config "$WORK/dred.json" >"$WORK/migrate.log" 2>&1; grep -q "schema at version 13" "$WORK/migrate.log" || fail "migrate: $(cat "$WORK/migrate.log")"
ok "migrate: schema at version 13"
"$BIN/dred" seed-fieldkit -config "$WORK/dred.json" | grep -q "listed bezgelor-field-kit" || fail "seed"
"$BIN/dred" seed-fieldkit -config "$WORK/dred.json" | grep -q "nothing to do" || fail "seed is not idempotent"
ok "seed-fieldkit: listed, and a second run changes nothing"
"$BIN/dred" serve -config "$WORK/dred.json" >"$WORK/dred.log" 2>&1 &
PIDS="$PIDS $!"
for i in $(seq 50); do curl -fs "$DRED/healthz" >/dev/null 2>&1 && break; sleep 0.1; done
curl -fs "$DRED/healthz" >/dev/null || fail "dred did not start: $(cat "$WORK/dred.log")"
fj admin auth add-oauth --name DRED --provider openidConnect --key forge --secret "$FORGE_SECRET" --skip-local-2fa \
	--auto-discover-url "$DRED/.well-known/openid-configuration" >/dev/null || fail "forgejo auth source"
[ "$(fj admin auth list 2>/dev/null | awk '$2 == "DRED" {print $1}')" = "$FORGE_SOURCE" ] || fail "forgejo auth source is not number $FORGE_SOURCE"
# The forge starts after DRED: it reads DRED's sign-in discovery as it starts.
fj web >"$WORK/forgejo.log" 2>&1 &
PIDS="$PIDS $!"
for i in $(seq 100); do curl -fs "$FORGE/api/healthz" >/dev/null 2>&1 && break; sleep 0.2; done
curl -fs "$FORGE/api/healthz" >/dev/null || fail "the forge did not start: $(tail -5 "$WORK/forgejo.log")"
ok "forge: Forgejo $(curl -fs "$FORGE/api/v1/version" | sed 's/.*"version":"\([^"]*\)".*/\1/') up beside DRED, signing in through it"

c() { curl -s -b "$JAR" -c "$JAR" "$@"; }
code() { c -o /dev/null -w '%{http_code}' "$@"; }

# Public pages and the seeded listing.
[ "$(code "$DRED/")" = 200 ] || fail "home"
c "$DRED/p/bezgelor-field-kit" | grep -q "Download 1.1.14" || fail "Field Kit page"
c "$DRED/p/bezgelor-field-kit" | grep -q "by Bezgelor" || fail "Field Kit credit"
ok "Field Kit page offers 1.1.14, by Bezgelor"
c "$DRED/projects?q=field&channel=release&api=16" | grep -q "1 found" || fail "browse"
c "$DRED/projects?q=no-such-addon" | grep -q "No project matches" || fail "browse, no match"
ok "browse: search with channel and API filters finds it; a miss says so"
c "$DRED/p/bezgelor-field-kit/v/1.1.14" | grep -q "BezgelorFieldKit-1.1.14.zip" || fail "release page"
ok "release page shows the file"
c "$DRED/api/v1/projects/bezgelor-field-kit" | grep -q '"release": "1.1.14"' || fail "API project"
ok "API lists the Field Kit"

# Staff pages need a sign-in.
[ "$(code "$DRED/projects/new")" = 303 ] || fail "anonymous staff page not redirected"
ok "staff page redirects an anonymous visitor"

# Sign in through the stub: DRED -> stub authorise (pick subject 1001) -> DRED callback.
AUTH=$(c -o /dev/null -w '%{redirect_url}' "$DRED/auth/stub/login")
case "$AUTH" in "$STUB"/authorize\?*) ;; *) fail "login did not redirect to the stub: $AUTH" ;; esac
echo "$AUTH" | grep -q "code_challenge_method=S256" || fail "no PKCE"
CB=$(curl -s -o /dev/null -w '%{redirect_url}' -X POST "$AUTH&subject=1001")
case "$CB" in "$DRED"/auth/stub/callback\?*) ;; *) fail "stub did not return to DRED: $CB" ;; esac
[ "$(code "$CB")" = 303 ] || fail "callback refused"
c "$DRED/account" | grep -q "dred.admin" || fail "not signed in as admin"
ok "OIDC sign-in through the stub (PKCE), admin from config"
[ "$(code "$CB")" = 400 ] || fail "callback replay accepted"
ok "callback replay refused"

CSRF=$(awk '$6 == "dred_csrf" {print $7}' "$JAR")
[ -n "$CSRF" ] || fail "no csrf cookie"

# Staff pages need 2-step verification: turn it on, with the stub as the authenticator app.
case "$(c -o /dev/null -w '%{redirect_url}' "$DRED/projects/new")" in "$DRED"/account/2fa\?need=1*) ;; *) fail "staff page without 2-step not sent to turn it on" ;; esac
KEY=$(c "$DRED/account/2fa" | sed -n 's/.*data-secret="\([A-Z2-7]*\)".*/\1/p')
[ -n "$KEY" ] || fail "no 2-step key on the enrolment page"
c -X POST "$DRED/account/2fa" --data-urlencode "csrf=$CSRF" -d action=on -d code="$("$BIN/oidcstub" -totp "$KEY")" | grep -q 'id="recovery-codes"' || fail "turning 2-step on"
ok "2-step: staff are sent to turn it on; turned on with a code"
[ "$(code -X POST "$DRED/projects" --data-urlencode "csrf=$CSRF" -d id=e2e-addon -d name=E2E -d kind=addon \
	-d license=MIT -d state=listed --data-urlencode "summary=An end-to-end test addon")" = 303 ] || fail "create project"
ok "staff created project e2e-addon"

# A project on the forge: its repository is made with it, public while the project is.
[ "$(code -X POST "$DRED/projects" --data-urlencode "csrf=$CSRF" -d id=e2e-forged -d name="E2E Forged" -d kind=addon \
	-d license=MIT -d state=listed -d host=forge --data-urlencode "summary=Kept on the forge")" = 303 ] || fail "create project on the forge: $(tail -3 "$WORK/dred.log")"
c "$DRED/p/e2e-forged" | grep -q "href=\"$FORGE/projects/e2e-forged\"" || fail "the project page does not link its repository"
git clone -q "$FORGE/projects/e2e-forged.git" "$WORK/clone" 2>"$WORK/clone.log" || fail "clone: $(cat "$WORK/clone.log")"
[ -f "$WORK/clone/README.md" ] || fail "the new repository has no first commit"
ok "forge: project e2e-forged has a public repository, cloned anonymously"
[ "$(code -X POST "$DRED/p/e2e-forged/state" --data-urlencode "csrf=$CSRF" -d state=hidden -d reason=e2e)" = 303 ] || fail "hide"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$FORGE/projects/e2e-forged")" = 404 ] || fail "a hidden project's repository is still public"
[ "$(code -X POST "$DRED/p/e2e-forged/state" --data-urlencode "csrf=$CSRF" -d state=listed -d reason=e2e)" = 303 ] || fail "list again"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$FORGE/projects/e2e-forged")" = 200 ] || fail "a listed project's repository stays private"
ok "forge: hiding the project hides its repository; listing shows it again"

# Sign in to the forge with the DRED account: a handle is chosen once on the way.
FJAR=$WORK/forge-cookies
fc() { curl -s -b "$FJAR" -c "$FJAR" "$@"; }
AUTHZ=$(fc -o /dev/null -w '%{redirect_url}' "$FORGE/user/oauth2/DRED")
case "$AUTHZ" in "$DRED"/oauth/authorize\?*) ;; *) fail "the forge did not send the sign-in to DRED: $AUTHZ $(tail -3 "$WORK/forgejo.log")" ;; esac
case "$(c -o /dev/null -w '%{redirect_url}' "$AUTHZ")" in "$DRED"/account/handle\?return=*) ;; *) fail "no handle asked for" ;; esac
[ "$(code -X POST "$DRED/account/handle" --data-urlencode "csrf=$CSRF" -d handle=kaihanga --data-urlencode "return=${AUTHZ#"$DRED"}")" = 303 ] || fail "choose a handle"
CB=$(c -o /dev/null -w '%{redirect_url}' "$AUTHZ")
case "$CB" in "$FORGE"/user/oauth2/DRED/callback\?*code=*) ;; *) fail "DRED did not return a code to the forge: $CB" ;; esac
fc -o /dev/null "$CB"
fc "$FORGE/" | grep -q 'kaihanga' || fail "not signed in to the forge: $(tail -5 "$WORK/forgejo.log")"
ok "forge: signed in with DRED as kaihanga (handle chosen once, 2-step from DRED)"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: token $FORGE_TOKEN" "$FORGE/api/v1/repos/projects/e2e-forged/collaborators/kaihanga")" = 204 ] || fail "the owner is not a collaborator"
ok "forge: the project's owner is a collaborator with write access"

# Upload: the fixture zip names bezgelor-field-kit in dred.json, so it is refused for e2e-addon...
ZIP=$WORK/fk.zip
curl -fs -o "$ZIP" "$DRED/p/bezgelor-field-kit/v/1.1.14/download" || fail "download"
SUM=$(sha256sum "$ZIP" | cut -d' ' -f1)
HDR=$(curl -sI "$DRED/p/bezgelor-field-kit/v/1.1.14/download" | tr -d '\r' | awk -F': ' 'tolower($1) == "x-checksum-sha256" {print $2}')
[ "$SUM" = "$HDR" ] || fail "checksum header $HDR does not match the file $SUM"
ok "download matches X-Checksum-Sha256 ($SUM)"
[ "$(code -X POST "$DRED/p/e2e-addon/releases" -F "csrf=$CSRF" -F "file=@$ZIP")" = 422 ] || fail "foreign zip accepted"
ok "upload of another project's zip refused"
# ...and taken for the Field Kit itself only as a new version, so the same version is a conflict.
[ "$(code -X POST "$DRED/p/bezgelor-field-kit/releases" -F "csrf=$CSRF" -F "file=@$ZIP")" = 409 ] || fail "duplicate version accepted"
ok "upload of an existing version refused (409)"
[ "$(code -X POST "$DRED/p/bezgelor-field-kit/releases" -F "file=@$ZIP")" = 403 ] || fail "upload without csrf accepted"
ok "upload without the CSRF token refused"

# The read API, downloads counted.
c "$DRED/api/v1/projects/bezgelor-field-kit/releases/1.1.14" | grep -q "\"sha256\": \"$SUM\"" || fail "API release sha"
c "$DRED/api/v1/projects/bezgelor-field-kit/releases/1.1.14" | grep -q '"downloads": 1' || fail "download not counted once"
ok "API release carries the SHA-256; the GET was counted, the HEAD was not"
c "$DRED/api/v1/projects/bezgelor-field-kit/releases/1.1.14" | grep -q '"signature": "' || fail "the seeded release is not signed"
c "$DRED/api/v1/key" | grep -q '"algorithm": "ed25519"' || fail "no public key"
grep -q '"project":"bezgelor-field-kit"' "$WORK/signed.log" || fail "the signing service did not log the record"
ok "the release carries a signed record, the key is published, the service logged it"
c "$DRED/api/v1/projects?q=e2e" | grep -q '"total": 2' || fail "search"
ok "API search finds e2e-addon and e2e-forged"
c "$DRED/staff/audit" | grep -q "project.create" || fail "audit"
ok "audit log holds project.create"

# A second sign-in stops for the 2-step code; the code finishes it.
JAR2=$WORK/cookies2
AUTH=$(curl -s -b "$JAR2" -c "$JAR2" -o /dev/null -w '%{redirect_url}' "$DRED/auth/stub/login")
CB=$(curl -s -o /dev/null -w '%{redirect_url}' -X POST "$AUTH&subject=1001")
[ "$(curl -s -b "$JAR2" -c "$JAR2" -o /dev/null -w '%{redirect_url}' "$CB")" = "$DRED/signin/2fa?return=%2F" ] || fail "second sign-in did not ask for the code"
[ "$(curl -s -b "$JAR2" -c "$JAR2" -o /dev/null -w '%{http_code}' "$DRED/staff/audit")" = 303 ] || fail "pending sign-in reached a staff page"
curl -s -b "$JAR2" -c "$JAR2" -o /dev/null "$DRED/signin/2fa"
CSRF2=$(awk '$6 == "dred_csrf" {print $7}' "$JAR2")
NEXT=$(( $(date +%s) + 30 ))
[ "$(curl -s -b "$JAR2" -c "$JAR2" -o /dev/null -w '%{http_code}' -X POST "$DRED/signin/2fa" --data-urlencode "csrf=$CSRF2" -d return=/staff/audit -d code="$("$BIN/oidcstub" -totp "$KEY" -at "$NEXT")")" = 303 ] || fail "2-step code refused"
[ "$(curl -s -b "$JAR2" -c "$JAR2" -o /dev/null -w '%{http_code}' "$DRED/staff/audit")" = 200 ] || fail "not signed in after the code"
ok "2-step: a second sign-in waits for the code, then is in"

# Sign out.
[ "$(code -X POST "$DRED/signout" -d "csrf=$CSRF")" = 303 ] || fail "sign-out"
[ "$(code "$DRED/staff/audit")" = 303 ] || fail "still signed in"
ok "sign-out"
echo "E2E PASS"
