"""Verdeckte Tests je Aufgabe (Schritt `hidden`): was der Bewerter (replay/repograder.py) zur Bewertung eines Patches braucht.

Je Aufgabe der Kette liegt privat unter `<Repo>/hidden/<variante>/pr<N>/`:

  manifest.json   Sprache, Klasse, Testdateien, entfernte Testdateien, Fail-to-Pass-Tests (`f2p`), alle Tests, die im Merge-Stand
                  im Umfang bestehen (`must_pass`, enthält f2p; das ist die Regressionsmenge), Läufe je Modul bzw. Testdateien
  files/<pfad>    die Testdateien des PRs im Stand des Merge-Commits (Bytes)

`must_pass` stammt aus einem Lauf des Merge-Standes im selben Container-Rahmen wie die Bewertung; der Umfang ist bei Go
`dirs` (die Pakete der Tests des PRs und ihre Eigentümer, wie in f2p.py), bei TypeScript die ganze vitest-Suite des Projekts
(`ts.run`; Ende-zu-Ende-Tests ausgenommen). Nichts davon verlässt den Host: die Agenten-Sandbox kennt das Verzeichnis nicht.
"""
from __future__ import annotations

import json
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from . import classify as cl
from . import common as c
from . import f2p as gof2p
from . import goscan, tsclass
from ._harness import rm_tree, safe_file
from .patchcheck import safe_relpath

SCHEMA = 1
TMP_IN_WORK = "/work/.replay-tmp"


class HiddenError(RuntimeError):
    """Die verdeckten Tests einer Aufgabe fehlen oder sind unbrauchbar (Ausgang infrastruktur, nie gescheitert)."""


def hidden_dir(slug, variant, pr):
    return c.repo_dir(slug) / "hidden" / variant / f"pr{pr}"


def load(directory):
    """Liest manifest.json und prüft es; liefert (Manifest, Verzeichnis der Dateien). Wirft HiddenError."""
    d = Path(directory)
    f = safe_file(d / "manifest.json", d)
    if f is None:
        raise HiddenError(f"keine verdeckten Tests: {d}/manifest.json fehlt")
    try:
        m = json.loads(f.read_text())
    except ValueError as ex:
        raise HiddenError(f"manifest.json unlesbar: {ex}") from ex
    if m.get("schema") != SCHEMA or m.get("lang") not in ("go", "ts") or m.get("klasse") not in ("I", "II"):
        raise HiddenError(f"manifest.json: Schema, Sprache oder Klasse unzulässig ({d})")
    for key in ("files", "removed", "f2p", "must_pass"):
        if not isinstance(m.get(key), list):
            raise HiddenError(f"manifest.json: {key} fehlt")
    try:
        for p in [*m["files"], *m["removed"]]:
            safe_relpath(p)
    except ValueError as ex:
        raise HiddenError(f"manifest.json: {ex}") from ex
    return m, d / "files"


def read_file(files_dir, rel):
    f = safe_file(Path(files_dir) / rel, files_dir)
    if f is None:
        raise HiddenError(f"verdeckte Testdatei fehlt: {rel}")
    return f.read_bytes()


def removed_tests(mirror, cand):
    """Testdateien, die der PR löscht: im Bewertungsbaum fallen sie weg, sonst blieben sie neben den Dateien des Merge-Standes."""
    out = c.git(mirror, "diff", "--name-only", "--no-renames", "--diff-filter=D", "-z", cand["base_sha"], cand["merge_sha"])
    return sorted(p for p in out.split("\0") if p and c.is_test_path(p))


def ts_suite(mirror, sha, root):
    """Alle vitest-Testdateien (Nicht-Ende-zu-Ende) des Projekts `root` im Stand sha, Pfade relativ zur Wurzel des Repos."""
    out = []
    for p in c.git(mirror, "ls-tree", "-r", "--name-only", sha).splitlines():
        if root and not p.startswith(root + "/"):
            continue
        if c.is_test_code(p) and not tsclass.E2E_PATH.search(p) and "node_modules" not in p.split("/"):
            out.append(p)
    return sorted(out)


def build_task(slug, variant, cand, cres, fres, slot, siblings=None, log=c.log, tmp_in_work=False):
    """Schreibt das Verzeichnis einer Aufgabe. Gibt das Manifest zurück (mit `hinweise`, falls etwas auffiel)."""
    mirror = c.mirror_path(slug)
    lang = cres.get("lang", "go")
    hid = cl.hidden_files(mirror, cand)
    # dazu Dateien des PRs, die erst die heutige Testpfad-Regel kennt (Snapshots, .mts-Tests): ältere Kandidatenzeilen führen sie nicht
    files = sorted(set(hid["all"]) | {p for p in cand["paths"] if c.is_test_path(p) and p in hid["tree"]})
    removed = removed_tests(mirror, cand)
    out = hidden_dir(slug, variant, cand["pr"])
    work = c.private_root() / "work"
    work.mkdir(parents=True, exist_ok=True)
    wroot = Path(tempfile.mkdtemp(prefix=f"hid{cand['pr']}-", dir=work))
    notes = []
    man = {"schema": SCHEMA, "repo": slug, "variant": variant, "pr": cand["pr"], "base": cand["base_sha"],
           "merge": cand["merge_sha"], "lang": lang, "klasse": fres["class"], "files": files, "removed": removed,
           "f2p": sorted(fres["f2p"]), "hinweise": notes}
    try:
        if lang == "ts":
            from . import tsf2p
            root = cres.get("ts_root", "")
            run = sorted(set(ts_suite(mirror, cand["merge_sha"], root)) | set(cres["ts_tests"]))
            key, _ = tsf2p.lock_key(mirror, cand["merge_sha"], root)
            nm = tsf2p.node_dir(slug, key)
            if not (nm / "node_modules").exists():
                raise HiddenError("node_modules des Merge-Standes fehlen (replay f2p --ts zuerst)")
            man["ts"] = {"root": root, "run": run, "lock_key": key}

            def merge_run(n):
                goscan.export_tree(mirror, cand["merge_sha"], wroot / f"merge{n}")
                return tsf2p.Runner(slug).phase(wroot / f"merge{n}", root, run, f"hid{cand['pr']}-merge{n}", nm)
        else:
            mods = cl.module_map(mirror, cand["merge_sha"])
            pkgs, owners = gof2p.test_packages(mirror, cand, hid)
            tags = gof2p.build_tags(mirror, cand["merge_sha"], sorted(set(hid["go_test"]) | {
                p for p in hid["tree"] if p.endswith("_test.go") and gof2p.posix_dir(p) in owners}))
            extra = gof2p.sibling_mounts(mirror, cand, wroot, siblings or {})
            man["go"] = {"mods": [[r, m] for r, m in mods], "dirs": sorted(pkgs), "tags": tags,
                         "siblings": _sibling_records(mirror, cand, siblings or {})}
            env_extra = {}
            if tmp_in_work:  # das /tmp des Containers (tmpfs, 2 GB) läuft bei großen Suiten voll („database or disk is full“)
                env_extra = {"TMPDIR": TMP_IN_WORK}
                man["go"]["env"] = env_extra

            def merge_run(n):
                goscan.export_tree(mirror, cand["merge_sha"], wroot / f"merge{n}")
                if env_extra:
                    (wroot / f"merge{n}" / TMP_IN_WORK[len("/work/"):]).mkdir(exist_ok=True)
                return gof2p.run_phase(gof2p.Runner(slug, env_extra=env_extra), wroot / f"merge{n}", sorted(pkgs), f"hid{cand['pr']}-merge{n}", slot, tags, mods, extra)
        ph = merge_run(1)
        if not _clean(ph, man["f2p"]):  # einmal wiederholen: ein Test, der unter Last scheitert, ist kein Befund über die Aufgabe
            notes.append("Merge-Lauf wiederholt")
            ph = merge_run(2)
        if ph["build_failed"] or ph["timed_out"] or not ph["passed"]:
            raise HiddenError(f"Merge-Stand besteht nicht im Bewertungsrahmen: build_failed={ph['build_failed'][:3]} "
                              f"timed_out={ph['timed_out']} {ph['output_tail'][-300:]}")
        man["must_pass"] = sorted(ph["passed"])
        missing = [t for t in man["f2p"] if t not in ph["passed"]]
        if missing:
            raise HiddenError(f"{len(missing)} Fail-to-Pass-Tests bestehen im Merge-Lauf nicht (auch nicht beim zweiten Mal): {missing[:3]}")
        man["merge_sekunden"] = ph["seconds"]
    finally:
        rm_tree(wroot)
    rm_tree(out)
    (out / "files").mkdir(parents=True)
    for p in files:
        data = c.cat_file(mirror, cand["merge_sha"], p)
        if data is None:
            raise HiddenError(f"Testdatei {p} fehlt im Merge-Stand")
        dest = out / "files" / p
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(data)
    (out / "manifest.json").write_text(json.dumps(man, indent=1, sort_keys=True, ensure_ascii=False))
    return man


def _clean(ph, f2p):
    return not (ph["build_failed"] or ph["timed_out"]) and bool(ph["passed"]) and all(t in ph["passed"] for t in f2p)


def _sibling_records(mirror, cand, siblings):
    """[{repo, sha, target}] der Nachbarstände (wie f2p.sibling_mounts), damit der Bewerter sie aus dem Spiegel des Nachbarn holt."""
    recs = []
    when = gof2p.commit_date(mirror, cand["merge_sha"])
    for mod, target in gof2p.sibling_needs(mirror, cand["merge_sha"]):
        sib = siblings.get(target.rsplit("/", 1)[-1])
        if not sib:
            continue
        sha = gof2p.sibling_state(c.mirror_path(sib), mod, when)
        if sha:
            recs.append({"repo": sib, "sha": sha, "target": target})
    return recs


def run(slug, variant, chain, classified, f2p_rows, jobs=4, siblings=None, log=c.log, tmp_in_work=False):
    """Baut die Verzeichnisse aller Aufgaben der Kette (`chain` = Kandidaten, in Reihenfolge). Gibt {pr: Manifest | Fehlertext} zurück."""
    results = {}

    def one(args):
        i, cd = args
        t0 = time.time()
        try:
            man = build_task(slug, variant, cd, classified[cd["pr"]], f2p_rows[cd["pr"]], i % jobs, siblings, log, tmp_in_work)
            log(f"  PR {cd['pr']}: {len(man['must_pass'])} Tests im Umfang, {len(man['f2p'])} F2P ({time.time() - t0:.0f}s)")
            return cd["pr"], man
        except Exception as ex:
            log(f"  PR {cd['pr']}: FEHLER {ex!r}"[:300])
            return cd["pr"], f"{type(ex).__name__}: {ex}"[:600]

    with ThreadPoolExecutor(max_workers=jobs) as ex:
        for pr, r in ex.map(one, list(enumerate(chain))):
            results[pr] = r
    return results
