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
[webhook]
ALLOWED_HOST_LIST = loopback
[actions]
ENABLED = true
[migrations]
ALLOW_LOCALNETWORKS = true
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
FORGE_HOOK_SECRET=e2e-forge-hook-secret-0123456789abcdef

cat > "$WORK/dred.json" <<EOF
{"listen": "127.0.0.1:18080", "base_url": "$DRED", "data_dir": "$WORK/data", "local_passwords": true,
 "admins": ["stub:1001"], "bezgelor": {"enabled": true}, "signer_socket": "$WORK/signer.sock",
 "forge": {"url": "$FORGE", "token": "$FORGE_TOKEN", "client_secret": "$FORGE_SECRET", "source_id": $FORGE_SOURCE,
   "hook_secret": "$FORGE_HOOK_SECRET", "mirror_hosts": ["localhost:13000"]},
 "providers": [{"name": "stub", "label": "Bezgelor", "type": "oidc", "issuer": "$STUB", "client_id": "dred", "client_secret": "dev-secret"}]}
EOF

"$BIN/oidcstub" -addr 127.0.0.1:19000 >"$WORK/stub.log" 2>&1 &
PIDS="$PIDS $!"
"$BIN/dred" signer init -key "$WORK/signer.key" | grep -q "key id" || fail "signer init"
[ "$("$BIN/dred" signer init -key "$WORK/signer.key" 2>&1 | grep -c 'file exists')" = 1 ] || fail "signer init overwrote a key"
"$BIN/dred" signer serve -key "$WORK/signer.key" -socket "$WORK/signer.sock" -log "$WORK/signed.log" >"$WORK/signer.log" 2>&1 &
SIGNER=$!
PIDS="$PIDS $SIGNER"
for i in $(seq 50); do [ -S "$WORK/signer.sock" ] && break; sleep 0.1; done
[ -S "$WORK/signer.sock" ] || fail "the signing service did not start: $(cat "$WORK/signer.log")"
ok "signer: key made once, service listening on its socket"
"$BIN/dred" migrate -config "$WORK/dred.json" >"$WORK/migrate.log" 2>&1; grep -q "schema at version 27" "$WORK/migrate.log" || fail "migrate: $(cat "$WORK/migrate.log")"
ok "migrate: schema at version 27"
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
c "$DRED/api/v1/projects?q=field" | grep -q '"release": "1.1.14"' || fail "API list gives no latest version"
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

# A signed tag pushed by the owner builds the release: the forge's webhook
# reaches DRED, DRED starts its own workflow, and the job (played here: the test
# run has no runner yet) fetches the source with its one-time token and sends
# the zip back. The owner's key is on their forge account, under the noreply
# address the forge knows them by; an unsigned tag is refused.
api() { curl -fs -H "Authorization: token $FORGE_TOKEN" "$FORGE/api/v1$1"; }
api /repos/dred-ci/builder/contents/.forgejo/workflows/build.yml | grep -q '"name":"build.yml"' || fail "DRED did not put its build workflow on the forge"
api /orgs/projects/hooks | grep -q "\"url\":\"$DRED/hooks/forge\"" || fail "DRED did not set the forge's webhook"
ok "forge: DRED's build workflow and tag webhook are in place"
OWNER_TOKEN=$(fj admin user generate-access-token --username kaihanga --token-name e2e-owner --scopes write:repository,write:user --raw 2>/dev/null | tail -n 1)
case "$OWNER_TOKEN" in *[!0-9a-f]* | "") fail "owner token";; esac
OWNER_EMAIL=kaihanga@users.noreply.forge.invalid
export GNUPGHOME="$WORK/gnupg"
mkdir -m 700 "$GNUPGHOME"
gpg --batch --pinentry-mode loopback --passphrase "" --quick-gen-key "Kaihanga <$OWNER_EMAIL>" ed25519 sign never 2>"$WORK/gpg.log" || fail "gpg key: $(cat "$WORK/gpg.log")"
GPGKEY=$(gpg --list-keys --with-colons "$OWNER_EMAIL" | awk -F: '/^fpr/ {print $10; exit}')
gpg --armor --export "$OWNER_EMAIL" | python3 -c 'import json,sys; print(json.dumps({"armored_public_key": sys.stdin.read()}))' >"$WORK/gpgkey.json"
curl -fs -H "Authorization: token $OWNER_TOKEN" -H "Content-Type: application/json" -d "@$WORK/gpgkey.json" "$FORGE/api/v1/user/gpg_keys" | grep -q '"can_sign":true' || fail "the owner's key was not added to the forge"
ok "forge: the owner's signing key is on their forge account"
SRC=$WORK/forged
git clone -q "http://kaihanga:$OWNER_TOKEN@localhost:13000/projects/e2e-forged.git" "$SRC" 2>"$WORK/clone.log" || fail "clone as the owner: $(cat "$WORK/clone.log")"
printf '<Addon Name="E2EForged" Version="1.0.0" APIVersion="16" Author="Kaihanga"/>\n' >"$SRC/toc.xml"
printf -- '-- built on the forge\n' >"$SRC/E2EForged.lua"
g() { git -C "$SRC" -c user.name=Kaihanga -c user.email="$OWNER_EMAIL" -c user.signingkey="$GPGKEY" "$@"; }
g add toc.xml E2EForged.lua && g commit -q -m "First release" || fail "commit"
g tag -a v0.9.0 -m "unsigned" && g push -q origin main v0.9.0 2>"$WORK/push.log" || fail "push: $(cat "$WORK/push.log")"
for i in $(seq 50); do c "$DRED/staff/audit" | grep -q "not signed with a key" && break; sleep 0.2; done
c "$DRED/staff/audit" | grep -q "not signed with a key" || fail "an unsigned tag was not refused: $(tail -3 "$WORK/dred.log")"
ok "forge: an unsigned tag is refused, and nothing is built"
g tag -s v1.0.0 -m "Fixed the quest list." && g push -q origin v1.0.0 2>"$WORK/push.log" || fail "signed tag: $(cat "$WORK/push.log")"
RUN=""
for i in $(seq 50); do RUN=$(api "/repos/dred-ci/builder/actions/runs" | python3 -c 'import json,sys; r=json.load(sys.stdin)["workflow_runs"]; print(r[0]["event_payload"] if r else "")'); [ -n "$RUN" ] && break; sleep 0.2; done
[ -n "$RUN" ] || fail "no build started on the forge: $(grep -i build "$WORK/dred.log" | tail -3)"
BUILD=$(echo "$RUN" | python3 -c 'import json,sys; print(json.load(sys.stdin)["inputs"]["build"])')
JOBTOKEN=$(echo "$RUN" | python3 -c 'import json,sys; print(json.load(sys.stdin)["inputs"]["token"])')
FOLDER=$(echo "$RUN" | python3 -c 'import json,sys; print(json.load(sys.stdin)["inputs"]["folder"])')
[ "$FOLDER" = E2EForged ] || fail "the build's folder is $FOLDER"
ok "forge: signed tag v1.0.0 pushed by the owner started DRED's build $BUILD on the forge"
JOB=$WORK/job
mkdir -p "$JOB/src"
curl -fs -H "Authorization: Bearer $JOBTOKEN" -o "$JOB/src.tar.gz" "$DRED/forge/builds/$BUILD/source" || fail "the job could not fetch the source"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer wrong" "$DRED/forge/builds/$BUILD/source")" = 401 ] || fail "the source without the build's token"
tar -xzf "$JOB/src.tar.gz" -C "$JOB/src" --strip-components=1 || fail "the source archive"
[ -f "$JOB/src/toc.xml" ] || fail "the source has no toc.xml"
python3 - "$JOB/src" "$FOLDER" "$JOB/release.zip" <<'PY' || fail "zip the build"
import os, sys, zipfile
src, folder, out = sys.argv[1:]
with zipfile.ZipFile(out, "w") as z:
    for root, dirs, files in os.walk(src):
        dirs[:] = [d for d in dirs if not d.startswith(".")]
        for f in files:
            if not f.startswith("."):
                p = os.path.join(root, f)
                z.write(p, os.path.join(folder, os.path.relpath(p, src)))
PY
curl -s -H "Authorization: Bearer $JOBTOKEN" -F "file=@$JOB/release.zip" -F "log=built by the e2e run" "$DRED/forge/builds/$BUILD/result" | grep -q '"state":"succeeded"' || fail "the build's result was not taken: $(tail -3 "$WORK/dred.log")"
c "$DRED/api/v1/projects/e2e-forged/releases/1.0.0" | grep -Fq '"changelog": "Fixed the quest list."' || fail "expected the signed tag message without its signature"
c "$DRED/api/v1/projects/e2e-forged/releases/1.0.0" | grep -q '"signature": "' || fail "the built release is not published and signed"
c "$DRED/api/v1/projects/e2e-forged/releases/1.0.0" | grep -q "\"source_sha256\": \"$(sha256sum "$JOB/src.tar.gz" | cut -d' ' -f1)\"" || fail "the API does not give the build's source hash"
[ "$(curl -fs "$DRED/p/e2e-forged/v/1.0.0/build.log")" = "built by the e2e run" ] || fail "the build log is not published"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $JOBTOKEN" "$DRED/forge/builds/$BUILD/source")" = 410 ] || fail "the job's token works after the build"
ok "forge: the build's result became release 1.0.0 of e2e-forged, signed; its token is spent"

# The same owner can read the history but cannot push while archived.
for action in archive restore; do
    [ "$(code -X POST "$DRED/p/e2e-forged/edit" --data-urlencode "csrf=$CSRF" \
        -d archive_action="$action" --data-urlencode "archive_reason=Now in the game")" = 303 ] || fail "$action addon"
    git ls-remote "$FORGE/projects/e2e-forged.git" HEAD >/dev/null || fail "read source after $action"
    download=$(curl -s -o /dev/null -w '%{http_code}' "$DRED/p/e2e-forged/v/1.0.0/download")
    if [ "$action" = archive ]; then
        [ "$download" = 410 ] || fail "archived download returned $download"
        c "$DRED/p/e2e-forged" | grep -q "Now in the game" || fail "archive reason missing"
        if g push -q origin HEAD:refs/heads/archive-test 2>"$WORK/archive.log"; then fail "owner can push to archived source"; fi
    else
        [ "$download" = 200 ] || fail "restored download returned $download"
        g push -q origin HEAD:refs/heads/archive-test 2>"$WORK/restore.log" || fail "owner cannot push after restore"
    fi
done
ok "archive blocks downloads and owner pushes, restore allows both again"

# A native client mod kept on the forge (spec 1.4): a moderator sets its recipe
# and files, a signed tag runs the native workflow, and the release waits for a
# person, who approves it.
api /repos/dred-ci/builder/contents/.forgejo/workflows/native-meson-mingw64.yml | grep -q '"name":"native-meson-mingw64.yml"' || fail "DRED did not put its native workflow on the forge"
[ "$(code -X POST "$DRED/projects" --data-urlencode "csrf=$CSRF" -d id=e2e-native -d name="E2E Native" -d kind=native \
	-d license=MIT -d state=listed -d host=forge --data-urlencode "summary=A native mod built by DRED")" = 303 ] || fail "create a native project on the forge"
[ "$(code -X POST "$DRED/p/e2e-native/native" --data-urlencode "csrf=$CSRF" -d recipe=meson-mingw64 -d client_build=16042 \
	--data-urlencode "files=build/version.dll -> version.dll")" = 303 ] || fail "native build settings"
NSRC=$WORK/native
git clone -q "http://kaihanga:$OWNER_TOKEN@localhost:13000/projects/e2e-native.git" "$NSRC" 2>"$WORK/clone.log" || fail "clone the native project: $(cat "$WORK/clone.log")"
printf "project('e2e-native', 'c', version : '1.0.0')\n" >"$NSRC/meson.build"
ng() { git -C "$NSRC" -c user.name=Kaihanga -c user.email="$OWNER_EMAIL" -c user.signingkey="$GPGKEY" "$@"; }
ng add meson.build && ng commit -q -m "First release" && ng tag -s v1.0.0 -m "1.0.0" && ng push -q origin main v1.0.0 2>"$WORK/push.log" || fail "native push: $(cat "$WORK/push.log")"
NRUN=""
for i in $(seq 50); do NRUN=$(api "/repos/dred-ci/builder/actions/runs" | python3 -c '
import json,sys
for r in json.load(sys.stdin)["workflow_runs"]:
    p = json.loads(r["event_payload"])
    if "files" in p.get("inputs", {}):
        print(r["event_payload"]); break'); [ -n "$NRUN" ] && break; sleep 0.2; done
[ -n "$NRUN" ] || fail "no native build started on the forge: $(grep -i build "$WORK/dred.log" | tail -3)"
NIN() { echo "$NRUN" | python3 -c "import json,sys; print(json.load(sys.stdin)['inputs']['$1'])"; }
[ "$(NIN files)" = build/version.dll ] && [ "$(NIN version)" = 1.0.0 ] || fail "native dispatch inputs: $NRUN"
NBUILD=$(NIN build)
NTOKEN=$(NIN token)
ok "forge: signed tag v1.0.0 of e2e-native started the native workflow (build $NBUILD)"
mkdir -p "$JOB/native/build"
curl -fs -H "Authorization: Bearer $NTOKEN" -o "$JOB/native.tar.gz" "$DRED/forge/builds/$NBUILD/source" || fail "the native job could not fetch the source"
printf 'MZ e2e native mod\n' >"$JOB/native/build/version.dll"
(cd "$JOB/native" && python3 -c 'import zipfile; z=zipfile.ZipFile("../native.zip","w"); z.write("build/version.dll"); z.close()') || fail "zip the native build"
curl -s -H "Authorization: Bearer $NTOKEN" -F "file=@$JOB/native.zip" -F "log=meson by the e2e run" "$DRED/forge/builds/$NBUILD/result" | grep -q '"state":"succeeded"' || fail "the native result was not taken: $(tail -3 "$WORK/dred.log")"
DLLSUM=$(sha256sum "$JOB/native/build/version.dll" | cut -d' ' -f1)
[ "$(curl -s -o /dev/null -w '%{http_code}' "$DRED/api/v1/projects/e2e-native/releases/1.0.0")" = 404 ] || fail "a native release is public before review"
HELD=$(c "$DRED/staff/queue" | sed -n 's/.*id="held-\([0-9]*\)".*/\1/p' | head -1)
c "$DRED/staff/queue" | grep -q "A first release: read the whole source" || fail "the native release is not in the queue with its source: $(tail -3 "$WORK/dred.log")"
[ "$(code -X POST "$DRED/staff/queue/$HELD" --data-urlencode "csrf=$CSRF" -d action=approve)" = 303 ] || fail "approve the native release"
NREL=$(c "$DRED/api/v1/projects/e2e-native/releases/1.0.0")
echo "$NREL" | python3 -c '
import json,sys
r = json.load(sys.stdin)
assert r["state"] == "published" and r["client_build"] == 16042 and r.get("signed"), r
assert [f["name"] for f in r["files"]] == ["version.dll"] and r["files"][0]["sha256"] == sys.argv[1], r["files"]' "$DLLSUM" || fail "the native release in the API: $NREL"
ok "forge: the native build became release 1.0.0 of e2e-native, held, approved by a person, signed, its files listed"

# Use the actual signed build as an optional component of a Lua addon.
[ "$(code -X POST "$DRED/p/e2e-native/components" --data-urlencode "csrf=$CSRF" -d setting=component -d enabled=on -d windows=on -d linux=on -d conflicts=extra/version.dll)" = 303 ] || fail "register component"
[ "$(code -X POST "$DRED/p/bezgelor-field-kit/components" --data-urlencode "csrf=$CSRF" -d setting=offer -d id=e2e-native -d enabled=on -d windows=on -d preselected=on)" = 303 ] || fail "offer component"
c "$DRED/api/v1/projects/bezgelor-field-kit" | python3 -c '
import json,sys
offer, = json.load(sys.stdin)["components"]
assert offer["id"] == "e2e-native" and offer["preselected"], offer
assert offer["rules"] == {"windows": True, "linux": False, "conflicts": ["extra/version.dll"]}, offer' || fail "component rules"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$DRED/p/e2e-native")" = 404 ] || fail "component has its own public page"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$DRED/p/e2e-native/v/1.0.0/download")" = 200 ] || fail "signed component not downloadable"
c "$DRED/api/v1/projects?q=e2e-native" | grep -q '"total": 0' || fail "component visible in search"
[ "$(code -X POST "$DRED/p/e2e-native/components" --data-urlencode "csrf=$CSRF" -d setting=component)" = 303 ] || fail "restore standalone listing"
c "$DRED/api/v1/projects/bezgelor-field-kit" | grep -q '"components"' && fail "recommendation survived unregistering"
ok "native component offered on selected systems only and downloadable without a standalone page"

# A discovery listing whose source lives elsewhere is mirrored onto the forge
# (here the source is e2e-native's public repository) and built from a tag.
[ "$(code -X POST "$DRED/projects" --data-urlencode "csrf=$CSRF" -d id=e2e-mirror -d name="E2E Mirror" -d kind=native -d license=MIT \
	-d state=listed --data-urlencode "external_url=https://example.org/e2e-mirror")" = 303 ] || fail "create a discovery listing"
[ "$(code -X POST "$DRED/p/e2e-mirror/native" --data-urlencode "csrf=$CSRF" -d recipe=meson-mingw64 -d client_build=16042 \
	--data-urlencode "files=build/version.dll -> version.dll" --data-urlencode "mirror=$FORGE/projects/e2e-native")" = 303 ] || fail "mirror the listing: $(tail -3 "$WORK/dred.log")"
api /repos/projects/e2e-mirror | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["mirror"], r' || fail "the forge has no mirror of the listing's source"
c "$DRED/api/v1/projects/e2e-mirror" | grep -q '"discovery"' && fail "the mirrored listing is still a discovery listing"
ok "forge: discovery listing e2e-mirror is now a mirror of its source on the forge, keeping its id"
[ "$(code -X POST "$DRED/p/e2e-mirror/native/build" --data-urlencode "csrf=$CSRF" -d tag=v1.0.0)" = 303 ] || fail "build a tag of the mirror"
MRUN=""
for i in $(seq 100); do MRUN=$(api "/repos/dred-ci/builder/actions/runs" | python3 -c '
import json,sys
for r in json.load(sys.stdin)["workflow_runs"]:
    p = json.loads(r["event_payload"])
    if "files" in p.get("inputs", {}) and p["inputs"]["build"] != sys.argv[1]:
        print(r["event_payload"]); break' "$NBUILD"); [ -n "$MRUN" ] && break; sleep 0.3; done
[ -n "$MRUN" ] || fail "no build of the mirror started: $(grep -i -E 'mirror|build' "$WORK/dred.log" | tail -3)"
MBUILD=$(echo "$MRUN" | python3 -c "import json,sys; print(json.load(sys.stdin)['inputs']['build'])")
MTOKEN=$(echo "$MRUN" | python3 -c "import json,sys; print(json.load(sys.stdin)['inputs']['token'])")
curl -fs -H "Authorization: Bearer $MTOKEN" -o "$JOB/mirror.tar.gz" "$DRED/forge/builds/$MBUILD/source" || fail "the mirror job could not fetch the source"
tar -tzf "$JOB/mirror.tar.gz" | grep -q '/meson.build$' || fail "the mirror's source lacks the synced meson.build"
curl -s -H "Authorization: Bearer $MTOKEN" -F "file=@$JOB/native.zip" -F "log=meson by the e2e run" "$DRED/forge/builds/$MBUILD/result" | grep -q '"state":"succeeded"' || fail "the mirror build's result was not taken"
c "$DRED/staff/queue" | grep -q 'href="/p/e2e-mirror/v/1.0.0"' || fail "the mirror's release is not in the review queue"
ok "forge: tag v1.0.0 of the mirror was synced, built and held for review"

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

# The key changes: the service restarts with another one and the same log, and
# sign-again moves the catalogue to it.
kill "$SIGNER" && wait "$SIGNER" 2>/dev/null || true
"$BIN/dred" signer init -key "$WORK/signer2.key" >"$WORK/signer2.txt" || fail "a second key"
KEY2=$(awk '/^key id/ {print $3}' "$WORK/signer2.txt")
rm -f "$WORK/signer.sock"
"$BIN/dred" signer serve -key "$WORK/signer2.key" -socket "$WORK/signer.sock" -log "$WORK/signed.log" >>"$WORK/signer.log" 2>&1 &
PIDS="$PIDS $!"
for i in $(seq 50); do [ -S "$WORK/signer.sock" ] && break; sleep 0.1; done
"$BIN/dred" sign-again -config "$WORK/dred.json" >"$WORK/again.txt" || fail "sign-again: $(cat "$WORK/again.txt")"
grep -q "would sign  bezgelor-field-kit" "$WORK/again.txt" || fail "sign-again lists nothing: $(cat "$WORK/again.txt")"
c "$DRED/api/v1/projects/bezgelor-field-kit/releases" | grep -q "$KEY2" && fail "listing changed a signature"
"$BIN/dred" sign-again -config "$WORK/dred.json" -yes >"$WORK/again.txt" || fail "sign-again -yes: $(cat "$WORK/again.txt")"
c "$DRED/api/v1/projects/bezgelor-field-kit/releases" | grep -q "$KEY2" || fail "the release does not carry the new key"
"$BIN/dred" sign-again -config "$WORK/dred.json" | grep -q " 0 were not" || fail "sign-again left some unsigned"
ok "sign-again: the published releases moved to a new key"
c "$DRED/api/v1/projects?q=e2e" | grep -q '"total": 4' || fail "search"
ok "API search finds e2e-addon, e2e-forged, e2e-native and e2e-mirror"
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

# A desktop plugin shares project discovery, but an old app must not fetch its zip.
"$BIN/dred" publish-plugin -owner stub:1001 -config "$WORK/dred.json" "$(dirname "$0")/plugins/legacy/bezgelor-server.json" | grep -q 'Plugin published' || fail "plugin publish"
"$BIN/dred" publish-plugin -owner stub:1001 -config "$WORK/dred.json" "$(dirname "$0")/plugins/legacy/bezgelor-server.json" | grep -q 'already listed' || fail "plugin duplicate"
c "$DRED/api/v1/projects?kind=plugin&api=16" | grep -q '"id": "bezgelor-server"' || fail "plugin discovery"
PLUGIN="$DRED/p/bezgelor-server/v/1.0.1/download"
[ "$(code -A dred-app/0.1.2 "$PLUGIN")" = 426 ] || fail "old app downloaded a plugin"
[ "$(code -A dred-app/0.2.1 "$PLUGIN")" = 200 ] || fail "compatible app refused"
ok "signed plugin publishing, discovery and compatibility"

# Sign out.
[ "$(code -X POST "$DRED/signout" -d "csrf=$CSRF")" = 303 ] || fail "sign-out"
[ "$(code "$DRED/staff/audit")" = 303 ] || fail "still signed in"
ok "sign-out"
echo "E2E PASS"
