"""Windows-only runtime details for the NexusForever supervisor."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import zipfile

from world_config import HOST, Problem, provision


def extract(exe, work):
    with zipfile.ZipFile(exe) as package:
        for path, key in json.loads(package.read("payload.json")).items():
            target = work / path
            target.parent.mkdir(parents=True, exist_ok=True)
            with package.open("data/" + key) as data, target.open("xb") as dest:
                shutil.copyfileobj(data, dest, 1024 * 1024)


def environment(work, log):
    system = os.environ["SystemRoot"]
    return dict(SystemRoot=system, WINDIR=system, SYSTEMDRIVE=os.environ["SystemDrive"],
                USERPROFILE=str(work), APPDATA=str(work), LOCALAPPDATA=str(work),
                HOME=str(work), HOMEDRIVE=work.drive, HOMEPATH=str(work)[len(work.drive):],
                TEMP=str(work), TMP=str(work), PATH=system + r"\System32;" + system,
                DOTNET_MULTILEVEL_LOOKUP="0", RABBITMQ_BASE=str(work / "rabbit"),
                RABBITMQ_CONF_ENV_FILE=str(work / "no-env"), RABBITMQ_HOME=str(work / "broker"),
                RABBITMQ_PLUGINS_DIR=str(work / "broker/plugins"), ERL_LIBS=str(work / "broker/plugins"),
                ERL_CRASH_DUMP=str(log / "erl.dump"), RABBITMQ_ENABLED_PLUGINS_FILE=str(work / "enabled_plugins"))


def broker(work):
    epmd, = (work / "otp").glob("erts-*/bin/epmd.exe")
    return [("Directory", [epmd, "-port", "14369", "-address", HOST], 14369),
            ("Broker", [work / "otp/bin/erl.exe", "-noinput", "-boot", "start_sasl",
                        "+S", "2:2", "+sbwt", "none", "-s", "rabbit", "boot"], 15673)]


def database(service, world, fresh):
    db = world / "db"
    tools = service.work / "db/bin"
    password = json.loads((world / "login.json").read_text())["admin"]
    if fresh:
        service.run("Initialize", [tools / "mariadb-install-db.exe", f"--datadir={db}",
                                   f"--password={password}", "--port=13306"])
    args = ["--no-defaults", "--protocol=tcp", "--host=" + HOST, "--port=13306", "--user=root"]
    p = service.spawn("Database", [tools / "mariadbd.exe", "--no-defaults", "--console",
                      f"--datadir={db}", "--bind-address=" + HOST, "--port=13306",
                      "--innodb-buffer-pool-size=128M", "--max-connections=240"])
    service.children.append(("Database", p))
    auth = dict(service.env, MYSQL_PWD=password)
    p.shutdown = ([tools / "mariadb-admin.exe", *args, "shutdown"], auth)
    service.wait(lambda: service.listening(13306), 60, "database startup")

    def sql(statement):
        return subprocess.check_output([tools / "mariadb.exe", *args, "-BN"], input=statement,
                                       text=True, encoding="utf-8", stderr=subprocess.DEVNULL,
                                       timeout=30, env=auth, creationflags=subprocess.CREATE_NO_WINDOW).strip()
    if Path(sql("SELECT @@datadir")) != db:
        raise Problem("Unexpected database directory. Stop the other server and try again.")
    if fresh:
        sql(provision(world))
    return sql


def terminate(proc):
    try:
        if hasattr(proc, "shutdown"):
            command, env = proc.shutdown
            subprocess.run(command, env=env, creationflags=subprocess.CREATE_NO_WINDOW,
                           timeout=45, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        elif hasattr(proc, "stop_file"):
            proc.stop_file.touch()
        else:
            proc.terminate()
        return proc.wait(timeout=30)
    except (OSError, subprocess.SubprocessError):
        proc.kill()
        proc.wait()
        return -1
