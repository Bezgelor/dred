"""Offline recovery tests for the private NexusForever profile."""
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import backups


class RecoveryTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.home = self.root / "personal"
        for folder in ("db", "map", "tbl"):
            (self.home / folder).mkdir(parents=True)
        self.hero = self.home / "db/hero"
        self.hero.write_bytes(b"original")
        (self.home / "login.json").write_text("private")
        (self.home / "Account.txt").write_text("first")
        self.store = backups.Store(self.root)

    def test_restore_keeps_both_versions_and_login(self):
        self.store.save()
        self.hero.write_bytes(b"recent")
        (self.home / "Account.txt").write_text("second")
        self.store.restore(1)
        self.assertEqual(self.hero.read_bytes(), b"original")
        self.assertEqual((self.home / "Account.txt").read_text(), "first")
        points = self.store.points()
        self.assertEqual([p["id"] for p in points], [2, 1])
        self.assertTrue(all(p["time"] and p["size"] for p in points))
        self.store.restore(2)
        self.assertEqual(self.hero.read_bytes(), b"recent")
        self.assertEqual((self.home / "Account.txt").read_text(), "second")

    def test_corrupt_and_invalid_points_leave_world_alone(self):
        self.store.save()
        self.hero.write_bytes(b"recent")
        (self.root / "backups/1/world/db/hero").write_bytes(b"tampered")
        for bad in (1, 2, True, -1, "../personal", None, 1.0):
            with self.assertRaises(backups.Invalid):
                self.store.restore(bad)
            self.assertEqual(self.hero.read_bytes(), b"recent")

    def test_failed_copy_never_publishes(self):
        with patch("shutil.copytree", side_effect=OSError("full")), self.assertRaises(OSError):
            self.store.save()
        self.assertEqual(self.store.points(), [])
        self.assertEqual(self.hero.read_bytes(), b"original")

    def test_failed_swap_recovers(self):
        self.store.save()
        self.hero.write_bytes(b"recent")
        rename = Path.rename
        def fail(src, dst):
            if dst == self.home and src.name == "replacement":
                raise OSError("busy")
            return rename(src, dst)
        with patch.object(Path, "rename", fail), self.assertRaises(OSError):
            self.store.restore(1)
        self.assertEqual(self.hero.read_bytes(), b"recent")

    def test_interrupted_restore_recovers_at_startup(self):
        self.home.rename(self.root / "restore-previous")
        backups.Store(self.root).recover()
        self.assertEqual(self.hero.read_bytes(), b"original")

    @unittest.skipIf(os.name == "nt", "requires symlink permission")
    def test_no_linked_data(self):
        (self.home / "link").symlink_to(self.root)
        with self.assertRaises(backups.Invalid):
            self.store.save()
        self.assertEqual(self.store.points(), [])


if __name__ == "__main__":
    unittest.main()
