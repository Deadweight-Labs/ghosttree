"""Schnittstellen zwischen Runner und dem, was später echt verdrahtet wird (B4): Agent, Bewerter, Hintergrundarbeit.

Der Runner kennt keine Sandbox und kein Modell. Ein echter Agent ist eine Klasse mit `run(ctx)`, die über
sandbox.py (make_sandbox / ContainerSandbox) startet; die Pfade in `SessionContext` sind Host-Pfade, die
der Agent-Adapter in die Sandbox einhängt (work, home) und beim ghosttree-Arm um den Server unter `aux/gt` ergänzt."""
from __future__ import annotations

import subprocess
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
    `execute(argv, ctx)` ist die Schnittstelle zur echten Verdrahtung: sie startet den Befehl in der Sandbox der Kette und
    liefert (rc, ausgabe). Der Standard läuft ohne Sandbox und ist nur für Probeläufe gedacht."""

    def __init__(self, execute: Optional[Callable] = None, argv=("ctx", "watch", "--once"), timeout=600):
        self.execute, self.argv, self.timeout = execute, list(argv), timeout

    def settle(self, ctx):
        if self.execute:
            rc, out = self.execute(self.argv, ctx)
        else:
            r = subprocess.run(self.argv, cwd=ctx.work, capture_output=True, text=True, timeout=self.timeout)
            rc, out = r.returncode, r.stdout + r.stderr
        if rc != 0:
            raise InfraError(f"{' '.join(self.argv)} endete mit {rc}: {out[-300:]}")
        return {"watch_rc": rc}


def default_background(arm):
    return CtxWatchBackground() if arm.background == "ctx-watch-once" else NullBackground()
