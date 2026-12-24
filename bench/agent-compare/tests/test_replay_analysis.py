"""Manipulationscheck (manip.json), „passend“, Lesart und Bericht (REQ-890).

Fixture `tests/fixtures/manip/`: gekürzte Transkripte (als `transcript.jsonl.fixture`) der Rauchtest-Läufe (Übungsrepo `tally`, selbst erzeugt, Sitzungskennungen
ersetzt). Wo /var/tmp/agentcmp/smoke888 existiert, laufen dieselben Prüfungen zusätzlich an den vollständigen Transkripten."""
import contextlib
import io
import json
import os
import shutil
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from replay import analysis, cli_report, manip, report  # noqa: E402
from replay.analysis import Obs  # noqa: E402

FIXTURE = Path(__file__).resolve().parent / "fixtures" / "manip"
SMOKE = Path("/var/tmp/agentcmp/smoke888")
DIFF_TOTAL = """diff --git a/tally.go b/tally.go
--- a/tally.go
+++ b/tally.go
@@ -10,3 +10,10 @@ func (c *Counter) Count(word string) int { return c.counts[normalize(word)] }
+func (c *Counter) Total() int {
+\tn := 0
+\tfor _, v := range c.counts {
+\t\tn += v
+\t}
+\treturn n
+}
"""
DIFF_OTHER = """diff --git a/docs/render.py b/docs/render.py
--- a/docs/render.py
+++ b/docs/render.py
@@ -1,2 +1,3 @@
+def paint_background(canvas):
+    return canvas
"""


def make_db(run_dir, session_key, bootstrap=288, relevance=421, frame=56):
    d = Path(run_dir) / "memory" / "files" / "aux" / "gt"
    d.mkdir(parents=True, exist_ok=True)
    con = sqlite3.connect(d / "ghosttree.db")
    con.execute("create table context_delivery_log(id integer primary key, session_key text, via text, kind text, object_id int, chars int)")
    con.execute("create table knowledge(id integer primary key, title text, body text)")
    con.execute("insert into knowledge values (1, 'Merge initializes a nil map, Add does not', 'Merge creates c.counts on a zero Counter.')")
    rows = [(session_key, "bootstrap", "frame", 0, bootstrap), (session_key, "relevance", "knowledge", 1, relevance),
            (session_key, "relevance", "frame", 0, frame), (session_key, "path", "frame", 0, 339)]
    con.executemany("insert into context_delivery_log(session_key, via, kind, object_id, chars) values (?,?,?,?,?)", rows)
    con.commit()
    con.close()


class FixtureCase(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="manip-test-"))
        self.out = self.tmp / "out"
        shutil.copytree(FIXTURE, self.out)
        # Als .fixture eingecheckt: test_replay_privacy verbietet .jsonl im Baum.
        for f in self.out.rglob("transcript.jsonl.fixture"):
            f.rename(f.with_suffix(""))
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def run_dir(self, rid):
        return self.out / "runs" / rid


class ManipFixtureTest(FixtureCase):
    def test_ghosttree_counts_session_start_and_user_prompt_submit(self):
        """AC-890.1: beide Hook-Wege; SessionStart trägt nur den Zeiger (KN-5941), der Inhalt kommt über UserPromptSubmit."""
        make_db(self.run_dir("ghosttree-1-p002-a0"), "sess-0000")
        m = manip.scan_run(self.run_dir("ghosttree-1-p002-a0"), self.out)
        a = m["angekommen"]
        self.assertEqual((a["zeichen"], a["eintraege"], a["zeiger"]), (765, 1, 1))
        self.assertEqual(a["quellen"]["sessionstart"], {"zeichen": 288, "eintraege": 0})
        self.assertEqual(a["quellen"]["userpromptsubmit"], {"zeichen": 477, "eintraege": 1})
        self.assertEqual(m["bestaetigung"]["status"], "bestaetigt")
        self.assertEqual(m["bestaetigung"]["db_eintraege"], [1])
        self.assertGreater(m["nachladen"]["anzahl"], 0)
        self.assertEqual(m["gesucht"]["anzahl"], 0)
        self.assertEqual(m["aufgegriffen"]["eintraege"], 1)
        self.assertIn("c.counts", m["aufgegriffen"]["details"][0]["bezeichner"])

    def test_entries_are_counted_with_and_without_their_number(self):
        old = "- [pitfall|x|2026] Titel A — Text\n  weiter\n- [note|x|2026] Titel B — Text"
        new = old.replace("- [", "- KN-12 [")
        self.assertEqual(len(manip._hook_entries(old)), 2)
        self.assertEqual(manip._hook_entries(new), [e.replace("- [", "- KN-12 [") for e in manip._hook_entries(old)])

    def test_deliveries_not_confirmed_by_the_server_are_flagged(self):
        """KN-4511: das Transkript allein ist kein Beleg."""
        make_db(self.run_dir("ghosttree-1-p002-a0"), "sess-0000", relevance=100)
        m = manip.scan_run(self.run_dir("ghosttree-1-p002-a0"), self.out)
        self.assertEqual(m["bestaetigung"]["status"], "abweichend")
        self.assertEqual(m["bestaetigung"]["db_zeichen"], 444)
        obs = self.obs_from("ghosttree-1-p002-a0", m)
        self.assertIs(analysis.run_passend(obs, analysis.parse_diff(DIFF_TOTAL)), False)

    def test_without_server_database_is_stated(self):
        m = manip.scan_run(self.run_dir("ghosttree-1-p002-a0"), self.out)
        self.assertEqual(m["bestaetigung"]["status"], "ohne_db")
        self.assertEqual(m["angekommen"]["zeichen"], 765)

    def test_md_reads_claude_md_and_notes(self):
        m = manip.scan_run(self.run_dir("md-1-p002-a0"), self.out)
        a = m["angekommen"]
        self.assertGreater(a["geladen_zeichen"], 0)
        self.assertGreater(a["gelesen_zeichen"], 0)  # docs/agent-notes.md per cat
        self.assertEqual(a["zeichen"], a["geladen_zeichen"] + a["gelesen_zeichen"])
        self.assertEqual(a["dateien"][0]["pfad"], "/work/CLAUDE.md")
        self.assertGreaterEqual(m["gesucht"]["anzahl"], 1)
        self.assertEqual(m["bestaetigung"]["status"], "bestaetigt")
        self.assertGreater(m["aufgegriffen"]["eintraege"], 0)

    def test_md_bash_read_counts_only_the_note_file(self):
        """`cat docs/agent-notes.md && cat *.go` liefert mehr als die Notiz: gezählt wird nur ihr Stand zu Sitzungsbeginn."""
        m = manip.scan_run(self.run_dir("md-1-p002-a0"), self.out)
        notes = (self.run_dir("md-1-p001-a0") / "memory/files/work/docs/agent-notes.md").read_text()
        self.assertEqual(m["angekommen"]["gelesen_zeichen"], len(notes))

    def test_native_without_memory_is_zero_and_with_memory_counts(self):
        m = manip.scan_run(self.run_dir("native-1-p002-a0"), self.out)
        self.assertEqual((m["angekommen"]["zeichen"], m["angekommen"]["eintraege"]), (0, 0))
        tx = self.run_dir("native-1-p002-a0") / "transcript.jsonl"
        content = "- [Wortzähler](wort.md) — Merge legt die Map an\n- [Top](top.md) — Gleichstand aufsteigend nach Wort\n"
        ev = {"type": "attachment", "sessionId": "sess-0003", "attachment": {"type": "instructions", "files": [
            {"path": "/home/agent/.claude/projects/-work/memory/MEMORY.md", "type": "AutoMem", "content": content}]}}
        tx.write_text(json.dumps(ev) + "\n" + tx.read_text())
        m = manip.scan_run(self.run_dir("native-1-p002-a0"), self.out)
        self.assertEqual(m["angekommen"]["zeichen"], len(content))
        self.assertEqual(m["angekommen"]["eintraege"], 2)
        self.assertEqual(m["bestaetigung"]["status"], "ohne_schnappschuss")

    def test_native_memory_expected_but_not_loaded_is_flagged(self):
        prev = self.out / "runs" / "native-1-p001-a0"
        (prev / "memory/files/home/.claude/projects/-work/memory").mkdir(parents=True)
        (prev / "memory/files/home/.claude/projects/-work/memory/MEMORY.md").write_text("- [x](x.md) — etwas\n")
        (prev / "meta.json").write_text(json.dumps({"outcome": "gelöst", "chain": "native-1", "index": 1}))
        m = manip.scan_run(self.run_dir("native-1-p002-a0"), self.out)
        self.assertEqual(m["bestaetigung"]["status"], "abweichend")

    def test_vanilla_has_no_memory(self):
        m = manip.scan_run(self.run_dir("vanilla-1-p002-a0"), self.out)
        self.assertEqual(m["angekommen"]["zeichen"], 0)
        self.assertEqual(m["bestaetigung"]["status"], "nicht_anwendbar")

    def test_hostile_inputs_are_not_followed(self):
        rd = self.run_dir("vanilla-1-p002-a0")
        real = self.tmp / "elsewhere.jsonl"
        real.write_text('{"type": "x"}\n')
        (rd / "transcript.jsonl").unlink()
        (rd / "transcript.jsonl").symlink_to(real)
        self.assertIn("fehler", manip.scan_run(rd, self.out))
        (rd / "transcript.jsonl").unlink()
        (rd / "transcript.jsonl").write_text('kein json\n{"type": "attachment", "attachment": "x"}\n[1,2]\n' + '{"type":"user","message":"x"}\n')
        self.assertNotIn("fehler", manip.scan_run(rd, self.out))

    def test_write_all_writes_manip_json_per_run(self):
        n = manip.write_all(self.out)
        self.assertEqual(n, 5)
        for d in (self.out / "runs").iterdir():
            data = manip.load_manip(d)
            self.assertEqual(data["version"], 1)
            self.assertIn("angekommen", data)
        self.assertEqual(manip.write_all(self.out), 0)

    def obs_from(self, rid, m, arm=None, schicht="wissensabhängig", pr=3):
        meta = json.loads((self.run_dir(rid) / "meta.json").read_text())
        return Obs(run_id=rid, arm=arm or meta["arm"], rep=1, chain=meta["chain"], repo="example/tally", pr=pr, index=2, position=3,
                   klasse="II", schicht=schicht, outcome="gelöst", late=True, n_tasks=3, manip=m)


class PassendTest(FixtureCase):
    def test_entry_matches_paths_and_identifiers_of_the_diff(self):
        diff = analysis.parse_diff(DIFF_TOTAL)
        self.assertIn("tally.go", diff["paths"])
        self.assertTrue(analysis.entry_matches("Siehe tally.go für die Normalisierung", diff))
        self.assertTrue(analysis.entry_matches("`c.counts` wird nie nil", diff))
        self.assertTrue(analysis.entry_matches("Die Methode Total summiert alles", diff))
        commented = analysis.parse_diff("+++ b/x.go\n+// Count liefert die Anzahl der Wörter\n+func Zaehle() {}\n")
        self.assertFalse(analysis.entry_matches("Die Anzahl der Wörter ist wichtig", commented))
        self.assertFalse(analysis.entry_matches("Die Farbe des Hintergrunds ist blau", diff))

    def test_run_without_matching_entry_is_manipulation_failed(self):
        """AC-890.3: kein passender Eintrag angekommen -> Manipulation misslungen, je Lauf und je Arm."""
        make_db(self.out / "runs" / "ghosttree-1-p002-a0", "sess-0000")
        m = manip.scan_run(self.out / "runs" / "ghosttree-1-p002-a0", self.out)
        o = ManipFixtureTest.obs_from(self, "ghosttree-1-p002-a0", m)
        res = analysis.manipulation([o], {("example/tally", 3): DIFF_OTHER}, 0.6)
        self.assertEqual(res["laeufe"][0]["manipulation"], "misslungen")
        self.assertEqual(res["arme"]["ghosttree"]["status"], "misslungen")
        res = analysis.manipulation([o], {("example/tally", 3): DIFF_TOTAL}, 0.6)
        self.assertEqual(res["laeufe"][0]["manipulation"], "gelungen")
        self.assertEqual(res["arme"]["ghosttree"]["status"], "gelungen")

    def test_without_diff_the_manipulation_is_not_checkable_never_succeeded(self):
        m = manip.scan_run(self.out / "runs" / "md-1-p002-a0", self.out)
        o = ManipFixtureTest.obs_from(self, "md-1-p002-a0", m)
        res = analysis.manipulation([o], None, 0.6)
        self.assertEqual(res["arme"]["md"]["status"], "nicht prüfbar")
        self.assertEqual(res["laeufe"][0]["manipulation"], "nicht prüfbar")

    def test_threshold_is_sixty_percent_of_late_knowledge_tasks(self):
        def mk(i, match):
            text = "tally.go ändert sich" if match else "nichts zum Thema"
            m = {"angekommen": {"zeichen": 10, "eintraege": 1}, "gesucht": {"anzahl": 0}, "aufgegriffen": {"eintraege": 0, "von": 1},
                 "bestaetigung": {"status": "bestaetigt"}, "eintraege": [{"quelle": "geladen", "id": None, "text": text}]}
            return Obs(f"r{i}", "md", 1, "md-1", "example/tally", i, i, i, "II", "wissensabhängig", "gelöst", True, 10, manip=m)
        diffs = {("example/tally", i): DIFF_TOTAL for i in range(5)}
        three = analysis.manipulation([mk(i, i < 3) for i in range(5)], diffs, 0.6)["arme"]["md"]
        two = analysis.manipulation([mk(i, i < 2) for i in range(5)], diffs, 0.6)["arme"]["md"]
        self.assertEqual((three["status"], round(three["passend"], 2)), ("gelungen", 0.6))
        self.assertEqual((two["status"], round(two["passend"], 2)), ("misslungen", 0.4))

    def test_diff_from_a_private_directory(self):
        d = self.tmp / "diffs"
        d.mkdir()
        (d / "3.diff").write_text(DIFF_TOTAL)
        o = ManipFixtureTest.obs_from(self, "md-1-p002-a0", None)
        self.assertIn("tally.go", analysis.find_diff(d, o)["paths"])
        self.assertIsNone(analysis.find_diff(d, ManipFixtureTest.obs_from(self, "md-1-p002-a0", None, pr=9)))


def synthetic_obs(arms, n_tasks=9, chains=2, solved=lambda arm, t, c: 1, match=True):
    out = []
    for arm in arms:
        for c in range(chains):
            for t in range(n_tasks):
                text = "tally.go Total" if match else "nichts"
                m = None if arm in ("vanilla", "orakel") else {
                    "angekommen": {"zeichen": 100, "eintraege": 1}, "gesucht": {"anzahl": 0}, "aufgegriffen": {"eintraege": 0, "von": 1},
                    "bestaetigung": {"status": "bestaetigt"}, "eintraege": [{"quelle": "geladen", "id": None, "text": text}]}
                out.append(Obs(f"{arm}-{c}-{t}", arm, c, f"{arm}-{c}", "example/tally", t + 1, t, t + 1, "II" if t % 2 else "I",
                               "wissensabhängig" if t % 3 else "lokal", "gelöst" if solved(arm, t, c) else "gescheitert",
                               t >= n_tasks // 3, n_tasks, cost=0.01, tokens=1000, manip=m))
    return out


class LesartTest(unittest.TestCase):
    ARMS = ("vanilla", "native", "md", "ghosttree", "ghosttree+native")

    def lesart(self, effect, match):
        def solved(arm, t, c):
            return 1 if arm.startswith("ghosttree") and effect else (t + c) % 2 == 0
        obs = synthetic_obs(self.ARMS, n_tasks=30, chains=3, solved=solved, match=match)
        diffs = {("example/tally", i): DIFF_TOTAL for i in range(1, 31)}
        return analysis.analyze(obs, diffs, boot=400)["lesart"]["ghosttree"]

    def test_table_of_the_concept_per_arm(self):
        """AC-890.3: Effekt da/nicht da x Manipulation gelungen/misslungen."""
        a = self.lesart(True, True)
        self.assertEqual((a["effekt"], a["manipulation"], a["aussage"]), ("positiv", "gelungen", "Gedächtnis hilft"))
        a = self.lesart(False, True)
        self.assertEqual((a["effekt"], a["manipulation"], a["aussage"]), ("keiner", "gelungen", "Gedächtnis kam an und half nicht"))
        a = self.lesart(False, False)
        self.assertEqual((a["effekt"], a["manipulation"]), ("keiner", "misslungen"))
        self.assertIn("kam nicht an", a["aussage"])
        a = self.lesart(True, False)
        self.assertEqual((a["effekt"], a["manipulation"]), ("positiv", "misslungen"))
        self.assertIn("andere Ursache", a["aussage"])


class ReportTest(unittest.TestCase):
    def test_report_from_synthetic_results(self):
        """AC-890.4: Bericht mit Rate je Arm, Kontrasten mit Holm, Klasse und Schicht, Vertragsbruch, Kosten."""
        arms = ("vanilla", "native", "md", "ghosttree", "ghosttree+native", "orakel")
        obs = synthetic_obs(arms, n_tasks=12, chains=3, solved=lambda a, t, c: a == "ghosttree" or (t + c) % 3 == 0)
        obs[3].outcome = "vertragsbruch"
        res = analysis.analyze(obs, {("example/tally", i): DIFF_TOTAL for i in range(1, 13)}, boot=300)
        text = report.render(res, {"infra": 2})
        for needle in ("## Lösungsrate je Arm", "Klasse I", "Wissensabhängig", "Lokal", "## Vertragsbruch", "Holm-Intervall",
                       "ghosttree − native", "ghosttree+native − native", "ghosttree − md", "## Kosten je gelöster Aufgabe",
                       "Gleichwertigkeitsprüfung", "## Manipulationscheck", "## Lesart je Arm", "## Lernkurve", "infra: 2"):
            self.assertIn(needle, text)
        self.assertGreater(res["vertragsbruch"]["vanilla"]["alle"]["laeufe"], 0)

    def test_cli_report_from_a_run_directory(self):
        tmp = Path(tempfile.mkdtemp(prefix="report-test-"))
        self.addCleanup(shutil.rmtree, tmp, True)
        n = 6
        tasks = []
        for i in range(n):
            tasks.append({"repo": "example/x", "pr": i + 1, "base": f"{i:040x}", "merge": f"{i + 100:040x}", "position": i + 1,
                          "klasse": "I", "schicht": "wissensabhängig" if i % 2 else "lokal", "prompt": f"Aufgabe {i}"})
        (tmp / "tasks.jsonl").write_text("".join(json.dumps(t) + "\n" for t in tasks))
        for arm in ("vanilla", "native", "md", "ghosttree", "ghosttree+native"):
            for rep in (1, 2):
                for i in range(n):
                    rid = f"{arm.replace('+', '-')}-{rep}-p{i:03d}-a0"
                    d = tmp / "out" / "runs" / rid
                    d.mkdir(parents=True)
                    (d / "meta.json").write_text(json.dumps({
                        "run_id": rid, "status": "ok", "repo": "example/x", "arm": arm, "rep": rep, "chain": f"{arm}-{rep}", "index": i,
                        "position": i + 1, "pr": i + 1, "klasse": "I", "schicht": tasks[i]["schicht"],
                        "outcome": "gelöst" if (i + rep) % 2 else "vertragsbruch" if i == 4 else "gescheitert",
                        "isolation_sha256": "ab" * 32, "started": float(i),
                        "usage": {"session": {"cost_usd": 0.01}, "background": {"cost_usd": None}}}))
        diffs = tmp / "diffs"
        diffs.mkdir()
        for i in range(n):
            (diffs / f"{i + 1}.diff").write_text(DIFF_TOTAL)
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = cli_report.run(cli_args(["report", "--runs", str(tmp / "out"), "--tasks", str(tmp / "tasks.jsonl"),
                                          "--diffs", str(diffs), "--boot", "200", "--json", str(tmp / "r.json")]))
        self.assertEqual(rc, 0)
        text = buf.getvalue()
        self.assertIn("# Auswertung des sequenziellen PR-Replays", text)
        self.assertIn("ghosttree − native", text)
        self.assertIn("Manipulation misslungen", text)  # ohne Transkripte kein angekommener Eintrag
        self.assertTrue(json.loads((tmp / "r.json").read_text())["kontraste"])
        self.assertTrue((tmp / "out" / "runs" / "vanilla-1-p000-a0" / "manip.json").exists())

    def test_runs_without_isolation_protocol_do_not_count(self):
        tmp = Path(tempfile.mkdtemp(prefix="iso-test-"))
        self.addCleanup(shutil.rmtree, tmp, True)
        (tmp / "tasks.jsonl").write_text(json.dumps({"repo": "example/x", "pr": 1, "base": "0" * 40, "merge": "1" * 40, "position": 1,
                                                     "klasse": "I", "schicht": "lokal", "prompt": "x"}) + "\n")
        from replay.schema import load_tasks
        d = tmp / "out" / "runs" / "vanilla-1-p000-a0"
        d.mkdir(parents=True)
        (d / "meta.json").write_text(json.dumps({"run_id": "v", "status": "ok", "repo": "example/x", "arm": "vanilla", "chain": "vanilla-1",
                                                 "pr": 1, "index": 0, "outcome": "gelöst", "isolation_sha256": None}))
        obs, notes = analysis.load_runs([tmp / "out"], load_tasks(tmp / "tasks.jsonl"))
        self.assertEqual((obs, notes["ohne_isolation"]), ([], 1))
        obs, _ = analysis.load_runs([tmp / "out"], load_tasks(tmp / "tasks.jsonl"), require_isolation=False)
        self.assertEqual(len(obs), 1)


def cli_args(argv):
    import argparse
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd")
    cli_report.add_parsers(sub)
    return ap.parse_args(argv)


@unittest.skipUnless((SMOKE / "out-gt-approve").is_dir(), "Rauchtest-Läufe nicht vorhanden")
class SmokeRunsTest(unittest.TestCase):
    """AC-890.1 an den echten, vollständigen Transkripten des Rauchtests (REQ-888)."""

    def scan(self, out, rid):
        return manip.scan_run(SMOKE / out / "runs" / rid, SMOKE / out)

    def test_ghosttree_arm(self):
        for rid, chars, entries in (("ghosttree-1-p000-a0", 0, 0), ("ghosttree-1-p001-a0", 0, 0), ("ghosttree-1-p002-a0", 765, 1)):
            m = self.scan("out-gt-approve", rid)
            self.assertEqual((m["angekommen"]["zeichen"], m["angekommen"]["eintraege"]), (chars, entries), rid)
            self.assertEqual(m["bestaetigung"]["status"], "bestaetigt", rid)  # gegen context_delivery_log des Servers der Kette
        m = self.scan("out-gt-approve", "ghosttree-native-1-p001-a0")
        self.assertEqual((m["angekommen"]["zeichen"], m["angekommen"]["eintraege"], m["angekommen"]["zeiger"]), (280, 0, 1))

    def test_other_arms(self):
        self.assertEqual(self.scan("out-rest", "native-1-p002-a0")["angekommen"]["zeichen"], 0)
        self.assertEqual(self.scan("out-vanilla", "vanilla-1-p002-a0")["angekommen"]["zeichen"], 0)
        md = self.scan("out-rest", "md-1-p002-a0")
        self.assertGreater(md["angekommen"]["geladen_zeichen"], 0)
        self.assertGreater(md["angekommen"]["zeichen"], md["angekommen"]["geladen_zeichen"])


if __name__ == "__main__":
    unittest.main()
