"""Unterbefehle `manip` und `report` des Replay-CLI (REQ-890); in cli.py nur eingehängt.

  python -m replay.cli manip  --runs <laufverzeichnis> [--force]
  python -m replay.cli report --runs <laufverzeichnis> [--runs ...] --tasks <tasks.jsonl> [--diffs <verzeichnis>] [--out bericht.md]

Ein Laufverzeichnis ist das `--out` eines Replay-Laufs (darin `runs/` und `chains/`). Der Diff je Aufgabe liegt als `<pr>.diff` im
privaten Diff-Verzeichnis. Läufe ohne gültiges Isolationsprotokoll zählen nicht (`--no-isolation-check` hebt das für Trockenläufe auf)."""
from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

from . import analysis, manip, report
from .schema import load_tasks


def add_parsers(sub):
    m = sub.add_parser("manip", help="manip.json je Lauf schreiben (Manipulationscheck)")
    m.add_argument("--runs", required=True, action="append")
    m.add_argument("--force", action="store_true", help="auch vorhandene manip.json neu schreiben")
    r = sub.add_parser("report", help="Auswertung als Markdown aus Laufverzeichnissen")
    r.add_argument("--runs", required=True, action="append", help="Laufverzeichnis (mehrfach möglich)")
    r.add_argument("--tasks", required=True)
    r.add_argument("--repo")
    r.add_argument("--diffs", help="Verzeichnis mit <pr>.diff je Aufgabe (privat)")
    r.add_argument("--out", help="Bericht in diese Datei schreiben (Standard: Ausgabe)")
    r.add_argument("--json", help="Ergebnis zusätzlich als JSON in diese Datei")
    r.add_argument("--boot", type=int, default=analysis.DEFAULTS["boot"])
    r.add_argument("--seed", type=int, default=analysis.DEFAULTS["seed"])
    r.add_argument("--margin", type=float, default=analysis.DEFAULTS["margin"], help="Gleichwertigkeitsgrenze, Anteil (0,05 = 5 Punkte)")
    r.add_argument("--cost-limit", type=float, default=analysis.DEFAULTS["cost_limit"], help="höchste Kostensteigerung, Anteil (0,10 = 10 %%)")
    r.add_argument("--threshold", type=float, default=analysis.DEFAULTS["threshold"], help="Schwelle der Manipulation, Anteil")
    r.add_argument("--no-isolation-check", action="store_true")


def run(a):
    if a.cmd == "manip":
        n = sum(manip.write_all(d, a.force) for d in a.runs)
        print(f"{n} manip.json geschrieben")
        return 0
    tasks = load_tasks(a.tasks, a.repo)
    for d in a.runs:
        manip.write_all(d)
    obs, notes = analysis.load_runs(a.runs, tasks, require_isolation=not a.no_isolation_check)
    if not obs:
        raise SystemExit("keine gewerteten Läufe in den Laufverzeichnissen")
    res = analysis.analyze(obs, a.diffs, boot=a.boot, seed=a.seed, margin=a.margin, cost_limit=a.cost_limit, threshold=a.threshold)
    text = report.render(res, notes)
    if a.out:
        Path(a.out).write_text(text)
    else:
        sys.stdout.write(text)
    if a.json:
        Path(a.json).write_text(json.dumps(res, indent=2, ensure_ascii=False, default=list))
    return 0
