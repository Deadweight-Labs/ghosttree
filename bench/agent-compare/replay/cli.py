"""Trockenlauf des Replay-Runners mit Schein-Agent (kein Modell, kein Netz).

  python -m replay.cli dry --tasks tasks.jsonl --mirror <spiegel.git> --out <verzeichnis> --arms vanilla,md --reps 2 [--repo R]

  python -m replay.cli exercise --dest <verzeichnis>
  python -m replay.cli real --tasks T --mirror M --out O --ctx-bin <verzeichnis mit ctx> [--build-ctx] [--arms ...] [--grader exercise]

`real` fährt die Ketten mit dem echten Agenten in der Container-Sandbox (replay/real.py); es braucht Docker, das Image
(image/build.sh) und den Schlüssel des Modell-Proxys (ANTHROPIC_API_KEY oder BENCH_UPSTREAM_KEY_ENV)."""
import argparse
import json
import sys
from pathlib import Path

from . import cli_report
from .campaign import Campaign, ChainKey
from .exercise import make_exercise
from .interfaces import NullBackground
from .mocks import MockAgent, MockGrader
from .rategate import RateGate
from .runner import ChainRunner
from .schema import load_tasks


def _price(text):
    parts = [float(x) for x in text.split(",")]
    if len(parts) != 4:
        raise argparse.ArgumentTypeError("--price: vier Zahlen, USD je Million Token: Eingabe,Ausgabe,Cache lesen,Cache schreiben")
    return tuple(parts)


def run_real(a):
    from . import real
    from .arms import get_arm
    out = Path(a.out).resolve()
    repo_root = Path(__file__).resolve().parents[3]
    ctx_dir = Path(a.ctx_bin).resolve()
    if a.build_ctx:
        real.build_ctx(repo_root, ctx_dir)
    cfg = real.RealConfig(ctx_bin=ctx_dir, model=a.model, image=a.image, price=a.price, max_turns=a.max_turns,
                          session_timeout=a.session_timeout, steps=tuple(s for s in a.steps.split(",") if s))
    tasks = load_tasks(a.tasks, a.repo)
    repo = tasks[0].repo
    scratch = out / "scratch"
    scratch.mkdir(parents=True, exist_ok=True)
    if a.grader == "exercise":
        from .exercise import ExerciseGrader
        grader = ExerciseGrader(a.mirror, scratch, cfg)
    elif a.grader == "repo":
        from .repograder import RepoGrader
        grader = RepoGrader(mirror=a.mirror, hidden_root=a.hidden, cfg=cfg)
    else:
        raise SystemExit(f"--grader {a.grader!r}: unbekannt (exercise oder repo)")
    gate = RateGate(per_minute=a.per_minute)

    def make(k):
        arm = get_arm(k.arm)
        agent, background = real.make_agent_and_background(cfg, arm)
        return ChainRunner(tasks, a.mirror, out, arm, k.rep, agent, grader, background=background, gate=gate,
                           git=real.make_git(cfg, scratch))

    keys = [ChainKey(repo, arm, r) for r in range(1, a.reps + 1) for arm in a.arms.split(",")]
    camp = Campaign(make, keys, {repo: len(tasks)}, a.block, a.max_par)
    try:
        report = camp.run()
    finally:
        for runner in camp.runners.values():
            runner.agent.close_all()
    print(json.dumps(report, indent=2, ensure_ascii=False))
    return 0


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
    e = sub.add_parser("exercise", help="Übungsrepo mit drei PRs, Spiegel und tasks.jsonl erzeugen")
    e.add_argument("--dest", required=True)
    r = sub.add_parser("real", help="Ketten mit dem echten Agenten in der Container-Sandbox")
    r.add_argument("--tasks", required=True)
    r.add_argument("--mirror", required=True)
    r.add_argument("--out", required=True)
    r.add_argument("--repo")
    r.add_argument("--arms", default="vanilla,native,md,ghosttree,ghosttree+native,orakel")
    r.add_argument("--reps", type=int, default=1)
    r.add_argument("--block", type=int, default=5)
    r.add_argument("--max-par", type=int, default=1)
    r.add_argument("--per-minute", type=int)
    r.add_argument("--ctx-bin", required=True, help="Verzeichnis mit der Linux-Binärdatei ctx")
    r.add_argument("--build-ctx", action="store_true", help="ctx aus diesem Checkout bauen (go build ./cmd/ctx)")
    r.add_argument("--model", default="claude-haiku-5-5")
    r.add_argument("--image")
    r.add_argument("--price", type=_price, help="Eingabe,Ausgabe,Cache lesen,Cache schreiben (USD je Million Token)")
    r.add_argument("--max-turns", type=int, default=80)
    r.add_argument("--session-timeout", type=int, default=1800)
    r.add_argument("--steps", default="watch,distill,garden", help="Hintergrundarbeit des ghosttree-Arms")
    r.add_argument("--grader", default="exercise", choices=("exercise", "repo"),
                   help="exercise: Übungsrepo; repo: echter Bewerter mit verdeckten Tests (replay/repograder.py), die Aufgaben aus tasks.jsonl")
    r.add_argument("--hidden", help="--grader repo: Ordner mit pr<N>/manifest.json (Standard: <Repo>/hidden/<Variante> unter $BENCH_PRIVATE)")
    cli_report.add_parsers(sub)
    a = ap.parse_args(argv)
    if a.cmd in ("manip", "report"):
        return cli_report.run(a)
    if a.cmd == "exercise":
        mirror, tasks = make_exercise(a.dest)
        print(json.dumps({"mirror": str(mirror), "tasks": str(tasks)}))
        return 0
    if a.cmd == "real":
        return run_real(a)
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
