"""Verkabelung der Schritte: liest und schreibt die privaten Dateien je Repo."""
import json
import tempfile
from collections import Counter
from pathlib import Path

from . import classify as cl
from . import common as c
from . import f2p as f2pmod
from . import layer as layermod


def _cands(a):
    cands = c.read_jsonl(c.repo_dir(a.repo) / "candidates.jsonl")
    if a.only:
        cands = [x for x in cands if x["pr"] in set(a.only)]
    if a.limit:
        cands = cands[: a.limit]
    return cands


def classify(a):
    out = c.repo_dir(a.repo)
    mirror = c.mirror_path(a.repo)
    rows = []
    for cd in _cands(a):
        with tempfile.TemporaryDirectory(dir=_work()) as t:
            try:
                res, entries = cl.classify_candidate(mirror, cd, t)
            except Exception as ex:
                res, entries = {"repo": a.repo, "pr": cd["pr"], "class": "III", "reasons": ["infrastruktur: " + repr(ex)[:300]],
                                "used": []}, []
        if res["class"] == "II":
            res["contract_sha256"] = cl.write_contract(a.repo, cd["pr"], res, entries)
        res.pop("contract_md", None)
        rows.append(res)
        c.log(f"  PR {cd['pr']}: Klasse {res['class']} {res['reasons']} {len(entries) or ''}")
    prev = {r["pr"]: r for r in c.read_jsonl(out / "classified.jsonl")}
    prev.update({r["pr"]: r for r in rows})
    c.write_jsonl(out / "classified.jsonl", [prev[k] for k in sorted(prev)])
    c.log(f"{a.repo}: {dict(Counter(r['class'] for r in rows))}")


def _work():
    p = c.private_root() / "work"
    p.mkdir(parents=True, exist_ok=True)
    return p


def f2p(a):
    out = c.repo_dir(a.repo)
    cands = _cands(a)
    classified = {r["pr"]: r for r in c.read_jsonl(out / "classified.jsonl")}
    missing = [x["pr"] for x in cands if x["pr"] not in classified]
    if missing:
        raise SystemExit(f"erst `classify` ausführen, es fehlen: {missing}")
    f2pmod.run(a.repo, cands, classified, jobs=a.jobs)


def layer(a):
    out = c.repo_dir(a.repo)
    chain = _chain(a.repo)
    c.write_jsonl(out / "layers.jsonl", [{"repo": a.repo, "pr": pr, **v} for pr, v in layermod.assign(chain).items()])
    c.log(f"{a.repo}: Schicht {dict(Counter(v['layer'] for v in layermod.assign(chain).values()))}")


def _final(a_repo):
    """{pr: endgültige Klasse und f2p-Ergebnis}: die Läufe haben das letzte Wort über die statische Klasse."""
    out = c.repo_dir(a_repo)
    classified = {r["pr"]: r for r in c.read_jsonl(out / "classified.jsonl")}
    f2p = {r["pr"]: r for r in c.read_jsonl(out / "f2p.jsonl")}
    final = {}
    for pr, cr in classified.items():
        fr = f2p.get(pr)
        if fr is None:
            final[pr] = {"class": cr["class"], "f2p_ok": None, "reasons": cr["reasons"], "static": cr}
        else:
            final[pr] = {"class": fr["class"], "f2p_ok": fr["f2p_ok"], "reasons": cr["reasons"] + fr["reasons"],
                         "static": cr, "f2p": fr}
    return final


def _chain(repo):
    final = _final(repo)
    cands = c.read_jsonl(c.repo_dir(repo) / "candidates.jsonl")
    return [x for x in cands if final.get(x["pr"], {}).get("class") in ("I", "II") and final[x["pr"]]["f2p_ok"]]


def tasks(a):
    out = c.repo_dir(a.repo)
    final = _final(a.repo)
    cands = c.read_jsonl(out / "candidates.jsonl")
    chain = _chain(a.repo)
    layers = layermod.assign(chain)
    rows = []
    for pos, cd in enumerate(chain, 1):
        f = final[cd["pr"]]
        text = (out / "texts" / f"{cd['pr']}.json").read_text() if (out / "texts" / f"{cd['pr']}.json").exists() else ""
        contract = f["static"].get("contract_sha256") if f["class"] == "II" else None
        rows.append({
            "repo": a.repo, "pr": cd["pr"], "base": cd["base_sha"], "merge": cd["merge_sha"], "position": pos,
            "history_index": cd["position"], "class": f["class"], "layer": layers[cd["pr"]]["layer"],
            "task_text_sha256": c.sha256_text(text), "task_text_state": "roh",
            "contract_sha256": contract, "scope": f["static"].get("scope", "voll"),
            "f2p_tests": len(f["f2p"]["f2p"]) if "f2p" in f and "f2p" in f["f2p"] else None,
            "merged_at": cd["merged_at"],
        })
    c.write_jsonl(out / "tasks.jsonl", rows)
    report = count_report(a.repo, cands, final, rows)
    (out / "report.json").write_text(json.dumps(report, indent=1, ensure_ascii=False))
    c.log(format_report(report))


def count_report(repo, cands, final, rows):
    reasons = Counter()
    for pr, f in final.items():
        if f["class"] == "III":
            for r in f["reasons"]:
                reasons[r.split(":")[0]] += 1
    return {
        "repo": repo, "kandidaten": len(cands),
        "statisch": dict(Counter(f["static"]["class"] for f in final.values())),
        "endgültig": dict(Counter(f["class"] for f in final.values())),
        "f2p_geprüft": sum(1 for f in final.values() if f["f2p_ok"] is not None),
        "f2p_bestanden": sum(1 for f in final.values() if f["f2p_ok"]),
        "aufgaben": len(rows),
        "je_klasse": dict(Counter(r["class"] for r in rows)),
        "je_schicht": dict(Counter(r["layer"] for r in rows)),
        "je_klasse_und_schicht": dict(Counter(f"{r['class']}/{r['layer']}" for r in rows)),
        "gründe_klasse_iii": dict(reasons),
        "ziel_aufgaben_klasse_i_ii": 90,
        "ziel_erreicht": len(rows) >= 90,
        "offen": ["Rubrik (Review-Kommentare) für die Schicht", "Entschärfung des Aufgabentexts durch ein Modell"],
    }


def format_report(r):
    return (f"{r['repo']}: {r['kandidaten']} Kandidaten, F2P bestanden {r['f2p_bestanden']}/{r['f2p_geprüft']}, "
            f"Aufgaben {r['aufgaben']} (Ziel {r['ziel_aufgaben_klasse_i_ii']}); Klasse {r['je_klasse']}; Schicht {r['je_schicht']}; "
            f"Klasse III wegen {r['gründe_klasse_iii']}")
