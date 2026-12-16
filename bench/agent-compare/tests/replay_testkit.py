"""Gemeinsame Hilfen der Replay-Tests: ein Mini-Git-Repo mit Merge-"PRs" und Spiegel. Alles lokal, in Sekunden."""
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))
_TMP = tempfile.mkdtemp(prefix="replay-test-")

from replay.schema import Task  # noqa: E402

GIT_ENV = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": "/nonexistent", "GIT_CONFIG_GLOBAL": "/dev/null",
           "GIT_CONFIG_NOSYSTEM": "1", "GIT_AUTHOR_NAME": "T", "GIT_AUTHOR_EMAIL": "t@example.invalid",
           "GIT_COMMITTER_NAME": "T", "GIT_COMMITTER_EMAIL": "t@example.invalid"}


def git(cwd, *args):
    r = subprocess.run(["git", *args], cwd=cwd, env=GIT_ENV, capture_output=True, text=True)
    assert r.returncode == 0, (args, r.stdout, r.stderr)
    return r.stdout.strip()


def make_repo(n=6, tmp=None):
    """Repo mit n gemergten PRs (--no-ff) und je einem direkten Commit auf main dazwischen. Liefert (spiegel, tasks)."""
    tmp = Path(tmp or tempfile.mkdtemp(prefix="repo-", dir=_TMP))
    src = tmp / "src"
    src.mkdir()
    git(src, "init", "-q", "-b", "main")
    (src / "CLAUDE.md").write_text("# Notizen des Repos\nStand 0\n")
    (src / "README.md").write_text("Mini\n")
    git(src, "add", "-A")
    git(src, "commit", "-q", "-m", "init")
    tasks = []
    for i in range(1, n + 1):
        base = git(src, "rev-parse", "HEAD")
        git(src, "switch", "-q", "-c", f"pr{i}")
        (src / f"feature{i}.go").write_text(f"package p\n\nfunc F{i}() int {{ return {i} }}\n")
        (src / "pkg").mkdir(exist_ok=True)
        (src / "pkg" / f"mod{i}.txt").write_text(f"modul {i}\n")
        git(src, "add", "-A")
        git(src, "commit", "-q", "-m", f"PR {i}")
        git(src, "switch", "-q", "main")
        git(src, "merge", "-q", "--no-ff", "-m", f"Merge PR {i}", f"pr{i}")
        merge = git(src, "rev-parse", "HEAD")
        tasks.append(Task(repo="beispiel/repo", pr=i, base=base, merge=merge, position=i, klasse="I",
                          schicht="wissensabhängig" if i % 2 else "lokal", prompt=f"Setze Aufgabe {i} um."))
        if i % 2:
            (src / "README.md").write_text(f"Mini, Stand nach PR {i}\n")  # direkter Commit zwischen zwei PRs
            git(src, "commit", "-q", "-am", f"direkt nach PR {i}")
    mirror = tmp / "mirror.git"
    git(tmp, "clone", "-q", "--mirror", str(src), str(mirror))
    return mirror, tasks


class ReplayCase(unittest.TestCase):
    """Ein Spiegel für die Klasse, ein frisches Ausgabeverzeichnis je Test."""

    @classmethod
    def setUpClass(cls):
        cls.mirror, cls.tasks = make_repo(6)

    def setUp(self):
        self.out = Path(tempfile.mkdtemp(prefix="out-", dir=_TMP))

    def runner(self, arm, agent, grader=None, rep=1, tasks=None, **kw):
        from replay.mocks import MockGrader
        from replay.arms import get_arm
        from replay.interfaces import NullBackground
        from replay.runner import ChainRunner
        if "background" not in kw and get_arm(arm).background:
            kw["background"] = NullBackground()  # ohne Sandbox-Verdrahtung gibt es kein ctx watch
        return ChainRunner(tasks or self.tasks, self.mirror, self.out, arm, rep, agent, grader or MockGrader(), **kw)

    def metas(self):
        import json
        return {p.parent.name: json.loads(p.read_text()) for p in sorted((self.out / "runs").glob("*/meta.json"))}
