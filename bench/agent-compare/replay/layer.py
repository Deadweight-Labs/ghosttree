"""Schritt 4: Schicht wissensabhängig / lokal (Konzept, Abschnitt 1, mechanischer Teil).

Wissensabhängig ist eine Aufgabe, wenn ihr echter Diff ein Verzeichnis berührt, das ein früherer Kandidat der Kette berührt
hat. Verzeichnis heißt das unmittelbare Verzeichnis einer geänderten Nicht-Test-Datei; berücksichtigt werden Aufgaben der
Kette (Klasse I oder II, Fail-to-Pass bestanden) in der Reihenfolge der Historie. Die erste Aufgabe ist lokal.

Nicht Teil dieses Schritts: der zweite Teil der Regel (Review-Kommentare, die auf eine Konvention verweisen, durch ein Modell
mit fester Rubrik) und die Entschärfung des Aufgabentexts. Das Feld `rubrik` bleibt `offen`.
"""
import posixpath
import re

from . import common as c

HOT_FILES = re.compile(r"(^|/)(go\.mod|CHANGELOG[^/]*)$")  # ändern fast alle PRs, sagen nichts über Wissen


RULES_DOC = {
    "dir": "ein unmittelbares Verzeichnis geänderter Nicht-Test-Dateien wurde von einem früheren Kandidaten der Kette berührt (Standard)",
    "file": "mindestens eine geänderte Nicht-Test-Datei (ohne erzeugte Dateien, go.mod, CHANGELOG) wurde von einem früheren Kandidaten der Kette geändert",
    "files:N": "mindestens N geänderte Nicht-Test-Dateien wurden schon von früheren Kandidaten der Kette geändert (zum Beispiel files:2)",
    "recent:N": "wie dir, aber nur Berührungen in den letzten N Aufgaben der Kette zählen (zum Beispiel recent:10)",
}


def dirs_of(paths):
    return {posixpath.dirname(p) or "." for p in paths}


def parse_rule(rule):
    if rule in ("dir", "file"):
        return rule, 0
    for name in ("recent", "files"):
        if rule.startswith(name + ":") and rule[len(name) + 1:].isdigit() and int(rule[len(name) + 1:]) > 0:
            return name, int(rule[len(name) + 1:])
    raise SystemExit(f"unbekannte Schichtregel {rule!r}: dir, file, files:N oder recent:N")


def assign(chain, rule="dir"):
    """chain: Kandidaten in Reihenfolge der Historie. Gibt {pr: {layer, shared, earlier_prs, rule}} zurück.

    Die Kette sind die Aufgaben (Klasse I/II, Fail-to-Pass bestanden); `recent:N` zählt nur die letzten N davon."""
    kind, n = parse_rule(rule)
    seen = {}  # Schlüssel (Verzeichnis oder Datei) -> PRs, die ihn berührt haben, in Kettenreihenfolge
    pos = {}
    out = {}
    for i, cand in enumerate(chain):
        pos[cand["pr"]] = i
        keys = ({p for p in cand["paths"] if not c.is_generated(p) and not HOT_FILES.search(p)}
                    if kind in ("file", "files") else dirs_of(cand["paths"]))
        shared = {}
        for k in keys:
            prs = [pr for pr in seen.get(k, []) if kind != "recent" or i - pos[pr] <= n]
            if prs:
                shared[k] = prs
        hit = len(shared) >= (n if kind == "files" else 1)
        out[cand["pr"]] = {
            "layer": "wissensabhängig" if hit else "lokal",
            "shared_dirs": sorted(shared),
            "earlier_prs": sorted({pr for prs in shared.values() for pr in prs}),
            "rule": rule,
            "rubrik": "offen",
        }
        for k in keys:
            seen.setdefault(k, []).append(cand["pr"])
    return out
