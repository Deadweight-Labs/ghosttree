"""CLI: python -m replay <schritt> --repo <besitzer>/<name>. Schritte: candidates classify f2p layer tasks all."""
import argparse
import sys

from . import common as c


def main(argv=None):
    ap = argparse.ArgumentParser(prog="replay", description=__doc__)
    sub = ap.add_subparsers(dest="step", required=True)
    for name in ("candidates", "classify", "f2p", "layer", "tasks", "all"):
        p = sub.add_parser(name)
        p.add_argument("--repo", required=True, help="<besitzer>/<name>")
        p.add_argument("--since", default=c.SINCE_DEFAULT)
        p.add_argument("--scope", choices=["mainline", "reachable"], default="mainline")
        p.add_argument("--no-refresh", action="store_true", help="Spiegel nicht aktualisieren")
        p.add_argument("--jobs", type=int, default=4, help="Container parallel (höchstens 4)")
        p.add_argument("--only", type=int, nargs="*", help="nur diese PR-Nummern")
        p.add_argument("--limit", type=int, default=0, help="höchstens so viele Aufgaben (Stichprobe)")
    a = ap.parse_args(argv)
    a.jobs = max(1, min(a.jobs, 4))
    steps = ["candidates", "classify", "f2p", "layer", "tasks"] if a.step == "all" else [a.step]
    for s in steps:
        if s == "candidates":
            from . import candidates
            candidates.run(a.repo, a.since, refresh=not a.no_refresh, scope=a.scope)
        else:
            from . import pipeline
            getattr(pipeline, s)(a)
    return 0


if __name__ == "__main__":
    sys.exit(main())
