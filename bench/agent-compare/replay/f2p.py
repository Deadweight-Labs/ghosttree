"""Schritt 3: Fail-to-Pass prüfen, offline im Container ohne Netz.

Je Kandidat drei Läufe (Go):
  merge        Stand des Merges: die Tests des PRs müssen bestehen.
  base         Stand `base_sha` plus die Testdateien des PRs (so bewertet der Harness): ohne Lösung scheitern sie.
  scaffold     nur Klasse II (Vertragsprobe 1): `base` plus Gerüst aus dem Vertrag; die Tests bauen und scheitern.
Daraus folgen die drei Vertragsproben: (1) Gerüst baut und scheitert, (2) der echte PR besteht, (3) ohne Gerüst baut es
nicht. Baut `base` plus Tests schon ohne Gerüst, braucht die Aufgabe keinen Vertrag (Klasse I).

Der Container nutzt `ContainerSandbox` aus dem Harness (Prüfung der Beschreibung, `docker inspect` nach dem Start: Netz
`none`, Wurzel nur lesbar, keine Capabilities). Abhängigkeiten liegen vorab in einem nur lesbar eingehängten Modulcache,
den `warm_modules` auf dem Host füllt (die einzige Stelle mit Netz); im Container gilt GOPROXY=off.
"""
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from . import classify as cl
from . import common as c
from . import goscan

HARNESS = Path(__file__).resolve().parent.parent / "harness"
sys.path.insert(0, str(HARNESS))
import sandbox as sbx  # noqa: E402

IMAGE = os.environ.get("REPLAY_IMAGE", "replay-go:local")
PHASE_TIMEOUT = 1500
GO_ENV = {
    "PATH": "/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
    "HOME": "/tmp", "GOPATH": "/tmp/gopath", "GOMODCACHE": "/gomod", "GOCACHE": "/gocache", "GOPROXY": "off",
    "GOFLAGS": "-mod=mod -buildvcs=false", "GOSUMDB": "off", "GOTOOLCHAIN": "local",
}
DEP_ERROR = re.compile(r"no required module provides package|missing go\.sum entry|cannot find module|"
                       r"module lookup disabled|not in std|updates to go\.mod needed|no matching versions")


def parse_go_json(text):
    """Wertet die Ausgabe von `go test -json` aus: bestandene und gescheiterte Tests, Baufehler je Paket."""
    passed, failed, skipped, pkgs = set(), set(), set(), {}
    build_failed, output, build_out = [], {}, []
    for line in text.splitlines():
        if not line.startswith("{"):
            continue
        try:
            ev = json.loads(line)
        except ValueError:
            continue
        pkg, test, act = ev.get("Package", ""), ev.get("Test"), ev.get("Action")
        if act == "build-output":  # Go 1.24+: Ausgabe des Compilers steht in eigenen Ereignissen
            build_out.append(ev.get("Output", ""))
        if act == "output" and not test:
            output.setdefault(pkg, []).append(ev.get("Output", ""))
        if test:
            key = f"{pkg}::{test}"
            if act == "pass":
                passed.add(key)
            elif act == "fail":
                failed.add(key)
            elif act == "skip":
                skipped.add(key)
        elif act in ("pass", "fail", "skip"):
            pkgs[pkg] = act
            if ev.get("FailedBuild"):
                build_failed.append(pkg)
    text_out = "".join(build_out) + "".join("".join(v) for k, v in output.items() if k in build_failed or pkgs.get(k) == "fail")
    return {"passed": passed, "failed": failed - passed, "skipped": skipped, "pkgs": pkgs,
            "build_failed": sorted(set(build_failed)), "output_tail": text_out[-1500:]}


def top_level(test_key):
    pkg, name = test_key.split("::", 1)
    return pkg, name.split("/", 1)[0]


class Runner:
    """Führt `go test` in einem Container ohne Netz aus. `slot` trennt die Build-Caches paralleler Läufe."""

    def __init__(self, slug, image=IMAGE):
        self.slug, self.image = slug, image
        self.modcache = c.shared_dir(slug) / "gomodcache"
        self.work = c.private_root() / "work"

    def phase(self, tree, pkgs, label, slot, tags=()):
        cache = c.private_root() / "gocache" / f"slot{slot}"
        cache.mkdir(parents=True, exist_ok=True)
        self.modcache.mkdir(parents=True, exist_ok=True)
        run_id = re.sub(r"[^A-Za-z0-9_-]", "-", f"rp-{label}")[:60]
        in_dir = Path(tempfile.mkdtemp(prefix=f"in-{run_id}-", dir=self.work))
        spec = sbx.SandboxSpec(
            run_id=run_id, host_home=str(Path.home()), allowed_roots=[str(c.private_root())],
            mounts=[sbx.Mount(str(tree), "/work", True), sbx.Mount(str(self.modcache), "/gomod"),
                    sbx.Mount(str(cache), "/gocache", True)],
            env={"PATH": GO_ENV["PATH"], "HOME": "/tmp"}, forwards=[], uid=os.getuid(), gid=os.getgid(),
            workdir="/work", limits={"cpus": 2, "memory": "6g", "pids": 4096})
        t0 = time.time()
        try:
            with sbx.make_sandbox("container", spec, in_dir, image=self.image) as box:
                tagargs = ["-tags", ",".join(tags)] if tags else []
                r = box.exec(["go", "test", "-json", "-count=1", "-timeout", "20m", *tagargs, *pkgs], env=GO_ENV, cwd="/work",
                             timeout=PHASE_TIMEOUT)
                facts = {**box.facts_summary(), "fingerprint": box.fingerprint}
        finally:
            shutil.rmtree(in_dir, ignore_errors=True)
        out = parse_go_json(r.stdout)
        out.update({"label": label, "rc": r.rc, "timed_out": r.timed_out, "seconds": round(time.time() - t0, 1),
                    "sandbox": facts, "stderr_tail": r.stderr[-500:]})
        return out


def summarize(ph):
    return {"label": ph["label"], "passed": len(ph["passed"]), "failed": len(ph["failed"]),
            "build_failed": ph["build_failed"], "timed_out": ph["timed_out"], "seconds": ph["seconds"],
            "sandbox": ph["sandbox"], "tail": ph["output_tail"][-600:] if ph["build_failed"] else ""}


def test_packages(mirror, cand, hidden):
    """(Pakete für `go test`, {Importpfad: Testfunktionen des PRs}). Dateien ohne eigene Tests (Feature-Dateien, Testdaten,
    Hilfscode) gehören zum nächsten Paket darüber, das Tests hat; dort zählen alle Tests als Tests des PRs."""
    tree = hidden["tree"]
    test_dirs = {posix_dir(p) for p in tree if p.endswith("_test.go")}
    pkgs = {posix_dir(p) for p in hidden["go_test"]}
    owners = set()
    for p in hidden["all"]:
        if p.endswith("_test.go"):
            continue
        d = posix_dir(p)
        while True:
            if d in test_dirs:
                owners.add(d)
                break
            if d in ("", "."):
                break
            d = posix_dir(d)
    return sorted(pkgs | owners), owners


def posix_dir(p):
    return p.rsplit("/", 1)[0] if "/" in p else ""


def pr_test_set(mirror, cand, hidden, work, mods):
    """Menge {(Importpfad, TestX)} der Tests, die der PR berührt; None bei einem Paket heißt: alle Tests des Pakets."""
    names = set()
    if not hidden["go_test"]:
        return names
    goscan.export_tree(mirror, cand["merge_sha"], work, hidden["go_test"])
    for u in goscan.uses(work, hidden["go_test"]):
        ip = cl.import_path(mods, posix_dir(u["file"]))
        for t in u["tests"]:
            names.add((ip, t))
    return names


NOT_TAGS = {"linux", "darwin", "windows", "amd64", "arm64", "cgo", "unix", "ignore", "go1"}


def build_tags(mirror, sha, files):
    """Positive Tags aus `//go:build`-Zeilen der Testdateien (zum Beispiel `bdd`): ohne sie bauen diese Dateien nicht mit."""
    tags = set()
    for p in files:
        head = (c.cat_file(mirror, sha, p) or b"")[:2000].decode(errors="replace")
        for line in head.splitlines():
            if line.startswith("//go:build"):
                expr = re.sub(r"!\s*\(?\s*\w+\)?", " ", line.removeprefix("//go:build"))
                tags |= {t for t in re.findall(r"[A-Za-z_][A-Za-z0-9_.]*", expr) if t not in NOT_TAGS and not t.startswith("go1")}
    return sorted(tags)


def overlay(mirror, sha, tree, files):
    for p in files:
        data = c.cat_file(mirror, sha, p)
        if data is None:
            continue
        dest = Path(tree) / p
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(data)


def decide(cls, merge, base, scaffold, pr_names, pkg_all, gomod_changed=False, allow_bump=False):
    """Wertet die Läufe aus. Gibt das Ergebnis mit endgültiger Klasse und Begründung zurück.

    Mit `allow_bump` gehört die go.mod/go.sum-Änderung des PRs zum Gerüst: Aufgaben, die nur an einer neuen Modulversion
    scheitern, werden Klasse II (auch wenn die Statik I sagte und kein Bezeichner im Vertrag steht)."""
    bump = allow_bump and gomod_changed
    res = {"class_static": cls, "class": cls, "reasons": [], "f2p_ok": False, "probes": {}}
    if merge["timed_out"] or merge["build_failed"] or not merge["passed"]:
        if merge["timed_out"]:
            res["reasons"].append("merge_zeitgrenze")
        elif merge["build_failed"] and re.search(r"replaced by|replacement directory|reading \.\./|/go\.mod: no such file", merge["output_tail"]):
            res["reasons"].append("merge_abhängigkeit_nicht_ladbar")  # go.mod verweist per replace auf ein lokales Nachbarverzeichnis
        else:
            res["reasons"].append("merge_nicht_bestanden")
        res["class"] = "III"
        return res

    def mine(key):
        ip, top = top_level(key)
        return ip in pkg_all or (ip, top) in pr_names

    pr_pass = {t for t in merge["passed"] if mine(t)}
    res["pr_tests_pass_at_merge"] = len(pr_pass)
    f2p = {t for t in pr_pass if t not in base["passed"]}
    res["f2p"] = sorted(f2p)
    res["probes"]["merge_besteht"] = bool(pr_pass)
    base_builds = not base["build_failed"] and not base["timed_out"]
    res["probes"]["base_baut"] = base_builds
    if not f2p:
        res["reasons"].append("kein_fail_to_pass")
        res["class"] = "III"
        return res
    res["f2p_ok"] = True
    if base_builds:
        if cls == "II":
            res["class"] = "I"
            res["reasons"].append("vertrag_unnötig_baut_ohne_gerüst")
        return res
    dep = bool(DEP_ERROR.search(base["output_tail"])) or gomod_changed
    if cls == "I" and not bump:
        res["class"] = "III"
        res["reasons"].append("abhängigkeit_fehlt" if dep else "baut_nicht_ohne_erkannten_vertrag")
        return res
    if DEP_ERROR.search(base["output_tail"]) and not bump:
        res["class"] = "III"
        res["reasons"].append("abhängigkeit_fehlt")
        return res
    res["probes"]["ohne_gerüst_baut_nicht"] = True
    if scaffold is None:
        res["class"] = "III"
        res["reasons"].append("gerüst_nicht_geprüft")
        return res
    sbuilds = not scaffold["build_failed"] and not scaffold["timed_out"]
    res["probes"]["gerüst_baut"] = sbuilds
    still = f2p & scaffold["passed"]
    res["probes"]["gerüst_scheitert"] = sbuilds and len(still) < len(f2p)
    res["scaffold_still_passing"] = len(still)
    if bump:
        res["module_bump_in_contract"] = True
    if res["probes"]["gerüst_baut"] and res["probes"]["gerüst_scheitert"]:
        if cls == "I":
            res["class"] = "II"
            res["reasons"].append("vertrag_nur_modulversion")
        return res
    res["class"] = "III"
    if gomod_changed and not sbuilds and not bump:
        res["reasons"].append("abhängigkeit_geändert")  # die Tests brauchen eine neue Modulversion, kein Vertrag ersetzt sie
    else:
        res["reasons"].append("vertragsprobe_gerüst_baut_nicht" if not sbuilds else "vertragsprobe_gerüst_scheitert_nicht")
    return res


def module_files(cand):
    return [p for p in cand["paths"] if p == "go.mod" or p.endswith("/go.mod") or p == "go.sum" or p.endswith("/go.sum")]


def bump_contract_md(entries_md, mirror, cand):
    """Vertrag mit Modulteil: die Zeilen der go.mod-Änderung des PRs (go.sum folgt daraus)."""
    diffs = []
    for p in module_files(cand):
        if p.endswith("go.mod"):
            diffs.append(f"```diff\n{c.git(mirror, 'diff', '-U0', cand['base_sha'], cand['merge_sha'], '--', p).strip()}\n```")
    head = entries_md or "# Schnittstellenvertrag\n\nDiese Aufgabe verlangt keine neuen Bezeichner."
    return head + "\n\n## Modulversionen\n\nDie Tests brauchen diese Änderung an go.mod (go.sum entsprechend):\n\n" + "\n\n".join(diffs) + "\n"


def check_candidate(slug, cand, cls_res, entries, slot, runner=None, allow_bump=False):
    """Alle Läufe eines Kandidaten. `cls_res` ist das Ergebnis von classify, `entries` der Vertrag."""
    mirror = c.mirror_path(slug)
    runner = runner or Runner(slug)
    wroot = Path(tempfile.mkdtemp(prefix=f"pr{cand['pr']}-", dir=runner.work))
    try:
        hidden = cl.hidden_files(mirror, cand)
        pkgs, owners = test_packages(mirror, cand, hidden)
        dirs_args = [f"./{p}" if p else "." for p in pkgs]
        mods = cl.module_map(mirror, cand["merge_sha"])
        owner_tests = [p for p in hidden["tree"] if p.endswith("_test.go") and posix_dir(p) in owners]
        tags = build_tags(mirror, cand["merge_sha"], sorted(set(hidden["go_test"]) | set(owner_tests)))
        pr_names = pr_test_set(mirror, cand, hidden, wroot / "uses", mods)
        pkg_all = {cl.import_path(mods, d) for d in owners}
        # merge
        goscan.export_tree(mirror, cand["merge_sha"], wroot / "merge")
        m = runner.phase(wroot / "merge", dirs_args, f"pr{cand['pr']}-merge", slot, tags)
        shutil.rmtree(wroot / "merge", ignore_errors=True)
        # base plus Testdateien
        goscan.export_tree(mirror, cand["base_sha"], wroot / "base")
        overlay(mirror, cand["merge_sha"], wroot / "base", hidden["all"])
        b = runner.phase(wroot / "base", dirs_args, f"pr{cand['pr']}-base", slot, tags)
        shutil.rmtree(wroot / "base", ignore_errors=True)
        s = None
        gomod_changed = any(p == "go.mod" or p.endswith("/go.mod") for p in cand["paths"])
        bump = allow_bump and gomod_changed
        dep_block = bool(DEP_ERROR.search(b["output_tail"])) and not bump
        if (cls_res["class"] == "II" or (cls_res["class"] == "I" and bump)) and not b["timed_out"] and b["build_failed"] \
                and not dep_block:
            goscan.export_tree(mirror, cand["base_sha"], wroot / "scaf")
            if entries:
                goscan.scaffold(wroot / "scaf", entries)
            if bump:
                overlay(mirror, cand["merge_sha"], wroot / "scaf", module_files(cand))
            overlay(mirror, cand["merge_sha"], wroot / "scaf", hidden["all"])
            s = runner.phase(wroot / "scaf", dirs_args, f"pr{cand['pr']}-scaf", slot, tags)
        res = decide(cls_res["class"], m, b, s, pr_names, {p for p in pkg_all if p}, gomod_changed, allow_bump)
        if res.get("module_bump_in_contract") and res["class"] == "II":
            res["contract_md"] = bump_contract_md(cls_res.get("contract_md_text"), mirror, cand)
        res.update({"repo": slug, "pr": cand["pr"], "packages": pkgs, "tags": tags,
                    "phases": [summarize(x) for x in (m, b, s) if x is not None]})
        res["seconds"] = round(sum(x["seconds"] for x in (m, b, s) if x is not None), 1)
        return res
    finally:
        shutil.rmtree(wroot, ignore_errors=True)


# ---------- Abhängigkeiten (Host, mit Netz) ----------

def warm_modules(slug, cands, log=c.log):
    """Füllt den Modulcache für alle go.mod-Stände von base und merge. Läuft auf dem Host (private Module brauchen die
    Anmeldung des Hosts); der Container sieht den Cache nur lesend und hat kein Netz."""
    mirror = c.mirror_path(slug)
    cache = c.shared_dir(slug) / "gomodcache"
    cache.mkdir(parents=True, exist_ok=True)
    done_file = c.shared_dir(slug) / "warm.json"
    done = json.loads(done_file.read_text()) if done_file.exists() else {}
    env = {**os.environ, "GOMODCACHE": str(cache), "GOFLAGS": "-mod=mod -modcacherw", "GOTOOLCHAIN": "local",
           "GOSUMDB": "off", "GOPRIVATE": os.environ.get("GOPRIVATE", f"github.com/{slug.split('/')[0]}/*"),
           "GIT_TERMINAL_PROMPT": "0"}
    for sha in sorted({s for cd in cands for s in (cd["base_sha"], cd["merge_sha"])}):
        for p in c.git(mirror, "ls-tree", "-r", "--name-only", sha).splitlines():
            if not (p == "go.mod" or p.endswith("/go.mod")):
                continue
            gm = c.cat_file(mirror, sha, p) or b""
            gs = c.cat_file(mirror, sha, p[:-3] + "sum") or b""
            key = c.sha256_text(gm.decode(errors="replace") + "\0" + gs.decode(errors="replace"))
            if key in done:
                continue
            with tempfile.TemporaryDirectory() as t:
                (Path(t) / "go.mod").write_bytes(gm)
                (Path(t) / "go.sum").write_bytes(gs)
                r = subprocess.run(["nice", "-n", "10", "go", "mod", "download"], cwd=t, env=env, capture_output=True, text=True)
            done[key] = {"ok": r.returncode == 0, "path": p, "err": "" if r.returncode == 0 else r.stderr[-300:]}
            log(f"  Abhängigkeiten {sha[:8]}:{p} {'ok' if r.returncode == 0 else 'FEHLER ' + r.stderr[-150:]}")
            done_file.write_text(json.dumps(done, indent=1))
    return done


def run(slug, cands, classified, variant="strict", allow_bump=False, jobs=4, sample=0, seed=1, reuse=None, keep_prev=False, log=c.log):
    """Prüft alle Kandidaten, deren Klasse I oder II ist (Vertragsrohstoff: contracts/<variant>/). Schreibt f2p.<variant>.jsonl.

    `reuse` ({pr: Ergebnis einer anderen Variante}) erspart Läufe, deren Ergebnis sich nicht ändern kann. Mit `sample`
    werden nur so viele zufällig (fester Seed) gewählte Kandidaten geprüft; der Bericht rechnet dann hoch."""
    import random
    out = c.repo_dir(slug)
    (c.private_root() / "work").mkdir(parents=True, exist_ok=True)
    todo = [cd for cd in cands if classified[cd["pr"]]["class"] in ("I", "II")]
    if sample and len(todo) > sample:
        todo = sorted(random.Random(seed).sample(todo, sample), key=lambda x: x["position"])
    results = {}
    reused = {}
    for cd in todo:
        old = (reuse or {}).get(cd["pr"])
        if old and old["class_static"] == classified[cd["pr"]]["class"] and not (allow_bump and any(
                p == "go.mod" or p.endswith("/go.mod") for p in cd["paths"])) and old.get("repo") == slug \
                and "infrastruktur" not in " ".join(old["reasons"]):
            reused[cd["pr"]] = {**old, "reused_from": "strict"}
    todo_run = [cd for cd in todo if cd["pr"] not in reused]
    warm_modules(slug, todo_run, log)
    cdir = c.contract_dir(slug, variant)

    def one(args):
        i, cd = args
        cres = classified[cd["pr"]]
        entries = json.loads((cdir / f"pr{cd['pr']}.json").read_text()) if cres["class"] == "II" else []
        if cres["class"] == "II":
            cres = {**cres, "contract_md_text": (cdir / f"pr{cd['pr']}.md").read_text()}
        t0 = time.time()
        try:
            r = check_candidate(slug, cd, cres, entries, i % jobs, allow_bump=allow_bump)
        except Exception as ex:  # ein Fehler eines Kandidaten stoppt nicht die anderen
            r = {"repo": slug, "pr": cd["pr"], "class_static": cres["class"], "class": "III", "f2p_ok": False,
                 "reasons": ["infrastruktur: " + repr(ex)[:300]], "seconds": round(time.time() - t0, 1)}
        md = r.pop("contract_md", None)
        if md:
            r["contract_sha256"] = write_contract_text(slug, cd["pr"], md, entries, variant)
        log(f"  PR {cd['pr']}: statisch {cres['class']} -> {r['class']} f2p={r['f2p_ok']} {r['reasons']} ({time.time() - t0:.0f}s)")
        return r

    with ThreadPoolExecutor(max_workers=jobs) as ex:
        for r in ex.map(one, list(enumerate(todo_run))):
            results[r["pr"]] = r
    results.update(reused)
    meta = {"sample": sample, "seed": seed, "geprüft": len(todo), "kandidaten_i_ii": sum(
        1 for cd in cands if classified[cd["pr"]]["class"] in ("I", "II"))}
    if keep_prev:  # Teilmenge (--only): die übrigen Ergebnisse bleiben stehen
        results = {**{r["pr"]: r for r in c.read_jsonl(c.vfile(slug, "f2p", variant))}, **results}
    c.write_jsonl(c.vfile(slug, "f2p", variant), [results[k] for k in sorted(results)])
    (out / f"f2p.{variant}.meta.json").write_text(json.dumps(meta))
    return results


def write_contract_text(slug, pr, md, entries, variant):
    return cl.write_contract(slug, pr, md, entries, variant)
