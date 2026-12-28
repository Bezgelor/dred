"""Exercise the real launch path with a stand-in game, never a private client."""
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import server


class LaunchTests(unittest.TestCase):
    def test_workspace_names_are_stable_and_contents_are_fresh(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            with server.workspace(root, True) as first:
                (first / "service").touch()
            with server.workspace(root, True) as second:
                self.assertEqual(first, second)
                self.assertFalse((second / "service").exists())
            first.mkdir()
            (first / "unrelated").touch()
            with server.workspace(root, True) as other:
                self.assertNotEqual(other, first)
            self.assertTrue((first / "unrelated").exists())

    def test_stopped_world_cannot_launch(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "personal").mkdir()
            requests = [json.dumps(dict(protocol=1, request=i, world="personal", action=dict(op=op)))
                        for i, op in enumerate(["play", "status"])]
            with patch.object(server.sys, "stdin", io.StringIO("\n".join(requests))), \
                    patch.object(server.sys, "stdout", io.StringIO()) as out, patch.object(server, "launch") as launch:
                server.serve(root)
            launch.assert_not_called()
            self.assertEqual([json.loads(line)["stage"] for line in out.getvalue().splitlines()], ["failed", "stopped"])

    @unittest.skipUnless(os.getenv("DRED_LAUNCH_TEST"), "needs a Windows compiler, and Wine on Linux")
    def test_command_line_and_working_directory(self):
        with tempfile.TemporaryDirectory(prefix="local game ") as tmp:
            root = Path(tmp)
            client = root / "Client64"
            client.mkdir()
            (root / "run").mkdir()
            source = root / "standin.c"
            source.write_text(r"""
#include <windows.h>
#include <stdio.h>
int main(void) {
    FILE *file = fopen("command.txt", "w");
    if (!file || getenv("DRED_LAUNCH_TEST")) return 1;
    fputs(GetCommandLineA(), file);
    return fclose(file);
}
""")
            cc = "gcc" if os.name == "nt" else "x86_64-w64-mingw32-gcc"
            subprocess.run([cc, source, "-o", client / "WildStar64.exe"], check=True)
            if os.name != "nt":
                subprocess.run([cc, "-Os", "-s", "-mwindows", Path(__file__).with_name("wine-launch.c"),
                                "-o", root / "run/launch.exe"], check=True)
            with patch.object(server, "check_client") as check:
                proc = server.launch(client, root)
                check.assert_called_once_with(client)
                self.assertEqual(proc.wait(timeout=90), 0)
            self.assertEqual((client / "command.txt").read_text(),
                             "/auth 127.0.0.1 /authNc 127.0.0.1 /lang en /patcher 127.0.0.1 "
                             "/SettingsKey WildStar /realmDataCenterId 9")


if __name__ == "__main__":
    unittest.main()
