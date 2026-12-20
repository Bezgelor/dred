#!/bin/sh
# Capture the rendered pages from the real binaries, signed in as the
# configured admin, and print them as one base64 tar between markers, so a
# run on a remote box can bring them back for a visual check.
# Usage: make build && scripts/pages.sh > pages.b64
set -eu

BIN=${BIN:-bin}
WORK=$(mktemp -d)
OUT=$WORK/pages
mkdir -p "$OUT"
JAR=$WORK/cookies
DRED=http://127.0.0.1:18081
STUB=http://127.0.0.1:19001
PIDS=""
cleanup() { for p in $PIDS; do kill "$p" 2>/dev/null || true; done; }
trap cleanup EXIT

cat > "$WORK/dred.json" <<EOT
{"listen": "127.0.0.1:18081", "base_url": "$DRED", "data_dir": "$WORK/data", "local_passwords": true,
 "admins": ["stub:1001"], "bezgelor": {"enabled": true},
 "providers": [{"name": "stub", "label": "Bezgelor", "type": "oidc", "issuer": "$STUB", "client_id": "dred", "client_secret": "dev-secret"}]}
EOT

"$BIN/oidcstub" -addr 127.0.0.1:19001 >"$WORK/stub.log" 2>&1 &
PIDS="$PIDS $!"
"$BIN/dred" migrate -config "$WORK/dred.json" >&2
"$BIN/dred" seed-fieldkit -config "$WORK/dred.json" >&2
"$BIN/dred" serve -config "$WORK/dred.json" >"$WORK/dred.log" 2>&1 &
PIDS="$PIDS $!"
for i in $(seq 50); do curl -fs "$DRED/healthz" >/dev/null 2>&1 && break; sleep 0.1; done

c() { curl -s -b "$JAR" -c "$JAR" "$@"; }
get() { c "$DRED$2" > "$OUT/$1.html"; }

# Anonymous views.
get home /
get getapp-none /get
mkdir -p "$WORK/data/app"
head -c 3962698 /dev/zero > "$WORK/data/app/DRED_0.1.0_x64-setup.exe"
head -c 84683256 /dev/zero > "$WORK/data/app/DRED_0.1.0_amd64.AppImage"
get getapp /get
get browse "/projects"
get browse-search "/projects?q=field&channel=release&api=16"
get browse-empty "/projects?q=no-such-addon"
get project /p/bezgelor-field-kit
get release /p/bezgelor-field-kit/v/1.1.14
get signin /signin
get notfound /p/no-such-project
c "$DRED/static/dred.css" > "$OUT/dred.css"

# Signed in as the admin.
AUTH=$(c -o /dev/null -w '%{redirect_url}' "$DRED/auth/stub/login")
CB=$(curl -s -o /dev/null -w '%{redirect_url}' -X POST "$AUTH&subject=1001")
c -o /dev/null "$CB"
get account /account
get account-2fa /account/2fa
# Turn 2-step on (staff pages need it), with the stub as the authenticator app.
CSRF=$(awk '$6 == "dred_csrf" {print $7}' "$JAR")
KEY=$(c "$DRED/account/2fa" | sed -n 's/.*data-secret="\([A-Z2-7]*\)".*/\1/p')
c -X POST "$DRED/account/2fa" --data-urlencode "csrf=$CSRF" -d action=on -d code="$("$BIN/oidcstub" -totp "$KEY")" > "$OUT/account-2fa-on.html"
get account-2fa-manage /account/2fa
get staff-new /projects/new
# More projects, so that browse has something to sort and filter.
add() { c -o /dev/null -X POST "$DRED/projects" --data-urlencode "csrf=$CSRF" -d kind="$2" -d license="$3" -d state=listed --data-urlencode "name=$1" \
	--data-urlencode "author=$4" --data-urlencode "categories=$5" --data-urlencode "summary=$6" -d external_url=https://example.org/mod; }
add "Better Quest Log" addon MIT "Quill" "quests, ui" "Quests sorted by distance, with a small map."
add "Auction House Helper With A Long Name" addon GPL-3.0-only "Someone With A Long Name (theirs)" "auction, economy, ui" "Prices, history and one-click relisting for people who live at the auction house."
add "Raid Frames" addon GPL-3.0-only "" "group, raid, unit-frames" "Compact frames for forty."
add "Shadows" native MIT "Maker" "graphics" "Sharper shadows."
get browse-more "/projects"
get browse-cards "/projects?view=cards&category=ui"
get edit /p/better-quest-log/edit
for f in browse categories newproject queue home; do c "$DRED/static/$f.js" > "$OUT/$f.js"; done
get upload /p/bezgelor-field-kit/upload
get audit /staff/audit
get home-staff /

# A second sign-in, stopped at the 2-step code.
JAR=$WORK/cookies2
AUTH=$(c -o /dev/null -w '%{redirect_url}' "$DRED/auth/stub/login")
CB=$(curl -s -o /dev/null -w '%{redirect_url}' -X POST "$AUTH&subject=1001")
c -o /dev/null "$CB"
get signin-2fa "/signin/2fa?return=%2F"

echo "-----BEGIN PAGES-----"
tar -C "$OUT" -czf - . | base64
echo "-----END PAGES-----"
