"""Kalibrierlauf des Bewerters ohne Modell (Schritt `calibrate`).

Je Aufgabe zwei Bewertungen durch denselben Weg wie ein Agentenpatch (replay/repograder.py):

  Referenz   der echte PR-Diff `base..merge` ohne Testdateien (Pfade der Testregel), nur Text: Blöcke mit Binärdaten, Symlinks oder
             Untermodulen entfallen (der Bewerter lehnt sie ab) und stehen im Befund; erwartet `gelöst`
  leer       ein leerer Patch; erwartet `gescheitert` (nicht `vertragsbruch`: ohne Änderung ist es keine verletzte Schnittstelle)

Abweichungen stehen im Bericht `calibration.<variante>.jsonl` (privat, je Aufgabe eine Zeile); ein Lauf, der schon eine Zeile
hat, wird übersprungen (`--redo` wiederholt)."""
from __future__ import annotations

import json
import re
import time
from concurrent.futures import ThreadPoolExecutor

from . import common as c
from .patchfilter import HEADER, block_paths
from .schema import FAILED, SOLVED, Task

_NONTEXT = re.compile(r"^(?:GIT binary patch|Binary files |(?:new|old|deleted) file mode 1[26]0000|(?:new|old) mode 1[26]0000|index \S+ 1[26]0000)",
                      re.M)
_SUB = re.compile(r"^(?:new file mode|old mode|new mode|deleted file mode) 160000|^index \S+ 160000", re.M)


def reference_patch(mirror, base, merge):
    """(Patch, entfallene Blöcke [(Pfad, Grund)]). Der Patch enthält nur Textblöcke von Nicht-Testdateien."""
    diff = c.git(mirror, "diff", "--binary", "--no-renames", "--no-ext-diff", "--no-textconv", base, merge)
    blocks, cur = [], []
    for line in diff.splitlines(keepends=True):
        if line.startswith(HEADER) and cur:
            blocks.append(cur)
            cur = []
        cur.append(line)
    if cur:
        blocks.append(cur)
    kept, dropped = [], []
    for blk in blocks:
        text = "".join(blk)
        paths = block_paths(blk[0]) if blk[0].startswith(HEADER) else []
        if any(c.is_test_path(p) for p in paths):
            continue
        if _NONTEXT.search(text) or _SUB.search(text):
            dropped.append((paths[-1] if paths else "?", "binär, Symlink oder Untermodul"))
            continue
        kept.append(text)
    return "".join(kept), dropped


def one(grader, mirror, task):
    t0 = time.time()
    row = {"repo": task.repo, "pr": task.pr, "klasse": task.klasse, "variant": task.extra.get("variant"), "position": task.position}
    ref, dropped = reference_patch(mirror, task.base, task.merge)
    row["referenz_entfallen"] = dropped
    row["referenz_leer"] = not ref.strip()
    try:
        v = grader.grade_detail(task, ref)
        row["referenz"] = v.outcome
        row["referenz_grund"] = v.reason
        row["referenz_detail"] = v.detail
    except Exception as ex:
        row.update(referenz="fehler", referenz_grund=f"{type(ex).__name__}: {ex}"[:300])
    try:
        v = grader.grade_detail(task, "")
        row["leer"] = v.outcome
        row["leer_grund"] = v.reason
        row["leer_detail"] = {k: v.detail[k] for k in v.detail if k in ("f2p", "f2p_fehlt", "regression", "must_pass", "bau")}
    except Exception as ex:
        row.update(leer="fehler", leer_grund=f"{type(ex).__name__}: {ex}"[:300])
    row["ok"] = row.get("referenz") == SOLVED and row.get("leer") == FAILED
    row["sekunden"] = round(time.time() - t0, 1)
    return row


def run(slug, variant, tasks, grader, mirror=None, jobs=4, redo=False, log=c.log):
    """Kalibriert die Aufgaben (`schema.Task` oder Zeilen der Pipeline) und schreibt calibration.<variante>.jsonl."""
    path = c.vfile(slug, "calibration", variant)
    mine = {t.pr for t in tasks}
    done = {r["pr"]: r for r in c.read_jsonl(path) if not (redo and r["pr"] in mine)}  # --redo ersetzt nur die genannten Aufgaben
    todo = [t for t in tasks if t.pr not in done]
    m = mirror or c.mirror_path(slug)

    def work(t):
        r = one(grader, m, t)
        log(f"  PR {t.pr} (Klasse {t.klasse}): Referenz {r.get('referenz')} {r.get('referenz_grund') or ''} | leer {r.get('leer')} "
            f"{r.get('leer_grund') or ''} ({r['sekunden']}s)")
        return r

    with ThreadPoolExecutor(max_workers=max(1, min(jobs, 4))) as ex:
        for r in ex.map(work, todo):
            done[r["pr"]] = r
            c.write_jsonl(path, [done[k] for k in sorted(done)])
    rows = [done[t.pr] for t in tasks if t.pr in done]
    summary = {"repo": slug, "variante": variant, "aufgaben": len(tasks),
               "referenz_geloest": sum(1 for r in rows if r.get("referenz") == SOLVED),
               "leer_gescheitert": sum(1 for r in rows if r.get("leer") == FAILED),
               "abweichungen": [r["pr"] for r in rows if not r.get("ok")]}
    c.vfile(slug, "calibration", variant, "summary.json").write_text(json.dumps(summary, indent=1, ensure_ascii=False))
    return summary


def tasks_from_rows(rows, variant):
    """Aufgaben aus den Zeilen der Pipeline (tasks.<variante>.jsonl) ohne Aufgabentext (die Kalibrierung braucht keinen)."""
    return [Task(repo=r["repo"], pr=r["pr"], base=r["base"], merge=r["merge"], position=r["position"], klasse=r["class"],
                 schicht=r["layer"], prompt="(Kalibrierung)", contract="(Kalibrierung)" if r["class"] == "II" else "",
                 extra={"variant": variant}) for r in rows]
