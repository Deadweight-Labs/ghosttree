"""Git-Seite des Replays: Klon nur bis base_k, Prüfung des Klons, Dateiliste des echten PRs, Arbeitsstand als Patch.

Der Klon wird aus einem Spiegel gebaut (`git init`, `git fetch <spiegel> <base>`, keine Tags, keine weiteren Refs). Der
Spiegel und die Befehle darauf sind vertrauenswürdig und laufen auf dem Host. Alles auf dem Repo, das der Agent
beschrieben hat, läuft über einen `GitExec`: `HostGit` (Probeläufe, Tests) oder `SandboxGit` (Sandbox ohne Netz über make_sandbox)."""
from __future__ import annotations

import os
import subprocess
from dataclasses import dataclass
from pathlib import Path

from ._harness import GIT, IsolationError, bench, rm_tree, sbx

TRUSTED_ENV = {"PATH": "/usr/local/bin:/usr/bin:/bin", "LANG": "C.UTF-8", "HOME": "/nonexistent", "GIT_CONFIG_NOSYSTEM": "1",
               "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_TERMINAL_PROMPT": "0"}
MAIN = "main"
PATCH_ARGS = ["diff", "--binary", "--no-ext-diff", "--no-textconv", "--cached"]


class ReplayIntegrityError(RuntimeError):
    """Der Klon enthält etwas, das er nicht enthalten darf (späterer Merge, fremde Refs). Die Kette bricht ab."""


class PatchError(RuntimeError):
    """Der Arbeitsstand des Agenten ließ sich nicht als Patch sichern."""


@dataclass
class GitResult:
    rc: int
    stdout: str
    stderr: str


def trusted_git(cwd, *args, check=True):
    r = subprocess.run(["git", *args], cwd=cwd, env=TRUSTED_ENV, capture_output=True, text=True,
                       stdin=subprocess.DEVNULL, timeout=900)
    if check and r.returncode != 0:
        raise RuntimeError(f"git {' '.join(args)} -> {r.returncode}: {(r.stdout + r.stderr)[-1500:]}")
    return GitResult(r.returncode, r.stdout, r.stderr)


def prepare_clone(mirror, task, work, remote=None):
    """Baut work neu: nur die Objekte, die von task.base aus erreichbar sind, ein Branch `main` auf base, nichts sonst.
    `remote` (eine URL, nie geholt) trägt `origin` ein: ghosttree legt Wissen je Projekt ab, und das Projekt ist der kanonische Remote."""
    work = Path(work)
    rm_tree(work)
    work.mkdir(parents=True)
    trusted_git(work, "init", "-q", "-b", MAIN)
    trusted_git(work, "-c", "protocol.file.allow=always", "fetch", "-q", "--no-tags", "--no-recurse-submodules",
                str(mirror), task.base)
    # FETCH_HEAD trägt den Pfad des Spiegels; der Agent soll ihn nicht sehen
    (work / ".git" / "FETCH_HEAD").unlink(missing_ok=True)
    trusted_git(work, "update-ref", f"refs/heads/{MAIN}", task.base)
    trusted_git(work, "reset", "-q", "--hard", "HEAD")
    if remote:
        trusted_git(work, "remote", "add", "origin", remote)


def verify_clone(work, task, tasks):
    """Prüft den frischen Klon: HEAD ist base, der Merge dieser und jeder späteren Aufgabe fehlt, for-each-ref zeigt
    nur refs/heads/main auf base. Liefert die Befunde für meta.json oder wirft ReplayIntegrityError."""
    head = trusted_git(work, "rev-parse", "HEAD").stdout.strip()
    problems = []
    if head != task.base:
        problems.append(f"HEAD {head} ist nicht base {task.base}")
    present = []
    for t in tasks:
        if t.position >= task.position:
            if trusted_git(work, "cat-file", "-e", t.merge, check=False).rc == 0:
                present.append(t.merge)
    if present:
        problems.append(f"Merge-Commits der Aufgabe oder späterer Aufgaben sind im Klon: {present}")
    refs = [ln for ln in trusted_git(work, "for-each-ref", "--format=%(refname) %(objectname)").stdout.splitlines() if ln]
    if refs != [f"refs/heads/{MAIN} {task.base}"]:
        problems.append(f"unerwartete Refs: {refs}")
    if (work / ".git" / "packed-refs").exists() and "refs/tags" in (work / ".git" / "packed-refs").read_text():
        problems.append("Tags in packed-refs")
    if problems:
        raise ReplayIntegrityError(f"Klon für PR {task.pr}: " + "; ".join(problems))
    return {"head": head, "refs": refs, "merge_absent": True, "later_merges_checked": sum(
        1 for t in tasks if t.position >= task.position)}


def oracle_files(mirror, task):
    """Dateiliste des echten PRs (base..merge) aus dem Spiegel; Vorrang hat `task.files`."""
    if task.files:
        return list(task.files)
    out = trusted_git(mirror, "diff", "--name-only", "-z", task.base, task.merge).stdout
    return sorted(f for f in out.split("\0") if f)


def harden_config(work):
    """Ersetzt .git/config des Agenten-Repos (reset_git_config des Harness) und entfernt danach den Remote-Abschnitt,
    den der Harness für ledgerly einträgt: ein Replay-Klon hat keinen Remote."""
    bench.reset_git_config(work)
    cfg = Path(work) / ".git" / "config"
    cfg.write_text("[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n\tlogallrefupdates = true\n")


class HostGit:
    """Git auf dem Host mit den Schutzschaltern des Harness (GIT). Für Probeläufe und Tests; der echte Lauf nimmt SandboxGit."""

    def run(self, work, argv):
        env = dict(TRUSTED_ENV, GIT_CONFIG_GLOBAL="/dev/null")
        r = subprocess.run([*GIT, *argv], cwd=work, env=env, capture_output=True, text=True, stdin=subprocess.DEVNULL,
                           timeout=900)
        return GitResult(r.returncode, r.stdout, r.stderr)


class SandboxGit:
    """Git in einer Sandbox ohne Netz (make_sandbox): der Stand des Agenten wird beschreibbar nach /work gehängt,
    HOME ist ein leeres Wegwerfverzeichnis. `kind` ist "container" oder "bwrap" (BENCH_SANDBOX)."""

    def __init__(self, kind, scratch, **box_kw):
        self.kind, self.scratch, self.n, self.box_kw = kind, Path(scratch), 0, box_kw

    def run(self, work, argv):
        self.n += 1
        work = Path(work).resolve()
        home = self.scratch / f"git-home-{self.n}"
        rm_tree(home)
        home.mkdir(parents=True)
        env = {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": sbx.SANDBOX_HOME, "LANG": "C.UTF-8", "TMPDIR": "/tmp",
               "GIT_CONFIG_NOSYSTEM": "1"}
        spec = sbx.SandboxSpec(
            run_id=f"git-{os.getpid()}-{self.n}", env=env, host_home=str(Path.home()),
            mounts=[sbx.Mount(str(work), "/work", True), sbx.Mount(str(home), sbx.SANDBOX_HOME, True)],
            allowed_roots=[str(work), str(home), str(self.scratch)], uid=os.getuid(), gid=os.getgid(), workdir="/work")
        box = sbx.make_sandbox(self.kind, spec, self.scratch / f"git-in-{self.n}", **self.box_kw)
        with box:
            r = box.exec([*GIT, *argv], env={**env, "GIT_CONFIG_GLOBAL": "/dev/null"}, cwd="/work", timeout=900)
        return GitResult(r.rc, r.stdout, r.stderr)


def extract_patch(git, work, base):
    """Arbeitsstand gegen base als Patch (inklusive neuer Dateien, binär sicher). Die Konfiguration des Repos wird vorher
    ersetzt; ist .git ein Symlink oder eine Datei, wirft reset_git_config IsolationError (die Kette bricht ab)."""
    work = Path(work)
    if not (work / ".git").exists():
        raise PatchError(f"{work} hat kein .git mehr")
    harden_config(work)
    add = git.run(work, ["add", "-A"])
    if add.rc != 0:
        raise PatchError(f"git add -A: {add.stderr[-500:]}")
    diff = git.run(work, [*PATCH_ARGS, base])
    if diff.rc != 0:
        raise PatchError(f"git diff: {diff.stderr[-500:]}")
    return diff.stdout
