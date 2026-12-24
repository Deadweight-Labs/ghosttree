"""Runner für eine Kette des sequenziellen PR-Replays (Arm x Wiederholung x Repo).

Je Aufgabe k, in dieser Reihenfolge:
  1. Klon nur bis base_k aus dem Spiegel, Prüfung (Merge fehlt, nur erwartete Refs)
  2. Gedächtnis des Arms aus Schritt k-1 einsetzen (HOME frisch bei vanilla/orakel)
  3. Sitzung über die Agent-Schnittstelle (Rate-Gate vorher)
  4. Arbeitsstand als Patch sichern
  5. Hintergrundarbeit des Arms abwarten
  6. Gedächtnis sichern, bewerten (Schnittstelle `Grader`)
  7. Agentencode verwerfen (Klon weg, frisches HOME ins Archiv), state.json fortschreiben

Ausgabeverzeichnis:
  chains/<arm>-<r>/state.json   Position, Schritte, Schnappschüsse, Lauf-IDs (je Repo ein eigenes Ausgabeverzeichnis)
  chains/<arm>-<r>/{home,work,aux}
  runs/<arm>-<r>-p<NNN>-a<n>/   meta.json, patch.diff, memory/, discarded/, home/ (nur frisches HOME), aborted.patch

Nichts, was ein Agent geschrieben hat, wird gelöscht: der Patch und der Gedächtnisstand bleiben je Lauf erhalten, Verdrängtes
und das frische HOME wandern ins Archiv. Weg ist nur der Klon (sein Inhalt steht im Patch)."""
from __future__ import annotations

import hashlib
import json
import os
import shutil
import time
from pathlib import Path

from . import chain_state as cs
from ._harness import IsolationError, rm_tree, valid_id
from .arms import build_prompt, get_arm
from .gitstate import (HostGit, PatchError, extract_patch, oracle_files, prepare_clone, verify_clone)
from .interfaces import AgentResult, InfraError, SessionContext, default_background
from .memory import MemoryStore
from .patchfilter import strip_paths
from .rategate import NoGate
from .schema import FAILED, INFRA, OUTCOMES, tasks_digest

USAGE_PLACEHOLDER = {"cost_usd": None, "input_tokens": None, "output_tokens": None, "cache_tokens": None, "requests": None}
META_VERSION = 1


def _atomic_write(path, text):
    path = Path(path)
    tmp = path.with_name(path.name + f".{os.getpid()}.tmp")
    tmp.write_text(text)
    os.replace(tmp, path)


def init_home(home, arm):
    """Baseline-HOME des Agenten: Einstellung für Auto-Memory und git-Identität, sonst leer."""
    (home / ".claude").mkdir(parents=True, exist_ok=True)
    (home / ".claude" / "settings.json").write_text(json.dumps({"autoMemoryEnabled": arm.auto_memory}, indent=2))
    (home / ".gitconfig").write_text("[user]\n\tname = Dev\n\temail = dev@example.invalid\n[init]\n\tdefaultBranch = main\n")


class ChainRunner:
    def __init__(self, tasks, mirror, out, arm, rep, agent, grader, background=None, gate=None, git=None,
                 max_infra_retries=3, remote="auto"):
        self.tasks = list(tasks)
        self.repos = {t.repo for t in self.tasks}
        if len(self.repos) != 1:
            raise ValueError(f"eine Kette gehört zu genau einem Repo, Aufgaben haben {sorted(self.repos)}")
        self.repo = self.tasks[0].repo
        self.mirror, self.out = Path(mirror).resolve(), Path(out).resolve()
        self.arm, self.rep = get_arm(arm) if isinstance(arm, str) else arm, rep
        self.chain_id = f"{self.arm.name}-{rep}"
        if not valid_id(self.chain_id.replace("+", "-")):
            raise ValueError(f"ungültige Kette {self.chain_id!r}")
        self.agent, self.grader = agent, grader
        self.background = background or default_background(self.arm)
        self.gate = gate or NoGate()
        self.git = git or HostGit()
        self.max_infra_retries = max_infra_retries
        # Remote des Klons (nie geholt): bei allen Armen gleich, damit ghosttree ein Projekt erkennt (ein reservierter Host wie
        # example.invalid zählt dort als Wegwerf-Remote und ergäbe kein Projekt). None: keiner.
        self.remote = f"https://github.com/{self.repo}.git" if remote == "auto" else remote
        self.store = MemoryStore(self.arm.memory_paths)
        self.dir = self.out / "chains" / self.chain_id
        self.state_path = self.dir / "state.json"
        self.home, self.work, self.aux = self.dir / "home", self.dir / "work", self.dir / "aux"
        self.digest = tasks_digest(self.tasks)
        self.state = None

    # ---------- Zustand ----------
    def load(self):
        st = cs.load_state(self.state_path)
        if st is None:
            self.dir.mkdir(parents=True, exist_ok=True)
            self.aux.mkdir(exist_ok=True)
            st = cs.new_state(self.repo, self.arm.name, self.rep, self.digest, len(self.tasks))
            cs.save_state(self.state_path, st)
            self.state = st
            hook = getattr(self.agent, "prepare_chain", None)
            if hook:
                hook(self.dir, self._roots())
        else:
            cs.check_matches(st, self.repo, self.arm.name, self.rep, self.digest, len(self.tasks))
            self.aux.mkdir(parents=True, exist_ok=True)
        self.state = st
        return st

    def _roots(self):
        return {"home": self.home, "work": self.work, "aux": self.aux}

    def _save(self):
        cs.save_state(self.state_path, self.state)

    def _rel(self, path):
        return str(Path(path).relative_to(self.out))

    # ---------- Ablauf ----------
    def run(self, stop_at=None):
        """Fährt die Kette ab der gespeicherten Position bis stop_at (Index, Standard: Ende). Liefert den Stand.
        Bleibt ein Schritt nach max_infra_retries Wiederholungen ein Infrastruktur-Ausgang, endet der Lauf mit
        status infra_blocked an derselben Position; ein neuer Aufruf versucht es mit frischem Budget erneut."""
        st = self.load()
        end = len(self.tasks) if stop_at is None else min(stop_at, len(self.tasks))
        if st["status"] in ("infra_blocked", "done"):
            st["status"] = "running" if st["position"] < len(self.tasks) else "done"
        self._salvage_leftover()
        while st["position"] < end:
            if not self._run_position(st["position"]):
                st["status"] = "infra_blocked"
                self._save()
                return st
        if st["position"] >= len(self.tasks):
            st["status"] = "done"
            finish = getattr(self.agent, "finish_chain", None)
            if finish:
                finish(self.dir, self._roots())
        self._save()
        return st

    def _run_position(self, idx):
        infra_here = 0
        while True:
            outcome = self._attempt(idx)
            if outcome != INFRA:
                return True
            infra_here += 1
            if infra_here > self.max_infra_retries:
                return False

    def _attempt(self, idx):
        st, task = self.state, self.tasks[idx]
        attempts = st["attempts"].setdefault(str(idx), [])
        run_id = f"{self.chain_id.replace('+', '-')}-p{idx:03d}-a{len(attempts)}"
        attempts.append(run_id)
        st["runs"].append(run_id)
        st["current"] = {"index": idx, "run_id": run_id}
        self._save()
        run_dir = self.out / "runs" / run_id
        run_dir.mkdir(parents=True)
        meta = {"version": META_VERSION, "run_id": run_id, "status": "started", "repo": self.repo, "arm": self.arm.name,
                "rep": self.rep, "chain": self.chain_id, "index": idx, "position": task.position, "pr": task.pr,
                "base": task.base, "klasse": task.klasse, "schicht": task.schicht, "prompt_hash": task.text_hash(),
                "attempt": len(attempts) - 1, "outcome": None, "counts_as_failed": None, "infra": None,
                "usage": {"session": dict(USAGE_PLACEHOLDER), "background": dict(USAGE_PLACEHOLDER), "wall_s": None},
                "isolation_sha256": None, "started": time.time()}
        self._write_meta(run_dir, meta)
        try:
            outcome = self._body(idx, task, run_id, run_dir, meta)
        except BaseException as ex:
            self._abort(run_dir, meta, ex)
            raise
        return outcome

    def _body(self, idx, task, run_id, run_dir, meta):
        st = self.state
        # HOME: frisch (altes ins Archiv) oder die der Kette
        if self.arm.fresh_home_per_task and self.home.exists():
            shutil.move(str(self.home), run_dir / "home-leftover")
        if not self.home.exists():
            self.home.mkdir(parents=True)
            init_home(self.home, self.arm)
        self.aux.mkdir(exist_ok=True)
        prepare_clone(self.mirror, task, self.work, self.remote)
        meta["git_check"] = verify_clone(self.work, task, self.tasks)
        if st["memory_snapshot"]:
            meta["memory_restore"] = self.store.restore(self._roots(), self.out / st["memory_snapshot"], run_dir / "discarded")
        files = oracle_files(self.mirror, task) if self.arm.oracle else ()
        prompt = build_prompt(self.arm, task, files)
        meta["prompt_sha256"] = hashlib.sha256(prompt.encode()).hexdigest()
        ctx = SessionContext(run_id=run_id, arm=self.arm, task=task, index=idx, attempt=meta["attempt"], prompt=prompt,
                             work=self.work, home=self.home, aux=self.aux, run_dir=run_dir, env=self.arm.env_hints(), mirror=self.mirror, remote=self.remote)
        self.gate.acquire()
        t0 = time.time()
        infra_reason = None
        try:
            result = self.agent.run(ctx)
        except InfraError as ex:
            result = AgentResult(infra_error=str(ex))
        meta["usage"]["wall_s"] = round(time.time() - t0, 3)
        if result.usage:
            meta["usage"]["session"].update(result.usage)
        meta["timed_out"] = result.timed_out
        meta["isolation_sha256"] = result.notes.get("isolation_sha256")
        meta["agent_notes"] = result.notes
        infra_reason = result.infra_error
        patch_error = None
        try:
            patch = extract_patch(self.git, self.work, task.base)
        except PatchError as ex:
            patch, patch_error = "", str(ex)
        patch_path = run_dir / "patch.diff"
        patch_path.write_text(patch)
        meta["patch"] = self._rel(patch_path)
        meta["patch_sha256"] = hashlib.sha256(patch.encode()).hexdigest()
        meta["patch_error"] = patch_error
        try:
            meta["background"] = self.background.settle(ctx)
            meta["usage"]["background"].update(meta["background"].pop("usage", None) or {})
        except InfraError as ex:
            infra_reason = infra_reason or str(ex)
        self._quiesce(ctx)
        manifest = self.store.snapshot(self._roots(), run_dir / "memory")
        meta["memory_snapshot"] = self._rel(run_dir / "memory")
        meta["memory_digest"] = manifest["digest"]
        meta["memory_skipped_symlinks"] = manifest["skipped_symlinks"]
        if infra_reason:
            outcome = INFRA
            meta["infra"] = {"reason": infra_reason}
        elif patch_error:
            outcome = FAILED
        else:
            try:
                graded = strip_paths(patch, self.arm.ignore_in_grading)
                meta["graded_patch_sha256"] = hashlib.sha256(graded.encode()).hexdigest()
                detail_fn = getattr(self.grader, "grade_detail", None)
                if detail_fn is None:
                    outcome = self.grader.grade(task, graded)
                else:  # echter Bewerter: Grund und Zahlen ins Protokoll (Namen der verdeckten Tests und Ausgaben nur in grading.json)
                    verdict = detail_fn(task, graded)
                    outcome = verdict.outcome
                    (run_dir / "grading.json").write_text(json.dumps({"outcome": outcome, "reason": verdict.reason, **verdict.detail},
                                                                     indent=1, ensure_ascii=False, default=str))
                    meta["grading"] = {"reason": verdict.reason, **{k: v for k, v in verdict.detail.items()
                                                                    if isinstance(v, (int, float, bool))}}
            except InfraError as ex:
                outcome, meta["infra"] = INFRA, {"reason": f"Bewertung: {ex}"}
        if outcome not in OUTCOMES:
            raise ValueError(f"Bewerter lieferte {outcome!r}, erlaubt: {OUTCOMES}")
        meta.update(outcome=outcome, counts_as_failed=outcome == FAILED, status="infra" if outcome == INFRA else "ok",
                    finished=time.time())
        self.gate.report(outcome == INFRA)
        # Agentencode verwerfen: HOME (nur frisch) ins Archiv, Klon weg; der Patch und das Gedächtnis liegen im Lauf
        if self.arm.fresh_home_per_task:
            shutil.move(str(self.home), run_dir / "home")
        rm_tree(self.work)
        self._write_meta(run_dir, meta)
        st["current"] = None
        if outcome == INFRA:
            st["infra_runs"].append({"run_id": run_id, "index": idx, "reason": meta["infra"]["reason"]})
        else:
            st["steps"].append({"index": idx, "position": task.position, "pr": task.pr, "base": task.base,
                                "run_id": run_id, "outcome": outcome, "patch": meta["patch"],
                                "memory_snapshot": meta["memory_snapshot"], "memory_digest": manifest["digest"],
                                "attempts": list(st["attempts"][str(idx)])})
            st["memory_snapshot"] = meta["memory_snapshot"]
            st["counts"][outcome] = st["counts"].get(outcome, 0) + 1
            st["position"] = idx + 1
        self._save()
        return outcome

    def _quiesce(self, ctx):
        """Dienste des Agenten (der ghosttree-Server der Kette) ruhen lassen, bevor das Gedächtnis kopiert wird."""
        hook = getattr(self.agent, "quiesce", None)
        if hook:
            hook(ctx)

    # ---------- Abbruch ----------
    def _abort(self, run_dir, meta, ex):
        """Ausnahme mitten im Schritt: Arbeitsstand als aborted.patch festhalten, Lauf als abgebrochen markieren.
        Der Schritt zählt nicht; die Position bleibt, die Kette setzt dort fort."""
        self._salvage_patch(run_dir)
        try:
            self._quiesce(None)
        except Exception:  # noqa: BLE001 - die ursprüngliche Ausnahme bleibt die Meldung
            pass
        meta.update(status="aborted", finished=time.time(), error=f"{type(ex).__name__}: {ex}")
        self._write_meta(run_dir, meta)
        self.state["aborted_runs"].append(meta["run_id"])
        self.state["current"] = None
        self._save()

    def _salvage_patch(self, run_dir):
        try:
            idx = int(json.loads((run_dir / "meta.json").read_text())["index"])
            if (self.work / ".git").exists():
                (run_dir / "aborted.patch").write_text(extract_patch(self.git, self.work, self.tasks[idx].base))
        except (PatchError, IsolationError, OSError, ValueError, KeyError):
            pass  # Sicherung nach bestem Wissen; die Ausnahme des Schritts wird ohnehin weitergereicht

    def _salvage_leftover(self):
        """Der Lauf wurde hart beendet (kein Handler lief): den liegengebliebenen Lauf als abgebrochen markieren."""
        cur = self.state.get("current")
        if not cur:
            return
        run_dir = self.out / "runs" / cur["run_id"]
        meta_path = run_dir / "meta.json"
        if meta_path.exists():
            meta = json.loads(meta_path.read_text())
            if meta.get("status") == "started":
                self._salvage_patch(run_dir)
                meta.update(status="aborted", error="Lauf hart beendet", finished=time.time())
                self._write_meta(run_dir, meta)
        if cur["run_id"] not in self.state["aborted_runs"]:
            self.state["aborted_runs"].append(cur["run_id"])
        self.state["current"] = None
        self._save()

    @staticmethod
    def _write_meta(run_dir, meta):
        _atomic_write(Path(run_dir) / "meta.json", json.dumps(meta, indent=2, ensure_ascii=False))
