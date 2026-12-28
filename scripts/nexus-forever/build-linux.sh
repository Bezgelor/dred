#!/usr/bin/env bash
# Build from git archives of the two pinned commits in a disposable builder.
set -euo pipefail
umask 077
[[ $# == 3 && $EUID != 0 && $(uname -sm) == "Linux x86_64" ]] || {
  echo "As a non-root user, run build-linux.sh server.tar.gz world.tar.gz output-file" >&2
  exit 1
}
here=$(cd "$(dirname "$0")" && pwd)
server=$(realpath "$1")
world=$(realpath "$2")
out=$(realpath -m "$3")
build=$(mktemp -d)
trap 'rm -rf -- "$build"' EXIT
cd "$build"
# git get-tar-commit-id exits after the header. Decompress to a regular file
# so a successful match cannot be masked by SIGPIPE from gzip.
archive() {
  gzip -dc "$1" > input.tar
  [[ $(git get-tar-commit-id < input.tar) == "$2" ]] || { echo "Wrong source revision." >&2; exit 1; }
  mkdir "$3"
  tar xf input.tar -C "$3"
  rm input.tar
}
archive "$server" a5befcbc474887e510721c5a7ca878f13e877925 server
archive "$world" 693c527017be4586a229a9b79c954fe7026e9070 database

export DOTNET_CLI_TELEMETRY_OPTOUT=1 DOTNET_NOLOGO=1 DOTNET_GENERATE_ASPNET_CERTIFICATE=false
[[ $(dotnet --version) == 11.0.101 ]]
sdk=$(dirname "$(realpath "$(command -v dotnet)")")
dest="$build/package"
mkdir -p "$dest"/{sdk/host/fxr,sdk/shared,run,world}
cp "$sdk"/{dotnet,LICENSE.txt,ThirdPartyNotices.txt} "$dest/sdk/"
cp -r "$sdk/host/fxr/11.0.1" "$dest/sdk/host/fxr/"
for runtime in Microsoft.NETCore.App Microsoft.AspNetCore.App; do
  mkdir "$dest/sdk/shared/$runtime"
  cp -r "$sdk/shared/$runtime/11.0.1" "$dest/sdk/shared/$runtime/"
done
cp server/LICENSE "$dest/NEXUSFOREVER-LICENSE"
cp database/LICENSE "$dest/WORLD-LICENSE"
cp -r database/{Alizar,Instance,Isigrol,LiveEvent,Olyssia} "$dest/world/"
cd server/Source
python3 -I "$here/prepare_source.py"
for name in MapGenerator WorldServer Aspire.Database.Migrations AuthServer StsServer API.Account API.Character Server.GroupServer Server.ChatServer Server.Character Server.Friendship; do
  dotnet publish "NexusForever.$name" -p:DebugType=None -p:PathMap="$build=/src" -c Release -o "$dest/run/$name" --no-self-contained --nologo -v:q -m:2
done
for project in NexusForever.Script.*; do
  dotnet build "$project" -p:SolutionDir="$PWD/" -p:DebugType=None -p:PathMap="$build=/src" -c Release -o "$build/modules" --nologo -m:2 -v:q
done
modules=("$build"/modules/NexusForever.Script.*.dll)
[[ ${#modules[@]} == 7 ]]
cp "${modules[@]}" "$dest/run/WorldServer/"
x86_64-w64-mingw32-gcc -Os -s -mwindows "$here/wine-launch.c" -o "$dest/run/launch.exe"
python3 -I "$here/package.py" "$dest" "$out"
sha256sum "$out"
