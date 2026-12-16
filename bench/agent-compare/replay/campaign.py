"""Kleiner Kampagnenplaner: verschränkt die Ketten (Arm x Wiederholung x Repo) blockweise.

Eine Kette ist strikt sequenziell, also verschränkt der Planer Blöcke von je `block_size` Aufgaben: Runde 1 fährt Block 1 aller Ketten,
Runde 2 Block 2 aller Ketten usw. Die Reihenfolge der Ketten rotiert je Runde (wie die Rotation je Wiederholung in run_campaign.py),
damit kein Arm systematisch zuerst oder zuletzt an die Reihe kommt (Tageszeit, Last des Modellzugangs). Innerhalb einer
Runde sind die Ketten unabhängig und dürfen parallel laufen (`max_par`). Das Rate-Gate sitzt im Runner (vor jeder Sitzung).
Eine Kette mit status infra_blocked setzt aus und wird im Bericht ausgewiesen; sie zählt nie als gescheitert."""
from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass


@dataclass(frozen=True)
class ChainKey:
    repo: str
    arm: str
    rep: int


@dataclass(frozen=True)
class WorkUnit:
    round: int
    key: ChainKey
    start: int
    stop: int


def plan_rounds(keys, totals, block_size):
    """Runden von Arbeitseinheiten. totals: {repo: Anzahl Aufgaben}. Die Schlüsselreihenfolge rotiert je Runde."""
    if block_size < 1:
        raise ValueError("block_size muss mindestens 1 sein")
    keys = list(keys)
    n_rounds = max((-(-totals[k.repo] // block_size) for k in keys), default=0)
    rounds = []
    for r in range(n_rounds):
        shift = r % len(keys) if keys else 0
        order = keys[shift:] + keys[:shift]
        units = [WorkUnit(r, k, r * block_size, min((r + 1) * block_size, totals[k.repo]))
                 for k in order if r * block_size < totals[k.repo]]
        rounds.append(units)
    return rounds


class Campaign:
    def __init__(self, make_runner, keys, totals, block_size=5, max_par=1):
        """make_runner(ChainKey) -> ChainRunner; wird je Kette einmal aufgerufen."""
        self.make_runner, self.keys, self.totals = make_runner, list(keys), dict(totals)
        self.block_size, self.max_par = block_size, max_par
        self.runners = {}
        self.log = []  # (Runde, ChainKey, Index nach dem Lauf, Status), in Reihenfolge des Abschlusses

    def run(self):
        blocked = set()
        for units in plan_rounds(self.keys, self.totals, self.block_size):
            todo = [u for u in units if u.key not in blocked]
            for u in todo:
                self.runners.setdefault(u.key, self.make_runner(u.key))
            if self.max_par > 1 and len(todo) > 1:
                with ThreadPoolExecutor(self.max_par) as ex:
                    results = list(ex.map(self._run_unit, todo))
            else:
                results = [self._run_unit(u) for u in todo]
            for u, st in zip(todo, results):
                self.log.append((u.round, u.key, st["position"], st["status"]))
                if st["status"] == "infra_blocked":
                    blocked.add(u.key)
        return self.report()

    def _run_unit(self, unit):
        return self.runners[unit.key].run(stop_at=unit.stop)

    def report(self):
        chains = {}
        for key, runner in self.runners.items():
            st = runner.state
            chains[f"{key.repo}/{key.arm}-{key.rep}"] = {
                "position": st["position"], "status": st["status"], "counts": dict(st["counts"]),
                "infra_runs": len(st["infra_runs"]), "aborted_runs": len(st["aborted_runs"])}
        return {"chains": chains, "blocked": sorted(f"{k.repo}/{k.arm}-{k.rep}" for k, r in self.runners.items()
                                                    if r.state["status"] == "infra_blocked")}
