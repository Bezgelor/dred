#!/usr/bin/env python3
"""Check a reviewed portable build against the manifest and stage immutable files offline."""
import hashlib
import json
from pathlib import Path
import shutil
import sys


def stage(source, destination):
    manifest = json.loads(Path(__file__).with_name("ws-launcher.json").read_text(encoding="utf-8"))
    names = {"WSLauncher", "WSLauncher.exe", "LICENSE", "THIRD-PARTY-NOTICES.txt", "source.tgz"}
    if names != set(manifest["files"]):
        raise ValueError("unexpected set of launcher files")
    for name in sorted(names):
        path = source / name
        if path.is_symlink() or not path.is_file():
            raise ValueError(name)
        size = path.stat().st_size
        with path.open("rb") as stream:
            digest = hashlib.file_digest(stream, "sha256").hexdigest()
        if manifest["files"][name] != {"sha256": digest, "size": size}:
            raise ValueError("review the changed artifact before staging " + name)
    destination.mkdir(parents=True, exist_ok=False)
    for name in sorted(names):
        digest = manifest["files"][name]["sha256"]
        target = destination / digest
        shutil.copyfile(source / name, target)
        with target.open("rb") as stream:
            if hashlib.file_digest(stream, "sha256").hexdigest() != digest:
                raise ValueError("staging failed for " + name)
        print(digest, name)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        raise SystemExit("usage: stage-launcher.py BUILD_DIRECTORY NEW_DIRECTORY")
    stage(Path(sys.argv[1]), Path(sys.argv[2]))
