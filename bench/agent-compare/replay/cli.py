"""Trockenlauf des Replay-Runners mit Schein-Agent (kein Modell, kein Netz).

  python -m replay.cli dry --tasks tasks.jsonl --mirror <spiegel.git> --out <verzeichnis> --arms vanilla,md --reps 2 [--repo R]

Der echte Agent (B4) wird nicht hier verdrahtet: ein Aufrufer baut ChainRunner/Campaign mit seinem Agent über sandbox.py."""
import argparse
import json
import sys
from pathlib import Path

from .campaign import Campaign, ChainKey
from .interfaces import NullBackground
from .mocks import MockAgent, MockGrader
from .rategate import RateGate
from .runner import ChainRunner
from .schema import load_tasks


def main(argv=None):
    ap = argparse.ArgumentParser(prog="replay.cli")
    sub = ap.add_subparsers(dest="cmd", required=True)
    d = sub.add_parser("dry", help="Trockenlauf mit Schein-Agent und Schein-Bewerter")
    d.add_argument("--tasks", required=True)
    d.add_argument("--mirror", required=True)
    d.add_argument("--out", required=True)
    d.add_argument("--repo")
    d.add_argument("--arms", default="vanilla,native,md,ghosttree")
    d.add_argument("--reps", type=int, default=1)
    d.add_argument("--block", type=int, default=5)
    d.add_argument("--max-par", type=int, default=1)
    d.add_argument("--per-minute", type=int)
    a = ap.parse_args(argv)
    tasks = load_tasks(a.tasks, a.repo)
    repo = tasks[0].repo
    gate = RateGate(per_minute=a.per_minute)
    keys = [ChainKey(repo, arm, r) for r in range(1, a.reps + 1) for arm in a.arms.split(",")]
    camp = Campaign(lambda k: ChainRunner(tasks, a.mirror, Path(a.out), k.arm, k.rep, MockAgent(), MockGrader(), gate=gate,
                                         background=NullBackground()),
                    keys, {repo: len(tasks)}, a.block, a.max_par)
    print(json.dumps(camp.run(), indent=2, ensure_ascii=False))


if __name__ == "__main__":
    sys.exit(main())
