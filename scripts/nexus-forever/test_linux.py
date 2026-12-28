"""Start the Linux distribution in a disposable Debian container without game files."""
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile

from server import Supervisor, check_ports, configure, listening

os.umask(0o077)
exe = Path(sys.argv[1]).resolve()
assert os.geteuid() and __debug__ and os.environ["GITHUB_ACTIONS"] == "true"
request = dict(protocol=1, request=1, world="personal", action=dict(op="status"))
reply = subprocess.check_output([exe, "--control-stdio"], input=json.dumps(request)+"\n", text=True, timeout=15)
assert json.loads(reply)["stage"] == "missing"
check_ports()
with tempfile.TemporaryDirectory() as tmp, tempfile.TemporaryFile() as lock:
    root = Path(tmp)
    server = Supervisor(root, lock.fileno())
    home = server.home
    for name in ("tbl", "map"):
        (home / name).mkdir(parents=True)
    (home / "login.json").write_text(json.dumps(dict(database=secrets.token_hex(24), broker=secrets.token_hex(24),
        account=dict(Username="local@example.test", Password=secrets.token_hex(8)))))
    (home / "Account.txt").write_text("test")
    server.environment(root)
    sys.argv[0] = str(exe)
    server.extract()
    configure(root, home)
    try:
        server.database(home, True)
        server.migrate()
        server.start_broker()
        for name in ("StsServer", "AuthServer", "API.Account", "API.Character", "Server.GroupServer", "Server.Character"):
            proc = server.spawn(name, [server.dotnet, f"NexusForever.{name}.dll"], root / "run" / name)
            server.children.append((name, proc))
        ports = {6600, 23115, 4000, 4001, 13306, 14369, 15673, 25674}
        server.wait(lambda: all(listening(p) for p in ports), 60, "login")
        lines = subprocess.check_output(["ss", "-Hln4t"], text=True).splitlines()
        assert {s.split()[3] for s in lines if int(s.split()[3].split(":")[-1]) in ports} == {"127.0.0.1:"+str(p) for p in ports}
        print("PASS packaged Linux supervisor, imports, broker, group, character and login services on loopback")
    except Exception:
        for path in server.log.iterdir():
            if path.is_file():
                data = path.read_bytes().lower()
                print(path.name, len(data), [x for x in ("error", "failed", "denied", "exception", "enoent", "not found") if x.encode() in data])
        raise
    finally:
        server.stop()
