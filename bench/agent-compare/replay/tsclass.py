"""TypeScript im Replay: Klasse und Vertrag aus dem Deklarationsdiff (Gegenstück zu classify.py für Go).

`tsscan/tsscan.mjs` liest mit dem TypeScript-Compiler (ohne Typauflösung) die exportierten Deklarationen der geänderten
Quelldateien auf `base` und `merge` und die Importe der Testdateien des PRs. Neu oder in der Signatur geändert ist, was nur auf
`merge` so steht; geschnitten mit den Importen der Tests ergibt das die benutzten Deklarationen:

  I    kein neuer oder geänderter Wert-Export wird von den Tests benutzt
  II   benutzt werden nur Wert-Exporte (Funktion, Klasse, Konstante, Enum), höchstens MAX_CONTRACT_SIGNATURES
  III  Testhelfer in Nicht-Test-Dateien, zu großer Vertrag, kein vitest im Projekt, nur Ende-zu-Ende-Tests

Typen (Schnittstellen, Typaliase) gelten nur als Vertragsteil, wenn die Signatur eines Eintrags sie nennt: zur Laufzeit sind sie
gelöscht, die Tests merken ihr Fehlen nicht. Wie bei Go gilt die Zuordnung über Namen: überschätzt, unterschätzt nie.
"""
import json
import os
import posixpath
import re
import subprocess
from pathlib import Path

from . import common as c

SRC = Path(__file__).resolve().parent / "tsscan" / "tsscan.mjs"
TS_VERSION = "5.6.3"
EXTS = (".ts", ".tsx", ".js", ".jsx", ".mjs")
TS_HELPER = re.compile(r"(^|/)(testutils?|test-utils?|test-helpers?|test-setup|testing|__mocks__|mocks?|fixtures?|fakes?|stubs?)(/|\.[tj]sx?$)"
                       r"|(^|/)test[-_][^/]*\.[tj]sx?$")
E2E_PATH = re.compile(r"(^|/)(e2e|playwright)(/|\.)")


def typescript_module():
    """Pfad des TypeScript-Compilers für `tsscan`; liegt im privaten Ordner und wird beim ersten Gebrauch installiert (Netz)."""
    d = c.private_root() / "tsscan-node"
    mod = d / "node_modules" / "typescript"
    if not mod.exists():
        d.mkdir(parents=True, exist_ok=True)
        r = subprocess.run(["npm", "install", "--no-audit", "--no-fund", "--prefix", str(d), f"typescript@{TS_VERSION}"],
                           capture_output=True, text=True)
        if r.returncode != 0:
            raise RuntimeError(f"typescript lässt sich nicht installieren: {r.stderr[-300:]}")
    return mod


def _run(mode, root, files):
    r = subprocess.run(["node", str(SRC), str(typescript_module()), mode, str(root), *files], capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError(f"tsscan {mode} gescheitert: {r.stderr[-500:]}")
    return json.loads(r.stdout)


def decls(root, files):
    return _run("decls", root, files)["decls"] if files else []


def uses(root, files):
    return _run("uses", root, files) if files else []


def project_root(tree, path):
    """Nächstes Verzeichnis oberhalb von `path` mit package.json ("" heißt Wurzel); None, wenn es keines gibt."""
    d = posixpath.dirname(path)
    while True:
        if (d + "/package.json" if d else "package.json") in tree:
            return d
        if not d:
            return None
        d = posixpath.dirname(d)


def aliases(mirror, sha, root):
    """{Präfix: Zielverzeichnis} aus compilerOptions.paths der tsconfig.json des Projekts (Kommentare erlaubt)."""
    raw = (c.cat_file(mirror, sha, posixpath.join(root, "tsconfig.json")) or b"").decode(errors="replace")
    raw = re.sub(r"^\s*//.*$|/\*.*?\*/", "", raw, flags=re.S | re.M)
    out = {}
    try:
        opts = json.loads(re.sub(r",(\s*[}\]])", r"\1", raw)).get("compilerOptions", {})
    except ValueError:
        return out
    base = opts.get("baseUrl", ".")
    for pat, targets in (opts.get("paths") or {}).items():
        if pat.endswith("/*") and targets and targets[0].endswith("/*"):
            out[pat[:-1]] = posixpath.normpath(posixpath.join(root, base, targets[0][:-1]))
    return out


def resolve(spec, from_file, tree, alias):
    """Datei im Baum, auf die `spec` zeigt; None bei Paketen aus node_modules."""
    cands = []
    if spec.startswith("."):
        cands.append(posixpath.normpath(posixpath.join(posixpath.dirname(from_file), spec)))
    else:
        for pre, target in alias.items():
            if spec.startswith(pre):
                cands.append(posixpath.normpath(posixpath.join(target, spec[len(pre):])))
    for base in cands:
        for p in [base] + [base + e for e in EXTS] + [posixpath.join(base, "index" + e) for e in EXTS]:
            if p in tree:
                return p
    return None


def key_of(d):
    return (d["file"], d["name"])


def diff_decls(base, merge):
    old = {key_of(d): " ".join(d["sig"].split()) for d in base}
    out = []
    for d in merge:
        k = key_of(d)
        if k not in old:
            out.append({**d, "change": "neu"})
        elif old[k] != " ".join(d["sig"].split()):
            out.append({**d, "change": "geändert"})
    return out


def used_decls(changed, uses_, resolved):
    """Wert-Deklarationen aus `changed`, die eine Testdatei über einen Import benutzt. `resolved`: {(Testdatei, Spezifizierer): Datei}."""
    found = {}
    for u in uses_:
        idents = set(u["idents"])
        for imp in u["imports"]:
            target = resolved.get((u["file"], imp["spec"]))
            if not target or imp["typeOnly"]:
                continue
            for d in changed:
                if d["file"] != target or not d["value"]:
                    continue
                named = d["name"] in imp["names"] or (d["name"] == "default" and imp["def"])
                if named or ((imp["ns"] or imp["dynamic"]) and d["name"] in idents):
                    found[key_of(d)] = d
    return list(found.values())


def contract_entries(used, changed):
    """Benutzte Deklarationen plus neue Typen, die ihre Signaturen nennen (auch mehrstufig, innerhalb derselben Datei)."""
    chosen = {key_of(d): d for d in used}
    types = [d for d in changed if not d["value"] and d["change"] == "neu"]
    grew = True
    while grew:
        grew = False
        for t in types:
            if key_of(t) in chosen:
                continue
            word = re.compile(r"(?<![\w.])" + re.escape(t["name"]) + r"\b")
            if any(e["file"] == t["file"] and e["name"] != t["name"] and word.search(e["sig"]) for e in chosen.values()):
                chosen[key_of(t)] = t
                grew = True
    return [{"dir": posixpath.dirname(d["file"]), "file": d["file"], "kind": d["kind"], "name": d["name"], "sig": d["sig"],
             "change": d["change"], "value": d["value"], "lang": "ts"}
            for d in sorted(chosen.values(), key=lambda x: (x["file"], x["name"]))]


def render_contract(entries, root=""):
    lines = ["# Schnittstellenvertrag", "",
             "Diese Exporte rufen die Tests der Aufgabe auf. Die Signaturen sind verbindlich, die Rümpfe nicht Teil des Vertrags.", ""]
    for f in sorted({e["file"] for e in entries}):
        lines += [f"## Modul `{f}`", "", "```ts"]
        lines += [e["sig"] for e in entries if e["file"] == f]
        lines += ["```", ""]
    return "\n".join(lines)


def classify(mirror, cand, work, h, allow_vitest_only=True):
    """Gibt (Ergebnis, Vertrag-Einträge) für einen Kandidaten ohne Go-Tests, aber mit TypeScript-Tests zurück."""
    from . import goscan
    base, merge, tree = cand["base_sha"], cand["merge_sha"], h["tree"]
    res = {"repo": cand["repo"], "pr": cand["pr"], "hidden_files": h["all"], "hidden_go": [], "hidden_ts": h["ts_test"],
           "reasons": [], "used": [], "lang": "ts"}
    tests = [t for t in h["ts_test"] if not E2E_PATH.search(t)]
    if not tests:
        res["class"] = "III"
        res["reasons"].append("ts_nur_ende_zu_ende")
        return res, []
    roots = {project_root(tree, t) for t in tests}
    if None in roots or len(roots) != 1:
        res["class"] = "III"
        res["reasons"].append("ts_projekt_unklar")
        return res, []
    root = roots.pop()
    pkg = (c.cat_file(mirror, merge, posixpath.join(root, "package.json")) or b"").decode(errors="replace")
    if '"vitest"' not in pkg:
        res["class"] = "III"
        res["reasons"].append("ts_kein_vitest")
        return res, []
    res.update({"ts_root": root, "ts_tests": tests})
    src = [p for p in cand["paths"] if p.endswith(EXTS) and not c.is_generated(p) and p.startswith(root + "/" if root else "")]
    work = Path(work)
    if src:
        goscan.export_tree(mirror, base, work / "base", src)
        goscan.export_tree(mirror, merge, work / "merge", src)
    goscan.export_tree(mirror, merge, work / "tests", tests)
    changed = diff_decls(decls(work / "base", src), decls(work / "merge", src))
    ups = uses(work / "tests", tests)
    alias = aliases(mirror, merge, root)
    resolved = {(u["file"], i["spec"]): resolve(i["spec"], u["file"], tree, alias) for u in ups for i in u["imports"]}
    used = used_decls(changed, ups, resolved)
    res["changed_total"] = len(changed)
    res["used"] = [{"dir": posixpath.dirname(d["file"]), "kind": d["kind"], "recv": "", "name": d["name"], "exported": True,
                    "change": d["change"]} for d in used]
    if not used:
        res["class"] = "I"
        return res, []
    if any(TS_HELPER.search(d["file"]) for d in used):
        res["reasons"].append("testhelfer_in_nicht_test_datei")
    entries = contract_entries(used, changed)
    res["signatures"] = len(entries)
    if len(entries) > c.MAX_CONTRACT_SIGNATURES:
        res["reasons"].append("vertrag_zu_gross")
    if res["reasons"]:
        res["class"] = "III"
        return res, []
    res["class"] = "II"
    res["contract_md"] = render_contract(entries)
    return res, entries


STUB_FUNC = 'export function {name}(..._args: any[]): any {{ throw new Error("nicht implementiert"); }}\n'


def scaffold(root, entries):
    """Gerüst: für neue Wert-Exporte des Vertrags ein Stück, das beim Aufruf abbricht (die Datei entsteht, falls es sie nicht gibt).
    Geänderte Signaturen bleiben auf dem Stand von `base`; Typen brauchen zur Laufzeit nichts."""
    root = Path(root)
    for e in entries:
        if e["change"] != "neu" or not e["value"]:
            continue
        name = e["name"]
        if e["kind"] == "func":
            stub = STUB_FUNC.format(name=name) if name != "default" else \
                'export default function (..._args: any[]): any { throw new Error("nicht implementiert"); }\n'
        elif e["kind"] == "class":
            stub = (f"export class {name} {{ constructor(..._args: any[]) {{ throw new Error(\"nicht implementiert\"); }} }}\n"
                    if name != "default" else
                    'export default class { constructor(..._args: any[]) { throw new Error("nicht implementiert"); } }\n')
        else:
            stub = f"export const {name}: any = undefined;\n" if name != "default" else "export default undefined as any;\n"
        p = root / e["file"]
        p.parent.mkdir(parents=True, exist_ok=True)
        with open(p, "a") as f:
            f.write("\n" + stub)
