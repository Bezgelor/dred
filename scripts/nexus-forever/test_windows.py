"""Exercise the native Windows import and offline recovery on a disposable runner."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time

import backups
from world_config import HOST, check_import, configure, provision


@contextmanager
def database(bin_dir, world, password, fresh=False):
    """Use a private server process, never a machine-wide Windows service."""
    data = world / "db"
    with socket.socket() as sock:
        sock.bind((HOST, 13306))
    if fresh:
        result = subprocess.run([bin_dir / "mariadb-install-db.exe", f"--datadir={data}",
                                 f"--password={password}", "--port=13306"],
                                stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT, timeout=60)
        if result.returncode:
            raise RuntimeError("Database initialization failed")
    client = ["--no-defaults", "--protocol=tcp", "--host=" + HOST, "--port=13306", "--user=root"]
    env = dict(os.environ, MYSQL_PWD=password)

    def sql(statement):
        return subprocess.check_output([bin_dir / "mariadb.exe", *client, "-BN"],
                                       input=statement, text=True, env=env, timeout=30).strip()

    proc = subprocess.Popen([bin_dir / "mariadbd.exe", "--no-defaults", "--console",
                             f"--datadir={data}", "--bind-address=" + HOST, "--port=13306",
                             "--innodb-buffer-pool-size=128M", "--max-connections=240"])
    try:
        for _ in range(120):
            if proc.poll() is not None:
                raise RuntimeError("Private MariaDB exited during startup")
            try:
                with socket.create_connection((HOST, 13306), timeout=0.3):
                    break
            except OSError:
                time.sleep(0.25)
        else:
            raise RuntimeError("Private MariaDB did not start")
        if Path(sql("SELECT @@datadir")) != data:
            raise RuntimeError("Unexpected database directory")
        if fresh:
            sql(provision(world))
        yield sql
        subprocess.run([bin_dir / "mariadb-admin.exe", *client, "shutdown"], check=True, env=env, timeout=60)
        if proc.wait(timeout=30):
            raise RuntimeError("Unclean shutdown")
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()


def exercise(root, work, bin_dir):
    store = backups.Store(root)
    home = store.home
    for name in ("tbl", "map"):
        (home / name).mkdir(parents=True)
    account = dict(Username="local@example.test", Password=secrets.token_hex(8))
    auth = dict(database=secrets.token_hex(24), broker=secrets.token_hex(24), account=account)
    (home / "login.json").write_text(json.dumps(auth))
    (home / "Account.txt").write_text(account["Username"])
    configure(work, home)
    password = secrets.token_hex(24)
    migrations = work / "run/Aspire.Database.Migrations"
    count = "SELECT COUNT(*) FROM nfworld.entity WHERE world=426"
    with database(bin_dir, home, password, fresh=True) as sql:
        result = subprocess.run([migrations / "NexusForever.Aspire.Database.Migrations.exe"],
                                cwd=migrations, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                timeout=600, check=True)
        check_import(result.stdout.decode(errors="replace"))
        assert sql("SELECT COUNT(*) FROM nfworld.version") == "71"
        assert sql("SELECT COUNT(*) FROM nfauth.account WHERE email='local@example.test'") == "1"
        original = int(sql(count))
        assert original > 1
        print("PASS Windows imported 71 migrations, local account and Northern Wilds", flush=True)

    store.save()
    with database(bin_dir, home, password) as sql:
        sql("DELETE FROM nfworld.entity WHERE world=426 LIMIT 1")
        assert int(sql(count)) == original - 1
    store.restore(1)
    with database(bin_dir, home, password) as sql:
        assert int(sql(count)) == original
    store.restore(2)
    with database(bin_dir, home, password) as sql:
        assert int(sql(count)) == original - 1
    print("PASS Windows reopened original world and automatic safety copy")


if __name__ == "__main__":
    if os.environ.get("GITHUB_ACTIONS") != "true" or os.name != "nt" or not __debug__:
        raise SystemExit("Use a disposable Windows runner with assertions enabled")
    with tempfile.TemporaryDirectory() as temp:
        exercise(Path(temp), Path(sys.argv[1]), Path(sys.argv[2]))
