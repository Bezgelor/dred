"""Bundle only a fresh, patched build, its runtime and world migrations."""
from pathlib import Path
import sys
import zipfile

root, dest = map(Path, sys.argv[1:])
if {p.name for p in root.iterdir()} != {"run", "sdk", "world", "WORLD-LICENSE", "NEXUSFOREVER-LICENSE"}:
    raise SystemExit("Use a clean staging directory.")
if len(list((root / "world").rglob("*.sql"))) != 71:
    raise SystemExit("Wrong world database.")
with dest.open("xb") as out:
    out.write(b"#!/usr/bin/python3 -I\n")
    with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED, compresslevel=2) as z:
        z.write(Path(__file__).with_name("SOURCES.txt"), "SOURCES.txt")
        z.write(Path(__file__).with_name("server.py"), "__main__.py")
        z.write(Path(__file__).with_name("backups.py"), "backups.py")
        z.write(Path(__file__).with_name("world_config.py"), "world_config.py")
        for p in sorted(root.rglob("*")):
            if p.is_symlink() or p.suffix in {".tbl", ".nfmap", ".log", ".archive", ".index"}:
                raise SystemExit("Unexpected file in the build.")
            if p.name.endswith(".example.json") and p.with_name(p.name.replace(".example", "")).exists():
                raise SystemExit("Refusing to include local settings.")
            if p.is_file():
                z.write(p, p.relative_to(root))
dest.chmod(0o700)
