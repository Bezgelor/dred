"""Linux helper checks. No game files, downloads or database services needed."""
import io
import json
from pathlib import Path
import socket
import struct
import tempfile
import unittest
from unittest.mock import patch

import server


class PreviewTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)

    def test_client_build_and_language(self):
        client = self.root / "Client64"
        client.mkdir()
        (client / "WildStar64.exe").touch()
        patch_dir = self.root / "Patch"
        patch_dir.mkdir()
        index = bytearray(1024)
        index[:4] = b"KCAP"
        struct.pack_into("<5Q", index, 0x208, len(index), 0, 600, 1, 0)
        struct.pack_into("<Q", index, 600, 700)
        struct.pack_into("<4sII", index, 700, b"XDIA", 0, 16042)
        for name in ["ClientData", "ClientDataEN"]:
            with self.assertRaises(server.Problem):
                server.check_client(client)
            (patch_dir / (name + ".archive")).touch()
            (patch_dir / (name + ".index")).write_bytes(index)
        self.assertEqual(server.check_client(client), patch_dir)
        struct.pack_into("<I", index, 708, 16041)
        for data in [index, index[:360], b"", b"wrong"]:
            (patch_dir / "ClientDataEN.index").write_bytes(data)
            with self.assertRaises(server.Problem):
                server.check_client(client)

    def test_collision_leaves_listener_alone(self):
        with socket.socket() as other:
            other.bind((server.HOST, 0))
            other.listen()
            port = other.getsockname()[1]
            with patch.object(server, "PORTS", [port]), self.assertRaisesRegex(server.Problem, str(port)):
                server.check_ports()
            self.assertTrue(server.listening(port))

    def test_duplicate_supervisor_refused(self):
        with (self.root / "personal.lock").open("a") as f:
            server.fcntl.flock(f, server.fcntl.LOCK_EX)
            with self.assertRaises(BlockingIOError):
                server.serve(self.root)

    def test_eof_cancels_setup_before_publication(self):
        request = {"protocol": 1, "request": 1, "world": "personal", "action": {"op": "setup"}}
        def blocked(worker, op, selected):
            if not worker.cancel.wait(2):
                (self.root / "personal").mkdir()
        with patch.object(server.sys, "stdin", io.StringIO(json.dumps(request))), \
                patch.object(server.sys, "stdout", io.StringIO()) as out, \
                patch.object(server.Supervisor, "operate", blocked):
            server.serve(self.root)
        self.assertIn(json.loads(out.getvalue())["stage"], ["starting", "busy"])
        self.assertFalse((self.root / "personal").exists())

    def test_setup_failure_removes_staging_and_hides_details(self):
        supervisor = server.Supervisor(self.root, -1)
        with patch.object(server, "check_ports"), patch.object(Path, "is_file", return_value=True), \
                patch.object(supervisor, "extract"), patch.object(server, "check_client"), \
                patch.object(supervisor, "setup", side_effect=RuntimeError("private log details")):
            supervisor.execute("setup", "/no-game")
        stage, message = supervisor.state
        self.assertEqual(stage, "failed")
        self.assertNotIn("private log details", message)
        self.assertFalse((self.root / "personal").exists())
        self.assertFalse(list(self.root.glob("setup-*")))

    def test_offline_backup_and_restore_through_the_pipe(self):
        home = self.root / "personal"
        for sub in ("db", "tbl", "map"):
            (home / sub).mkdir(parents=True)
        (home / "login.json").write_text("synthetic-login-marker")
        (home / "Account.txt").write_text("synthetic-login-marker")
        hero = home / "db/hero"
        hero.write_text("before")
        def send(**action):
            request = dict(protocol=1, world="personal", request=1, action=action)
            with patch.object(server.sys, "stdin", io.StringIO(json.dumps(request))), \
                    patch.object(server.sys, "stdout", io.StringIO()) as out, \
                    patch.object(server, "check_ports"):
                server.serve(self.root)
            self.assertNotIn("synthetic-login-marker", out.getvalue())
            return json.loads(out.getvalue())
        self.assertNotIn("restore", send(op="status")["capabilities"])
        send(op="backup")
        self.assertIn("restore", send(op="status")["capabilities"])
        hero.write_text("after")
        send(op="restore", id=1)
        self.assertEqual(hero.read_text(), "before")
        self.assertEqual(len(send(op="status")["points"]), 2)
        send(op="restore", id=2)
        self.assertEqual(hero.read_text(), "after")

    def test_partial_import_even_if_process_succeeds(self):
        supervisor = server.Supervisor(self.root, -1)
        supervisor.log = supervisor.work = self.root
        supervisor.dotnet = self.root / "dotnet"
        valid = "Applying world database migration: example.sql\n"
        with patch.object(supervisor, "run"):
            for log in (valid * 70, valid * 71 + "Failed to apply", valid * 71 + "[ERROR]"):
                (self.root / "Import").write_text(log)
                with self.assertRaises(server.Problem):
                    supervisor.migrate()
            (self.root / "Import").write_text(valid * 71)
            supervisor.migrate()


if __name__ == "__main__":
    unittest.main()
