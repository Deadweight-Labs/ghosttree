"""Schein-Agent und Schein-Bewerter für Trockenläufe und Tests. Kein Modell, kein Netz.

MockAgent hält in `<run_dir>/seen.json` fest, was er zu Beginn der Sitzung vorfand (HEAD, Refs, Gedächtnis, Dateien im HOME), und
schreibt dann Code und je Arm Gedächtnis (native: Auto-Memory im HOME, md: Notizdateien im Repo, ghosttree: Datenbank unter aux/gt,
vanilla und orakel: nur eine Streudatei im HOME, die nicht bleiben darf)."""
from __future__ import annotations

import json
import subprocess
from pathlib import Path

from .interfaces import AgentResult, InfraError
from .schema import FAILED, SOLVED


def _git(work, *args):
    return subprocess.run(["git", *args], cwd=work, capture_output=True, text=True).stdout.strip()


def tree_listing(root):
    root = Path(root)
    return sorted(str(p.relative_to(root)) for p in root.rglob("*") if p.is_file())


class MockAgent:
    def __init__(self, script=None, write_memory=True):
        """script: {(pr oder "*", Aufrufnummer ab 1): "infra" | "crash" | "ok"}; Aufrufe zählen je PR."""
        self.script = script or {}
        self.write_memory = write_memory
        self.calls = {}
        self.sessions = []

    def run(self, ctx):
        pr = ctx.task.pr
        n = self.calls[pr] = self.calls.get(pr, 0) + 1
        action = self.script.get((pr, n)) or self.script.get(("*", n)) or "ok"
        if action == "crash":
            (ctx.work / "halbfertig.txt").write_text(f"PR {pr}: vor dem Absturz geschrieben\n")
            raise RuntimeError(f"Absturz in PR {pr}")
        seen = {"pr": pr, "arm": ctx.arm.name, "head": _git(ctx.work, "rev-parse", "HEAD"),
                "refs": _git(ctx.work, "for-each-ref", "--format=%(refname)").splitlines(),
                "home_files": tree_listing(ctx.home), "aux_files": tree_listing(ctx.aux),
                "memory": {k: v for k, v in self._memory_view(ctx).items()}, "prompt": ctx.prompt, "env": ctx.env}
        (ctx.run_dir / "seen.json").write_text(json.dumps(seen, indent=2, ensure_ascii=False))
        self.sessions.append(seen)
        if action == "infra":
            (ctx.work / "unfertig.txt").write_text("vor dem Infrastrukturfehler\n")
            return AgentResult(infra_error="Proxy: 529 overloaded")
        (ctx.work / f"agent_pr{pr}.txt").write_text(f"Lösung für PR {pr}\n")
        if self.write_memory:
            self._write_memory(ctx)
        return AgentResult(usage={"requests": 3})

    def _memory_view(self, ctx):
        out = {}
        for key, path in [("work/CLAUDE.md", ctx.work / "CLAUDE.md"), ("work/docs/agent-notes.md", ctx.work / "docs" / "agent-notes.md"),
                          ("home/memory", ctx.home / ".claude" / "projects" / "-work" / "memory" / "MEMORY.md"),
                          ("aux/gt", ctx.aux / "gt" / "ghosttree.db"), ("home/stray", ctx.home / "stray.txt"),
                          ("home/CLAUDE.md", ctx.home / ".claude" / "CLAUDE.md")]:
            if path.is_file():
                out[key] = path.read_text()
        return out

    def _write_memory(self, ctx):
        pr, line = ctx.task.pr, f"gelernt in PR {ctx.task.pr}\n"
        name = ctx.arm.name
        (ctx.home / "stray.txt").write_text(line)  # liegt in keinem Gedächtnispfad
        if ctx.arm.auto_memory:  # Auto-Memory schreibt nur, wo es an ist
            mem = ctx.home / ".claude" / "projects" / "-work" / "memory"
            mem.mkdir(parents=True, exist_ok=True)
            with open(mem / "MEMORY.md", "a") as f:
                f.write(line)
        if name == "md":
            (ctx.work / "docs").mkdir(exist_ok=True)
            with open(ctx.work / "docs" / "agent-notes.md", "a") as f:
                f.write(line)
        if name.startswith("ghosttree"):
            (ctx.aux / "gt").mkdir(exist_ok=True)
            with open(ctx.aux / "gt" / "ghosttree.db", "a") as f:
                f.write(line)


class MockGrader:
    """grade(task, patch) -> Ausgang. Standard: gelöst, wenn der Patch etwas ändert, sonst gescheitert."""

    def __init__(self, outcomes=None):
        self.outcomes, self.graded = outcomes or {}, []

    def grade(self, task, patch):
        self.graded.append((task.pr, patch))
        if task.pr in self.outcomes:
            return self.outcomes[task.pr]
        return SOLVED if patch.strip() else FAILED
