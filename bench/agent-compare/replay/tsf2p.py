"""Fail-to-Pass für TypeScript (vitest), Gegenstück zu den Go-Läufen in f2p.py.

Gleiche drei Läufe (merge, base plus Testdateien, nur Klasse II scaffold) und dieselbe Entscheidung (`f2p.decide`). Unterschiede:
  - Laufen die Testdateien des PRs, nicht ganze Pakete; ein Test heißt `<Datei>::<vollständiger Name>`.
  - „Baut nicht“ heißt: eine Testdatei lässt sich nicht laden (fehlendes Modul, Syntaxfehler). Ein fehlender benannter Export
    ist zur Laufzeit nur `undefined` und lässt den Test scheitern, aber die Datei laden; deshalb ist Klasse II hier vor allem
    der Fall „neue Datei“, und das Gerüst legt Stücke an, die beim Aufruf abbrechen.
  - node_modules entstehen einmal je Sperrdatei auf dem Host (mit Netz) und liegen im Container nur lesbar; alle drei Läufe
    benutzen die des Merge-Stands.
"""
import json
import os
import re
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

from . import classify as cl
from . import common as c
from . import f2p as gof2p
from . import goscan, tsclass
from ._harness import safe_file

sbx = gof2p.sbx
IMAGE = os.environ.get("REPLAY_NODE_IMAGE", "replay-node:local")
INSTALL_IMAGE = os.environ.get("REPLAY_NODE_IMAGE", "replay-node:local")
PHASE_TIMEOUT = 1200
NODE_ENV = {"PATH": "/usr/local/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/tmp", "CI": "1", "NODE_ENV": "test",
            "NO_COLOR": "1", "NEXT_TELEMETRY_DISABLED": "1"}
RESULT = ".replay-result.json"
MAX_RESULT_BYTES = 64 * 1024 * 1024


def read_result(path, tree):
    """Text des vitest-Berichts, nur wenn er eine reguläre Datei unterhalb von tree ohne Symlink ist und die Größengrenze einhält."""
    f = safe_file(path, tree)
    if f is None or f.stat().st_size > MAX_RESULT_BYTES:
        return None
    return f.read_text(errors="replace")
# Meldungen einer Datei, die sich nicht laden lässt (im Unterschied zu einem Test, der beim Ausführen abbricht)
LOAD_ERROR = re.compile(r"Failed to resolve import|Failed to load url|Cannot find (module|package)|SyntaxError|Transform failed|"
                        r"Does the file exist|is not exported|Unexpected token|Expected [\"'`\w]+ but found")


def parse_vitest(text, root_in_container):
    """Wertet den JSON-Bericht von vitest aus. Eine Datei, die gar keine Tests meldet und scheitert, lässt sich nicht laden."""
    out = {"passed": set(), "failed": set(), "skipped": set(), "pkgs": {}, "build_failed": [], "output_tail": ""}
    try:
        data = json.loads(text)
    except ValueError:
        return None
    msgs = []
    for tr in data.get("testResults", []):
        rel = tr["name"].removeprefix(root_in_container).lstrip("/")
        results = tr.get("assertionResults", [])
        if tr.get("status") == "failed" and not results:
            if LOAD_ERROR.search(tr.get("message", "")):
                out["build_failed"].append(rel)
            msgs.append(f"{rel}: {tr.get('message', '')[:400]}")
        for a in results:
            key = f"{rel}::{a.get('fullName') or a.get('title')}"
            st = a.get("status")
            (out["passed"] if st == "passed" else out["failed"] if st == "failed" else out["skipped"]).add(key)
            if st == "failed":
                msgs.append(f"{key}: {' '.join(a.get('failureMessages') or [])[:200]}")
        out["pkgs"][rel] = tr.get("status")
    out["failed"] -= out["passed"]
    out["output_tail"] = "\n".join(msgs)[-1500:]
    return out


class Runner:
    def __init__(self, slug, image=IMAGE):
        self.slug, self.image = slug, image
        self.work = c.private_root() / "work"

    def phase(self, tree, root, files, label, nm_dir):
        """vitest über `files` (relativ zur Wurzel des Repos) im Projekt `root` ("" oder zum Beispiel `ui`)."""
        run_id = re.sub(r"[^A-Za-z0-9_-]", "-", f"rp-{label}")[:60]
        in_dir = Path(tempfile.mkdtemp(prefix=f"in-{run_id}-", dir=self.work))
        proj = f"/work/{root}" if root else "/work"
        rel_files = [f[len(root) + 1:] if root else f for f in files]
        spec = sbx.SandboxSpec(
            run_id=run_id, host_home=str(Path.home()), allowed_roots=[str(c.private_root())],
            mounts=[sbx.Mount(str(tree), "/work", True), sbx.Mount(str(nm_dir / "node_modules"), proj + "/node_modules")],
            env={"PATH": NODE_ENV["PATH"], "HOME": "/tmp"}, forwards=[], uid=os.getuid(), gid=os.getgid(),
            workdir="/work", limits={"cpus": 2, "memory": "6g", "pids": 4096})
        t0 = time.time()
        res_path = Path(tree) / root / RESULT
        try:
            with sbx.make_sandbox("container", spec, in_dir, image=self.image) as box:
                r = box.exec(["node", "node_modules/vitest/vitest.mjs", "run", *rel_files, "--reporter=json",
                              f"--outputFile={proj}/{RESULT}"],
                             env=NODE_ENV, cwd=proj, timeout=PHASE_TIMEOUT)
                facts = {**box.facts_summary(), "fingerprint": box.fingerprint}
        finally:
            shutil.rmtree(in_dir, ignore_errors=True)
        raw = read_result(res_path, tree)
        out = parse_vitest(raw, proj) if raw is not None else None
        if out is None:
            out = {"passed": set(), "failed": set(), "skipped": set(), "pkgs": {}, "build_failed": ["(aufbau)"],
                   "output_tail": (r.stdout + r.stderr)[-1500:]}
        out.update({"label": label, "rc": r.rc, "timed_out": r.timed_out, "seconds": round(time.time() - t0, 1),
                    "sandbox": facts, "stderr_tail": r.stderr[-500:]})
        return out


# ---------- node_modules (Host, mit Netz) ----------

def lock_key(mirror, sha, root):
    """(Schlüssel, Dateien) der Abhängigkeiten eines Projekts: package.json, Sperrdatei und .npmrc."""
    files = {}
    for name in ("package.json", "package-lock.json", ".npmrc"):
        data = c.cat_file(mirror, sha, f"{root}/{name}" if root else name)
        if data is not None:
            files[name] = data
    return c.sha256_text("\0".join(f"{k}={v.decode(errors='replace')}" for k, v in sorted(files.items())))[:16], files


def node_dir(slug, key):
    return c.shared_dir(slug) / "nodemodules" / key


def warm_node(slug, cands, classified, log=c.log):
    """Installiert node_modules je Sperrdatei-Stand (`npm ci --ignore-scripts`, im Container mit Netz; die Läufe selbst haben keins)."""
    mirror = c.mirror_path(slug)
    done = set()
    for cd in cands:
        root = classified[cd["pr"]].get("ts_root", "")
        key, files = lock_key(mirror, cd["merge_sha"], root)
        if key in done or (node_dir(slug, key) / "node_modules").exists():
            done.add(key)
            continue
        done.add(key)
        d = node_dir(slug, key)
        shutil.rmtree(d, ignore_errors=True)
        d.mkdir(parents=True)
        for name, data in files.items():
            (d / name).write_bytes(data)
        r = subprocess.run(["nice", "-n", "10", "docker", "run", "--rm", "--user", f"{os.getuid()}:{os.getgid()}", "-v", f"{d}:/w", "-w", "/w",
                            "-e", "HOME=/tmp", "-e", "NODE_ENV=development", INSTALL_IMAGE, "npm", "ci", "--ignore-scripts", "--no-audit",
                            "--no-fund"], capture_output=True, text=True)
        log(f"  node_modules {key} {'ok' if r.returncode == 0 else 'FEHLER ' + (r.stderr or r.stdout)[-200:]}")
        if r.returncode != 0:
            shutil.rmtree(d / "node_modules", ignore_errors=True)


def check_candidate(slug, cand, cls_res, entries, slot=0, runner=None, **_):
    mirror = c.mirror_path(slug)
    runner = runner or Runner(slug)
    root = cls_res.get("ts_root", "")
    tests = cls_res["ts_tests"]
    key, _files = lock_key(mirror, cand["merge_sha"], root)
    nm = node_dir(slug, key)
    if not (nm / "node_modules").exists():
        return {"repo": slug, "pr": cand["pr"], "class_static": cls_res["class"], "class": "III", "f2p_ok": False,
                "reasons": ["abhängigkeit_nicht_installiert"], "probes": {}, "seconds": 0, "lang": "ts"}
    wroot = Path(tempfile.mkdtemp(prefix=f"pr{cand['pr']}-", dir=runner.work))
    try:
        def tree(name, sha, overlay_tests=True):
            goscan.export_tree(mirror, sha, wroot / name)
            if overlay_tests:
                gof2p.overlay(mirror, cand["merge_sha"], wroot / name, tests)
            return wroot / name

        m = runner.phase(tree("merge", cand["merge_sha"]), root, tests, f"pr{cand['pr']}-merge", nm)
        shutil.rmtree(wroot / "merge", ignore_errors=True)
        b = runner.phase(tree("base", cand["base_sha"]), root, tests, f"pr{cand['pr']}-base", nm)
        shutil.rmtree(wroot / "base", ignore_errors=True)
        s = None
        if cls_res["class"] == "II" and b["build_failed"] and not b["timed_out"]:
            t = tree("scaf", cand["base_sha"])
            tsclass.scaffold(t, entries)
            s = runner.phase(t, root, tests, f"pr{cand['pr']}-scaf", nm)
        rel_tests = {t[len(root) + 1:] if root else t for t in tests}  # Schlüssel der Läufe sind relativ zum Projekt
        res = gof2p.decide(cls_res["class"], m, b, s, set(), rel_tests)
        res.update({"repo": slug, "pr": cand["pr"], "packages": tests, "tags": [], "lang": "ts",
                    "phases": [gof2p.summarize(x) for x in (m, b, s) if x is not None]})
        res["seconds"] = round(sum(x["seconds"] for x in (m, b, s) if x is not None), 1)
        return res
    finally:
        shutil.rmtree(wroot, ignore_errors=True)
