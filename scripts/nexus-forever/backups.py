"""Private, offline snapshots. The supervisor holds the profile lock throughout."""
import hashlib
import json
from pathlib import Path
import shutil
import stat
import tempfile
import time


class Invalid(Exception):
    pass


def directory(path):
    info = path.lstat()
    if not stat.S_ISDIR(info.st_mode) or getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT:
        raise Invalid("Expected a private directory.")


def files(path):
    directory(path)
    for child in sorted(path.iterdir()):
        info = child.lstat()
        if getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT:
            raise Invalid("Linked files cannot be backed up.")
        if stat.S_ISDIR(info.st_mode):
            yield from files(child)
        elif stat.S_ISREG(info.st_mode):
            yield child
        else:
            raise Invalid("Unexpected file in the world.")


def fingerprint(world):
    for folder in ("db", "map", "tbl"):
        directory(world / folder)
    digest = hashlib.sha256()
    size = 0
    for file in files(world):
        digest.update(file.relative_to(world).as_posix().encode() + b"\0")
        part = hashlib.sha256()
        with file.open("rb") as stream:
            while chunk := stream.read(1024 * 1024):
                part.update(chunk)
                size += len(chunk)
        digest.update(part.digest())
    for required in ("login.json", "Account.txt"):
        if not (world / required).is_file():
            raise Invalid("Incomplete world.")
    return digest.hexdigest(), size


class Store:
    def __init__(self, root):
        self.home = root / "personal"
        self.previous = root / "restore-previous"
        self.folder = root / "backups"

    def recover(self):
        # A process can exit between the two renames. At this point the
        # safety snapshot has already been verified and published.
        if self.previous.exists():
            directory(self.previous)
            if not self.home.exists():
                self.previous.rename(self.home)
            else:
                directory(self.home)
                shutil.rmtree(self.previous)

    def ids(self):
        self.folder.mkdir(mode=0o700, exist_ok=True)
        directory(self.folder)
        return sorted((int(p.name) for p in self.folder.iterdir()
                       if p.name.isascii() and p.name.isdecimal() and len(p.name) <= 10
                       and 0 < int(p.name) < 2**32), reverse=True)

    def read(self, number):
        if type(number) is not int or number not in self.ids():
            raise Invalid("Unknown backup.")
        path = self.folder / str(number)
        directory(path)
        manifest = path / "snapshot.json"
        if not stat.S_ISREG(manifest.lstat().st_mode) or manifest.stat().st_size > 1024:
            raise Invalid("Invalid backup record.")
        meta = json.loads(manifest.read_text())
        if (meta["format"] != 1 or meta["id"] != number
                or any(type(meta[k]) is not int or meta[k] < 0 for k in ("time", "size"))):
            raise Invalid("Invalid backup record.")
        return meta

    def points(self):
        result = []
        for number in self.ids():
            try:
                meta = self.read(number)
            except (Invalid, OSError, ValueError, TypeError, KeyError):
                continue
            result.append({k: meta[k] for k in ("id", "time", "size")})
        return result

    def save(self):
        number = max(self.ids(), default=0) + 1
        if number >= 2**32:
            raise Invalid("Too many backups.")
        expected, size = fingerprint(self.home)
        with tempfile.TemporaryDirectory(dir=self.folder) as tmp:
            stage = Path(tmp) / "point"
            stage.mkdir(mode=0o700)
            shutil.copytree(self.home, stage / "world", symlinks=True)
            if fingerprint(stage / "world") != (expected, size):
                raise Invalid("Backup verification failed.")
            meta = dict(format=1, id=number, time=int(time.time()), size=size, sha256=expected)
            (stage / "snapshot.json").write_text(json.dumps(meta))
            stage.rename(self.folder / str(number))

    def restore(self, number):
        self.recover()
        meta = self.read(number)
        source = self.folder / str(number) / "world"
        expected = (meta["sha256"], meta["size"])
        if fingerprint(source) != expected:
            raise Invalid("Backup verification failed.")
        with tempfile.TemporaryDirectory(dir=self.folder) as tmp:
            replacement = Path(tmp) / "replacement"
            shutil.copytree(source, replacement, symlinks=True)
            if fingerprint(replacement) != expected:
                raise Invalid("Restore verification failed.")
            self.save()
            self.home.rename(self.previous)
            try:
                replacement.rename(self.home)
            finally:
                self.recover()
