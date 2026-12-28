"""Assemble the native x64 launcher, embedded Python and pinned offline services."""
import hashlib
import json
from pathlib import Path, PurePosixPath
import subprocess
import sys
import zipfile


class Payload:
    def __init__(self, z):
        self.z, self.files, self.seen, self.names = z, {}, {}, set()

    def add(self, path, data):
        p = PurePosixPath(path)
        if (p.is_absolute() or ".." in p.parts or "\\" in path or ":" in path or
                path.lower() in self.names or p.name.lower() in ("login.json", "account.txt", ".erlang.cookie")
                or p.suffix.lower() in {".log", ".tbl", ".nfmap", ".archive", ".index"}):
            raise ValueError("Unexpected or duplicate package member " + path)
        self.names.add(path.lower())
        key = hashlib.sha256(data).hexdigest()
        if key not in self.seen:
            self.z.writestr("data/" + key, data)
            self.seen[key] = True
        self.files[path] = key

    def finish(self):
        self.z.writestr("payload.json", json.dumps(self.files))


def build(root, dest, bootstrap_only=False):
    here = Path(__file__).resolve().parent
    if dest.exists():
        raise ValueError("Use a fresh output path")
    subprocess.run([r"C:\Windows\Microsoft.NET\Framework64\v4.0.30319\csc.exe",
                    "/nologo", "/platform:x64", "/target:exe", "/out:" + str(dest),
                    "/r:System.IO.Compression.dll", "/r:System.IO.Compression.FileSystem.dll",
                    here / "Launcher.cs"], check=True)
    with zipfile.ZipFile(dest, "a", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as z:
        for name in ("server.py", "world_config.py", "backups.py", "windows_support.py"):
            z.write(here / name, "bootstrap/" + name)
        with zipfile.ZipFile(root / "python.zip") as python:
            for name in python.namelist():
                if "/" not in name:
                    z.writestr("bootstrap/" + name, python.read(name))
        if bootstrap_only:
            return
        payload = Payload(z)
        payload.add("SOURCES.txt", (here / "SOURCES.txt").read_bytes())
        if len(list((root / "world").rglob("*.sql"))) != 71:
            raise ValueError("Expected 71 migrations")
        for directory in ("run", "sdk", "world"):
            for path in sorted((root / directory).rglob("*")):
                if path.is_symlink():
                    raise ValueError("Unexpected link")
                if not path.is_file() or path.suffix == ".pdb":
                    continue
                if path.name.endswith(".example.json") and path.with_name(path.name.replace(".example", "")).exists():
                    raise ValueError("Local service settings found")
                payload.add(path.relative_to(root).as_posix(), path.read_bytes())
        for name in ("WORLD-LICENSE", "NEXUSFOREVER-LICENSE", "OTP-LICENSE"):
            payload.add(name, (root / name).read_bytes())
        with zipfile.ZipFile(root / "otp.zip") as otp:
            for name in otp.namelist():
                if (name.endswith(("/", ".pdb", ".lib")) or "/doc/" in name or "/src/" in name
                        or name.startswith(("lib/wx-", "usr/", "doc/", "vc_redist."))):
                    continue
                payload.add("otp/" + name, otp.read(name))
        with zipfile.ZipFile(root / "broker.zip") as broker:
            for name in broker.namelist():
                rel = name.partition("/")[2]
                if not name.endswith("/") and rel.startswith(("plugins/", "LICENSE")):
                    payload.add("broker/" + rel, broker.read(name))
        with zipfile.ZipFile(root / "mariadb.zip") as db:
            for name in db.namelist():
                rel = name.partition("/")[2]
                if name.endswith("/"):
                    continue
                if (rel.startswith(("share/", "COPYING", "README", "THIRDPARTY", "LICENSE", "CREDITS"))
                        or rel.startswith("bin/") and (rel.endswith(".dll") or rel[4:] in
                            ("mariadbd.exe", "mysqld.exe", "mariadb-install-db.exe", "mariadb.exe", "mariadb-admin.exe"))):
                    payload.add("db/" + rel, db.read(name))
        payload.finish()
    print("Windows package bytes:", dest.stat().st_size, flush=True)
    if dest.stat().st_size > 256 << 20:
        raise ValueError("Runtime exceeds DRED's 256 MiB limit")


if __name__ == "__main__":
    build(*map(Path, sys.argv[1:3]), bootstrap_only=sys.argv[3:] == ["--bootstrap"])
