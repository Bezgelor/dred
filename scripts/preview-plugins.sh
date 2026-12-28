#!/usr/bin/env bash
# Run a Linux debug build against a disposable, signed catalogue on loopback.
# Place this beside the two binaries, or set DRED_PREVIEW_BIN to their directory.
set -euo pipefail
umask 077
bin=${DRED_PREVIEW_BIN:-$(cd "$(dirname "$0")" && pwd)}
work=$(mktemp -d /tmp/dred-preview.XXXXXXXX)
pids=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  wait || true
  rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
export HOME="$work/home" XDG_CONFIG_HOME="$work/config" XDG_CACHE_HOME="$work/cache" XDG_DATA_HOME="$work/data"
mkdir -p "$HOME" "$XDG_CONFIG_HOME" "$XDG_CACHE_HOME" "$XDG_DATA_HOME/dred" "$work/Addons"
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
base="http://127.0.0.1:$port"
cat >"$work/site.json" <<JSON
{"listen":"127.0.0.1:$port","base_url":"$base","data_dir":"$work/server","signer_socket":"$work/signer.sock"}
JSON
cat >"$XDG_DATA_HOME/dred/state.json" <<JSON
{"server":"$base","addons_dir":"$work/Addons"}
JSON
site=(env -i "PATH=$PATH" "HOME=$HOME" "$bin/dred")
"${site[@]}" signer init -key "$work/key" > "$work/key-info"
"${site[@]}" signer serve -socket "$work/signer.sock" -key "$work/key" -log "$work/signatures" &
pids+=("$!")
for _ in {1..100}; do [[ -S "$work/signer.sock" ]] && break; sleep 0.1; done
"${site[@]}" migrate -config "$work/site.json"
openssl rand -hex 24 | "${site[@]}" user add-local -config "$work/site.json" kaihanga
"${site[@]}" publish-plugin -owner local:kaihanga -config "$work/site.json" "$(dirname "$0")/plugins/bezgelor-server.json"
"${site[@]}" serve -config "$work/site.json" > "$work/site.log" 2>&1 &
pids+=("$!")
for _ in {1..100}; do
  if curl -fsS "$base/api/v1/projects/bezgelor-server" >/dev/null 2>&1; then break; fi
  sleep 0.1
done
curl -fsS "$base/api/v1/projects/bezgelor-server" >/dev/null || { cat "$work/site.log"; exit 1; }
DRED_APP_DEV_KEY=$(awk '/^key id/{id=$3} /^public key/{print id ":" $3}' "$work/key-info")
export DRED_APP_DEV_KEY
# Never contact a public runtime feed from this disposable catalogue.
export DRED_DEV_RUNTIME_FEED= DRED_DEV_RUNTIME_PUBLIC_KEY=
if (( $# )); then
  if [[ $1 != --test-runtime || $# -lt 2 || $# -gt 3 || $(uname -m) != x86_64 ]]; then
    echo "Usage on Linux x86-64: $0 [--test-runtime BASE.bin [NEW.bin]]" >&2
    exit 2
  fi
  shift
  echo "Using the selected executables with a temporary test key. Only use trusted local builds."
  node "$(dirname "$0")/preview-runtime.mjs" "$work" "$@" &
  feed=$!
  pids+=("$feed")
  for _ in {1..100}; do
    [[ -s "$work/url" ]] && break
    kill -0 "$feed" 2>/dev/null || exit 1
    sleep 0.1
  done
  DRED_DEV_RUNTIME_PUBLIC_KEY=$(<"$work/public")
  DRED_DEV_RUNTIME_FEED=$(<"$work/url")
  export DRED_DEV_RUNTIME_PUBLIC_KEY DRED_DEV_RUNTIME_FEED
  if (( $# == 2 )); then
    printf 'After setup, offer 0.1.1 by running this in another terminal\ntouch %q/update\n' "$work"
  fi
fi
printf 'Preview catalogue %s/p/bezgelor-server\nClose the preview to discard this temporary profile.\n' "$base"
dbus-run-session -- "$bin/dred-app" dred://install/bezgelor-server
