"""Schritt 2: Klasse I/II/III bestimmen und den Schnittstellenvertrag ziehen (Konzept, Abschnitt 2).

Statische Einordnung aus dem AST (Go): Deklarationen des Merge-Stands, die es auf `base` nicht gab oder deren Signatur
sich geändert hat, geschnitten mit den Bezeichnern der Testdateien des PRs.

  I    keine neue oder geänderte Deklaration wird von den Tests benutzt (äußere Fläche: HTTP, CLI, Dateiformat)
  II   benutzt werden nur exportierte Deklarationen, höchstens MAX_CONTRACT_SIGNATURES
  III  benutzt werden nicht exportierte Deklarationen, Testhelfer aus Nicht-Test-Dateien, mehr Signaturen, keine
       Go-Tests oder nur TypeScript-Tests

Die Zuordnung eines Bezeichners zu einer Deklaration geht über den Namen (kein Typ-Auflösen): ein Treffer zählt, wenn die
Testdatei im selben Verzeichnis liegt oder den Importpfad des Pakets führt. Das überschätzt (gleiche Namen), nie
unterschätzt; die Läufe in `f2p` korrigieren in beide Richtungen (baut ohne Gerüst, ist es Klasse I).
"""
import json
import posixpath
import re
from pathlib import Path

from . import common as c
from . import goscan

HELPER_PATH = re.compile(
    r"(^|/)(testutil|testutils|testhelpers?|testsupport|testing|fixtures?|mocks?|fakes?|stubs?)(/|\.go$)|(^|/)test[^/]*\.go$")
TS_REASON = "ts_zurückgestellt"


def norm(sig):
    return " ".join(sig.split())


def module_map(mirror, sha):
    """[(Verzeichnis der go.mod, Modulpfad)], längstes Verzeichnis zuerst."""
    mods = []
    for p in c.git(mirror, "ls-tree", "-r", "--name-only", sha).splitlines():
        if p == "go.mod" or p.endswith("/go.mod"):
            body = (c.cat_file(mirror, sha, p) or b"").decode(errors="replace")
            m = re.search(r"^module\s+(\S+)", body, re.M)
            if m:
                mods.append((posixpath.dirname(p), m.group(1).strip('"')))
    return sorted(mods, key=lambda x: -len(x[0]))


def import_path(mods, directory):
    for root, mod in mods:
        if root == "" or directory == root or directory.startswith(root + "/"):
            rel = directory[len(root):].lstrip("/") if root else directory
            return mod + ("/" + rel if rel else "")
    return None


def key_of(d):
    return (d["dir"], d.get("recv", ""), d["name"], d["kind"])


def diff_decls(base, merge):
    """Neue und in der Signatur geänderte Deklarationen des Merge-Stands gegenüber base (Mitglieder neuer Typen ausgenommen)."""
    old = {key_of(d): norm(d["sig"]) for d in base}
    new_types = {(d["dir"], d["name"]) for d in merge if d["kind"] == "type" and key_of(d) not in old}
    out = []
    for d in merge:
        k = key_of(d)
        if d["kind"] in ("field", "imethod") and (d["dir"], d.get("recv", "")) in new_types:
            continue
        if k not in old:
            out.append({**d, "change": "neu"})
        elif d["kind"] in ("func", "method", "field", "imethod") and old[k] != norm(d["sig"]):
            out.append({**d, "change": "geändert"})
    return out


def used_decls(changed, uses, mods):
    """Die Deklarationen aus `changed`, die eine Testdatei in `uses` benutzt."""
    imports_of = {u["file"]: set(u["imports"]) for u in uses}
    found = {}
    for u in uses:
        tdir = posixpath.dirname(u["file"])
        local = set(u["local"])
        idents = set(u["idents"])
        for d in changed:
            reach = d["dir"] == tdir or import_path(mods, d["dir"]) in imports_of[u["file"]]
            if not reach or d["name"] not in idents:
                continue
            if d["kind"] in ("func", "type", "var", "const") and d["name"] in local and d["dir"] == tdir:
                continue  # in der Testdatei selbst neu definiert
            found[key_of(d)] = d
    return list(found.values())


def contract_entries(used, changed, imports):
    """Einträge des Vertrags: benutzte Deklarationen, bei benutzten Mitgliedern neuer Typen der Typ selbst."""
    by_key = {key_of(d): d for d in changed}
    chosen = {key_of(d): d for d in used}
    for u in used:
        if u["kind"] == "method":
            t = by_key.get((u["dir"], "", u.get("recv", ""), "type"))
            if t is not None and t["change"] == "neu":
                chosen[key_of(t)] = t
    # Neue Typen, die in den Signaturen vorkommen, gehören zum Vertrag, sonst baut das Gerüst nicht (auch mehrstufig).
    changed_types = [d for d in changed if d["kind"] == "type" and d["change"] == "neu"]
    grew = True
    while grew:
        grew = False
        for t in changed_types:
            if key_of(t) in chosen:
                continue
            word = re.compile(r"(?<![\w.])" + re.escape(t["name"]) + r"\b")
            if any(e["dir"] == t["dir"] and e["kind"] != "type" and word.search(e["sig"]) or
                   e["dir"] == t["dir"] and e["kind"] == "type" and e["name"] != t["name"] and word.search(e["sig"])
                   for e in chosen.values()):
                chosen[key_of(t)] = t
                grew = True
    entries = []
    for d in sorted(chosen.values(), key=lambda x: (x["dir"], x["kind"] != "type", x.get("recv", ""), x["name"])):
        al = {i["alias"]: i["path"] for i in imports.get(d["file"]) or []}
        entries.append({"dir": d["dir"], "pkg": d["pkg"], "kind": d["kind"], "recv": d.get("recv", ""),
                        "name": d["name"], "sig": d["sig"], "imports": al, "change": d["change"],
                        "exported": d["exported"]})
    return entries


def render_contract(entries, mods):
    """Der Vertrag als Markdown: Paket, Signaturen, keine Rümpfe."""
    lines = ["# Schnittstellenvertrag", "",
             "Diese Bezeichner rufen die Tests der Aufgabe auf. Die Signaturen sind verbindlich, die Rümpfe nicht Teil des Vertrags.", ""]
    for dirpath in sorted({e["dir"] for e in entries}):
        pkg = next(e["pkg"] for e in entries if e["dir"] == dirpath)
        lines += [f"## Paket `{pkg}` (`{import_path(mods, dirpath) or dirpath}`)", "", "```go"]
        for e in (x for x in entries if x["dir"] == dirpath):
            sig = e["sig"]
            if e["kind"] == "field":
                sig = f"// Feld in {e['recv']}: {e['name']} {sig}"
            elif e["kind"] == "imethod":
                sig = f"// Methode der Schnittstelle {e['recv']}: {e['name']}{sig.removeprefix('func')}"
            lines.append(sig)
        lines += ["```", ""]
    return "\n".join(lines)


def hidden_files(mirror, cand):
    """Testdateien des PRs, die es im Merge-Stand gibt, nach Art getrennt."""
    present = set(c.git(mirror, "ls-tree", "-r", "--name-only", cand["merge_sha"]).splitlines())
    hidden = [p for p in cand["test_files"] if p in present]
    go = [p for p in hidden if p.endswith(".go")]
    return {
        "all": hidden,
        "go_test": [p for p in go if p.endswith("_test.go")],
        "go": go,
        "ts_test": [p for p in hidden if c.lang_of(p) == "ts" and c.is_test_code(p)],
        "other": [p for p in hidden if not p.endswith(".go") and not (c.lang_of(p) == "ts" and c.is_test_code(p))],
        "tree": present,
    }


def classify_candidate(mirror, cand, work, allow_unexported=False, allow_ts=False):
    """Gibt (Ergebnis, Vertrag-Einträge) zurück. `work` ist ein leeres Verzeichnis für die Baumausschnitte.

    Mit `allow_unexported` darf der Vertrag auch neue oder geänderte nicht exportierte Bezeichner enthalten, wenn die Tests im
    selben Paket liegen (Testdatei im Verzeichnis der Deklaration, nicht im externen `_test`-Paket). Mit `allow_ts` werden
    Kandidaten ohne Go-Tests, aber mit vitest-Tests, über `tsclass` eingeordnet (statt Klasse III `ts_zurückgestellt`)."""
    base, merge = cand["base_sha"], cand["merge_sha"]
    h = hidden_files(mirror, cand)
    res = {"repo": cand["repo"], "pr": cand["pr"], "hidden_files": h["all"], "hidden_go": h["go"],
           "hidden_ts": h["ts_test"], "reasons": [], "used": []}
    entries = []
    if not h["go_test"] and not [p for p in h["go"] if p.startswith("features/")]:
        if allow_ts and h["ts_test"]:
            from . import tsclass
            return tsclass.classify(mirror, cand, work, h)
        res["class"] = "III"
        res["reasons"].append(TS_REASON if h["ts_test"] else "keine_go_tests")
        return res, entries
    if h["ts_test"]:
        res["scope"] = "go_only"  # TS-Tests werden nicht gewertet (zurückgestellt), die Go-Tests entscheiden
    go_changed = [p for p in cand["paths"] if p.endswith(".go") and not c.is_generated(p)]
    dirs = sorted({posixpath.dirname(p) for p in go_changed})
    mods = module_map(mirror, merge)
    work = Path(work)
    if dirs:
        specs = [f"{d}/*.go" if d else "*.go" for d in dirs]
        goscan.export_tree(mirror, base, work / "base", specs)
        goscan.export_tree(mirror, merge, work / "merge", specs)
    goscan.export_tree(mirror, merge, work / "tests", h["go"])
    sb = goscan.decls(work / "base", dirs)
    sm = goscan.decls(work / "merge", dirs)
    changed = diff_decls(sb["decls"], sm["decls"])
    uses = goscan.uses(work / "tests", h["go"])
    used = used_decls(changed, uses, mods)
    res["changed_total"] = len(changed)
    res["used"] = [{"dir": d["dir"], "kind": d["kind"], "recv": d.get("recv", ""), "name": d["name"],
                    "exported": d["exported"], "change": d["change"]} for d in used]
    if not used:
        res["class"] = "I"
        return res, entries
    helper = [d for d in used if HELPER_PATH.search(d["file"])]
    unexported = [d for d in used if not d["exported"]]
    if helper:
        res["reasons"].append("testhelfer_in_nicht_test_datei")
    if unexported:
        in_pkg = {posixpath.dirname(u["file"]) for u in uses if not u["external"]}
        if allow_unexported and all(d["dir"] in in_pkg for d in unexported):
            res["unexported_in_contract"] = len(unexported)
        else:
            res["reasons"].append("nicht_exportierte_bezeichner")
    entries = contract_entries(used, changed, sm["imports"])
    res["signatures"] = len(entries)
    if len(entries) > c.MAX_CONTRACT_SIGNATURES:
        res["reasons"].append("vertrag_zu_gross")
    if res["reasons"]:
        res["class"] = "III"
        return res, []
    res["class"] = "II"
    res["contract_md"] = render_contract(entries, mods)
    return res, entries


def write_contract(slug, pr, md, entries, variant):
    d = c.contract_dir(slug, variant)
    d.mkdir(parents=True, exist_ok=True)
    (d / f"pr{pr}.md").write_text(md)
    (d / f"pr{pr}.json").write_text(json.dumps(entries, indent=1, ensure_ascii=False))
    return c.sha256_text(md)
