"""state.json einer Kette: Position, Schritte, Gedächtnis-Schnappschüsse, Lauf-IDs. Wird nach jedem Schritt atomar geschrieben
(Datei neben der Zieldatei, dann os.replace), damit ein Abbruch nie einen halben Stand hinterlässt. Pfade sind relativ zum
Ausgabeverzeichnis, damit es verschiebbar bleibt."""
from __future__ import annotations

import json
import os
import time
from pathlib import Path

VERSION = 1


class StateMismatch(RuntimeError):
    """Der gespeicherte Stand gehört zu einer anderen Kette oder Aufgabenliste."""


def new_state(repo, arm, rep, digest, total):
    return {"version": VERSION, "repo": repo, "arm": arm, "rep": rep, "chain": f"{arm}-{rep}", "tasks_sha256": digest,
            "total": total, "position": 0, "status": "running", "memory_snapshot": None, "steps": [], "runs": [],
            "infra_runs": [], "aborted_runs": [], "attempts": {}, "current": None,
            "counts": {}, "created": time.time(), "updated": time.time()}


def load_state(path):
    path = Path(path)
    if not path.exists():
        return None
    st = json.loads(path.read_text())
    if st.get("version") != VERSION:
        raise StateMismatch(f"{path}: Version {st.get('version')} statt {VERSION}")
    return st


def save_state(path, state):
    path = Path(path)
    state["updated"] = time.time()
    tmp = path.with_name(path.name + f".{os.getpid()}.tmp")
    with open(tmp, "w") as f:
        f.write(json.dumps(state, indent=2, ensure_ascii=False))
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)


def check_matches(state, repo, arm, rep, digest, total):
    for key, want in (("repo", repo), ("arm", arm), ("rep", rep), ("tasks_sha256", digest), ("total", total)):
        if state.get(key) != want:
            raise StateMismatch(f"state.json passt nicht zur Kette: {key} ist {state.get(key)!r}, erwartet {want!r}. "
                                "Anderes Ausgabeverzeichnis wählen; die Kette wird nicht mit anderen Eingaben fortgesetzt.")
