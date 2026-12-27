"""Run only in disposable CI with MariaDB. No game files or existing database."""
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile

import server


def exercise(root, lock):
    service = server.Supervisor(root, lock.fileno())
    home = service.home
    home.mkdir()
    for name in ("tbl", "map"):
        (home / name).mkdir()
    (home / "login.json").write_text(json.dumps(dict(database=secrets.token_hex(24))))
    (home / "Account.txt").write_text("local test")
    service.environment(root)

    def sql(statement, fresh=False):
        try:
            service.database(home, fresh)
            return subprocess.check_output(
                ["mariadb", "--no-defaults", "--socket=" + str(root / "db.sock"), "-BN"],
                input=statement, text=True, env=service.env).strip()
        finally:
            service.stop()

    sql("CREATE TABLE nfcharacter.hero(name TEXT, items INT); "
        "INSERT INTO nfcharacter.hero VALUES ('Rook', 7);", fresh=True)
    service.operate("backup", None)
    sql("UPDATE nfcharacter.hero SET items=11")
    service.operate("restore", 1)
    query = "SELECT name,items FROM nfcharacter.hero"
    assert sql(query) == "Rook\t7"
    service.operate("restore", 2)
    assert sql(query) == "Rook\t11"
    print("PASS private MariaDB restart, restore and safety copy")


if __name__ == "__main__":
    if os.environ.get("GITHUB_ACTIONS") != "true" or not __debug__:
        raise SystemExit("Use a disposable runner with assertions enabled")
    os.umask(0o077)
    server.check_ports()
    with tempfile.TemporaryDirectory() as temp, tempfile.TemporaryFile() as lock:
        exercise(Path(temp), lock)
