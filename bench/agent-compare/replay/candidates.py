"""Schritt 1: Kandidaten ziehen.

Quelle sind die gemergten PRs laut `gh` (eingeloggt) und ein nackter Spiegel des Repos. `base_sha` ist der erste
Elternteil des Merge- oder Squash-Commits auf dem Zielbranch, `merge_sha` der Commit selbst; der Diff der Aufgabe ist
immer `git diff base_sha merge_sha`.

Auswahlregel (feststehend, im README wiederholt). Ein PR ist Kandidat, wenn
  1. er ab `--since` (Standard 2026-07-01), bei `--until` auch nur bis dahin, gemergt wurde,
  2. er in den Zielbranch ging (`--branch`, sonst der Standardbranch des Spiegels), sein Merge-Commit auf dessen
     Erster-Elternteil-Linie liegt (`--scope reachable` lockert das auf „vom Zielbranch erreichbar“) und kein anderer PR
     denselben Commit hat (sonst ist `base_sha` nicht der Stand vor genau diesem PR); mit `--ref` (Alt-Linie) zählen alle
     PRs, deren Merge-Commit ein Vorfahr des Refs ist,
  3. die Dateizahl des Diffs mit der von GitHub gemeldeten übereinstimmt (sonst Rebase-Merge: der Diff des letzten
     Commits wäre nicht der PR),
  4. der Diff mindestens eine Testdatei enthält (Go `_test.go`, JS/TS `*.test.*`/`*.spec.*`),
  5. die geänderten Zeilen in Nicht-Test-Dateien (ohne erzeugte Dateien und Sperrdateien) zwischen
     MIN_NONTEST_LINES und MAX_NONTEST_LINES liegen und
  6. der Diff zwischen MIN_FILES und MAX_FILES Dateien berührt.
"""
import json
import subprocess
from pathlib import Path

from . import common as c


def fetch_prs(slug, since, until=None, runner=subprocess.run):
    """Gemergte PRs ab `since` (Datum) über `gh pr list`. Titel und Texte bleiben privat."""
    window = f"{since}..{until}" if until else f">={since}"
    cmd = ["gh", "pr", "list", "-R", c.base_slug(slug), "--state", "merged", "--limit", "5000", "-S", f"merged:{window}",
           "--json", "number,title,body,mergedAt,baseRefName,headRefName,mergeCommit,changedFiles,url"]
    r = runner(cmd, capture_output=True, text=True)
    if r.returncode != 0:
        raise SystemExit(f"gh pr list gescheitert: {(r.stderr or '').strip()[:300]}")
    return json.loads(r.stdout)


def ensure_mirror(slug, runner=subprocess.run):
    """Nackter Spiegel unter mirrors/. Neu angelegt oder aktualisiert (der einzige Schritt mit Netz außer gh)."""
    path = c.mirror_path(slug)
    if path.exists():
        r = runner(["git", "-C", str(path), "remote", "update", "--prune"], capture_output=True, text=True)
    else:
        path.parent.mkdir(parents=True, exist_ok=True)
        r = runner(["git", "clone", "--mirror", f"https://github.com/{c.base_slug(slug)}.git", str(path)],
                   capture_output=True, text=True)
    if r.returncode != 0:
        raise SystemExit(f"Spiegel gescheitert: {(r.stderr or '').strip()[:300]}")
    return path


def default_branch(mirror):
    ref = c.git(mirror, "symbolic-ref", "HEAD").strip()
    return ref.removeprefix("refs/heads/")


PROMOTION_HEADS = {"dev", "develop", "development"}
PROMOTION_BASES = {"main", "master"}


def history_index(mirror, tips):
    """(Position in der Historie ab `tips`, Menge der Commits auf der Erster-Elternteil-Linie). `tips` ist ein Ref, eine SHA
    oder eine Liste davon (die Historie ist dann die Vereinigung)."""
    tips = [tips] if isinstance(tips, str) else list(tips)
    allc = c.git(mirror, "rev-list", "--topo-order", "--reverse", *tips).split()
    first = set(c.git(mirror, "rev-list", "--first-parent", *tips).split())
    return {s: i for i, s in enumerate(allc)}, first


def merge_shas(prs, since, until=None):
    """Merge-Commits der PRs im Zeitraum (jeder ist selbst eine Spitze der Alt-Linie)."""
    return sorted({(p.get("mergeCommit") or {}).get("oid") for p in prs
                   if (p.get("mergeCommit") or {}).get("oid") and (p.get("mergedAt") or "")[:10] >= since
                   and not (until and (p.get("mergedAt") or "")[:10] > until)})


def fetch_missing(mirror, shas, runner=subprocess.run):
    """Holt Commits, die ein Spiegel nicht hat (die Historie vor einer Umstellung ist von keinem Branch mehr erreichbar, GitHub
    liefert sie aber auf Anfrage nach SHA). Gibt die Zahl der geholten Commits zurück."""
    have = set(c.git(mirror, "cat-file", "--batch-check=%(objectname) %(objecttype)", check=False, input="\n".join(shas) + "\n")
               .replace(" commit", "").split())
    got = 0
    for sha in shas:
        if sha in have:
            continue
        r = runner(["git", "-C", str(mirror), "fetch", "-q", "origin", sha], capture_output=True, text=True)
        got += r.returncode == 0
    return got


def patch_id(mirror, base, merge):
    """Stabile Patch-ID des Diffs base..merge; zwei PRs mit gleichem Diff sind dieselbe Änderung auf zwei Linien."""
    diff = c.git(mirror, "diff", "--no-renames", base, merge)
    out = subprocess.run(["git", "patch-id", "--stable"], input=diff, capture_output=True, text=True).stdout.split()
    return out[0] if out else None


def size_of(files):
    """(Zeilen in Nicht-Test-Dateien, Zeilen in Testdateien, Nicht-Test-Pfade, Testpfade)."""
    nontest_lines = test_lines = 0
    nontest, tests = [], []
    for path, a, d in files:
        if c.is_test_path(path):
            tests.append(path)
            test_lines += a + d
        else:
            nontest.append(path)
            if not c.is_generated(path):
                nontest_lines += a + d
    return nontest_lines, test_lines, nontest, tests


def build_candidates(prs, mirror, since, slug="", scope="mainline", branch=None, ref=None, until=None):
    """Wendet die Auswahlregel an. Gibt (Kandidaten, abgelehnte [{pr, grund}]) zurück.

    scope "mainline" (Standard): Ziel ist der Standardbranch und der Merge liegt auf seiner Erster-Elternteil-Linie.
    scope "reachable": jeder PR, dessen Merge-Commit vom Standardbranch erreichbar ist (auch gestapelte PRs, die in
    einen Integrationsbranch gingen); `base_sha` bleibt der erste Elternteil, aber die Kette ist dann nicht linear."""
    branch = branch or default_branch(mirror)
    # Mit `ref` (Tag, Branch oder SHA) zählen alle PRs, deren Merge-SHA ein Vorfahr des Refs ist; die Reihenfolge ist die
    # topologische der Historie. Der Zielbranch laut GitHub zählt nicht (die Alt-Linie hat keinen Branch mehr). Die
    # Erster-Elternteil-Linie reicht dafür nicht: dort liegen nur die großen Integrations-Merges, nicht die PRs.
    index, first = history_index(mirror, ref if ref else f"refs/heads/{branch}")
    if ref:
        scope = "ref"
    seen_patch = {}
    by_merge = {}
    for p in prs:
        sha = (p.get("mergeCommit") or {}).get("oid")
        if sha:
            by_merge.setdefault(sha, []).append(p["number"])
    cands, rejected = [], []

    def reject(p, why, **extra):
        rejected.append({"repo": slug, "pr": p["number"], "grund": why, **extra})

    for p in sorted(prs, key=lambda x: (index.get((x.get("mergeCommit") or {}).get("oid"), 1 << 60), x["number"])):
        merged = p.get("mergedAt") or ""
        sha = (p.get("mergeCommit") or {}).get("oid")
        if merged[:10] < since or (until and merged[:10] > until):
            reject(p, "ausserhalb_zeitraum")
        elif p.get("headRefName") in PROMOTION_HEADS and p.get("baseRefName") in PROMOTION_BASES:
            reject(p, "freigabe_promotion")  # sammelt nur, was als eigene PRs schon im Entwicklungszweig lag
        elif scope == "mainline" and p.get("baseRefName") != branch:
            reject(p, "anderer_zielbranch", ziel=p.get("baseRefName"))
        elif not sha or sha not in index:
            reject(p, "nicht_im_standardbranch")
        elif scope == "mainline" and sha not in first:
            reject(p, "nicht_auf_erster_elternlinie")
        elif len(by_merge[sha]) > 1:
            reject(p, "merge_commit_geteilt", andere=[n for n in by_merge[sha] if n != p["number"]])
        else:
            ps = c.parents(mirror, sha)
            if not ps:
                reject(p, "kein_elternteil")
                continue
            base = ps[0]
            files = c.changed_files(mirror, base, sha)
            want = p.get("changedFiles") or 0
            if abs(len(files) - want) > max(2, want // 5):
                reject(p, "diff_weicht_ab", git_dateien=len(files), github_dateien=want)
                continue
            lines, tlines, nontest, tests = size_of(files)
            code_tests = [t for t in tests if c.is_test_code(t)]
            if not code_tests:
                reject(p, "keine_testdatei")
            elif not (c.MIN_NONTEST_LINES <= lines <= c.MAX_NONTEST_LINES):
                reject(p, "groesse_zeilen", zeilen=lines)
            elif not (c.MIN_FILES <= len(files) <= c.MAX_FILES):
                reject(p, "groesse_dateien", dateien=len(files))
            elif (pid := patch_id(mirror, base, sha)) in seen_patch:
                reject(p, "diff_dublette", andere=[seen_patch[pid]])
            else:
                seen_patch[pid] = p["number"]
                cands.append({
                    "repo": slug, "pr": p["number"], "merge_sha": sha, "base_sha": base, "merged_at": merged,
                    "position": index[sha], "paths": sorted(nontest), "test_files": sorted(tests),
                    "size": {"nontest_lines": lines, "test_lines": tlines, "files": len(files)},
                    "title": p.get("title", ""), "url": p.get("url", ""),
                })
    cands.sort(key=lambda x: x["position"])
    return cands, rejected


def run(slug, since=c.SINCE_DEFAULT, refresh=True, scope="mainline", branch=None, ref=None, until=None):
    out = c.repo_dir(slug)
    out.mkdir(parents=True, exist_ok=True)
    mirror = ensure_mirror(slug) if refresh or not c.mirror_path(slug).exists() else c.mirror_path(slug)
    prs = fetch_prs(slug, since, until)
    if ref:
        shas = merge_shas(prs, since, until)
        if refresh:
            fetch_missing(mirror, shas)
        # `@prs`: die Merge-Commits der PRs im Zeitraum sind selbst die Spitzen (Historie ohne Branch, zum Beispiel vor einer
        # Umstellung); sonst eine oder mehrere durch Komma getrennte Refs.
        ref = [s for s in shas if c.git(mirror, "cat-file", "-t", s, check=False).strip() == "commit"] if ref == "@prs" \
            else ref.split(",")
    # Der Text der PRs (Beschreibung) ist Rohstoff für den späteren Schritt „Aufgabentext entschärfen“; er bleibt privat.
    texts = out / "texts"
    texts.mkdir(exist_ok=True)
    for p in prs:
        (texts / f"{p['number']}.json").write_text(json.dumps({"title": p.get("title", ""), "body": p.get("body", "")},
                                                              ensure_ascii=False, indent=1))
    cands, rejected = build_candidates(prs, mirror, since, slug, scope, branch, ref, until)
    c.write_jsonl(out / "candidates.jsonl", cands)
    c.write_jsonl(out / "rejected.jsonl", rejected)
    reasons = {}
    for r in rejected:
        reasons[r["grund"]] = reasons.get(r["grund"], 0) + 1
    c.log(f"{slug}: {len(prs)} PRs ab {since}, {len(cands)} Kandidaten; abgelehnt: {reasons}")
    return cands
