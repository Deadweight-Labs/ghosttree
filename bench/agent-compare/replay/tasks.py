"""CLI: python -m replay <schritt> --repo <besitzer>/<name>. Schritte: candidates classify f2p layer tasks all."""
import argparse
import sys

from . import common as c


def main(argv=None):
    ap = argparse.ArgumentParser(prog="replay", description=__doc__)
    sub = ap.add_subparsers(dest="step", required=True)
    for name in ("candidates", "classify", "f2p", "layer", "tasks", "all"):
        p = sub.add_parser(name)
        p.add_argument("--repo", required=True, help="<besitzer>/<name>[@linie], die Linie trennt die Ausgaben")
        p.add_argument("--since", default=c.SINCE_DEFAULT)
        p.add_argument("--scope", choices=["mainline", "reachable"], default="mainline")
        p.add_argument("--branch", help="Zielbranch der PRs (Standard: Standardbranch des Spiegels)")
        p.add_argument("--ref", help="Tag, Branch oder SHA (mehrere durch Komma) der Alt-Linie; @prs: die Merge-Commits der PRs im Zeitraum")
        p.add_argument("--until", help="nur PRs bis zu diesem Datum (JJJJ-MM-TT)")
        p.add_argument("--layer-rule", default="dir", help="Schichtregel: dir (Standard), file oder recent:N")
        p.add_argument("--no-refresh", action="store_true", help="Spiegel nicht aktualisieren")
        p.add_argument("--jobs", type=int, default=4, help="Container parallel (höchstens 4)")
        p.add_argument("--allow-unexported", action="store_true",
                       help="Klasse II darf neue nicht exportierte Bezeichner im Vertrag haben (Tests im selben Paket)")
        p.add_argument("--allow-module-bump", action="store_true",
                       help="go.mod/go.sum-Änderung des PRs gehört zum Gerüst (statt Klasse III)")
        p.add_argument("--ts", action="store_true",
                       help="TypeScript-Tests (vitest) werden gewertet: Klasse und Vertrag aus dem Deklarationsdiff, Läufe im Node-Container; "
                            "die Variante heißt dann strict-ts, relaxed-ts, ...")
        p.add_argument("--sibling", action="append", metavar="VERZEICHNIS=<besitzer>/<name>",
                       help="Nachbarrepo für `replace ../verzeichnis` in go.mod: der passende frühere Stand liegt dann im Container "
                            "an diesem Pfad (Spiegel muss vorhanden sein; mehrfach angebbar)")
        p.add_argument("--sample", type=int, default=0, help="f2p nur für so viele zufällige Kandidaten, Bericht rechnet hoch")
        p.add_argument("--seed", type=int, default=1)
        p.add_argument("--only", type=int, nargs="*", help="nur diese PR-Nummern")
        p.add_argument("--limit", type=int, default=0, help="höchstens so viele Aufgaben (Stichprobe)")
    a = ap.parse_args(argv)
    a.jobs = max(1, min(a.jobs, 4))
    steps = ["candidates", "classify", "f2p", "layer", "tasks"] if a.step == "all" else [a.step]
    for s in steps:
        if s == "candidates":
            from . import candidates
            candidates.run(a.repo, a.since, refresh=not a.no_refresh, scope=a.scope, branch=a.branch, ref=a.ref, until=a.until)
        else:
            from . import pipeline
            getattr(pipeline, s)(a)
    return 0


if __name__ == "__main__":
    sys.exit(main())
