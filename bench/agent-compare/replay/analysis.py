"""Auswertung des sequenziellen PR-Replays (Konzept, Abschnitte 1, 3, 4, 5; REQ-890).

Eingabe sind Beobachtungen (`Obs`, eine je gewerteter Sitzung), gelesen aus Laufverzeichnissen (`load_runs`) oder erfunden (Tests).
Alles Folgende ist vorab festgelegt und steht hier als Parameter mit Standardwert, nicht im Ergebnis:

  späte Aufgaben     Position nach dem ersten Drittel der Kette: Index >= max(1, N // 3), N = Aufgaben des Repos.
  Lösungsrate        je Aufgabe der Anteil gelöster Läufe (Ketten) eines Arms; je Arm der Mittelwert über die Aufgaben. Vertragsbruch
                     und gescheitert zählen als nicht gelöst; Infrastruktur-Läufe fehlen (sie sind weder gelöst noch gescheitert).
  Kontrast           Unterschied der Aufgabenmittel (Paarvergleich je Aufgabe über die Ketten), Bootstrap über Aufgaben.
  drei Kontraste     ghosttree - native, ghosttree+native - native, ghosttree - md; Holm über die drei (stats.py).
  Gleichwertigkeit   Lösungsrate nicht schlechter als -5 Punkte (untere Grenze des Holm-Intervalls) bei Kosten je gelöster Aufgabe
                     unter +10 % (Punktschätzung; die obere Bootstrap-Grenze steht daneben).
  Manipulation       gelungen, wenn bei mindestens 60 % der späten, wissensabhängigen Aufgaben ein passender Eintrag
                     angekommen ist (Anteil je Aufgabe über die Ketten gemittelt, dann über die Aufgaben).
  passend            ein angekommener oder abgerufener Eintrag nennt einen Pfad oder Bezeichner des echten Diffs der Aufgabe.
                     (Das zweite Merkmal des Konzepts, „entstand in einer früheren Aufgabe mit überlappenden Verzeichnissen“, ist
                     nicht umgesetzt: die Herkunft der Einträge steht in den Läufen nicht.)

Der Diff kommt aus einer privaten Datei je Aufgabe (`<diffs>/<pr>.diff`); fehlt sie, ist „passend“ unbekannt und die Manipulation
„nicht prüfbar“ (nie stillschweigend „gelungen“)."""
from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass, field
from pathlib import Path

from . import stats
from ._harness import safe_file
from .manip import idents, load_manip, path_tokens
from .schema import CONTRACT_BREACH, FAILED, INFRA, SOLVED

CONTRASTS = (("ghosttree", "native"), ("ghosttree+native", "native"), ("ghosttree", "md"))
MEMORY_ARMS = ("native", "md", "ghosttree", "ghosttree+native")
SUBSETS = ("alle", "wissensabhängig", "lokal", "klasse I", "klasse II")
MAX_DIFF_BYTES = 8 * 1024 * 1024

DEFAULTS = {"boot": 4000, "seed": 20261216, "alpha": 0.05, "margin": 0.05, "cost_limit": 0.10, "threshold": 0.60,
            "effect_subset": "alle", "count_retrieved": True}

LESART = {
    ("da", "gelungen"): "Gedächtnis hilft",
    ("keiner", "gelungen"): "Gedächtnis kam an und half nicht",
    ("keiner", "misslungen"): "Benchmark sagt nichts über den Nutzen; Befund ist „kam nicht an“",
    ("da", "misslungen"): "Effekt hat eine andere Ursache; nicht als Gedächtniseffekt berichten",
    ("negativ", "gelungen"): "Gedächtnis kam an und schadet",
    ("negativ", "misslungen"): "Unterschied hat eine andere Ursache; nicht als Gedächtniseffekt berichten",
}


@dataclass
class Obs:
    run_id: str
    arm: str
    rep: int
    chain: str
    repo: str
    pr: int
    index: int
    position: int
    klasse: str
    schicht: str
    outcome: str
    late: bool
    n_tasks: int
    cost: float | None = None
    tokens: int | None = None
    manip: dict | None = field(default=None, repr=False)

    @property
    def task(self):
        return (self.repo, self.pr)

    @property
    def solved(self):
        return 1 if self.outcome == SOLVED else 0


# ---------------------------------------------------------------- Laden
def _num(x):
    return x if isinstance(x, (int, float)) and not isinstance(x, bool) else None


def run_cost(usage):
    """(USD, Token) einer Sitzung samt Hintergrundarbeit; None, wenn die Größe fehlt."""
    s, b = (usage or {}).get("session") or {}, (usage or {}).get("background") or {}
    cost = None
    if _num(s.get("cost_usd")) is not None:
        cost = s["cost_usd"] + (_num(b.get("cost_usd")) or 0.0)
    parts = [_num(s.get(k)) for k in ("input_tokens", "output_tokens", "cache_tokens")]
    tokens = None
    if any(p is not None for p in parts):
        tokens = sum(p or 0 for p in parts) + sum(_num(b.get(k)) or 0 for k in ("input_tokens", "output_tokens", "cache_tokens"))
    return cost, tokens


def load_runs(out_dirs, tasks, require_isolation=True, early_div=3, with_manip=True):
    """Beobachtungen aus Laufverzeichnissen. Liefert (Obs-Liste, Hinweise). Nur Läufe mit status ok und einem Ausgang der
    Wertung; Infrastruktur, Abbrüche, Läufe ohne Isolationsprotokoll (wenn verlangt) und doppelte Läufe zählen nicht."""
    n_by_repo, idx_pr = {}, {}
    for t in tasks:
        n_by_repo[t.repo] = n_by_repo.get(t.repo, 0) + 1
    for t in sorted(tasks, key=lambda t: (t.repo, t.position)):
        idx_pr[(t.repo, t.pr)] = sum(1 for u in tasks if u.repo == t.repo and u.position < t.position)
    notes = {"infra": 0, "abgebrochen": 0, "ohne_isolation": 0, "doppelt": 0, "unbekannte_aufgabe": 0, "ohne_manip": 0}
    seen = {}
    for out in ([out_dirs] if isinstance(out_dirs, (str, Path)) else out_dirs):
        out = Path(out)
        runs = out / "runs"
        for name in sorted(os.listdir(runs)) if runs.is_dir() else []:
            rd = runs / name
            mp = safe_file(rd / "meta.json", rd)
            if rd.is_symlink() or mp is None or mp.stat().st_size > 4 * 1024 * 1024:
                continue
            try:
                m = json.loads(mp.read_text())
            except ValueError:
                continue
            if m.get("status") != "ok" or m.get("outcome") in (None, INFRA):
                notes["infra" if m.get("status") == "infra" or m.get("outcome") == INFRA else "abgebrochen"] += 1
                continue
            if require_isolation and not m.get("isolation_sha256"):
                notes["ohne_isolation"] += 1
                continue
            key = (m.get("repo"), m.get("chain"), m.get("index"))
            if key in seen:
                notes["doppelt"] += 1
                if (m.get("started") or 0) <= seen[key][0]:
                    continue
            if (m.get("repo"), m.get("pr")) not in idx_pr:
                notes["unbekannte_aufgabe"] += 1
                continue
            n = n_by_repo[m["repo"]]
            idx = idx_pr[(m["repo"], m["pr"])]
            cost, tokens = run_cost(m.get("usage"))
            mani = load_manip(rd) if with_manip else None
            if with_manip and mani is None:
                notes["ohne_manip"] += 1
            seen[key] = (m.get("started") or 0, Obs(
                run_id=m["run_id"], arm=m["arm"], rep=m.get("rep", 0), chain=m["chain"], repo=m["repo"], pr=m["pr"], index=idx,
                position=m.get("position", idx), klasse=m.get("klasse", ""), schicht=m.get("schicht", ""), outcome=m["outcome"],
                late=idx >= max(1, n // early_div), n_tasks=n, cost=cost, tokens=tokens, manip=mani))
    return [v[1] for v in seen.values()], notes


# ---------------------------------------------------------------- Diffs und „passend“
def parse_diff(text):
    """{paths, basenames, idents} eines Diffs: Pfade der Dateien, Bezeichner aus geänderten Zeilen und Kopfzeilen der Hunks."""
    text = (text or "")[:MAX_DIFF_BYTES]
    paths, toks = set(), set()
    for line in text.splitlines():
        if line.startswith("diff --git "):
            for p in re.findall(r" [ab]/(\S+)", line):
                paths.add(p)
        elif line.startswith(("+++ ", "--- ")):
            p = line[4:].strip()
            if p.startswith(("a/", "b/")):
                paths.add(p[2:])
        elif line.startswith("@@"):
            toks |= idents(line.split("@@")[-1], code=True)
        elif line[:1] in ("+", "-"):
            body = line[1:].strip()
            if not body.startswith(("//", "#", "/*", "*")):  # Kommentarwörter (deutsche Substantive) sind keine Bezeichner
                toks |= idents(body, code=True)
    return {"paths": paths, "basenames": {p.rsplit("/", 1)[-1] for p in paths}, "idents": toks | {p.rsplit("/", 1)[-1] for p in paths}}


def entry_matches(text, diff):
    """Nennt der Eintrag einen Pfad oder Bezeichner des Diffs?"""
    for p in path_tokens(text):
        if p in diff["paths"] or p.rsplit("/", 1)[-1] in diff["basenames"] or any(q.endswith("/" + p) for q in diff["paths"]):
            return True
    return bool(idents(text) & diff["idents"])


def find_diff(diffs, obs):
    """Diff einer Aufgabe: dict {(repo, pr) oder pr: Text} oder Verzeichnis mit `<pr>.diff`, `pr-<pr>.diff`, `<repo>-<pr>.diff`."""
    if diffs is None:
        return None
    if isinstance(diffs, dict):
        text = diffs.get(obs.task, diffs.get(obs.pr))
        return parse_diff(text) if text is not None else None
    base = Path(diffs)
    name = obs.repo.split("/")[-1]
    for n in (f"{obs.pr}.diff", f"pr-{obs.pr}.diff", f"{name}-{obs.pr}.diff"):
        p = safe_file(base / n, base)
        if p is not None and p.stat().st_size <= MAX_DIFF_BYTES:
            return parse_diff(p.read_text(errors="replace"))
    return None


def run_passend(o, diff, count_retrieved=True):
    """None (unbekannt), True oder False: kam ein passender Eintrag an oder wurde einer abgerufen?"""
    if o.arm not in MEMORY_ARMS:
        return False
    if o.manip is None or "fehler" in o.manip or diff is None:
        return None
    if (o.manip.get("bestaetigung") or {}).get("status") == "abweichend":
        return False  # Zustellung nicht bestätigt (KN-4511): zählt nicht als angekommen
    for e in o.manip.get("eintraege") or []:
        if not count_retrieved and e.get("quelle") == "abruf":
            continue
        if isinstance(e.get("text"), str) and entry_matches(e["text"], diff):
            return True
    return False


# ---------------------------------------------------------------- Kennzahlen
def subset_pred(name):
    return {"alle": lambda o: True, "wissensabhängig": lambda o: o.schicht == "wissensabhängig",
            "lokal": lambda o: o.schicht == "lokal", "klasse I": lambda o: o.klasse == "I",
            "klasse II": lambda o: o.klasse == "II"}[name]


def task_means(obs, arm, pred=None, late_only=True, key=lambda o: o.solved):
    """{Aufgabe: Mittel von key über die Läufe des Arms}."""
    acc = {}
    for o in obs:
        if o.arm == arm and (o.late or not late_only) and (pred is None or pred(o)):
            acc.setdefault(o.task, []).append(key(o))
    return {t: stats.mean(v) for t, v in acc.items()}


def paired_diffs(a, b):
    tasks = sorted(set(a) & set(b))
    return tasks, [a[t] - b[t] for t in tasks]


def cost_ratio(obs, arm_a, arm_b, unit, boot, rng, alpha):
    """Kosten je gelöster Aufgabe von a im Verhältnis zu b (Verhältnis der Summen), Bootstrap über Aufgaben."""
    pick = (lambda o: o.cost) if unit == "USD" else (lambda o: o.tokens)
    per = {}
    for o in obs:
        if o.late and o.arm in (arm_a, arm_b):
            c = pick(o)
            if c is None:
                return None
            e = per.setdefault(o.task, {arm_a: [0.0, 0], arm_b: [0.0, 0]})[o.arm]
            e[0] += c
            e[1] += o.solved
    rows = [(v[arm_a][0], v[arm_a][1], v[arm_b][0], v[arm_b][1]) for v in per.values() if v[arm_a][0] and v[arm_b][0]]
    if len(rows) < 2:
        return None

    def ratio(rs):
        ca, sa = sum(r[0] for r in rs), sum(r[1] for r in rs)
        cb, sb = sum(r[2] for r in rs), sum(r[3] for r in rs)
        if not sa or not sb:
            return None
        return (ca / sa) / (cb / sb)

    point = ratio(rows)
    if point is None:
        return None
    dist = []
    n = len(rows)
    for _ in range(boot):
        r = ratio(rng.choices(rows, k=n))
        if r is not None:
            dist.append(r)
    dist.sort()
    ci = (stats.quantile(dist, alpha / 2), stats.quantile(dist, 1 - alpha / 2)) if len(dist) > 10 else None
    return {"verhaeltnis": point, "ci": ci, "einheit": unit, "n": n}


def cost_per_solved(obs, arm):
    """{einheit: (Summe, gelöst)} über die späten Läufe eines Arms; USD nur, wenn jede Sitzung Kosten hat."""
    rows = [o for o in obs if o.arm == arm and o.late]
    solved = sum(o.solved for o in rows)
    out = {"laeufe": len(rows), "geloest": solved}
    for unit, pick in (("USD", lambda o: o.cost), ("Token", lambda o: o.tokens)):
        vals = [pick(o) for o in rows]
        if rows and all(v is not None for v in vals):
            tot = sum(vals)
            out[unit] = {"summe": tot, "je_geloest": tot / solved if solved else None}
    return out


# ---------------------------------------------------------------- Lernkurve
def learning_curve(obs, alpha=0.05, ref=None):
    """Wechselwirkung Arm x Position, logistisch (Näherung ohne zufällige Effekte, siehe stats.py)."""
    arms = sorted({o.arm for o in obs})
    if len(arms) < 2:
        return {"hinweis": "weniger als zwei Arme"}
    ref = ref if ref in arms else ("native" if "native" in arms else arms[0])
    others = [a for a in arms if a != ref]
    x, y, cl = [], [], []
    for o in obs:
        pos = o.index / (o.n_tasks - 1) if o.n_tasks > 1 else 0.0
        row = [1.0, pos]
        for a in others:
            d = 1.0 if o.arm == a else 0.0
            row += [d, d * pos]
        x.append(row)
        y.append(o.solved)
        cl.append(o.task)
    if len(x) < 10 or len(set(cl)) < 3:
        return {"hinweis": "zu wenige Beobachtungen oder Aufgaben"}
    try:
        fit = stats.fit_logit(x, y, cl)
    except ValueError as ex:
        return {"hinweis": f"nicht schätzbar: {ex}"}
    res = {"referenz": ref, "position_referenz": stats.wald(fit["beta"][1], fit["se"][1]), "wechselwirkung": {}, "beobachtungen": len(x),
           "aufgaben": fit["cluster"]}
    for k, a in enumerate(others):
        j = 3 + 2 * k
        res["wechselwirkung"][a] = stats.wald(fit["beta"][j], fit["se"][j])
    return res


# ---------------------------------------------------------------- Manipulation
def manipulation(obs, diffs, threshold, count_retrieved=True, buckets=10):
    """Je Arm mit Gedächtnis: Anteil später, wissensabhängiger Aufgaben mit passendem Eintrag, Status, Größen je Position, Läufe."""
    out = {"arme": {}, "laeufe": []}
    for arm in sorted({o.arm for o in obs}):
        rows = [o for o in obs if o.arm == arm]
        late = [o for o in rows if o.late and o.schicht == "wissensabhängig"]
        scope = "späte wissensabhängige Aufgaben"
        if not late:
            late, scope = [o for o in rows if o.late], "späte Aufgaben (keine wissensabhängigen vorhanden)"
        info = {"bereich": scope, "laeufe": len(late)}
        if arm not in MEMORY_ARMS:
            info.update(status="kein Gedächtnis", passend=None)
            out["arme"][arm] = info
            continue
        per_task, unknown = {}, 0
        for o in late:
            diff = find_diff(diffs, o)
            p = run_passend(o, diff, count_retrieved)
            if p is None:
                unknown += 1
                status = "nicht prüfbar"
            else:
                per_task.setdefault(o.task, []).append(1 if p else 0)
                status = "gelungen" if p else "misslungen"
            out["laeufe"].append({"lauf": o.run_id, "arm": arm, "aufgabe": o.pr, "passend": p, "manipulation": status})
        have = [o for o in late if o.manip and "fehler" not in o.manip]
        info["ohne_daten"] = len(late) - len(have)
        info["passend_unbekannt"] = unknown
        if per_task:
            rate = stats.mean(stats.mean(v) for v in per_task.values())
            info["passend"] = rate
            info["aufgaben"] = len(per_task)
            info["status"] = "gelungen" if rate >= threshold else "misslungen"
        else:
            info.update(passend=None, aufgaben=0, status="nicht prüfbar")
        m = [o.manip for o in have]
        info["angekommen_zeichen"] = stats.mean(x["angekommen"]["zeichen"] for x in m) if m else None
        info["angekommen_eintraege"] = stats.mean(x["angekommen"]["eintraege"] for x in m) if m else None
        info["gesucht"] = stats.mean(1 if x["gesucht"]["anzahl"] else 0 for x in m) if m else None
        arrived = sum(x["aufgegriffen"].get("von", 0) for x in m)
        info["aufgegriffen_laeufe"] = stats.mean(1 if x["aufgegriffen"]["eintraege"] else 0 for x in m) if m else None
        info["aufgegriffen_anteil"] = sum(x["aufgegriffen"]["eintraege"] for x in m) / arrived if arrived else None
        conf = {}
        for x in m:
            s = (x.get("bestaetigung") or {}).get("status", "?")
            conf[s] = conf.get(s, 0) + 1
        info["bestaetigung"] = conf
        info["je_position"] = _by_position(rows, buckets)
        out["arme"][arm] = info
    return out


def _by_position(rows, buckets):
    acc = {}
    for o in rows:
        if o.manip is None or "fehler" in o.manip or o.n_tasks < 1:
            continue
        b = min(buckets - 1, o.index * buckets // o.n_tasks) if o.n_tasks > buckets else o.index
        v = acc.setdefault(b, [[], [], []])
        v[0].append(o.manip["angekommen"]["eintraege"])
        v[1].append(o.manip["angekommen"]["zeichen"])
        v[2].append(o.manip.get("vorlauf_zeichen", 0) or 0)
    return [{"stufe": b, "eintraege": stats.mean(v[0]), "zeichen": stats.mean(v[1]), "vorlauf": stats.mean(v[2])}
            for b, v in sorted(acc.items())]


# ---------------------------------------------------------------- Hauptauswertung
def contrast_table(obs, subset, contrasts, boot, rng, alpha, margin, cost_limit):
    pred = subset_pred(subset)
    means = {}
    for a, b in contrasts:
        for arm in (a, b):
            means.setdefault(arm, task_means(obs, arm, pred))
    m = len(contrasts)
    rows = []
    for a, b in contrasts:
        tasks, d = paired_diffs(means[a], means[b])
        res = stats.paired_boot(d, boot, rng, alpha, m)
        res.update(a=a, b=b, aufgaben=len(tasks))
        rows.append(res)
    adj = stats.holm([r["p"] for r in rows], alpha)
    for r, (padj, rej) in zip(rows, adj):
        r["p_holm"], r["holm_verworfen"] = padj, rej
        est = r["schaetzung"]
        r["richtung"] = "positiv" if rej and est and est > 0 else "negativ" if rej and est and est < 0 else "keiner"
    return rows


def analyze(obs, diffs=None, contrasts=CONTRASTS, **kw):
    p = {**DEFAULTS, **kw}
    rng = stats.make_rng(p["seed"])
    arms = sorted({o.arm for o in obs})
    res = {"parameter": {k: p[k] for k in ("boot", "seed", "alpha", "margin", "cost_limit", "threshold", "effect_subset")}}
    late = [o for o in obs if o.late]
    # Basis
    res["basis"] = {a: {"laeufe": sum(1 for o in obs if o.arm == a), "spaet": sum(1 for o in late if o.arm == a),
                        "ketten": len({o.chain for o in obs if o.arm == a}),
                        "ausgang": {k: sum(1 for o in late if o.arm == a and o.outcome == k) for k in (SOLVED, FAILED, CONTRACT_BREACH)}}
                    for a in arms}
    # Raten
    res["raten"] = {}
    for sub in SUBSETS:
        pred = subset_pred(sub)
        res["raten"][sub] = {}
        for a in arms:
            tm = task_means(obs, a, pred)
            if not tm:
                continue
            vals = list(tm.values())
            ci = None
            if len(vals) >= 2:
                dist = sorted(stats.boot_means(vals, p["boot"], rng))
                ci = (stats.quantile(dist, p["alpha"] / 2), stats.quantile(dist, 1 - p["alpha"] / 2))
            res["raten"][sub][a] = {"rate": stats.mean(vals), "ci": ci, "aufgaben": len(vals),
                                    "laeufe": sum(1 for o in late if o.arm == a and pred(o))}
    # Vertragsbruch
    res["vertragsbruch"] = {}
    for a in arms:
        for sub in ("alle", "klasse I", "klasse II"):
            rows = [o for o in late if o.arm == a and subset_pred(sub)(o)]
            if rows:
                res["vertragsbruch"].setdefault(a, {})[sub] = {"anteil": sum(1 for o in rows if o.outcome == CONTRACT_BREACH) / len(rows),
                                                              "laeufe": len(rows)}
    # Kontraste (nur wo beide Arme vorkommen)
    usable = tuple(c for c in contrasts if c[0] in arms and c[1] in arms)
    res["kontraste"] = {sub: contrast_table(obs, sub, usable, p["boot"], rng, p["alpha"], p["margin"], p["cost_limit"])
                        for sub in SUBSETS} if usable else {}
    res["lernkurve"] = learning_curve(obs, p["alpha"])
    # Kosten und Gleichwertigkeit
    res["kosten"] = {a: cost_per_solved(obs, a) for a in arms}
    res["gleichwertigkeit"] = []
    for r in res["kontraste"].get(p["effect_subset"], []):
        unit = "USD" if all("USD" in res["kosten"][x] for x in (r["a"], r["b"])) else "Token"
        cr = cost_ratio(obs, r["a"], r["b"], unit, p["boot"], rng, p["alpha"])
        lower = r["ci_holm"][0] if r["ci_holm"] else None
        not_worse = lower is not None and lower > -p["margin"]
        cost_ok = cr is not None and cr["verhaeltnis"] - 1 < p["cost_limit"]
        res["gleichwertigkeit"].append({
            "a": r["a"], "b": r["b"], "untere_grenze": lower, "nicht_schlechter": not_worse, "kosten": cr, "kosten_ok": cost_ok,
            "gleichwertig": bool(not_worse and cost_ok)})
    # Manipulation und Lesart
    res["manipulation"] = manipulation(obs, diffs, p["threshold"], p["count_retrieved"])
    res["lesart"] = lesart(res, usable, obs, p)
    return res


def lesart(res, contrasts, obs, p):
    """Je Arm mit Gedächtnis: Effekt (positiv/keiner/negativ) x Manipulation -> Aussage nach der Tabelle des Konzepts."""
    out = {}
    table = res["kontraste"].get(p["effect_subset"], [])
    for arm in MEMORY_ARMS:
        if not any(o.arm == arm for o in obs):
            continue
        manip = res["manipulation"]["arme"].get(arm, {}).get("status", "nicht prüfbar")
        mine = [r for r in table if r["a"] == arm]
        if mine:
            quelle = "festgelegte Kontraste mit Holm: " + ", ".join(f"{r['a']} - {r['b']}" for r in mine)
            dirs = {r["richtung"] for r in mine}
            effekt = "positiv" if "positiv" in dirs else "negativ" if "negativ" in dirs else "keiner"
        elif arm in ("native", "md") and any(o.arm == "vanilla" for o in obs):
            rng = stats.make_rng(p["seed"] + 7)
            _t, d = paired_diffs(task_means(obs, arm, subset_pred(p["effect_subset"])), task_means(obs, "vanilla", subset_pred(p["effect_subset"])))
            r = stats.paired_boot(d, p["boot"], rng, p["alpha"])
            quelle = f"beschreibend gegen vanilla ({arm} - vanilla, ohne Holm)"
            ci = r["ci"]
            effekt = "keiner" if not ci else "positiv" if ci[0] > 0 else "negativ" if ci[1] < 0 else "keiner"
        else:
            out[arm] = {"effekt": None, "manipulation": manip, "aussage": "Effekt nicht bestimmbar (kein Vergleichsarm)", "quelle": ""}
            continue
        aussage = "Manipulation nicht prüfbar (kein Diff oder keine Läufe)" if manip == "nicht prüfbar" else LESART[(
            "da" if effekt == "positiv" else effekt, manip)]
        out[arm] = {"effekt": effekt, "manipulation": manip, "aussage": aussage, "quelle": quelle}
    return out
