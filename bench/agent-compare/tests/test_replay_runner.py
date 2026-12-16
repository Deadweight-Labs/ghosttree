"""Kettenlauf: Basis-Commit je Aufgabe, Wiederaufnahme, Erhalt der Agentenarbeit, Infrastruktur-Ausgänge."""
import json
import subprocess
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from replay_testkit import ReplayCase, git  # noqa: F401  (setzt sys.path und Umgebung)

from replay.gitstate import ReplayIntegrityError, prepare_clone, verify_clone
from replay.mocks import MockAgent, MockGrader
from replay.schema import FAILED, INFRA, SOLVED


class DryChainTest(ReplayCase):
    def test_every_task_starts_on_its_base_and_no_later_object_exists(self):
        """AC-883.1"""
        agent = MockAgent()
        st = self.runner("vanilla", agent).run()
        self.assertEqual((st["status"], st["position"]), ("done", 5 + 1))
        self.assertEqual(len(agent.sessions), 6)
        for task, seen in zip(self.tasks, agent.sessions):
            self.assertEqual(seen["head"], task.base)
            self.assertEqual(seen["refs"], ["refs/heads/main"])
        # unabhängig vom Runner nachgeprüft: frischer Klon je Aufgabe über den Spiegel
        for i, task in enumerate(self.tasks):
            work = self.out / f"check{i}"
            prepare_clone(self.mirror, task, work)
            for later in self.tasks[i:]:
                r = subprocess.run(["git", "cat-file", "-e", later.merge], cwd=work, capture_output=True)
                self.assertNotEqual(r.returncode, 0, f"Merge von PR {later.pr} ist im Klon von PR {task.pr}")
            self.assertEqual(git(work, "for-each-ref", "--format=%(refname) %(objectname)"), f"refs/heads/main {task.base}")
            self.assertNotIn(str(self.mirror), (work / ".git" / "config").read_text())
            self.assertFalse((work / ".git" / "FETCH_HEAD").exists())

    def test_the_base_contains_what_was_merged_between_two_prs(self):
        """Der direkte Commit zwischen PR 1 und PR 2 steckt in base_2, aber nicht der Merge von PR 1 selbst wegzudenken: er ist Vorfahre."""
        agent = MockAgent()
        self.runner("vanilla", agent).run(stop_at=2)
        self.assertEqual(agent.sessions[1]["head"], self.tasks[1].base)
        work = self.out / "w"
        prepare_clone(self.mirror, self.tasks[1], work)
        self.assertIn("Stand nach PR 1", (work / "README.md").read_text())
        self.assertTrue((work / "feature1.go").exists())
        self.assertFalse((work / "feature2.go").exists())

    def test_verify_clone_rejects_a_clone_with_a_foreign_ref_or_a_later_merge(self):
        work = self.out / "w"
        prepare_clone(self.mirror, self.tasks[2], work)
        verify_clone(work, self.tasks[2], self.tasks)
        git(work, "tag", "spaeter")
        with self.assertRaises(ReplayIntegrityError):
            verify_clone(work, self.tasks[2], self.tasks)
        git(work, "tag", "-d", "spaeter")
        git(work, "-c", "protocol.file.allow=always", "fetch", "-q", "--no-tags", str(self.mirror), self.tasks[2].merge)
        with self.assertRaises(ReplayIntegrityError) as cm:
            verify_clone(work, self.tasks[2], self.tasks)
        self.assertIn("Merge", str(cm.exception))


class ResumeTest(ReplayCase):
    def test_an_interrupted_chain_continues_at_the_same_position(self):
        """AC-883.3"""
        agent = MockAgent(script={(3, 1): "crash"})
        with self.assertRaises(RuntimeError):
            self.runner("native", agent).run()
        state = json.loads((self.out / "chains" / "native-1" / "state.json").read_text())
        self.assertEqual((state["position"], state["status"], len(state["steps"])), (2, "running", 2))
        self.assertEqual([s["pr"] for s in state["steps"]], [1, 2])
        self.assertIsNone(state["current"])
        self.assertEqual(len(state["aborted_runs"]), 1)
        # neuer Prozess: neue Objekte, derselbe Ausgabeort
        again = MockAgent()
        st = self.runner("native", again).run()
        self.assertEqual([s["pr"] for s in again.sessions], [3, 4, 5, 6])  # 1 und 2 laufen nicht noch einmal
        self.assertEqual((st["status"], st["position"]), ("done", 6))
        self.assertEqual(again.sessions[0]["head"], self.tasks[2].base)
        self.assertIn("gelernt in PR 2", again.sessions[0]["memory"]["home/memory"])
        self.assertNotIn("gelernt in PR 3", again.sessions[0]["memory"].get("home/memory", ""))
        self.assertEqual(len(st["runs"]), len(set(st["runs"])))

    def test_state_json_holds_position_snapshots_and_run_ids(self):
        self.runner("md", MockAgent()).run(stop_at=3)
        st = json.loads((self.out / "chains" / "md-1" / "state.json").read_text())
        self.assertEqual(st["position"], 3)
        self.assertEqual(len(st["steps"]), 3)
        for step in st["steps"]:
            self.assertTrue((self.out / step["memory_snapshot"] / "manifest.json").is_file())
            self.assertIn(step["run_id"], st["runs"])
        self.assertEqual(st["memory_snapshot"], st["steps"][-1]["memory_snapshot"])

    def test_resume_with_a_different_task_list_is_refused(self):
        from replay.chain_state import StateMismatch
        self.runner("vanilla", MockAgent()).run(stop_at=1)
        with self.assertRaises(StateMismatch):
            self.runner("vanilla", MockAgent(), tasks=self.tasks[:5]).run()

    def test_a_hard_killed_run_is_salvaged_on_resume(self):
        """Kein Handler lief (Prozess beendet): der nächste Start sichert den liegengebliebenen Klon als Patch."""
        agent = MockAgent(script={(2, 1): "crash"})
        with self.assertRaises(RuntimeError):
            self.runner("vanilla", agent).run()
        (run,) = [r for r, m in self.metas().items() if m["status"] == "aborted"]
        run_dir = self.out / "runs" / run
        (run_dir / "aborted.patch").unlink()
        meta = json.loads((run_dir / "meta.json").read_text())
        meta["status"] = "started"
        (run_dir / "meta.json").write_text(json.dumps(meta))
        sp = self.out / "chains" / "vanilla-1" / "state.json"
        st = json.loads(sp.read_text())
        st["current"], st["aborted_runs"] = {"index": 1, "run_id": run}, []
        sp.write_text(json.dumps(st))
        self.runner("vanilla", MockAgent()).run(stop_at=1 + 1)
        self.assertIn("halbfertig.txt", (run_dir / "aborted.patch").read_text())
        self.assertEqual(json.loads((run_dir / "meta.json").read_text())["status"], "aborted")


class PreservationTest(ReplayCase):
    def test_patches_and_memory_states_survive_every_step(self):
        """AC-883.4"""
        agent = MockAgent(script={(4, 1): "crash"})
        with self.assertRaises(RuntimeError):
            self.runner("md", agent).run()
        self.runner("md", MockAgent()).run()
        metas = self.metas()
        ok = [m for m in metas.values() if m["status"] == "ok"]
        self.assertEqual(len(ok), 6)
        for m in ok:
            patch = (self.out / m["patch"]).read_text()
            self.assertIn(f"agent_pr{m['pr']}.txt", patch)
            self.assertIn("Lösung für PR", patch)
            snap = self.out / m["memory_snapshot"]
            self.assertTrue((snap / "manifest.json").is_file())
            self.assertIn("work/docs/agent-notes.md", json.loads((snap / "manifest.json").read_text())["files"])
        aborted = [r for r, m in metas.items() if m["status"] == "aborted"]
        self.assertEqual(len(aborted), 1)
        self.assertIn("halbfertig.txt", (self.out / "runs" / aborted[0] / "aborted.patch").read_text())
        # die Notizen wachsen von Schritt zu Schritt und alle Zwischenstände bleiben liegen
        sizes = [len((self.out / m["memory_snapshot"] / "files" / "work/docs/agent-notes.md").read_text().splitlines()) for m in ok]
        self.assertEqual(sizes, [1, 2, 3, 4, 5, 6])

    def test_the_fresh_home_of_vanilla_is_archived_not_deleted(self):
        self.runner("vanilla", MockAgent()).run(stop_at=2)
        for run in ("vanilla-1-p000-a0", "vanilla-1-p001-a0"):
            self.assertTrue((self.out / "runs" / run / "home" / "stray.txt").is_file())
        self.assertFalse((self.out / "chains" / "vanilla-1" / "home").exists())

    def test_a_symlink_in_a_memory_path_is_neither_followed_nor_copied(self):
        secret = self.out / "geheim.txt"
        secret.write_text("nicht lesen")

        class Sneaky(MockAgent):
            def run(self, ctx):
                res = super().run(ctx)
                (ctx.work / "docs" / "agent-notes.md").unlink()
                (ctx.work / "docs" / "agent-notes.md").symlink_to(secret)
                return res

        self.runner("md", Sneaky()).run(stop_at=1)
        m = self.metas()["md-1-p000-a0"]
        self.assertIn("work/docs/agent-notes.md", m["memory_skipped_symlinks"])
        files = list((self.out / m["memory_snapshot"] / "files").rglob("*"))
        self.assertFalse([f for f in files if f.is_file() and "nicht lesen" in f.read_text()])


class InfraTest(ReplayCase):
    def test_infra_outcomes_are_retried_and_reported_separately(self):
        """AC-883.5"""
        agent = MockAgent(script={(2, 1): "infra", (2, 2): "infra"})
        grader = MockGrader()
        st = self.runner("native", agent, grader).run()
        self.assertEqual(st["status"], "done")
        metas = self.metas()
        infra = [m for m in metas.values() if m["outcome"] == INFRA]
        self.assertEqual(len(infra), 2)
        for m in infra:
            self.assertFalse(m["counts_as_failed"])
            self.assertEqual(m["status"], "infra")
            self.assertIn("overloaded", m["infra"]["reason"])
        final = metas["native-1-p001-a2"]
        self.assertEqual((final["outcome"], final["attempt"], final["counts_as_failed"]), (SOLVED, 2, False))
        self.assertEqual(st["counts"], {SOLVED: 6})
        self.assertNotIn(FAILED, st["counts"])
        self.assertEqual([r["run_id"] for r in st["infra_runs"]], ["native-1-p001-a0", "native-1-p001-a1"])
        self.assertEqual(len(grader.graded), 6)  # Infrastruktur-Läufe wurden nie bewertet
        # die Arbeit des Infrastruktur-Laufs bleibt liegen
        self.assertIn("unfertig.txt", (self.out / infra[0]["patch"]).read_text())

    def test_exhausted_retries_block_the_chain_without_a_failed_count(self):
        agent = MockAgent(script={("*", n): "infra" for n in range(1, 10)})
        runner = self.runner("vanilla", agent, max_infra_retries=2)
        st = runner.run()
        self.assertEqual((st["status"], st["position"], st["steps"]), ("infra_blocked", 0, []))
        self.assertEqual(len(st["infra_runs"]), 3)
        self.assertEqual(st["counts"], {})
        # später gesund: dieselbe Position wird erneut versucht und die Kette läuft durch
        st = self.runner("vanilla", MockAgent(), max_infra_retries=2).run()
        self.assertEqual((st["status"], st["position"]), ("done", 6))
        self.assertEqual(st["counts"], {SOLVED: 6})

    def test_infra_error_raised_by_the_agent_and_by_the_background_are_infra(self):
        from replay.interfaces import InfraError

        class Raising(MockAgent):
            def run(self, ctx):
                if self.calls.get(ctx.task.pr, 0) == 0:
                    self.calls[ctx.task.pr] = 1
                    raise InfraError("Container-Start fehlgeschlagen")
                return super().run(ctx)

        class FlakyBackground:
            n = 0

            def settle(self, ctx):
                FlakyBackground.n += 1
                if FlakyBackground.n == 2:
                    raise InfraError("ctx watch: Zeitüberschreitung")
                return {}

        st = self.runner("ghosttree", Raising(), background=FlakyBackground()).run(stop_at=1)
        self.assertEqual(st["counts"], {SOLVED: 1})
        reasons = [r["reason"] for r in st["infra_runs"]]
        self.assertEqual(len(reasons), 2)
        self.assertIn("Container-Start", reasons[0])
        self.assertIn("Zeitüberschreitung", reasons[1])


class GraderInterfaceTest(ReplayCase):
    def test_outcomes_come_from_the_grader_and_are_validated(self):
        grader = MockGrader({2: "vertragsbruch", 3: FAILED})
        st = self.runner("vanilla", MockAgent(), grader).run(stop_at=3)
        self.assertEqual(st["counts"], {SOLVED: 1, "vertragsbruch": 1, FAILED: 1})
        m = self.metas()
        self.assertFalse(m["vanilla-1-p001-a0"]["counts_as_failed"])
        self.assertTrue(m["vanilla-1-p002-a0"]["counts_as_failed"])
        with self.assertRaises(ValueError):
            self.runner("vanilla", MockAgent(), MockGrader({4: "kaputt"}), rep=2).run()

    def test_meta_json_has_usage_placeholders(self):
        self.runner("vanilla", MockAgent()).run(stop_at=1)
        m = self.metas()["vanilla-1-p000-a0"]
        self.assertEqual(set(m["usage"]["session"]), {"cost_usd", "input_tokens", "output_tokens", "cache_tokens", "requests"})
        self.assertEqual(m["usage"]["session"]["requests"], 3)
        self.assertIsNone(m["usage"]["background"]["cost_usd"])
        for key in ("arm", "pr", "klasse", "schicht", "base", "outcome", "isolation_sha256"):
            self.assertIn(key, m)


if __name__ == "__main__":
    unittest.main()
