#!/bin/bash
# Keep both credentials out of argv, files, build logs and the mod container.
set +x
set -euo pipefail
[[ $BUILD =~ ^[0-9]+$ && $DRED_RUN =~ ^[0-9a-f-]{36}$ ]]
: "${CIRCLE_OIDC_TOKEN_V3:?CircleCI OIDC V3 is required}"
unset TOKEN
exchange() {
  printf 'header = "Authorization: Bearer %s"\n' "$CIRCLE_OIDC_TOKEN_V3" |
    curl -qfsS --max-time 20 --proto '=https' -K - -X POST \
      -H "X-DRED-Run: $DRED_RUN" "$DRED_URL/forge/builds/$BUILD/circleci"
}
TOKEN=$(exchange)
unset CIRCLE_OIDC_TOKEN CIRCLE_OIDC_TOKEN_V2 CIRCLE_OIDC_TOKEN_V3
if [[ $BUILD == 0 ]]; then
  [[ -z $TOKEN ]]
  echo 'DRED verified this CircleCI run. No build was claimed.'
  exit 0
fi
[[ $TOKEN =~ ^[a-zA-Z0-9_-]{40,}$ ]]
export TOKEN
exec ci/native/build.sh
