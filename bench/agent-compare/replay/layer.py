"""Schritt 4: Schicht wissensabhängig / lokal (Konzept, Abschnitt 1, mechanischer Teil).

Wissensabhängig ist eine Aufgabe, wenn ihr echter Diff ein Verzeichnis berührt, das ein früherer Kandidat der Kette berührt
hat. Verzeichnis heißt das unmittelbare Verzeichnis einer geänderten Nicht-Test-Datei; berücksichtigt werden Aufgaben der
Kette (Klasse I oder II, Fail-to-Pass bestanden) in der Reihenfolge der Historie. Die erste Aufgabe ist lokal.

Nicht Teil dieses Schritts: der zweite Teil der Regel (Review-Kommentare, die auf eine Konvention verweisen, durch ein Modell
mit fester Rubrik) und die Entschärfung des Aufgabentexts. Das Feld `rubrik` bleibt `offen`.
"""
import posixpath


def dirs_of(paths):
    return {posixpath.dirname(p) or "." for p in paths}


def assign(chain):
    """chain: Kandidaten in Reihenfolge der Historie. Gibt {pr: {layer, shared_dirs, earlier}} zurück."""
    seen = {}
    out = {}
    for cand in chain:
        mine = dirs_of(cand["paths"])
        shared = sorted(d for d in mine if d in seen)
        out[cand["pr"]] = {
            "layer": "wissensabhängig" if shared else "lokal",
            "shared_dirs": shared,
            "earlier_prs": sorted({pr for d in shared for pr in seen[d]}),
            "rubrik": "offen",
        }
        for d in mine:
            seen.setdefault(d, []).append(cand["pr"])
    return out
