"""Test the actual Windows package on a disposable host without any game files."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time
import threading

from server import Supervisor, check_ports, listening
from world_config import configure


@contextmanager
def control(exe):
    with subprocess.Popen([exe, "--control-stdio"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          text=True, creationflags=subprocess.CREATE_NO_WINDOW) as p:
        def request(op="status", **args):
            req = dict(protocol=1, world="personal", request=1, action=dict(op=op, **args))
            p.stdin.write(json.dumps(req) + "\n")
            p.stdin.flush()
            timer = threading.Timer(15, p.kill)
            timer.start()
            try:
                line = p.stdout.readline()
            finally:
                timer.cancel()
            if not line:
                raise RuntimeError(f"Windows helper closed or timed out during {op}")
            reply = json.loads(line)
            assert reply["request"] == 1 and reply["protocol"] == 1
            return reply
        try:
            yield request
        finally:
            p.stdin.close()
            if p.poll() is None:
                assert p.wait(timeout=45) == 0


def finish(request, op, **args):
    result = request(op, **args)
    for _ in range(450):
        if result["stage"] != "busy":
            assert result["stage"] == "stopped", result["message"]
            return result
        time.sleep(0.2)
        result = request()
    raise TimeoutError(op)


def exercise(root, exe):
    os.environ["DRED_NEXUS_EXE"] = str(exe)
    check_ports()
    with control(exe) as request:
        assert request()["stage"] == "missing"
        other = subprocess.run([exe, "--control-stdio"], input="", text=True, capture_output=True, timeout=20)
        assert other.returncode != 0
    print("PASS Windows bootstrap, control pipe, exclusive lock and EOF", flush=True)
    service = Supervisor(root, -1)
    home = service.home
    for name in ("tbl", "map"):
        (home / name).mkdir(parents=True)
    account = dict(Username="local@example.test", Password=secrets.token_hex(8))
    auth = dict(database=secrets.token_hex(24), broker=secrets.token_hex(24),
                admin=secrets.token_hex(24), account=account)
    (home / "login.json").write_text(json.dumps(auth))
    (home / "Account.txt").write_text(account["Username"])
    work = root / "test services"
    work.mkdir()
    service.environment(work)
    service.extract()
    configure(work, home)
    count = "SELECT COUNT(*) FROM nfworld.entity WHERE world=426"
    try:
        sql = service.database(home, True)
        service.migrate()
        assert sql("SELECT COUNT(*) FROM nfworld.version") == "71"
        assert sql("SELECT COUNT(*) FROM nfauth.account WHERE email='local@example.test'") == "1"
        original = int(sql(count))
        assert original > 1
        print("PASS Windows imported 71 migrations, local account and Northern Wilds", flush=True)
        service.start_broker()
        print("PASS Windows packaged broker", flush=True)
        for name in ("API.Account", "API.Character"):
            proc = service.spawn(name, [service.dotnet, f"NexusForever.{name}.dll"], work / "run" / name)
            service.children.append((name, proc))
        service.wait(lambda: listening(4000) and listening(4001), 60, "API")
        service.stop()
        assert proc.returncode == 0
        print("PASS Windows services started and stopped", flush=True)
        with control(exe) as request:
            assert finish(request, "backup")["points"]
            sql = service.database(home, False)
            sql("DELETE FROM nfworld.entity WHERE world=426 LIMIT 1")
            assert int(sql(count)) == original - 1
            service.stop()
            assert len(finish(request, "restore", id=1)["points"]) == 2
            sql = service.database(home, False)
            assert int(sql(count)) == original
            service.stop()
            finish(request, "restore", id=2)
            sql = service.database(home, False)
            assert int(sql(count)) == original - 1
            service.stop()
        print("PASS Windows reopened original world and automatic safety copy")
    except Exception:
        # No raw logs, paths or connection strings in CI.
        for name, proc in service.children:
            print(name, "exit", proc.poll())
        for path in service.log.iterdir():
            if path.is_file():
                data = path.read_bytes().lower()
                print(path.name, len(data), [word for word in (
                    "error", "exception", "invalid", "failed", "denied", "undef", "enoent",
                    "not found", "no such file", "refused", "application started") if word.encode() in data])
        raise
    finally:
        service.stop()


if __name__ == "__main__":
    if os.environ.get("GITHUB_ACTIONS") != "true" or os.name != "nt" or not __debug__:
        raise SystemExit("Use a disposable Windows runner with assertions enabled")
    exe = Path(sys.argv[1]).resolve()
    assert exe.parent.name == "runtime"
    if "--bootstrap" in sys.argv:
        with control(exe) as request:
            assert request()["stage"] == "missing"
        print("PASS Windows bootstrap and control pipe")
    else:
        exercise(exe.parent.parent, exe)
