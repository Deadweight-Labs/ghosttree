"""CLI: python -m replay <schritt> --repo <besitzer>/<name>.

Schritte der Pipeline: candidates classify f2p layer tasks (all = diese fünf). Danach, je für sich: hidden (verdeckte Tests je Aufgabe),
prompts (entschärfte Aufgabentexte) und calibrate (Kalibrierlauf des Bewerters); `tasks` danach noch einmal nimmt Texte und Hashes auf."""
import argparse
import os
import sys

from . import common as c


def main(argv=None):
    ap = argparse.ArgumentParser(prog="replay", description=__doc__)
    sub = ap.add_subparsers(dest="step", required=True)
    for name in ("candidates", "classify", "f2p", "layer", "tasks", "all", "hidden", "prompts", "calibrate"):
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
        p.add_argument("--tmp-in-work", action="store_true",
                       help="hidden (Go): TMPDIR der Tests liegt im Arbeitsbaum statt im 2-GB-tmpfs des Containers (große Suiten, sonst 'disk is full')")
        p.add_argument("--redo", action="store_true", help="calibrate: auch Aufgaben wiederholen, die schon eine Zeile haben")
        p.add_argument("--model", help="prompts: Modell der Entschärfung (Standard claude-sonnet-5-5)")
        p.add_argument("--proxy-url", help="prompts: Adresse des Bench-Proxys (Standard http://127.0.0.1:18320/v1/messages)")
    a = ap.parse_args(argv)
    a.jobs = max(1, min(a.jobs, 4))
    if a.step in ("hidden", "calibrate", "f2p"):
        os.nice(10)  # die Container laufen mit niedriger Last (README)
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
