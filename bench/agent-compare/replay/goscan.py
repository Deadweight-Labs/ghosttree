"""Aufruf des Go-Hilfsprogramms goscan (Quelle: replay/goscan/). Das Programm wird bei Bedarf in den privaten Ordner gebaut."""
import hashlib
import json
import os
import subprocess
import tarfile
import tempfile
from pathlib import Path

from . import common as c

SRC = Path(__file__).resolve().parent / "goscan"


def binary():
    """Pfad der gebauten Binärdatei; sie trägt den Hash der Quellen im Namen, veraltete werden nicht wiederverwendet."""
    h = hashlib.sha256()
    for f in sorted(SRC.glob("*.go")) + [SRC / "go.mod"]:
        h.update(f.read_bytes())
    out = c.private_root() / "bin" / f"goscan-{h.hexdigest()[:12]}"
    if not out.exists():
        out.parent.mkdir(parents=True, exist_ok=True)
        env = {**os.environ, "GOFLAGS": "-mod=mod", "GOTOOLCHAIN": "local"}
        r = subprocess.run(["go", "build", "-o", str(out), "."], cwd=SRC, capture_output=True, text=True, env=env)
        if r.returncode != 0:
            raise RuntimeError(f"goscan lässt sich nicht bauen: {r.stderr[-500:]}")
    return out


def _run(*args):
    r = subprocess.run([str(binary()), *args], capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError(f"goscan {args[0]} gescheitert: {r.stderr[-500:]}")
    return r.stdout


def decls(root, dirs):
    """{'decls': [...], 'imports': {datei: [{alias, path}]}} der Nicht-Test-Dateien in `dirs` unter `root`."""
    return json.loads(_run("decls", str(root), *dirs)) if dirs else {"decls": [], "imports": {}}


def uses(root, files):
    return json.loads(_run("uses", str(root), *files)) if files else []


def scaffold(root, entries):
    with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as f:
        json.dump(entries, f)
    try:
        _run("scaffold", str(root), f.name)
    finally:
        os.unlink(f.name)


def export_tree(mirror, sha, dest, pathspecs=None):
    """Legt den Stand `sha` (oder nur die Pfade) unter `dest` ab. Kein Checkout, keine Hooks, keine .git."""
    dest = Path(dest)
    dest.mkdir(parents=True, exist_ok=True)
    cmd = ["git", "-C", str(mirror), "archive", "--format=tar", sha]
    if pathspecs:
        cmd += ["--", *pathspecs]
    with tempfile.TemporaryFile() as tmp:
        r = subprocess.run(cmd, stdout=tmp, stderr=subprocess.PIPE)
        if r.returncode != 0:
            # Pfade, die es in diesem Stand nicht gibt, sind kein Fehler: dann bleibt der Baum leer.
            return False
        tmp.seek(0)
        with tarfile.open(fileobj=tmp) as tar:
            tar.extractall(dest, filter="data")
    return True
