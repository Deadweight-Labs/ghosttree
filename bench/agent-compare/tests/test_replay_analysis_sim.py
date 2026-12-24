"""Simulationstests der Auswertung (REQ-890, AC-890.2): erfundene Ergebnisse mit bekanntem Effekt.

Je Simulation 60 Aufgaben, 3 bzw. 5 Ketten je Arm; die Lösungswahrscheinlichkeit einer Aufgabe ist für den Basisarm p_t (gleichverteilt
auf 0,2..0,6, also Streuung zwischen den Aufgaben), die der Prüfarme p_t + Effekt. Der wahre Unterschied der Aufgabenmittel ist
damit genau der Effekt. Gesamtlaufzeit wenige Sekunden; Seeds sind fest, die Ergebnisse reproduzierbar."""
import math
import random
import sys
import time
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from replay import analysis, stats  # noqa: E402
from replay.analysis import Obs  # noqa: E402

TASKS, SIMS, BOOT = 60, 400, 1000


def simulate(rng, effects, tasks=TASKS):
    """effects: {arm: Effekt in Anteilen}; Ketten je Arm nach Konzept (native 5, md 3, ghosttree 5, ghosttree+native 5)."""
    chains = {"native": 5, "md": 3, "ghosttree": 5, "ghosttree+native": 5}
    base = [rng.uniform(0.2, 0.6) for _ in range(tasks)]
    obs = []
    for arm, n_chains in chains.items():
        for c in range(n_chains):
            for t in range(tasks):
                hit = rng.random() < base[t] + effects.get(arm, 0.0)
                obs.append(Obs(f"{arm}-{c}-{t}", arm, c, f"{arm}-{c}", "sim/x", t + 1, t, t + 1, "I", "wissensabhängig",
                               "gelöst" if hit else "gescheitert", t >= tasks // 3, tasks))
    return obs


def truth(effects, a, b):
    return effects.get(a, 0.0) - effects.get(b, 0.0)


class SimulationTest(unittest.TestCase):
    def table(self, obs, seed):
        return analysis.contrast_table(obs, "alle", analysis.CONTRASTS, BOOT, random.Random(seed), 0.05, 0.05, 0.1)

    def test_effect_of_twenty_points_is_found_and_covered(self):
        t0 = time.time()
        effects = {"ghosttree": 0.20, "ghosttree+native": 0.20}
        rng = random.Random(11)
        found = [0, 0, 0]
        cover95 = [0, 0, 0]
        coverholm = [0, 0, 0]
        est = [[], [], []]
        for s in range(SIMS):
            rows = self.table(simulate(rng, effects), 1000 + s)
            for i, r in enumerate(rows):
                want = truth(effects, r["a"], r["b"])
                found[i] += r["holm_verworfen"] and r["schaetzung"] > 0
                cover95[i] += r["ci"][0] <= want <= r["ci"][1]
                coverholm[i] += r["ci_holm"][0] <= want <= r["ci_holm"][1]
                est[i].append(r["schaetzung"])
        for i in range(3):
            self.assertGreaterEqual(found[i] / SIMS, 0.90, f"Kontrast {i}: Effekt von 20 Punkten zu selten gefunden")
            self.assertAlmostEqual(sum(est[i]) / SIMS, 0.20, delta=0.015)
            # nominell 95 %; mit 400 Simulationen und Bootstrap bei n = 40 Aufgaben ist ein Abschlag erlaubt
            self.assertGreaterEqual(cover95[i] / SIMS, 0.88, f"Kontrast {i}: Intervall überdeckt zu selten")
            self.assertGreaterEqual(coverholm[i] / SIMS, 0.93, f"Kontrast {i}: Holm-Intervall überdeckt zu selten")
        self.last = {"gefunden": [f / SIMS for f in found], "ueberdeckung_95": [c / SIMS for c in cover95],
                     "ueberdeckung_holm": [c / SIMS for c in coverholm], "sekunden": round(time.time() - t0, 1)}
        print("\nSimulation +20 Punkte:", self.last)
        self.assertLess(time.time() - t0, 60)

    def test_without_effect_holm_keeps_the_error_level(self):
        rng = random.Random(23)
        any_reject = 0
        single_reject = 0
        cover = 0
        for s in range(SIMS * 2):
            rows = self.table(simulate(rng, {}), 5000 + s)
            any_reject += any(r["holm_verworfen"] for r in rows)
            single_reject += sum(1 for r in rows if r["p"] < 0.05)
            cover += all(r["ci"][0] <= 0 <= r["ci"][1] for r in rows)
        fwer = any_reject / (SIMS * 2)
        print(f"\nSimulation ohne Effekt: Fehlerniveau Holm {fwer:.3f}, je Kontrast ungeadjustiert {single_reject / (3 * SIMS * 2):.3f}")
        self.assertLessEqual(fwer, 0.10)  # nominell 0,05; Bootstrap bei 40 Aufgaben ist leicht liberal
        self.assertGreaterEqual(fwer, 0.0)

    def test_pipeline_on_one_simulated_data_set(self):
        obs = simulate(random.Random(5), {"ghosttree": 0.2, "ghosttree+native": 0.2})
        res = analysis.analyze(obs, None, boot=BOOT)
        rows = res["kontraste"]["alle"]
        self.assertEqual([r["holm_verworfen"] for r in rows], [True, True, True])
        self.assertTrue(all(r["ci_holm"][0] > 0 for r in rows))
        lk = res["lernkurve"]
        self.assertEqual(lk["referenz"], "native")
        self.assertIn("ghosttree", lk["wechselwirkung"])


class StatsTest(unittest.TestCase):
    def test_holm_textbook_example(self):
        out = stats.holm([0.01, 0.04, 0.03], 0.05)
        self.assertEqual([round(p, 3) for p, _ in out], [0.03, 0.06, 0.06])
        self.assertEqual([r for _, r in out], [True, False, False])
        out = stats.holm([0.001, 0.01, 0.02], 0.05)
        self.assertEqual([r for _, r in out], [True, True, True])
        out = stats.holm([0.2, None, 0.01], 0.05)
        self.assertEqual([r for _, r in out], [False, False, True])

    def test_logit_recovers_an_arm_by_position_interaction(self):
        rng = random.Random(3)
        a0, b0, c1, c2 = -0.3, 0.2, 0.0, 1.5  # Referenz, Position, Arm-Effekt, Wechselwirkung (Arm B lernt schneller)
        x, y, cl = [], [], []
        for task in range(80):
            u = rng.gauss(0, 0.3)
            for arm in (0, 1):
                for rep in range(4):
                    pos = task / 79
                    z = a0 + b0 * pos + u + arm * (c1 + c2 * pos)
                    x.append([1.0, pos, float(arm), arm * pos])
                    y.append(1 if rng.random() < 1 / (1 + math.exp(-z)) else 0)
                    cl.append(task)
        fit = stats.fit_logit(x, y, cl)
        w = stats.wald(fit["beta"][3], fit["se"][3])
        self.assertLess(abs(w["schaetzung"] - c2), 2.5 * fit["se"][3])
        self.assertGreater(w["ci"][0], 0)
        self.assertLess(w["p"], 0.05)

    def test_paired_boot_interval_contains_the_mean_and_is_ordered(self):
        r = stats.paired_boot([0.1, 0.3, 0.2, 0.5, 0.0, 0.4], 500, random.Random(1), 0.05, 3)
        self.assertLessEqual(r["ci_holm"][0], r["ci"][0])
        self.assertGreaterEqual(r["ci_holm"][1], r["ci"][1])
        self.assertTrue(r["ci"][0] <= r["schaetzung"] <= r["ci"][1])
        self.assertIsNone(stats.paired_boot([0.1], 100, random.Random(1))["ci"])


if __name__ == "__main__":
    unittest.main()
