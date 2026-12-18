#!/bin/sh
# Fetch the pinned Forgejo, DRED's forge (spec section 7), and print its path.
# The checksum is pinned here, so a changed file on the release host is refused.
# Usage: FORGEJO_CACHE=dir scripts/forgejo-fetch.sh
set -eu

VERSION=15.0.14
SHA256=94196168d6cbe0046450f480160a2025d8f310a0da9f67c275e6db2ee8855031
URL=https://codeberg.org/forgejo/forgejo/releases/download/v$VERSION/forgejo-$VERSION-linux-amd64

DIR=${FORGEJO_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/dred}
BIN=$DIR/forgejo-$VERSION
mkdir -p "$DIR"
if ! echo "$SHA256  $BIN" | sha256sum -c - >/dev/null 2>&1; then
	curl -fsSL --retry 2 -o "$BIN.part" "$URL" || { echo "forgejo-fetch: download failed: $URL" >&2; exit 1; }
	echo "$SHA256  $BIN.part" | sha256sum -c - >/dev/null 2>&1 || { rm -f "$BIN.part"; echo "forgejo-fetch: checksum mismatch for $URL" >&2; exit 1; }
	mv "$BIN.part" "$BIN"
	chmod 755 "$BIN"
fi
echo "$BIN"
