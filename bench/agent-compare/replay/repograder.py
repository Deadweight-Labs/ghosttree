"""Bewerter für die echten Aufgaben (Go und TypeScript): Patch des Agenten, verdeckte Tests des PRs, Container ohne Netz.

`RepoGrader.grade(task, patch)` liefert einen Ausgang aus schema.OUTCOMES, `grade_detail` zusätzlich Grund und Zahlen.

Ablauf je Bewertung (alles Host-seitige schreibt nur in Verzeichnisse, die der Bewerter selbst frisch anlegt):

1. Der Patch wird als Text geprüft und zerlegt (patchcheck.py): Symlinks, Binärpatches, Pfade außerhalb des Baums und `.git`
   führen zu `gescheitert` (Grund `patch_abgelehnt`). Blöcke, die eine Testdatei berühren, fallen weg.
2. Der Baum entsteht frisch aus dem Spiegel (`git archive` auf base_k, nie aus dem Agentenbaum). Testdateien, die der PR löscht, werden
   entfernt (require_real_dirs gegen Symlinks im Baum), die verdeckten Testdateien des PRs darübergelegt.
3. Der bereinigte Patch wird in einem Container ohne Netz mit `git apply` angewendet (nie auf dem Host; außerhalb eines
   Git-Repos lehnt git Pfade außerhalb des Arbeitsbaums selbst ab).
4. Die Tests laufen in Containern ohne Netz wie in f2p.py (Go: `go test -json` je Modul; TypeScript: vitest, node_modules nur lesbar).

Ausgang:

  gelöst         alle Fail-to-Pass-Tests und alle Tests der Regressionsmenge (`must_pass`) bestehen
  gescheitert    Patch abgelehnt oder nicht anwendbar, Lösung baut nicht, ein Test aus der Menge scheitert oder fehlt, Zeitgrenze
  vertragsbruch  nur Klasse II: die Lösung baut, aber die verdeckten Tests bauen bzw. laden nicht gegen sie (Name oder Signatur des
                 Vertrags verletzt); ein Patch ohne Änderung außerhalb der Tests ist kein Vertragsbruch, sondern gescheitert
  infrastruktur  Verdeckte Tests fehlen, Container-Fehler (Isolation, Docker): wird wiederholt, zählt nie als gescheitert

Bekannte Grenze: Code des Agenten läuft in den Testprozessen und könnte den Bericht des Testlaufs (go test -v-Ausgabe auf stdout,
vitest-Bericht im Baum) beeinflussen; er läuft eingesperrt, ohne Netz und ohne Zugriff auf die verdeckten Tests außerhalb des
Containers. Der Go-Build-Cache ist je Bewertung frisch (Reflink-Kopie des vertrauten Caches der Pipeline, danach gelöscht): ein Patch kann
keine spätere Bewertung vergiften."""
from __future__ import annotations

import os
import queue
import shutil
import stat
import subprocess
import tempfile
import threading
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path

from . import common as c
from . import f2p as gof2p
from . import goscan, hidden, patchcheck
from ._harness import GIT, IsolationError, require_real_dirs, rm_tree, sbx
from .interfaces import InfraError
from .schema import CONTRACT_BREACH, FAILED, SOLVED

SLOTS = 4  # höchstens so viele Container gleichzeitig
APPLY_TIMEOUT = 180


@dataclass
class Verdict:
    outcome: str
    reason: str = ""
    detail: dict = field(default_factory=dict)


class RepoGrader:
    """Bewerter für tasks.jsonl der Zielrepos. `mirror` und `hidden_root` sind nur für Tests und Sonderfälle nötig: Standard ist
    der Spiegel des Repos der Aufgabe und `<Repo>/hidden/<variante>/` unter $BENCH_PRIVATE."""

    def __init__(self, mirror=None, hidden_root=None, cfg=None, slots=SLOTS, go_image=None, node_image=None):
        self.mirror = Path(mirror) if mirror else None
        self.hidden_root = Path(hidden_root) if hidden_root else None
        self.kw = cfg.container_kw() if cfg is not None else {}
        self.go_image = go_image or self.kw.get("image") or gof2p.IMAGE
        self.node_image = node_image
        self.slots = queue.Queue()
        for i in range(max(1, min(int(slots), SLOTS))):
            self.slots.put(i)
        self.n = 0
        self.lock = threading.Lock()

    # ---------- Schnittstelle des Runners ----------
    def grade(self, task, patch):
        return self.grade_detail(task, patch).outcome

    def grade_detail(self, task, patch):
        with self.lock:
            self.n += 1
            n = self.n
        try:
            return self._grade(task, patch, n)
        except (IsolationError, hidden.HiddenError, OSError, subprocess.SubprocessError) as ex:
            raise InfraError(f"Bewertung PR {task.pr}: {type(ex).__name__}: {ex}"[:400]) from ex

    # ---------- Ablauf ----------
    @contextmanager
    def slot(self):
        s = self.slots.get()
        try:
            yield s
        finally:
            self.slots.put(s)

    def _hidden_dir(self, task):
        if self.hidden_root is not None:
            return self.hidden_root / f"pr{task.pr}"
        variant = task.extra.get("variant")
        if not variant:
            raise hidden.HiddenError("Aufgabe ohne Feld variant: der Ordner der verdeckten Tests ist unbekannt")
        return hidden.hidden_dir(task.repo, variant, task.pr)

    def _mirror(self, task):
        return self.mirror or c.mirror_path(task.repo)

    def _grade(self, task, patch, n):
        man, files_dir = hidden.load(self._hidden_dir(task))
        if man["pr"] != task.pr or man["base"] != task.base or man["merge"] != task.merge:
            raise hidden.HiddenError(f"Manifest passt nicht zur Aufgabe (PR {man['pr']} statt {task.pr})")
        try:
            eff, dropped, _ = patchcheck.effective(patch)
        except patchcheck.PatchRejected as ex:
            return Verdict(FAILED, f"patch_abgelehnt: {ex}")
        work = c.private_root() / "work"
        work.mkdir(parents=True, exist_ok=True)
        root = Path(tempfile.mkdtemp(prefix=f"grade{task.pr}-", dir=work))
        try:
            with self.slot() as slot:
                v = self._run(task, man, files_dir, eff, root, slot, n)
            v.detail["verworfene_testdateien_des_agenten"] = len(dropped)
            v.detail["patch_leer"] = not eff.strip()
            return v
        finally:
            rm_tree(root)

    def _run(self, task, man, files_dir, eff, root, slot, n):
        tree = root / "tree"
        if not goscan.export_tree(self._mirror(task), task.base, tree):
            raise hidden.HiddenError(f"base {task.base[:10]} nicht im Spiegel")
        self._lay(tree, man, files_dir)
        self._prepare(tree, man)  # vor dem Patch: er darf die Pfade des Bewerters nicht belegen (patchcheck lehnt sie ab)
        if eff.strip():
            ok, tail = self._apply(root, tree, eff, n)
            if not ok:
                return Verdict(FAILED, "patch_nicht_anwendbar", {"git": tail[-400:]})
        if man["lang"] == "ts":
            return self._run_ts(task, man, tree, eff, slot)
        return self._run_go(task, man, tree, eff, slot, root)

    def _lay(self, tree, man, files_dir):
        """Entfernt die Testdateien, die der PR löscht, und legt die verdeckten Testdateien über den frischen Baum."""
        tree = Path(tree)
        for rel in man["removed"]:
            parent = os.path.dirname(rel)
            if parent:
                if not (tree / parent).is_dir():
                    continue
                require_real_dirs(tree, parent)
            p = tree / rel
            if p.is_symlink() or p.is_file():
                p.unlink()
        for rel in man["files"]:
            parent = os.path.dirname(rel)
            if parent:
                self._mkdirs(tree, parent)
            dest = tree / rel
            if dest.is_symlink() or dest.is_dir():
                raise hidden.HiddenError(f"Ziel der Testdatei ist ein Symlink oder Verzeichnis: {rel}")
            dest.write_bytes(hidden.read_file(files_dir, rel))

    @staticmethod
    def _mkdirs(tree, parent):
        cur = Path(tree)
        for part in Path(parent).parts:
            cur = cur / part
            if cur.is_symlink():
                raise hidden.HiddenError(f"Symlink im Baum: {cur}")
            cur.mkdir(exist_ok=True)
        require_real_dirs(tree, parent)

    def _apply(self, root, tree, eff, n):
        """`git apply` im Container ohne Netz (Image der Go-Toolchain hat git); (ok, Ausgabe)."""
        pdir = root / "patch"
        pdir.mkdir()
        (pdir / "patch.diff").write_bytes(eff.encode("utf-8", "surrogateescape"))
        env = {"PATH": "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin", "HOME": "/tmp"}
        spec = sbx.SandboxSpec(
            run_id=f"rg-apply-{os.getpid()}-{n}", host_home=str(Path.home()), allowed_roots=[str(c.private_root())],
            mounts=[sbx.Mount(str(tree), "/work", True), sbx.Mount(str(pdir), "/patch")], env=env, forwards=[],
            uid=os.getuid(), gid=os.getgid(), workdir="/work", limits={"cpus": 1, "memory": "1g", "pids": 256})
        in_dir = Path(tempfile.mkdtemp(prefix="in-apply-", dir=root))
        with sbx.make_sandbox("container", spec, in_dir, image=self.go_image) as box:
            r = box.exec([*GIT, "apply", "--whitespace=nowarn", "/patch/patch.diff"], env={**env, "GIT_CONFIG_NOSYSTEM": "1",
                         "GIT_CONFIG_GLOBAL": "/dev/null"}, cwd="/work", timeout=APPLY_TIMEOUT)
        return r.rc == 0 and not r.timed_out, (r.stdout + r.stderr)

    # ---------- Go ----------
    def _fresh_gocache(self, slot, root):
        """Build-Cache dieser Bewertung: Kopie (Reflink, auf btrfs ohne Platz) des Caches des Platzes, den die Pipeline mit vertrauten Bäumen
        gefüllt hat. Der Bewerter schreibt nie in diesen; was Agentencode in den Cache der Bewertung legt, geht mit ihr verloren."""
        dst = root / "gocache"
        src = c.private_root() / "gocache" / f"slot{slot}"
        if src.is_dir():
            r = subprocess.run(["cp", "-a", "--reflink=auto", str(src), str(dst)], capture_output=True, text=True, stdin=subprocess.DEVNULL)
            if r.returncode != 0:
                raise hidden.HiddenError(f"Build-Cache nicht kopierbar: {r.stderr[-200:]}")
        else:
            dst.mkdir()
        return dst

    def _run_go(self, task, man, tree, eff, slot, root):
        g = man["go"]
        mods = [(r, m) for r, m in g["mods"]]
        extra = []
        for sb in g.get("siblings", []):
            dest = root / "sibling" / sb["target"].rsplit("/", 1)[-1]
            goscan.export_tree(c.mirror_path(sb["repo"]), sb["sha"], dest)
            extra.append((dest, sb["target"]))
        env_extra = dict(g.get("env") or {})
        runner = gof2p.Runner(task.repo, image=self.go_image, env_extra=env_extra, cache_dir=self._fresh_gocache(slot, root))
        ph = gof2p.run_phase(runner, tree, g["dirs"], f"grade{task.pr}", slot, g["tags"], mods, extra)
        return self._decide(task, man, ph, eff, lambda: self._go_builds(runner, tree, g, mods, extra, slot, task))

    def _prepare(self, tree, man):
        """Legt die Pfade des Bewerters im frischen Baum an: TMPDIR der Go-Tests, bei TypeScript entfällt eine Berichtsdatei des Standes.
        Prüft mit lstat den Typ; ein Baum aus dem Spiegel, der dort etwas Fremdes trägt, ist ein Fehler des Spiegels (infrastruktur)."""
        if man["lang"] == "go" and (man["go"].get("env") or {}):
            self._tmpdir(tree, man["go"]["env"])
        elif man["lang"] == "ts":
            from . import tsf2p
            root = man["ts"]["root"]
            if root:
                require_real_dirs(tree, root)
            res = Path(tree) / root / tsf2p.RESULT
            try:
                if not stat.S_ISREG(os.lstat(res).st_mode):
                    raise hidden.HiddenError(f"{tsf2p.RESULT} im Stand ist keine reguläre Datei")
                os.unlink(res)
            except FileNotFoundError:
                pass

    @staticmethod
    def _tmpdir(tree, env):
        """Legt das Verzeichnis für TMPDIR im frischen Baum an (nur Namen unter /work/ sind zulässig; ein Verzeichnis, das der Patch
        schon angelegt hat, ist ein Symlink-freier Pfad: er wurde abgelehnt oder ist ein echtes Verzeichnis)."""
        t = env.get("TMPDIR", "")
        if not t.startswith("/work/") or ".." in t.split("/"):
            raise hidden.HiddenError(f"TMPDIR im Manifest unzulässig: {t!r}")
        rel = t[len("/work/"):]
        if os.path.dirname(rel):
            require_real_dirs(tree, os.path.dirname(rel))
        d = Path(tree) / rel
        if os.path.lexists(d) and not stat.S_ISDIR(os.lstat(d).st_mode):
            raise hidden.HiddenError(f"{rel} im Stand ist kein Verzeichnis")
        d.mkdir(exist_ok=True)

    def _go_builds(self, runner, tree, g, mods, extra, cslot, task):
        """Baut der Stand des Agenten ohne die verdeckten Tests (`go build` der Pakete)? Bei Fehlern im Bau: nein."""
        groups = {}
        for d in g["dirs"]:
            r = gof2p.module_root(mods, d)
            rel = d[len(r):].lstrip("/") if r else d
            groups.setdefault(r, []).append(f"./{rel}" if rel else ".")
        for r, pk in sorted(groups.items()):
            res = self._go_exec(runner, tree, ["go", "build", *(["-tags", ",".join(g["tags"])] if g["tags"] else []), *pk],
                                f"{task.pr}-build", cslot, f"/work/{r}" if r else "/work", extra)
            if res.rc != 0 or res.timed_out:
                return False
        return True

    def _go_exec(self, runner, tree, argv, label, slot, cwd, extra):
        cache = runner.cache_dir
        cache.mkdir(parents=True, exist_ok=True)
        runner.modcache.mkdir(parents=True, exist_ok=True)
        run_id = f"rg-{label}"[:60].replace("+", "-")
        in_dir = Path(tempfile.mkdtemp(prefix=f"in-{run_id}-", dir=runner.work))
        spec = sbx.SandboxSpec(
            run_id=run_id, host_home=str(Path.home()), allowed_roots=[str(c.private_root())],
            mounts=[sbx.Mount(str(tree), "/work", True), sbx.Mount(str(runner.modcache), "/gomod"),
                    sbx.Mount(str(cache), "/gocache", True), *(sbx.Mount(str(s), d) for s, d in extra)],
            env={"PATH": gof2p.GO_ENV["PATH"], "HOME": "/tmp"}, forwards=[], uid=os.getuid(), gid=os.getgid(), workdir="/work",
            limits={"cpus": 2, "memory": "6g", "pids": 4096})
        try:
            with sbx.make_sandbox("container", spec, in_dir, image=runner.image) as box:
                return box.exec(argv, env={**gof2p.GO_ENV, **runner.env_extra}, cwd=cwd, timeout=gof2p.PHASE_TIMEOUT)
        finally:
            shutil.rmtree(in_dir, ignore_errors=True)

    # ---------- TypeScript ----------
    def _run_ts(self, task, man, tree, eff, slot):
        from . import tsf2p
        t = man["ts"]
        nm = tsf2p.node_dir(task.repo, t["lock_key"])
        if not (nm / "node_modules").exists():
            raise hidden.HiddenError("node_modules fehlen (replay f2p --ts)")
        runner = tsf2p.Runner(task.repo, **({"image": self.node_image} if self.node_image else {}))
        ph = tsf2p.Runner.phase(runner, tree, t["root"], t["run"], f"grade{task.pr}", nm)
        return self._decide(task, man, ph, eff, None)

    # ---------- Entscheidung ----------
    def _decide(self, task, man, ph, eff, builds):
        passed = ph["passed"]
        counts = {"bestanden": len(passed), "gescheitert": len(ph["failed"]), "sekunden": ph["seconds"]}
        missing_f2p = [t for t in man["f2p"] if t not in passed]
        missing = [t for t in man["must_pass"] if t not in passed]
        counts.update(f2p=len(man["f2p"]), f2p_fehlt=len(missing_f2p), regression=len(set(missing) - set(missing_f2p)),
                      must_pass=len(man["must_pass"]))
        if ph["timed_out"]:
            return Verdict(FAILED, "zeitgrenze", counts)
        if ph["build_failed"]:
            counts["bau"] = ph["build_failed"][:5]
            counts["ausgabe"] = ph["output_tail"][-400:]
            if man["klasse"] == "II" and eff.strip() and self._contract_break(man, ph, builds):
                return Verdict(CONTRACT_BREACH, "verdeckte_tests_bauen_nicht_gegen_die_loesung", counts)
            return Verdict(FAILED, "loesung_oder_tests_bauen_nicht", counts)
        if not missing:
            return Verdict(SOLVED, "", counts)
        counts["fehlt_beispiele"] = missing[:5]
        return Verdict(FAILED, "fail_to_pass_scheitert" if missing_f2p else "regression", counts)

    @staticmethod
    def _contract_break(man, ph, builds):
        """Go: die Lösung baut ohne die Tests, die Tests bauen nicht. TypeScript: Importfehler (fehlendes Modul oder Export), kein Syntaxfehler."""
        if man["lang"] == "ts":
            from . import tsf2p
            return bool(tsf2p.LOAD_ERROR.search(ph["output_tail"])) and not _syntax(ph["output_tail"])
        return builds is not None and builds()


def _syntax(text):
    import re
    return bool(re.search(r"SyntaxError|Transform failed|Unexpected token|Expected [\"'`\w]+ but found", text))
