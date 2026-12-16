"""Aufgabenliste (tasks.jsonl) und Ausgänge des PR-Replays.

Eine Zeile je Aufgabe, ein JSON-Objekt. Pflichtfelder: repo, pr, base, merge, position, klasse, schicht.
Den Text der Aufgabe liefert entweder `prompt` (inline) oder `prompt_file` (relativ zur tasks.jsonl, nur darunter).
Bei Klasse II kommt der Schnittstellenvertrag als `contract` oder `contract_file` dazu. `prompt_hash` ist optional;
steht er da, muss er zum Text passen (sha256 über `Task.agent_text()`), sonst bricht das Laden ab.
Optional: `files` (Dateiliste des echten PRs für den Arm orakel; fehlt sie, zieht der Runner sie aus dem Spiegel).
Unbekannte Felder bleiben in `Task.extra` erhalten."""
from __future__ import annotations

import hashlib
import json
import os
import re
from dataclasses import dataclass, field
from pathlib import Path

SOLVED, FAILED, CONTRACT_BREACH, INFRA = "gelöst", "gescheitert", "vertragsbruch", "infrastruktur"
OUTCOMES = (SOLVED, FAILED, CONTRACT_BREACH, INFRA)
KLASSEN = ("I", "II")
SCHICHTEN = ("wissensabhängig", "lokal")
SHA = re.compile(r"(?:[0-9a-f]{40}|[0-9a-f]{64})")
KNOWN = {"repo", "pr", "base", "merge", "position", "klasse", "schicht", "prompt", "prompt_file", "prompt_hash",
         "contract", "contract_file", "files"}


class TaskFileError(ValueError):
    """Die Aufgabenliste verletzt das Schema."""


@dataclass(frozen=True)
class Task:
    repo: str
    pr: int
    base: str
    merge: str
    position: int
    klasse: str
    schicht: str
    prompt: str
    contract: str = ""
    prompt_hash: str | None = None
    files: tuple = ()
    extra: dict = field(default_factory=dict, compare=False)

    def agent_text(self):
        """Der Aufgabentext, wie der Agent ihn bekommt (ohne Zusätze des Arms): Auftrag, bei Klasse II mit Vertrag."""
        if self.klasse == "II" and self.contract:
            return f"{self.prompt.rstrip()}\n\nSchnittstellenvertrag:\n\n{self.contract.strip()}\n"
        return self.prompt

    def text_hash(self):
        return hashlib.sha256(self.agent_text().encode()).hexdigest()


def _read_under(base_dir, rel, what, lineno):
    base = os.path.realpath(base_dir)
    p = os.path.realpath(os.path.join(base, rel))
    if not (p == base or p.startswith(base + os.sep)):
        raise TaskFileError(f"Zeile {lineno}: {what} {rel!r} liegt außerhalb von {base_dir}")
    try:
        return Path(p).read_text()
    except OSError as ex:
        raise TaskFileError(f"Zeile {lineno}: {what} {rel!r} nicht lesbar: {ex}") from ex


def parse_task(obj, lineno=0, base_dir="."):
    if not isinstance(obj, dict):
        raise TaskFileError(f"Zeile {lineno}: kein Objekt")
    for key in ("repo", "pr", "base", "merge", "position", "klasse", "schicht"):
        if key not in obj:
            raise TaskFileError(f"Zeile {lineno}: Feld {key} fehlt")
    if not isinstance(obj["repo"], str) or not obj["repo"]:
        raise TaskFileError(f"Zeile {lineno}: repo muss ein nichtleerer Text sein")
    for key in ("pr", "position"):
        if not isinstance(obj[key], int) or isinstance(obj[key], bool):
            raise TaskFileError(f"Zeile {lineno}: {key} muss eine ganze Zahl sein")
    for key in ("base", "merge"):
        if not isinstance(obj[key], str) or not SHA.fullmatch(obj[key]):
            raise TaskFileError(f"Zeile {lineno}: {key} ist keine volle Commit-Kennung (Kleinbuchstaben-Hex)")
    if obj["klasse"] not in KLASSEN:
        raise TaskFileError(f"Zeile {lineno}: klasse {obj['klasse']!r}, erlaubt: {KLASSEN} (Klasse III fällt vorher heraus)")
    if obj["schicht"] not in SCHICHTEN:
        raise TaskFileError(f"Zeile {lineno}: schicht {obj['schicht']!r}, erlaubt: {SCHICHTEN}")
    prompt = obj.get("prompt")
    if prompt is None and obj.get("prompt_file"):
        prompt = _read_under(base_dir, obj["prompt_file"], "prompt_file", lineno)
    if not isinstance(prompt, str) or not prompt.strip():
        raise TaskFileError(f"Zeile {lineno}: weder prompt noch prompt_file mit Inhalt")
    contract = obj.get("contract")
    if contract is None and obj.get("contract_file"):
        contract = _read_under(base_dir, obj["contract_file"], "contract_file", lineno)
    contract = contract or ""
    if obj["klasse"] == "II" and not contract.strip():
        raise TaskFileError(f"Zeile {lineno}: Klasse II braucht einen Vertrag (contract oder contract_file)")
    files = obj.get("files") or ()
    if not isinstance(files, (list, tuple)) or not all(isinstance(f, str) for f in files):
        raise TaskFileError(f"Zeile {lineno}: files muss eine Liste von Pfaden sein")
    task = Task(repo=obj["repo"], pr=obj["pr"], base=obj["base"], merge=obj["merge"], position=obj["position"],
                klasse=obj["klasse"], schicht=obj["schicht"], prompt=prompt, contract=contract,
                prompt_hash=obj.get("prompt_hash"), files=tuple(files),
                extra={k: v for k, v in obj.items() if k not in KNOWN})
    if task.prompt_hash is not None and task.prompt_hash != task.text_hash():
        raise TaskFileError(f"Zeile {lineno}: prompt_hash passt nicht zum Aufgabentext (PR {task.pr})")
    return task


def load_tasks(path, repo=None):
    """Liest tasks.jsonl, prüft das Schema und liefert die Aufgaben eines Repos nach `position` sortiert.
    Positionen müssen je Repo eindeutig sein, PRs ebenso. Mehrere Repos ohne Angabe von `repo` sind ein Fehler."""
    path = Path(path)
    tasks = []
    for i, line in enumerate(path.read_text().splitlines(), 1):
        if line.strip():
            try:
                obj = json.loads(line)
            except json.JSONDecodeError as ex:
                raise TaskFileError(f"Zeile {i}: kein JSON: {ex}") from ex
            tasks.append(parse_task(obj, i, path.parent))
    repos = sorted({t.repo for t in tasks})
    if repo is None:
        if len(repos) > 1:
            raise TaskFileError(f"mehrere Repos in {path}: {repos}; repo angeben")
    else:
        tasks = [t for t in tasks if t.repo == repo]
    tasks.sort(key=lambda t: t.position)
    for what in ("position", "pr"):
        seen = [getattr(t, what) for t in tasks]
        if len(set(seen)) != len(seen):
            raise TaskFileError(f"{what} ist nicht eindeutig")
    if not tasks:
        raise TaskFileError(f"keine Aufgaben für {repo or 'das Repo'} in {path}")
    return tasks


def tasks_digest(tasks):
    """Bindet eine Kette an ihre Aufgabenliste: Wiederaufnahme mit einer anderen Liste ist ein Fehler."""
    h = hashlib.sha256()
    for t in tasks:
        h.update(json.dumps([t.repo, t.pr, t.base, t.merge, t.position, t.klasse, t.schicht, t.text_hash()]).encode())
    return h.hexdigest()
