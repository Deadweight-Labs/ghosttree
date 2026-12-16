"""Bericht als Markdown aus dem Ergebnis von analysis.analyze (Aufbau: Konzept, Abschnitte 1, 3, 4, 5).

Zahlen in Prozentpunkten bzw. Prozent; Intervalle sind Bootstrap-Perzentilintervalle über Aufgaben. Der Bericht nennt vorab festgelegte
Parameter und Ausschlüsse, damit niemand eine Zahl ohne ihre Grundlage liest."""
from __future__ import annotations

from .analysis import SUBSETS

ARM_ORDER = ("vanilla", "native", "md", "ghosttree", "ghosttree+native", "orakel")


def pct(x, d=1):
    return "–" if x is None else f"{100 * x:.{d}f} %"


def pts(x, d=1):
    return "–" if x is None else f"{100 * x:+.{d}f}"


def ci_pts(ci):
    return "–" if not ci else f"[{100 * ci[0]:+.1f}; {100 * ci[1]:+.1f}]"


def ci_pct(ci):
    return "–" if not ci else f"[{100 * ci[0]:.1f}; {100 * ci[1]:.1f}] %"


def num(x, d=1):
    return "–" if x is None else f"{x:.{d}f}"


def table(head, rows):
    out = ["| " + " | ".join(head) + " |", "|" + "|".join("---" for _ in head) + "|"]
    out += ["| " + " | ".join(str(c) for c in r) + " |" for r in rows]
    return "\n".join(out)


def _arms(d):
    return [a for a in ARM_ORDER if a in d] + sorted(a for a in d if a not in ARM_ORDER)


def render(res, notes=None, title="Auswertung des sequenziellen PR-Replays"):
    P = res["parameter"]
    L = [f"# {title}", ""]
    L += ["Hauptmetrik ist die Lösungsrate auf den späten Aufgaben (nach dem ersten Drittel der Kette). Intervalle: Bootstrap über "
          f"Aufgaben ({P['boot']} Ziehungen, Seed {P['seed']}), Niveau {100 * (1 - P['alpha']):.0f} %. Holm-Intervalle: Niveau "
          "1 − α/3. Festgelegt: Gleichwertigkeit = nicht schlechter als "
          f"−{100 * P['margin']:.0f} Punkte bei Kosten je gelöster Aufgabe unter +{100 * P['cost_limit']:.0f} %; Manipulation gelungen ab "
          f"{100 * P['threshold']:.0f} % später, wissensabhängiger Aufgaben mit passendem Eintrag.", ""]
    # Basis
    L += ["## Datenbasis", ""]
    rows = []
    for a in _arms(res["basis"]):
        b = res["basis"][a]
        o = b["ausgang"]
        rows.append([a, b["ketten"], b["laeufe"], b["spaet"], o.get("gelöst", 0), o.get("gescheitert", 0), o.get("vertragsbruch", 0)])
    L += [table(["Arm", "Ketten", "Läufe", "späte Läufe", "gelöst", "gescheitert", "Vertragsbruch"], rows), ""]
    if notes:
        txt = ", ".join(f"{k.replace('_', ' ')}: {v}" for k, v in notes.items() if v)
        L += [f"Nicht gewertet: {txt or 'nichts'}.", ""]
    # Raten
    L += ["## Lösungsrate je Arm (späte Aufgaben)", "",
          "Je Aufgabe der Anteil gelöster Läufe, je Arm der Mittelwert über die Aufgaben; Vertragsbruch zählt als nicht gelöst.", ""]
    rows = []
    for a in _arms(res["raten"]["alle"]):
        rows.append([a] + [f"{pct(res['raten'][s][a]['rate'])} {ci_pct(res['raten'][s][a]['ci'])} (n={res['raten'][s][a]['aufgaben']})"
                           if a in res["raten"][s] else "–" for s in SUBSETS])
    L += [table(["Arm"] + [s.capitalize() if s != "alle" else "Alle späten" for s in SUBSETS], rows), ""]
    L += ["Klasse I und II sowie die Schichten stehen getrennt nebeneinander; laufen Klasse I und II auseinander, gilt Klasse I als "
          "die sauberere Messung. Die lokalen Aufgaben sind die Gegenprobe zur Hypothese.", ""]
    # Vertragsbruch
    L += ["## Vertragsbruch (getrennt)", ""]
    rows = []
    for a in _arms(res["vertragsbruch"]):
        v = res["vertragsbruch"][a]
        rows.append([a] + [f"{pct(v[s]['anteil'])} (n={v[s]['laeufe']})" if s in v else "–" for s in ("alle", "klasse I", "klasse II")])
    L += [table(["Arm", "Alle späten", "Klasse I", "Klasse II"], rows),
          "", "Anteil der späten Läufe, deren verdeckte Tests gegen die Lösung nicht bauen. Zählt als nicht gelöst; die Spalte zeigt, "
          "ob ein Arm an der Schnittstelle scheitert oder an der Sache.", ""]
    # Kontraste
    L += ["## Festgelegte Kontraste (Holm über drei)", ""]
    for sub in SUBSETS:
        rows_c = res["kontraste"].get(sub)
        if not rows_c:
            continue
        L += [f"### {sub.capitalize() if sub != 'alle' else 'Alle späten Aufgaben'}", ""]
        rows = []
        for r in rows_c:
            rows.append([f"{r['a']} − {r['b']}", r["aufgaben"], pts(r["schaetzung"]), ci_pts(r["ci"]), ci_pts(r["ci_holm"]),
                         num(r["p"], 4), num(r["p_holm"], 4), "ja, " + r["richtung"] if r["holm_verworfen"] else "nein"])
        L += [table(["Kontrast", "Aufgaben", "Unterschied (Punkte)", "95 %-Intervall", "Holm-Intervall", "p", "p (Holm)", "Holm verwirft"],
                    rows), ""]
    # Lernkurve
    lk = res.get("lernkurve") or {}
    L += ["## Lernkurve: Arm × Position", ""]
    if "wechselwirkung" in lk:
        L += [f"Logistisches Modell `gelöst ~ Arm × Position` (feste Effekte, clusterrobuste Standardfehler je Aufgabe; Näherung des "
              f"Modells mit zufälligen Effekten, siehe README), Referenzarm `{lk['referenz']}`, {lk['beobachtungen']} Beobachtungen in "
              f"{lk['aufgaben']} Aufgaben. Position auf 0..1 skaliert; Koeffizient = Änderung der Log-Odds über die ganze Kette im "
              "Vergleich zur Referenz.", ""]
        rows = [[a, num(w["schaetzung"], 2), f"[{w['ci'][0]:.2f}; {w['ci'][1]:.2f}]", num(w.get("p"), 3)] for a, w in lk["wechselwirkung"].items()]
        L += [table(["Arm × Position", "Koeffizient", "95 %-Intervall", "p"], rows), ""]
    else:
        L += [lk.get("hinweis", "nicht berechnet"), ""]
    # Kosten
    L += ["## Kosten je gelöster Aufgabe", ""]
    rows = []
    for a in _arms(res["kosten"]):
        k = res["kosten"][a]
        rows.append([a, k["laeufe"], k["geloest"],
                     num(k.get("USD", {}).get("je_geloest"), 4) if "USD" in k else "–",
                     num(k.get("Token", {}).get("je_geloest"), 0) if "Token" in k else "–"])
    L += [table(["Arm", "späte Läufe", "gelöst", "USD je gelöster", "Token je gelöster"], rows), "",
          "Summe aus Sitzung und Hintergrundarbeit (Collector, Destiller, Gärtner) über die späten Läufe geteilt durch die Zahl der gelösten.", ""]
    L += ["### Gleichwertigkeitsprüfung", ""]
    rows = []
    for g in res["gleichwertigkeit"]:
        k = g["kosten"]
        rows.append([f"{g['a']} − {g['b']}", pts(g["untere_grenze"]), "ja" if g["nicht_schlechter"] else "nein",
                     cost_cell(k),
                     "ja" if g["kosten_ok"] else "nein", "**ja**" if g["gleichwertig"] else "nein"])
    L += [table(["Kontrast", "untere Holm-Grenze (Punkte)", f"nicht schlechter als −{100 * P['margin']:.0f}", "Kosten je gelöster",
                 f"unter +{100 * P['cost_limit']:.0f} %", "gleichwertig"], rows) if rows else "Keine Kontraste.", ""]
    # Manipulation
    man = res["manipulation"]
    L += ["## Manipulationscheck", "",
          "Je Arm aus der passenden Quelle (README, Abschnitt Auswertung). `passend` gegen den echten Diff der Aufgabe; Schwelle "
          f"{100 * P['threshold']:.0f} %.", ""]
    rows = []
    for a in _arms(man["arme"]):
        m = man["arme"][a]
        rows.append([a, m["bereich"], m["laeufe"], pct(m.get("passend")), num(m.get("angekommen_zeichen"), 0), num(m.get("angekommen_eintraege")),
                     pct(m.get("gesucht")), pct(m.get("aufgegriffen_laeufe")), json_inline(m.get("bestaetigung")), m["status"]])
    L += [table(["Arm", "Bereich", "Läufe", "passender Eintrag angekommen", "Zeichen im Kontext", "Einträge", "gesucht", "aufgegriffen",
                 "Zustellung bestätigt", "Manipulation"], rows), ""]
    L += ["Spalten: *gesucht* = Anteil der Läufe mit mindestens einem aktiven Abruf; *aufgegriffen* = Anteil der Läufe, in denen ein "
          "Eintrag im späteren Tun wieder auftaucht (einfache Heuristik, Obergrenze).", ""]
    miss = [r for r in man["laeufe"] if r["manipulation"] == "misslungen"]
    unk = [r for r in man["laeufe"] if r["manipulation"] == "nicht prüfbar"]
    L += [f"Läufe ohne passenden angekommenen Eintrag (**Manipulation misslungen**): {len(miss)} von {len(man['laeufe'])} "
          f"(nicht prüfbar: {len(unk)}).", ""]
    if miss:
        L += ["<details><summary>Läufe mit misslungener Manipulation</summary>", "",
              ", ".join(f"`{r['lauf']}`" for r in miss[:200]) + (" …" if len(miss) > 200 else ""), "", "</details>", ""]
    # Größe je Position
    for a in _arms(man["arme"]):
        pos = man["arme"][a].get("je_position") or []
        if pos:
            L += [f"Gedächtnis im Kontext je Position, `{a}` (Mittel Einträge / Zeichen; fester Vorlauf in Klammern):", "",
                  ", ".join(f"{p['stufe'] + 1}: {p['eintraege']:.1f} / {p['zeichen']:.0f}" + (f" ({p['vorlauf']:.0f})" if p['vorlauf'] else "")
                            for p in pos), ""]
    # Lesart
    L += ["## Lesart je Arm", "",
          "Effekt auf die Hauptmetrik (" + P["effect_subset"] + ") und Manipulation ergeben nach der Tabelle des Konzepts die Aussage.", ""]
    rows = []
    for a in _arms(res["lesart"]):
        r = res["lesart"][a]
        rows.append([a, r["effekt"] or "–", r["manipulation"], r["aussage"], r["quelle"]])
    L += [table(["Arm", "Effekt", "Manipulation", "Aussage", "Quelle des Effekts"], rows), "",
          table(["Effekt", "Manipulation", "Aussage"],
                [["da", "gelungen", "Gedächtnis hilft"], ["nicht da", "gelungen", "Gedächtnis kam an und half nicht"],
                 ["nicht da", "misslungen", "Benchmark sagt nichts über den Nutzen; Befund ist „kam nicht an“"],
                 ["da", "misslungen", "Effekt hat eine andere Ursache; nicht als Gedächtniseffekt berichten"]]), ""]
    return "\n".join(L).rstrip() + "\n"


def cost_cell(k):
    if not k:
        return "–"
    ci = "" if not k["ci"] else f" [{100 * (k['ci'][0] - 1):+.1f}; {100 * (k['ci'][1] - 1):+.1f}] %"
    return f"{100 * (k['verhaeltnis'] - 1):+.1f} %{ci} ({k['einheit']})"


def json_inline(d):
    return ", ".join(f"{k} {v}" for k, v in (d or {}).items()) or "–"
