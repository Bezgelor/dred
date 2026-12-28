"""NexusForever local server. Only DRED owns the command pipe."""
import concurrent.futures
from contextlib import contextmanager
import json
import os
from pathlib import Path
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

if os.name == "nt":
    import msvcrt
    import windows_support
else:
    import fcntl
    import pwd
    import resource

import backups
from world_config import HOST, Problem, check_import, configure, provision

VERSION = "0.1.1"
SERVICES = ("StsServer", "AuthServer", "API.Account", "API.Character", "Server.GroupServer",
            "Server.ChatServer", "Server.Character", "Server.Friendship", "WorldServer")
PORTS = (13306, 14369, 15673, 25674, 6600, 23115, 24000, 4000, 4001)
BROKER = "/usr/lib/rabbitmq/bin/rabbitmq-server"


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


@contextmanager
def workspace(root, windows):
    # Windows remembers firewall choices by program path. The world lock
    # serializes these operations. Never run files left by an earlier session.
    if windows:
        work = root / "services"
        try:
            work.mkdir(mode=0o700)
        except FileExistsError:
            # A crash or an unrelated directory must not lead to reuse or deletion.
            pass
        else:
            try:
                yield work
            finally:
                shutil.rmtree(work)
            return
    with tempfile.TemporaryDirectory() as tmp:
        yield Path(tmp)


def launch(folder, work):
    check_client(folder)
    client = (Path(folder) / "WildStar64.exe").resolve(strict=True)
    env = {k: v for k, v in os.environ.items() if not k.upper().startswith("DRED_")}
    streams = dict(stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if os.name == "nt":
        # Pass an explicit application name. WildStar expects /auth first.
        args = ("/auth 127.0.0.1 /authNc 127.0.0.1 /lang en /patcher 127.0.0.1 "
                "/SettingsKey WildStar /realmDataCenterId 9")
        return subprocess.Popen(args, executable=str(client), cwd=client.parent, env=env, **streams)
    wine = shutil.which("wine") or shutil.which("wine64")
    if not wine:
        raise Problem("Install Wine to launch WildStar on this computer.")
    if env.get("WILDSTAR_PREFIX"):
        env["WINEPREFIX"] = env["WILDSTAR_PREFIX"]
    return subprocess.Popen([wine, work / "run/launch.exe"], cwd=client.parent, env=env,
                            start_new_session=True, **streams)


def check_ports():
    for port in PORTS:
        with socket.socket() as sock:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE if os.name == "nt" else socket.SO_REUSEADDR, 1)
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


class Supervisor:
    def __init__(self, root, lock):
        self.root, self.lock = root, lock
        self.home = root / "personal"
        self.store = backups.Store(root)
        self.store.recover()
        self.children = []
        self.game = None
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

        if os.name == "nt":
            self.env.update(windows_support.environment(work, self.log))

    def set(self, stage, message):
        self.state = (stage, message)

    def spawn(self, name, args, cwd=None, data=None):
        with (self.log / name).open("wb") as log:
            options = (dict(creationflags=subprocess.CREATE_NO_WINDOW) if os.name == "nt"
                       else dict(start_new_session=True, pass_fds=(self.lock,)))
            p = subprocess.Popen(args, cwd=cwd or self.work, env=self.env,
                                 stdin=subprocess.PIPE if data else subprocess.DEVNULL,
                                 stdout=log, stderr=subprocess.STDOUT, **options)
        if os.name == "nt" and name in SERVICES:
            p.stop_file = cwd / "dred.stop"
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
        if os.name == "nt":
            return windows_support.terminate(p)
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
        if os.name == "nt":
            windows_support.extract(os.environ["DRED_NEXUS_EXE"], self.work)
            self.dotnet = self.work / "sdk/dotnet.exe"
            return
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

    listening = staticmethod(listening)

    def database(self, world, fresh):
        if os.name == "nt":
            return windows_support.database(self, world, fresh)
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
            self.run("Provision", ["mariadb", "--no-defaults", f"--socket={sock}", "-u", user], data=provision(world))

    def migrate(self):
        name = "Aspire.Database.Migrations"
        self.run("Import", [self.dotnet, f"NexusForever.{name}.dll"], self.work / "run" / name)
        log = (self.log / "Import").read_text(errors="replace")
        check_import(log)

    def setup(self, world, patch):
        self.set("busy", "Preparing tables and maps from WildStar. This can take several minutes.")
        self.assets(world, patch)
        self.set("busy", "Creating the private database and importing the world.")
        auth = dict(database=secrets.token_hex(24), broker=secrets.token_hex(24),
                    account=dict(Username="local@example.test", Password=secrets.token_hex(8)))
        if os.name == "nt":
            auth["admin"] = secrets.token_hex(24)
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
        self.start_broker()
        self.start_services()

    def start_broker(self):
        commands = windows_support.broker(self.work) if os.name == "nt" else [
            ("Directory", ["epmd", "-port", "14369", "-address", HOST], 14369),
            ("Broker", [BROKER], 15673),
        ]
        for name, args, port in commands:
            self.children.append((name, self.spawn(name, args)))
            self.wait(lambda: listening(port), 60, name)

    def start_services(self):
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
            self.set("running", "Choose Show local login file for your password, then Launch WildStar. Sign in as local@example.test.")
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
            with workspace(self.root, os.name == "nt") as work:
                self.environment(work)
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
        if os.name != "nt" and (not Path(BROKER).is_file() or not Path("/usr/sbin/mariadbd").is_file()):
            raise Problem("This preview requires Debian 13 with MariaDB and RabbitMQ installed.")
        if op == "setup":
            patch = check_client(selected)
        self.extract()
        if op == "setup":
            stage = Path(tempfile.mkdtemp(dir=self.root, prefix="setup-"))
            try:
                self.setup(stage, patch)
            finally:
                shutil.rmtree(stage, ignore_errors=True)
        else:
            self.start()


def serve(root):
    with (root / "personal.lock").open("a") as lock:
        if os.name == "nt":
            lock.seek(0)
            msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
        else:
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
                elif op == "play":
                    try:
                        if stage != "running" or server.cancel.is_set():
                            raise Problem("Start NexusForever before launching WildStar.")
                        if server.game is not None and server.game.poll() is None:
                            raise Problem("WildStar is already open. Close it before launching again.")
                        server.game = launch(req.get("selected"), server.work)
                    except (OSError, Problem) as exc:
                        # Fail only the request. The world must keep running.
                        reason = str(exc) if isinstance(exc, Problem) else "Cannot launch WildStar. Check the client folder in Settings."
                        print(json.dumps(dict(protocol=1, request=req["request"], stage="failed",
                                              message=reason, version=VERSION)), flush=True)
                        continue
                elif op != "status":
                    raise ValueError
                stage, message = server.state
                actions = {"missing": ["setup"], "stopped": ["start"], "running": ["stop", "show_account", "play"],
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
    if sys.argv[1:] != ["--control-stdio"]:
        sys.exit(1)
    if os.name == "nt":
        sys.stdin.reconfigure(encoding="utf-8")
        serve(Path(os.environ["DRED_NEXUS_EXE"]).resolve().parent.parent)
    else:
        if os.geteuid() == 0:
            sys.exit(1)
        os.umask(0o077)
        resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
        serve(Path(sys.argv[0]).resolve().parent.parent)
