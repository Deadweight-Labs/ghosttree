"""Statistik des Replays in reinem Python (Standardbibliothek): Bootstrap über Aufgaben, Holm, logistische Regression.

numpy, scipy und statsmodels sind auf den Zielrechnern nicht vorhanden; nichts hier braucht sie.

Bootstrap
  `paired_boot` zieht Aufgaben mit Zurücklegen (Cluster: Aufgabe) und liefert die Verteilung des mittleren Unterschieds.
  Das Intervall ist das Perzentilintervall, der p-Wert der zweiseitige Perzentil-p-Wert ((Anzahl auf der anderen Seite von 0 + 1) /
  (B + 1), verdoppelt, höchstens 1).

Holm
  Über die festgelegten Kontraste (hier drei): sortierte p-Werte, Schwelle α/(m−i+1), Absteigen bis zum ersten Nicht-Verwerfen;
  angepasste p-Werte nach Holm (monoton). Das „Holm-Intervall“ ist das Intervall zum Niveau 1−α/m (Bonferroni-Niveau, simultan
  gültig, also konservativer als nötig); die Entscheidung trifft der Holm-Test, nicht das Intervall.

Lernkurve
  Das Konzept nennt `gelöst ~ Arm × Position + (1 | Aufgabe) + (1 | Kette)`. Ohne statsmodels ist ein Modell mit zufälligen Effekten
  nicht sauber zu bauen; die dokumentierte Näherung ist die logistische Regression mit festen Effekten `gelöst ~ Arm × Position`
  (Position auf 0..1 skaliert), geschätzt per IRLS mit kleinem Ridge-Zuschlag (λ = 0,01 auf allen Koeffizienten außer dem
  Achsenabschnitt, gegen Trennung) und mit clusterrobusten Standardfehlern (Sandwich, Cluster: Aufgabe, Korrektur G/(G−1)).
  Die Cluster-Standardfehler fangen die Abhängigkeit innerhalb einer Aufgabe ab, die das Zufallsintercept der Aufgabe modellieren
  würde; die Abhängigkeit innerhalb einer Kette bleibt unberücksichtigt (die Intervalle sind dort eher zu eng)."""
from __future__ import annotations

import math
import random


def mean(xs):
    xs = list(xs)
    return sum(xs) / len(xs) if xs else float("nan")


def quantile(sorted_xs, q):
    """Perzentil mit linearer Interpolation; sorted_xs aufsteigend, nicht leer."""
    n = len(sorted_xs)
    pos = q * (n - 1)
    lo = int(math.floor(pos))
    hi = min(lo + 1, n - 1)
    return sorted_xs[lo] + (sorted_xs[hi] - sorted_xs[lo]) * (pos - lo)


def boot_means(values, boot, rng):
    """Verteilung des Mittels bei Ziehen mit Zurücklegen (Liste der Länge boot)."""
    n = len(values)
    out = []
    for _ in range(boot):
        out.append(sum(rng.choices(values, k=n)) / n)
    return out


def paired_boot(diffs, boot, rng, alpha=0.05, m=1):
    """diffs: Unterschied je Aufgabe. Liefert Schätzung, Intervall (1−α), Holm-Intervall (1−α/m), p-Wert, n. Weniger als zwei
    Aufgaben: alles None außer n."""
    n = len(diffs)
    if n < 2:
        return {"n": n, "schaetzung": mean(diffs) if n else None, "ci": None, "ci_holm": None, "p": None}
    dist = sorted(boot_means(list(diffs), boot, rng))
    le = sum(1 for x in dist if x <= 0)
    ge = sum(1 for x in dist if x >= 0)
    p = min(1.0, 2 * (min(le, ge) + 1) / (boot + 1))
    return {"n": n, "schaetzung": mean(diffs),
            "ci": (quantile(dist, alpha / 2), quantile(dist, 1 - alpha / 2)),
            "ci_holm": (quantile(dist, alpha / (2 * m)), quantile(dist, 1 - alpha / (2 * m))),
            "p": p}


def holm(pvalues, alpha=0.05):
    """Holm-Verfahren. pvalues: Liste (None erlaubt, zählt nicht mit). Liefert [(p_angepasst, verworfen)] in Eingabereihenfolge."""
    idx = [i for i, p in enumerate(pvalues) if p is not None]
    m = len(idx)
    order = sorted(idx, key=lambda i: pvalues[i])
    adj, reject = {}, {}
    running, still = 0.0, True
    for rank, i in enumerate(order):
        a = min(1.0, (m - rank) * pvalues[i])
        running = max(running, a)
        adj[i] = running
        if still and pvalues[i] <= alpha / (m - rank):
            reject[i] = True
        else:
            still = False
            reject[i] = False
    return [(adj.get(i), reject.get(i, False)) for i in range(len(pvalues))]


# ---------------------------------------------------------------- logistische Regression
def solve(a, b):
    """Löst a x = b (a quadratisch, Liste von Listen) per Gauß mit Spaltenpivot. ValueError bei singulärer Matrix."""
    n = len(a)
    m = [row[:] + [b[i]] for i, row in enumerate(a)]
    for c in range(n):
        piv = max(range(c, n), key=lambda r: abs(m[r][c]))
        if abs(m[piv][c]) < 1e-12:
            raise ValueError("singuläre Matrix")
        m[c], m[piv] = m[piv], m[c]
        for r in range(c + 1, n):
            f = m[r][c] / m[c][c]
            if f:
                for k in range(c, n + 1):
                    m[r][k] -= f * m[c][k]
    x = [0.0] * n
    for r in range(n - 1, -1, -1):
        x[r] = (m[r][n] - sum(m[r][k] * x[k] for k in range(r + 1, n))) / m[r][r]
    return x


def invert(a):
    n = len(a)
    cols = [solve(a, [1.0 if i == j else 0.0 for i in range(n)]) for j in range(n)]
    return [[cols[j][i] for j in range(n)] for i in range(n)]


def _sigmoid(z):
    if z >= 0:
        return 1.0 / (1.0 + math.exp(-z))
    e = math.exp(z)
    return e / (1.0 + e)


def fit_logit(x, y, clusters=None, ridge=0.01, iters=50, tol=1e-8):
    """Logistische Regression. x: Zeilen (erste Spalte = Achsenabschnitt), y: 0/1. Liefert {beta, se, cov} mit clusterrobusten
    Standardfehlern, wenn clusters (gleiche Länge) gegeben ist, sonst mit den Modell-Standardfehlern."""
    n, p = len(x), len(x[0])
    beta = [0.0] * p
    pen = [0.0] + [ridge] * (p - 1)
    for _ in range(iters):
        hess = [[0.0] * p for _ in range(p)]
        grad = [0.0] * p
        for xi, yi in zip(x, y):
            mu = _sigmoid(sum(b * v for b, v in zip(beta, xi)))
            w = max(mu * (1 - mu), 1e-9)
            for j in range(p):
                grad[j] += (yi - mu) * xi[j]
                xj = xi[j] * w
                for k in range(j, p):
                    hess[j][k] += xj * xi[k]
        for j in range(p):
            grad[j] -= pen[j] * beta[j]
            hess[j][j] += pen[j]
            for k in range(j):
                hess[j][k] = hess[k][j]
        step = solve(hess, grad)
        beta = [b + s for b, s in zip(beta, step)]
        if max(abs(s) for s in step) < tol:
            break
    mus = [_sigmoid(sum(b * v for b, v in zip(beta, xi))) for xi in x]
    hess = [[0.0] * p for _ in range(p)]
    for xi, mu in zip(x, mus):
        w = max(mu * (1 - mu), 1e-9)
        for j in range(p):
            for k in range(p):
                hess[j][k] += w * xi[j] * xi[k]
    for j in range(p):
        hess[j][j] += pen[j]
    bread = invert(hess)
    if clusters is None:
        cov = bread
    else:
        groups = {}
        for xi, yi, mu, g in zip(x, y, mus, clusters):
            s = groups.setdefault(g, [0.0] * p)
            for j in range(p):
                s[j] += (yi - mu) * xi[j]
        meat = [[0.0] * p for _ in range(p)]
        for s in groups.values():
            for j in range(p):
                for k in range(p):
                    meat[j][k] += s[j] * s[k]
        gcount = len(groups)
        corr = gcount / (gcount - 1) if gcount > 1 else 1.0
        cov = [[0.0] * p for _ in range(p)]
        for j in range(p):
            for k in range(p):
                cov[j][k] = corr * sum(bread[j][a] * meat[a][b] * bread[b][k] for a in range(p) for b in range(p))
    se = [math.sqrt(max(cov[j][j], 0.0)) for j in range(p)]
    return {"beta": beta, "se": se, "cov": cov, "n": n, "cluster": len(set(clusters)) if clusters is not None else None}


def normal_cdf(z):
    return 0.5 * (1 + math.erf(z / math.sqrt(2)))


def wald(beta, se, level=0.95):
    z = {0.95: 1.959964, 0.99: 2.575829}.get(level)
    if z is None:
        z = 1.959964
    if se <= 0:
        return {"schaetzung": beta, "ci": (beta, beta), "p": None}
    zz = beta / se
    return {"schaetzung": beta, "se": se, "ci": (beta - z * se, beta + z * se), "p": 2 * (1 - normal_cdf(abs(zz)))}


def make_rng(seed):
    return random.Random(seed)
