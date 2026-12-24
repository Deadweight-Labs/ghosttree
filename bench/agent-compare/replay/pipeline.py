"""Verkabelung der Schritte: liest und schreibt die privaten Dateien je Repo."""
import json
import tempfile
from collections import Counter
from pathlib import Path

from . import classify as cl
from . import common as c
from . import f2p as f2pmod
from . import layer as layermod
from . import prompts as promptsmod


def _cands(a):
    cands = c.read_jsonl(c.repo_dir(a.repo) / "candidates.jsonl")
    if a.only:
        cands = [x for x in cands if x["pr"] in set(a.only)]
    if a.limit:
        cands = cands[: a.limit]
    return cands


def variant_of(a):
    return getattr(a, "variant", None) or c.variant_name(getattr(a, "allow_unexported", False),
                                                         getattr(a, "allow_module_bump", False), getattr(a, "ts", False))


def classify(a):
    v = variant_of(a)
    mirror = c.mirror_path(a.repo)
    rows = []
    for cd in _cands(a):
        with tempfile.TemporaryDirectory(dir=_work()) as t:
            try:
                res, entries = cl.classify_candidate(mirror, cd, t, allow_unexported=getattr(a, "allow_unexported", False),
                                                     allow_ts=getattr(a, "ts", False))
            except Exception as ex:
                res, entries = {"repo": a.repo, "pr": cd["pr"], "class": "III", "reasons": ["infrastruktur: " + repr(ex)[:300]],
                                "used": []}, []
        if res["class"] == "II":
            res["contract_sha256"] = cl.write_contract(a.repo, cd["pr"], res["contract_md"], entries, v)
        res.pop("contract_md", None)
        rows.append(res)
        c.log(f"  PR {cd['pr']}: Klasse {res['class']} {res['reasons']} {len(entries) or ''}")
    path = c.vfile(a.repo, "classified", v)
    known = {x["pr"] for x in c.read_jsonl(c.repo_dir(a.repo) / "candidates.jsonl")}
    prev = {r["pr"]: r for r in c.read_jsonl(path) if r["pr"] in known}  # Zeilen früherer Kandidatenläufe fallen weg
    prev.update({r["pr"]: r for r in rows})
    c.write_jsonl(path, [prev[k] for k in sorted(prev)])
    c.log(f"{a.repo} [{v}]: {dict(Counter(r['class'] for r in rows))}")


def _work():
    p = c.private_root() / "work"
    p.mkdir(parents=True, exist_ok=True)
    return p


def f2p(a):
    v = variant_of(a)
    cands = _cands(a)
    classified = {r["pr"]: r for r in c.read_jsonl(c.vfile(a.repo, "classified", v))}
    missing = [x["pr"] for x in cands if x["pr"] not in classified]
    if missing:
        raise SystemExit(f"erst `classify` ausführen, es fehlen: {missing}")
    reuse = None
    src = c.base_variant(v) if v.endswith("-ts") else "strict"  # Läufe für Go-Kandidaten ändern sich mit dem TS-Schalter nicht
    if v != src:
        reuse = {r["pr"]: r for r in c.read_jsonl(c.vfile(a.repo, "f2p", src))}
    f2pmod.run(a.repo, cands, classified, variant=v, allow_bump=getattr(a, "allow_module_bump", False), jobs=a.jobs,
               sample=getattr(a, "sample", 0), seed=getattr(a, "seed", 1), reuse=reuse, keep_prev=bool(a.only), reuse_from=src,
               known={x["pr"] for x in c.read_jsonl(c.repo_dir(a.repo) / "candidates.jsonl")},
               siblings=dict(x.split("=", 1) for x in getattr(a, "sibling", None) or []))


def layer(a):
    v = variant_of(a)
    chain = _chain(a.repo, v)
    got = layermod.assign(chain, getattr(a, "layer_rule", "dir"))
    c.write_jsonl(c.vfile(a.repo, "layers", v), [{"repo": a.repo, "pr": pr, **x} for pr, x in got.items()])
    c.log(f"{a.repo} [{v}]: Schicht {dict(Counter(x['layer'] for x in got.values()))}")


def _final(a_repo, v):
    """{pr: endgültige Klasse und f2p-Ergebnis}: die Läufe haben das letzte Wort über die statische Klasse."""
    classified = {r["pr"]: r for r in c.read_jsonl(c.vfile(a_repo, "classified", v))}
    f2p = {r["pr"]: r for r in c.read_jsonl(c.vfile(a_repo, "f2p", v))}
    final = {}
    for pr, cr in classified.items():
        fr = f2p.get(pr)
        if fr is None:
            final[pr] = {"class": cr["class"], "f2p_ok": None, "reasons": cr["reasons"], "static": cr}
        else:
            final[pr] = {"class": fr["class"], "f2p_ok": fr["f2p_ok"], "reasons": cr["reasons"] + fr["reasons"],
                         "static": cr, "f2p": fr}
    return final


def _chain(repo, v):
    final = _final(repo, v)
    cands = c.read_jsonl(c.repo_dir(repo) / "candidates.jsonl")
    return [x for x in cands if final.get(x["pr"], {}).get("class") in ("I", "II") and final[x["pr"]]["f2p_ok"]]


def tasks(a):
    v = variant_of(a)
    out = c.repo_dir(a.repo)
    final = _final(a.repo, v)
    cands = c.read_jsonl(out / "candidates.jsonl")
    chain = _chain(a.repo, v)
    rule = getattr(a, "layer_rule", "dir")
    layers = layermod.assign(chain, rule)
    rows = []
    for pos, cd in enumerate(chain, 1):
        f = final[cd["pr"]]
        tf = out / "texts" / f"{cd['pr']}.json"
        text = tf.read_text() if tf.exists() else ""
        contract = None
        if f["class"] == "II":
            contract = f.get("f2p", {}).get("contract_sha256") or f["static"].get("contract_sha256")
        row = {
            "repo": a.repo, "pr": cd["pr"], "base": cd["base_sha"], "merge": cd["merge_sha"], "position": pos,
            "history_index": cd["position"], "class": f["class"], "layer": layers[cd["pr"]]["layer"],
            "task_text_sha256": c.sha256_text(text), "task_text_state": "roh", "layer_rule": rule,
            "contract_sha256": contract, "scope": f["static"].get("scope", "voll"), "variant": v,
            "module_bump_in_contract": bool(f.get("f2p", {}).get("module_bump_in_contract")),
            "unexported_in_contract": f["static"].get("unexported_in_contract", 0),
            "f2p_tests": len(f["f2p"]["f2p"]) if "f2p" in f and "f2p" in f["f2p"] else None,
            "merged_at": cd["merged_at"],
            "lang": f["static"].get("lang", "go"),
        }
        row.update(runner_fields(a.repo, v, row))
        rows.append(row)
    c.write_jsonl(c.vfile(a.repo, "tasks", v), rows)
    meta_path = out / f"f2p.{v}.meta.json"
    meta = json.loads(meta_path.read_text()) if meta_path.exists() else {}
    report = count_report(a.repo, cands, final, rows, v, meta)
    report["schicht_je_regel"] = {r: dict(Counter(x["layer"] for x in layermod.assign(chain, r).values()))
                                  for r in ("dir", "file", "files:2", "recent:10")}
    report["schichtregel"] = rule
    c.vfile(a.repo, "report", v, "json").write_text(json.dumps(report, indent=1, ensure_ascii=False))
    c.log(format_report(report))


def runner_fields(repo, v, row):
    """Felder, mit denen dieselbe Zeile für `load_tasks` und den Runner taugt: klasse/schicht, bei vorhandenem entschärftem Text
    `prompt_file` (relativ zur Datei) samt Hashes, bei Klasse II `contract_file`; `hidden_sha256` bindet die verdeckten Tests."""
    from .schema import Task
    out_dir = c.repo_dir(repo)
    fields = {"klasse": row["class"], "schicht": row["layer"]}
    man = out_dir / "hidden" / v / f"pr{row['pr']}" / "manifest.json"
    if man.is_file():
        fields["hidden_sha256"] = c.sha256_text(man.read_text())
    meta_f, txt_f = out_dir / "prompts" / f"pr{row['pr']}.json", out_dir / "prompts" / f"pr{row['pr']}.txt"
    if not (meta_f.is_file() and txt_f.is_file()):
        return fields
    meta, text = json.loads(meta_f.read_text()), txt_f.read_text()
    if meta.get("state") != "entschärft" or meta.get("rubrik_sha256") != promptsmod.rubrik_sha() or meta.get("text_sha256") != c.sha256_text(text):
        return fields
    contract = ""
    if row["class"] == "II":
        cf = out_dir / "contracts" / v / f"pr{row['pr']}.md"
        if not cf.is_file():
            return fields
        contract = cf.read_text()
        fields["contract_file"] = f"contracts/{v}/pr{row['pr']}.md"
    task = Task(repo=row["repo"], pr=row["pr"], base=row["base"], merge=row["merge"], position=row["position"], klasse=row["class"],
                schicht=row["layer"], prompt=text, contract=contract)
    fields.update(prompt_file=f"prompts/pr{row['pr']}.txt", prompt_hash=task.text_hash(), rubrik_sha256=meta["rubrik_sha256"],
                  prompt_text_sha256=meta["text_sha256"], prompt_model=meta["model"], task_text_state="entschärft",
                  task_text_sha256=meta["text_sha256"])
    return fields


def _final_chain(a):
    v = variant_of(a)
    chain = _chain(a.repo, v)
    if getattr(a, "only", None):
        chain = [x for x in chain if x["pr"] in set(a.only)]
    if getattr(a, "limit", 0):
        chain = chain[: a.limit]
    return v, chain, _final(a.repo, v)


def hidden(a):
    """Schritt `hidden`: verdeckte Tests je Aufgabe privat ablegen (replay/hidden.py)."""
    from . import hidden as hidmod
    v, chain, final = _final_chain(a)
    classified = {r["pr"]: r for r in c.read_jsonl(c.vfile(a.repo, "classified", v))}
    f2p_rows = {r["pr"]: r for r in c.read_jsonl(c.vfile(a.repo, "f2p", v))}
    res = hidmod.run(a.repo, v, chain, classified, f2p_rows, jobs=a.jobs,
                     siblings=dict(x.split("=", 1) for x in getattr(a, "sibling", None) or []),
                     tmp_in_work=getattr(a, "tmp_in_work", False))
    rep = {str(pr): (r if isinstance(r, str) else "ok") for pr, r in res.items()}
    (c.repo_dir(a.repo) / "hidden" / v).mkdir(parents=True, exist_ok=True)
    prev = c.repo_dir(a.repo) / "hidden" / v / "report.json"
    if getattr(a, "only", None) and prev.is_file():  # Teilmenge: die übrigen Ergebnisse bleiben stehen
        rep = {**json.loads(prev.read_text()), **rep}
    (c.repo_dir(a.repo) / "hidden" / v / "report.json").write_text(json.dumps(rep, indent=1, ensure_ascii=False))
    bad = {pr: r for pr, r in rep.items() if r != "ok"}
    c.log(f"{a.repo} [{v}]: verdeckte Tests {len(rep) - len(bad)}/{len(rep)} ok" + (f"; Fehler: {bad}" if bad else ""))


def prompts(a):
    """Schritt `prompts`: entschärfte Aufgabentexte über den Bench-Proxy (replay/prompts.py)."""
    v, chain, final = _final_chain(a)
    classes = {pr: f["class"] for pr, f in final.items()}
    f2p = {pr: f.get("f2p", {}).get("f2p", []) for pr, f in final.items()}
    kw = {}
    if getattr(a, "model", None):
        kw["model"] = a.model
    if getattr(a, "proxy_url", None):
        kw["url"] = a.proxy_url
    recs = promptsmod.run(a.repo, chain, classes, f2p, **kw)
    tot = promptsmod.totals(recs.values())
    states = Counter(r["state"] for r in recs.values())
    (c.repo_dir(a.repo) / "prompts").mkdir(parents=True, exist_ok=True)
    (c.repo_dir(a.repo) / "prompts" / f"report.{v}.json").write_text(json.dumps(
        {"zustand": dict(states), "verbrauch_neu": tot, "markiert": {str(k): r.get("befund") for k, r in recs.items() if r["state"] != "entschärft"}},
        indent=1, ensure_ascii=False))
    c.log(f"{a.repo} [{v}]: Texte {dict(states)}; neu erzeugt: {tot}")


def calibrate(a):
    """Schritt `calibrate`: Referenzpatch gelöst, leerer Patch gescheitert (replay/calibrate.py)."""
    from . import calibrate as cal
    from .repograder import RepoGrader
    v = variant_of(a)
    rows = c.read_jsonl(c.vfile(a.repo, "tasks", v))
    if getattr(a, "only", None):
        rows = [r for r in rows if r["pr"] in set(a.only)]
    if getattr(a, "limit", 0):
        rows = rows[: a.limit]
    summary = cal.run(a.repo, v, cal.tasks_from_rows(rows, v), RepoGrader(), jobs=a.jobs, redo=getattr(a, "redo", False))
    c.log(f"{a.repo} [{v}]: Referenz gelöst {summary['referenz_geloest']}/{summary['aufgaben']}, leer gescheitert "
          f"{summary['leer_gescheitert']}/{summary['aufgaben']}, Abweichungen {summary['abweichungen']}")


def count_report(repo, cands, final, rows, variant="strict", meta=None):
    meta = meta or {}
    reasons = Counter()
    for pr, f in final.items():
        if f["class"] == "III":
            for r in f["reasons"]:
                reasons[r.split(":")[0]] += 1
    def secs_of(f):
        r = f.get("f2p") or {}
        return r.get("seconds") if r.get("seconds") is not None else (sum(p["seconds"] for p in r["phases"]) if r.get("phases") else None)

    secs = [secs_of(f) for f in final.values() if "f2p" in f and "reused_from" not in f["f2p"] and secs_of(f) is not None]
    secs_all = [secs_of(f) for f in final.values() if "f2p" in f and secs_of(f) is not None]
    rep = {
        "repo": repo, "variante": variant, "kandidaten": len(cands),
        "statisch": dict(Counter(f["static"]["class"] for f in final.values())),
        "endgültig": dict(Counter(f["class"] for f in final.values())),
        "f2p_geprüft": sum(1 for f in final.values() if f["f2p_ok"] is not None),
        "f2p_bestanden": sum(1 for f in final.values() if f["f2p_ok"]),
        "f2p_sekunden_mittel": round(sum(secs) / len(secs), 1) if secs else None,
        "f2p_sekunden_mittel_inkl_wiederverwendet": round(sum(secs_all) / len(secs_all), 1) if secs_all else None,
        "aufgaben": len(rows),
        "je_klasse": dict(Counter(r["class"] for r in rows)),
        "je_schicht": dict(Counter(r["layer"] for r in rows)),
        "je_klasse_und_schicht": dict(Counter(f"{r['class']}/{r['layer']}" for r in rows)),
        "gründe_klasse_iii": dict(reasons),
        "ziel_aufgaben_klasse_i_ii": 90,
        "ziel_erreicht": len(rows) >= 90,
        "offen": ["Rubrik (Review-Kommentare) für die Schicht"]
                 + (["Entschärfung des Aufgabentexts durch ein Modell (`replay prompts`, danach `tasks` noch einmal)"]
                    if any(r.get("task_text_state") != "entschärft" for r in rows) else []),
    }
    n, tot = meta.get("geprüft"), meta.get("kandidaten_i_ii")
    if meta.get("sample") and n and tot and n < tot:
        k = tot / n
        rep["hochrechnung"] = {
            "art": "Stichprobe der statisch als I/II eingestuften Kandidaten, linear hochgerechnet (keine Unsicherheitsangabe)",
            "stichprobe": n, "grundgesamtheit": tot, "faktor": round(k, 2),
            "aufgaben_geschätzt": round(len(rows) * k),
            "je_klasse_geschätzt": {key: round(val * k) for key, val in Counter(r["class"] for r in rows).items()},
            "je_schicht_geschätzt": {key: round(val * k) for key, val in Counter(r["layer"] for r in rows).items()},
        }
    return rep


def format_report(r):
    s = (f"{r['repo']} [{r['variante']}]: {r['kandidaten']} Kandidaten, F2P bestanden {r['f2p_bestanden']}/{r['f2p_geprüft']}, "
         f"Aufgaben {r['aufgaben']} (Ziel {r['ziel_aufgaben_klasse_i_ii']}); Klasse {r['je_klasse']}; Schicht {r['je_schicht']}; "
         f"Klasse III wegen {r['gründe_klasse_iii']}; F2P im Mittel {r['f2p_sekunden_mittel']} s")
    if "hochrechnung" in r:
        s += f"; HOCHRECHNUNG: {r['hochrechnung']['aufgaben_geschätzt']} Aufgaben"
    return s
