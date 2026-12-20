#!/bin/bash
# Builds one tag of a native client mod and sends it to DRED (spec 1.4.2 and 7).
# An administrator starts it with what "dred build-native" printed:
#   BUILD, TOKEN, RECIPE, VERSION, FILES, and DRED_URL.
# The mod's own code runs only inside a container that has no network, no
# privileges and no sight of the token; this script moves the source in and the
# result out. DRED holds the result until a person has reviewed it, then signs it.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ $BUILD =~ ^[0-9]+$ && $TOKEN =~ ^[A-Za-z0-9_-]+$ && $RECIPE =~ ^[a-z0-9-]+$ && $VERSION =~ ^[0-9A-Za-z.+-]+$ && $FILES =~ ^[A-Za-z0-9._/\ -]+$ ]] || { echo "a parameter is missing or malformed"; exit 2; }
recipe=internal/web/recipes/$RECIPE.sh
[ -f "$recipe" ] || { echo "no recipe $RECIPE"; exit 2; }
work=$(mktemp -d); mkdir "$work/in" "$work/out"; chmod 755 "$work" "$work/in"; chmod 777 "$work/out"
auth() { printf 'header = "Authorization: Bearer %s"\n' "$TOKEN"; }

docker build -t dred-native ci/native
curl -fsS -K <(auth) -o "$work/in/src.tar.gz" "$DRED_URL/forge/builds/$BUILD/source"
install -m 644 "$recipe" "$work/in/recipe.sh"

ok=1
docker run --rm --network none --cap-drop ALL --security-opt no-new-privileges --pids-limit 2000 --memory 6g \
  -v "$work/in:/in:ro" -v "$work/out:/out" -e VERSION="$VERSION" -e FILES="$FILES" dred-native \
  bash -c 'cp /in/src.tar.gz . && sh /in/recipe.sh && cp release.zip /out/release.zip' 2>&1 | tee "$work/build.log" || ok=0
# DRED takes a log of at most 1 MB; its end says why a build failed.
tail -c 1000000 "$work/build.log" > "$work/log"

if [ $ok = 1 ] && [ -f "$work/out/release.zip" ] && [ ! -L "$work/out/release.zip" ]; then
  curl -sS --fail-with-body -K <(auth) -F "file=@$work/out/release.zip" -F "log=@$work/log" "$DRED_URL/forge/builds/$BUILD/result"
else
  curl -sS --fail-with-body -K <(auth) -F failed=1 -F "log=@$work/log" "$DRED_URL/forge/builds/$BUILD/result"
  exit 1
fi
