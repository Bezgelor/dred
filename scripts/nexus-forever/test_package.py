"""Offline checks for Windows packaging. No game or upstream builds."""
import json
from pathlib import Path
import tempfile
import unittest
import zipfile

import windows_package


class WindowsPackageTests(unittest.TestCase):
    def test_catalogue_targets(self):
        spec = json.loads(Path(__file__).parent.parent.joinpath("plugins/nexus-forever.json").read_text())
        self.assertIn("windows-x86_64", spec["targets"])
        self.assertIn("linux-x86_64", spec["targets"])
        self.assertEqual("0.2.4", spec["minDred"])
        self.assertEqual("nexus-local", spec["runtime"]["executable"])

    def test_pack_once_and_extract_independent_files(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            path = root / "runtime.exe"
            with zipfile.ZipFile(path, "w") as archive:
                package = windows_package.Payload(archive)
                package.add("run/one/lib.dll", b"duplicate")
                package.add("run/two/lib.dll", b"duplicate")
                package.add("world/readme", b"different")
                for name in ("run/a/log.log", "tbl/a.tbl", "map/a.nfmap", "run/../bad",
                             "a\\bad", "login.json", "Game.archive", "run/ONE/lib.dll"):
                    with self.assertRaises(ValueError):
                        package.add(name, b"bad")
                package.finish()
            with zipfile.ZipFile(path) as archive:
                self.assertEqual(len(archive.namelist()), 3)
            import windows_support
            windows_support.extract(path, root)
            (root / "run/one/lib.dll").write_bytes(b"changed")
            self.assertEqual((root / "run/two/lib.dll").read_bytes(), b"duplicate")
            self.assertEqual((root / "world/readme").read_bytes(), b"different")


if __name__ == "__main__":
    unittest.main()
