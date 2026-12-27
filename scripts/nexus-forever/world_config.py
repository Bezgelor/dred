"""NexusForever service configuration shared by native preview builds."""
import json
import re

DATABASES = ("auth", "character", "world", "group", "chat", "friendship", "query")
HOST = "127.0.0.1"


class Problem(Exception):
    """Only reviewed messages may cross the pipe."""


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


def provision(world):
    pw = json.loads((world / "login.json").read_text())["database"]
    sql = f"CREATE USER 'dred'@'{HOST}' IDENTIFIED BY '{pw}';\n"
    for db in DATABASES:
        sql += f"CREATE DATABASE nf{db} CHARACTER SET utf8mb4;\n"
        sql += f"GRANT ALL PRIVILEGES ON nf{db}.* TO 'dred'@'{HOST}';\n"
    return sql


def check_import(log):
    if (len(re.findall(r"Applying world database migration:|Skipping already applied world database migration:", log)) != 71
            or re.search(r"Failed to apply|Unhandled exception|^fail:|\[ERROR|\[FATAL", log, re.I | re.M)):
        raise Problem("World import failed. Your previous world is unchanged.")
