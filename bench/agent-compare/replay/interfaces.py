"""Schnittstellen zwischen Runner und dem, was später echt verdrahtet wird (B4): Agent, Bewerter, Hintergrundarbeit.

Der Runner kennt keine Sandbox und kein Modell. Ein echter Agent ist eine Klasse mit `run(ctx)`, die über
sandbox.py (make_sandbox / ContainerSandbox) startet; die Pfade in `SessionContext` sind Host-Pfade, die
der Agent-Adapter in die Sandbox einhängt (work, home) und beim ghosttree-Arm um den Server unter `aux/gt` ergänzt."""
from __future__ import annotations

import subprocess
import tempfile
from dataclasses import dataclass, field
from pathlib import Path
from typing import Callable, Optional, Protocol


class InfraError(RuntimeError):
    """Fehler der Infrastruktur (Proxy, Container-Start, Zeitüberschreitung der Infrastruktur), nicht der Aufgabe.
    Der Schritt wird wiederholt und nie als gescheitert gezählt."""


@dataclass
class SessionContext:
    run_id: str
    arm: object
    task: object
    index: int
    attempt: int
    prompt: str
    work: Path
    home: Path
    aux: Path
    run_dir: Path
    env: dict = field(default_factory=dict)
    mirror: Optional[Path] = None  # Spiegel des Repos (vertrauenswürdig); der ghosttree-Arm baut daraus einen sauberen Klon für Collector und Gärtner
    remote: Optional[str] = None  # URL, die der Klon als origin trägt (nie geholt)


@dataclass
class AgentResult:
    infra_error: Optional[str] = None  # gesetzt: Infrastruktur-Ausgang
    timed_out: bool = False  # Zeitüberschreitung der Sitzung zählt als inhaltlich (präregistriert)
    usage: dict = field(default_factory=dict)  # Verbrauch laut Proxy, wenn bekannt
    notes: dict = field(default_factory=dict)


class Agent(Protocol):
    def run(self, ctx: SessionContext) -> AgentResult: ...


class Grader(Protocol):
    def grade(self, task, patch: str) -> str:
        """Liefert einen Ausgang aus schema.OUTCOMES. Bewertung ohne Modell und ohne Zugriff des Agenten."""


class Background(Protocol):
    def settle(self, ctx: SessionContext) -> dict:
        """Lässt die Hintergrundarbeit des Arms zu Ende laufen. Ein Fehler der Infrastruktur wirft InfraError."""


class NullBackground:
    def settle(self, ctx):
        return {}


class CtxWatchBackground:
    """ghosttree-Arm: `ctx watch --once` holt den Stop-Hook im Kopflos-Modus nach (README, Audit der ersten Messung).
    `execute(argv, ctx)` ist Pflicht: die echte Verdrahtung startet den Befehl in der Sandbox der Kette und liefert (rc, ausgabe).
    Ein Lauf auf dem Host geht nur mit ausdrücklichem `allow_host=True` (Tests und Probeläufe): dann mit leerer Umgebung bis auf
    PATH und in einem frischen Verzeichnis außerhalb des Agentenbaums, nie im Klon des Agenten."""

    def __init__(self, execute: Optional[Callable] = None, argv=("ctx", "watch", "--once"), timeout=600, allow_host=False):
        if execute is None and not allow_host:
            raise ValueError("CtxWatchBackground braucht execute (Ausführung in der Sandbox); "
                             "ein Lauf auf dem Host nur mit allow_host=True")
        self.execute, self.argv, self.timeout, self.allow_host = execute, list(argv), timeout, allow_host

    def settle(self, ctx):
        if self.execute:
            rc, out = self.execute(self.argv, ctx)
        else:
            with tempfile.TemporaryDirectory(prefix="ctx-watch-") as cwd:
                r = subprocess.run(self.argv, cwd=cwd, env={"PATH": "/usr/local/bin:/usr/bin:/bin"}, capture_output=True,
                                   text=True, timeout=self.timeout, stdin=subprocess.DEVNULL)
            rc, out = r.returncode, r.stdout + r.stderr
        if rc != 0:
            raise InfraError(f"{' '.join(self.argv)} endete mit {rc}: {out[-300:]}")
        return {"watch_rc": rc}


def default_background(arm, execute=None):
    """Hintergrundarbeit des Arms. Beim ghosttree-Arm ist `execute` (Ausführung in der Sandbox) Pflicht, sonst ValueError."""
    return CtxWatchBackground(execute=execute) if arm.background == "ctx-watch-once" else NullBackground()
