#!/bin/bash
# Keep both credentials out of argv, files, build logs and the mod container.
set +x
set -euo pipefail
[[ $BUILD =~ ^[0-9]+$ && $DRED_RUN =~ ^[1-9][0-9]*$ ]]
: "${ACTIONS_ID_TOKEN_REQUEST_URL:?the job needs id-token: write}" "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:?}"
unset TOKEN
bearer() { printf 'header = "Authorization: Bearer %s"\n' "$1"; }
# GitHub signs an identity that only this DRED accepts.
identity=$(bearer "$ACTIONS_ID_TOKEN_REQUEST_TOKEN" |
  curl -qfsS --retry 3 --max-time 20 --proto '=https' -K - "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=$DRED_URL" | jq -er .value)
unset ACTIONS_ID_TOKEN_REQUEST_URL ACTIONS_ID_TOKEN_REQUEST_TOKEN
TOKEN=$(bearer "$identity" |
  curl -qfsS --max-time 20 --proto '=https' -K - -X POST \
    -H "X-DRED-Run: $DRED_RUN" "$DRED_URL/forge/builds/$BUILD/actions")
unset identity
if [[ $BUILD == 0 ]]; then
  [[ -z $TOKEN ]]
  echo 'DRED verified this GitHub Actions run. No build was claimed.'
  exit 0
fi
[[ $TOKEN =~ ^[a-zA-Z0-9_-]{40,}$ ]]
export TOKEN
# The mod's build output is printed; do not let it give the runner commands.
echo "::stop-commands::$(cat /proc/sys/kernel/random/uuid)"
exec ci/native/build.sh
