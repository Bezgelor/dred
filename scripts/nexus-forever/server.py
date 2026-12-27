"""NexusForever Linux preview. Only DRED owns the command pipe."""
import concurrent.futures
import fcntl
import json
import os
from pathlib import Path
import pwd
import re
import resource
import secrets
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import zipfile

import backups

VERSION = "0.1.0"
DATABASES = ("auth", "character", "world", "group", "chat", "friendship", "query")
SERVICES = ("StsServer", "AuthServer", "API.Account", "API.Character", "Server.GroupServer",
            "Server.ChatServer", "Server.Character", "Server.Friendship", "WorldServer")
PORTS = (13306, 14369, 15673, 25674, 6600, 23115, 24000, 4000, 4001)
BROKER = "/usr/lib/rabbitmq/bin/rabbitmq-server"
HOST = "127.0.0.1"


class Problem(Exception):
    """Only reviewed messages may cross the pipe."""


def check_client(folder):
    try:
        client = Path(folder)
        patch = client.parent / "Patch"
        if not client.is_absolute() or not (client / "WildStar64.exe").is_file():
            raise ValueError
        for name in ("ClientData", "ClientDataEN"):
            if not (patch / (name + ".archive")).is_file():
                raise ValueError
            with (patch / (name + ".index")).open("rb") as f:
                if f.read(4) != b"KCAP":
                    raise ValueError
                f.seek(0x208)
                size, _, table, count, info = struct.unpack("<5Q", f.read(40))
                if info >= count or size > os.fstat(f.fileno()).st_size:
                    raise ValueError
                f.seek(table + 16 * info)
                f.seek(struct.unpack("<Q", f.read(8))[0])
                magic, _, build = struct.unpack("<4sII", f.read(12))
                if magic != b"XDIA" or build != 16042:
                    raise ValueError
        return patch
    except (TypeError, ValueError, OSError, OverflowError, struct.error):
        raise Problem("Choose the WildStar build 16042 client folder with English game files in Settings.") from None


def check_ports():
    for port in PORTS:
        with socket.socket() as sock:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            try:
                sock.bind((HOST, port))
            except OSError:
                raise Problem(f"Port {port} is in use. Stop the other local server first.") from None


def listening(port):
    try:
        with socket.create_connection((HOST, port), timeout=0.5):
            return True
    except OSError:
        return False


def configure(work, world):
    auth = json.loads((world / "login.json").read_text())

    def connect(name):
        if name not in DATABASES:
            raise ValueError
        return f"server={HOST};port=13306;user=dred;password={auth['database']};database=nf{name}"

    templates = sorted((work / "run").glob("*/*.example.json"))
    if len(templates) != 10:
        raise Problem("Incomplete server package.")
    for src in templates:
        raw = re.sub(r'server=127\.0\.0\.1;port=3306;user=nexusforever;password=nexusforever;database=nexus_forever_([a-z]+)',
                     lambda match: connect(match[1]), src.read_text())
        raw = raw.replace("0.0.0.0", HOST).replace("http://localhost", "http://" + HOST)
        raw = raw.replace("amqp://nexusforever:nexusforever@localhost:5672",
                          f"amqp://dred:{auth['broker']}@{HOST}:15673")
        cfg = json.loads(raw)
        if "GameTable" in cfg:
            cfg["GameTable"]["GameTablePath"] = str(world / "tbl")
        if "Script" in cfg:
            cfg["Script"]["Dynamic"]["Enable"] = False
            cfg["Realm"]["Map"]["MapPath"] = str(world / "map")
        if "WorldDatabase" in cfg:
            cfg = {"ConnectionStrings": {n + "db": connect(n) for n in DATABASES},
                   "WorldDatabase": {"Path": str(work / "world")},
                   "AccountCreation": auth["account"]}
        src.with_name(src.name.replace(".example", "")).write_text(json.dumps(cfg))
    (work / "rabbitmq.conf").write_text(
        f"listeners.tcp.1 = {HOST}:15673\ndistribution.listener.interface = {HOST}\n"
        f"default_user = dred\ndefault_pass = {auth['broker']}\n")


class Supervisor:
    def __init__(self, root, lock):
        self.root, self.lock = root, lock
        self.home = root / "personal"
        self.store = backups.Store(root)
        self.store.recover()
        self.children = []
        self.cancel = threading.Event()
        self.failed = False
        self.reset()

    def reset(self):
        if self.home.exists():
            self.set("stopped", "Ready to start.")
        else:
            self.set("missing", "Set up a world using your local WildStar files.")

    def environment(self, work):
        self.log = Path(tempfile.mkdtemp(prefix="log-", dir=self.root))
        self.work = work
        self.env = dict(PATH="/usr/bin:/usr/sbin:/bin", LANG="C.UTF-8", HOME=str(work),
                        DOTNET_ROOT=str(work / "sdk"), DOTNET_gcServer="0",
                        DOTNET_CLI_TELEMETRY_OPTOUT="1", ERL_EPMD_ADDRESS=HOST,
                        ERL_EPMD_PORT="14369", RABBITMQ_NODENAME="dred@localhost",
                        RABBITMQ_CONFIG_FILE=str(work / "rabbitmq.conf"),
                        RABBITMQ_CONF_ENV_FILE="/dev/null", RABBITMQ_DIST_PORT="25674",
                        RABBITMQ_MNESIA_BASE=str(work / "rabbit"),
                        RABBITMQ_LOG_BASE=str(self.log), RABBITMQ_PID_FILE=str(work / "rabbit.pid"),
                        RABBITMQ_SERVER_ADDITIONAL_ERL_ARGS="+S 2:2")

    def set(self, stage, message):
        self.state = (stage, message)

    def spawn(self, name, args, cwd=None, data=None):
        with (self.log / name).open("wb") as log:
            p = subprocess.Popen(args, cwd=cwd or self.work, env=self.env, start_new_session=True,
                                 stdin=subprocess.PIPE if data else subprocess.DEVNULL,
                                 stdout=log, stderr=subprocess.STDOUT, pass_fds=(self.lock,))
        if data:
            try:
                p.stdin.write(data.encode())
                p.stdin.close()
            except OSError:
                self.terminate(p)
                raise
        return p

    def wait(self, ready, timeout, name):
        end = time.monotonic() + timeout
        while True:
            if self.cancel.is_set():
                raise InterruptedError
            if any(p.poll() is not None for _, p in self.children):
                raise Problem(f"A service stopped during {name}. Check the private logs.")
            if ready():
                return
            if time.monotonic() >= end:
                raise Problem(f"Timed out during {name}. Check the private logs.")
            self.cancel.wait(0.3)

    @staticmethod
    def terminate(p):
        if p.poll() is not None:
            return p.returncode
        os.killpg(p.pid, signal.SIGTERM)
        try:
            return p.wait(timeout=30)
        except subprocess.TimeoutExpired:
            os.killpg(p.pid, signal.SIGKILL)
            return p.wait()

    def run(self, name, args, cwd=None, data=None):
        p = self.spawn(name, args, cwd, data)
        try:
            self.wait(lambda: p.poll() is not None, 600, name)
            if p.returncode:
                raise Problem(f"{name} failed. Check the private logs.")
        finally:
            self.terminate(p)

    def extract(self):
        with zipfile.ZipFile(sys.argv[0]) as package:
            package.extractall(self.work)
        self.dotnet = self.work / "sdk/dotnet"
        self.dotnet.chmod(0o700)

    def assets(self, world, patch):
        def generate(i):
            args = ["-e"] if not i else ["-g", "--worldId", str(i)]
            self.run(f"MapGenerator-{i}", [self.dotnet, self.work / "run/MapGenerator/NexusForever.MapGenerator.dll",
                                         "-i", patch, "-o", world, *args])
        generate(0)
        tables = world / "tbl"
        if len(list(tables.glob("*.tbl"))) != 384 or not (tables / "en-US.bin").is_file():
            raise Problem("WildStar tables are incomplete. Check your installation.")
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as workers:
            list(workers.map(generate, (22, 51, 1061, 3460)))
        for name in ("NewPlayerExperience", "Eastern", "Western", "NewCentral"):
            if not (world / "map" / (name + ".nfmap")).is_file():
                raise Problem("A required WildStar map could not be generated.")

    def database(self, world, fresh):
        db = world / "db"
        user = pwd.getpwuid(os.getuid()).pw_name
        sock = str(self.work / "db.sock")
        if fresh:
            self.run("Initialize", ["/usr/bin/mariadb-install-db", "--no-defaults", f"--datadir={db}",
                                    "--skip-test-db", f"--auth-root-socket-user={user}"])
        self.children.append(("Database", self.spawn("Database", [
            "/usr/sbin/mariadbd", "--no-defaults", f"--datadir={db}", f"--socket={sock}",
            f"--pid-file={self.work}/db.pid", f"--bind-address={HOST}", "--port=13306",
            "--skip-name-resolve", "--max-connections=240", "--innodb-buffer-pool-size=128M"])))
        self.wait(lambda: Path(sock).exists() and listening(13306), 60, "database startup")
        if fresh:
            pw = json.loads((world / "login.json").read_text())["database"]
            sql = f"CREATE USER 'dred'@'{HOST}' IDENTIFIED BY '{pw}';\n"
            for db in DATABASES:
                sql += f"CREATE DATABASE nf{db} CHARACTER SET utf8mb4;\n"
                sql += f"GRANT ALL PRIVILEGES ON nf{db}.* TO 'dred'@'{HOST}';\n"
            self.run("Provision", ["mariadb", "--no-defaults", f"--socket={sock}", "-u", user], data=sql)

    def migrate(self):
        name = "Aspire.Database.Migrations"
        self.run("Import", [self.dotnet, f"NexusForever.{name}.dll"], self.work / "run" / name)
        log = (self.log / "Import").read_text(errors="replace")
        if (len(re.findall(r"Applying world database migration:|Skipping already applied world database migration:", log)) != 71
                or re.search(r"Failed to apply|Unhandled exception|^fail:|\[ERROR|\[FATAL", log, re.I | re.M)):
            raise Problem("World import failed. Your previous world is unchanged.")

    def setup(self, world, patch):
        self.set("busy", "Preparing tables and maps from WildStar. This can take several minutes.")
        self.assets(world, patch)
        self.set("busy", "Creating the private database and importing the world.")
        auth = dict(database=secrets.token_hex(24), broker=secrets.token_hex(24),
                    account=dict(Username="local@example.test", Password=secrets.token_hex(8)))
        (world / "login.json").write_text(json.dumps(auth))
        (world / "Account.txt").write_text("Local NexusForever login\nlocal@example.test\n" + auth["account"]["Password"] + "\n")
        configure(self.work, world)
        self.database(world, True)
        self.migrate()
        self.stop()
        if self.cancel.is_set():
            raise InterruptedError
        world.rename(self.home)

    def start(self):
        configure(self.work, self.home)
        self.database(self.home, False)
        for name, args, port in [("Directory", ["epmd", "-port", "14369", "-address", HOST], 14369),
                                 ("Broker", [BROKER], 15673)]:
            self.children.append((name, self.spawn(name, args)))
            self.wait(lambda: listening(port), 60, name)
        for name in SERVICES:
            self.children.append((name, self.spawn(name, [self.dotnet, f"NexusForever.{name}.dll"],
                                                   self.work / "run" / name)))
            self.cancel.wait(1)
            if self.cancel.is_set():
                raise InterruptedError
        log = self.log / "WorldServer"
        self.wait(lambda: b"Application started." in log.read_bytes()
                  and all(listening(i) for i in (4000, 4001, 6600, 23115, 24000)), 240, "world startup")
        # The authentication service needs one realm discovery interval.
        if not self.cancel.wait(10):
            self.set("running", "Connect to 127.0.0.1 with the local account.")
            self.wait(lambda: False, float("inf"), "play")

    def stop(self):
        unsafe = False
        while self.children:
            name, p = self.children.pop()
            try:
                code = self.terminate(p)
            except ProcessLookupError:
                code = p.wait()
            if name in ("WorldServer", "Database"):
                data = (self.log / name).read_bytes()
                unsafe |= code != 0 or b"[FATAL" in data or b"Unhandled exception" in data
                if name == "WorldServer":
                    unsafe |= b"Stopped!" not in data
        if unsafe:
            raise Problem("Shutdown could not be verified. Check the private logs before using this world.")

    def execute(self, op, selected):
        try:
            with tempfile.TemporaryDirectory() as tmp:
                self.environment(Path(tmp))
                try:
                    self.operate(op, selected)
                finally:
                    self.stop()
        except InterruptedError:
            pass
        except backups.Invalid as e:
            self.failed = str(e)
        except Problem as e:
            self.failed = str(e)
        except Exception:
            self.failed = "Server operation failed. Check your disk space and private logs."
        if self.failed:
            self.set("failed", self.failed)
        else:
            self.reset()

    def operate(self, op, selected):
        check_ports()
        if op in ("backup", "restore"):
            if self.children or not self.home.is_dir():
                raise Problem("Stop NexusForever before managing backups.")
            if op == "backup":
                self.set("busy", "Saving and checking your world.")
                self.store.save()
            else:
                self.set("busy", "Checking the backup and saving your current world before restoring.")
                self.store.restore(selected)
            return
        if not Path(BROKER).is_file() or not Path("/usr/sbin/mariadbd").is_file():
            raise Problem("This preview requires Debian 13 with MariaDB and RabbitMQ installed.")
        self.extract()
        if op == "setup":
            patch = check_client(selected)
            stage = Path(tempfile.mkdtemp(dir=self.root, prefix="setup-"))
            try:
                self.setup(stage, patch)
            finally:
                shutil.rmtree(stage, ignore_errors=True)
        else:
            self.start()


def serve(root):
    with (root / "personal.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        server = Supervisor(root, lock.fileno())
        worker = None
        saving = False
        try:
            for line in sys.stdin:
                req = json.loads(line)
                if req["protocol"] != 1 or req["world"] != "personal":
                    raise ValueError
                op = req["action"]["op"]
                stage, _ = server.state
                if op in ("backup", "restore") and stage == "stopped":
                    saving = True
                    server.set("busy", "Preparing a private world copy.")
                    worker = threading.Thread(target=server.execute, args=(op, req["action"].get("id")))
                    worker.start()
                elif op in ("setup", "start") and stage == ("missing" if op == "setup" else "stopped"):
                    saving = False
                    server.cancel.clear()
                    server.set("starting", "Preparing NexusForever…")
                    worker = threading.Thread(target=server.execute, args=(op, req.get("selected")))
                    worker.start()
                elif op == "stop" and not saving and stage in ("starting", "busy", "running"):
                    server.set("stopping", "Waiting for services to close.")
                    server.cancel.set()
                elif op != "status":
                    raise ValueError
                stage, message = server.state
                actions = {"missing": ["setup"], "stopped": ["start"], "running": ["stop", "show_account"],
                           "busy": ["stop"], "starting": ["stop"]}
                points = []
                if stage == "stopped":
                    points = server.store.points()
                    actions["stopped"].append("backup")
                    if points:
                        actions["stopped"].append("restore")
                elif stage == "busy" and saving:
                    actions["busy"] = []
                if stage == "failed":
                    server.failed = False
                    server.reset()
                print(json.dumps(dict(protocol=1, request=req["request"], stage=stage, message=message,
                                      version=VERSION, points=points, capabilities=actions.get(stage, []))), flush=True)
        finally:
            server.cancel.set()
            if worker:
                worker.join()


if __name__ == "__main__":
    if os.geteuid() == 0 or sys.argv[1:] != ["--control-stdio"]:
        sys.exit(1)
    os.umask(0o077)
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    serve(Path(sys.argv[0]).resolve().parent.parent)
