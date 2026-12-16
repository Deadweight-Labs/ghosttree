"""Gedächtnis je Arm: was in Aufgabe k entsteht, ist in k+1 da (oder gerade nicht, wo der Arm es nicht behält)."""
import json
import shutil
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from replay_testkit import ReplayCase  # noqa: E402

from replay.arms import ARMS, MD_SUFFIX, ORACLE_HEADER, get_arm  # noqa: E402
from replay.memory import MemoryStore  # noqa: E402
from replay.mocks import MockAgent  # noqa: E402

BASELINE = {".claude/settings.json", ".gitconfig"}


class MemoryAcrossTasksTest(ReplayCase):
    def run_two(self, arm):
        agent = MockAgent()
        self.runner(arm, agent).run(stop_at=3)
        return agent.sessions

    def test_native_auto_memory_reaches_the_next_task(self):
        """AC-883.2 native"""
        s = self.run_two("native")
        self.assertNotIn("home/memory", s[0]["memory"])
        self.assertEqual(s[1]["memory"]["home/memory"], "gelernt in PR 1\n")
        self.assertEqual(s[2]["memory"]["home/memory"], "gelernt in PR 1\ngelernt in PR 2\n")
        self.assertEqual(json.loads((self.out / "chains/native-1/home/.claude/settings.json").read_text()), {"autoMemoryEnabled": True})

    def test_md_notes_come_back_over_the_repo_at_the_next_base(self):
        """AC-883.2 md, und der feste Zusatz steht im Aufgabentext"""
        s = self.run_two("md")
        self.assertEqual(s[0]["memory"]["work/CLAUDE.md"], "# Notizen des Repos\nStand 0\n")  # Stand des Repos bei base_1
        self.assertNotIn("work/docs/agent-notes.md", s[0]["memory"])
        self.assertEqual(s[1]["memory"]["work/docs/agent-notes.md"], "gelernt in PR 1\n")
        self.assertEqual(s[2]["memory"]["work/docs/agent-notes.md"], "gelernt in PR 1\ngelernt in PR 2\n")
        for sess in s:
            self.assertIn(MD_SUFFIX, sess["prompt"])
            self.assertEqual(sess["env"], {"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"})
        # Agentencode ist verworfen: feature1.go des Agenten gibt es nicht, nur Notizen sind zurückgekehrt
        self.assertEqual(s[1]["head"], self.tasks[1].base)

    def test_ghosttree_server_state_reaches_the_next_task(self):
        """AC-883.2 ghosttree (Datenverzeichnis des Servers unter aux/gt)"""
        s = self.run_two("ghosttree")
        self.assertNotIn("aux/gt", s[0]["memory"])
        self.assertEqual(s[2]["memory"]["aux/gt"], "gelernt in PR 1\ngelernt in PR 2\n")
        self.assertNotIn("home/memory", s[1]["memory"])  # Auto-Memory ist aus: das Gedächtnis im HOME wird nicht übernommen
        self.assertNotIn(MD_SUFFIX, s[0]["prompt"])

    def test_ghosttree_plus_native_keeps_both(self):
        s = self.run_two("ghosttree+native")
        self.assertEqual(s[1]["memory"]["aux/gt"], "gelernt in PR 1\n")
        self.assertEqual(s[1]["memory"]["home/memory"], "gelernt in PR 1\n")
        self.assertEqual(s[0]["env"], {})

    def test_vanilla_keeps_nothing_and_leaves_no_file_in_home(self):
        """AC-883.2 vanilla"""
        s = self.run_two("vanilla")
        for sess in s:
            self.assertEqual(sess["memory"].get("home/memory"), None)
            self.assertEqual(sess["memory"].get("home/stray"), None)
            self.assertEqual(set(sess["home_files"]), BASELINE)  # genau das frische HOME, nichts aus der Aufgabe davor
            self.assertEqual(sess["aux_files"], [])
        self.assertNotIn("work/docs/agent-notes.md", s[2]["memory"])
        self.assertEqual(s[2]["memory"]["work/CLAUDE.md"], "# Notizen des Repos\nStand 0\n")  # nur der Stand des Repos bei base_k
        self.assertEqual(json.loads((self.out / "runs/vanilla-1-p001-a0/home/.claude/settings.json").read_text()),
                         {"autoMemoryEnabled": False})

    def test_oracle_gets_the_file_list_of_the_real_pr_and_nothing_else(self):
        s = self.run_two("orakel")
        self.assertIn(ORACLE_HEADER, s[1]["prompt"])
        self.assertIn("- feature2.go", s[1]["prompt"])
        self.assertIn("- pkg/mod2.txt", s[1]["prompt"])
        self.assertNotIn("feature3.go", s[1]["prompt"])
        self.assertEqual(set(s[2]["home_files"]), BASELINE)
        self.assertNotIn(ORACLE_HEADER, self.run_two_other()[0]["prompt"])

    def run_two_other(self):
        agent = MockAgent()
        self.runner("native", agent, rep=7).run(stop_at=1)
        return agent.sessions

    def test_every_arm_has_a_fixed_memory_path_list(self):
        self.assertEqual(ARMS["vanilla"].memory_paths, ())
        self.assertEqual(ARMS["orakel"].memory_paths, ())
        for name in ("native", "md", "ghosttree", "ghosttree+native"):
            self.assertTrue(get_arm(name).memory_paths, name)
        with self.assertRaises(ValueError):
            get_arm("claudemem")


class MemoryRestoreTest(ReplayCase):
    def test_a_diverged_home_is_archived_and_replaced_by_the_last_snapshot_on_resume(self):
        """Ein abgebrochener Schritt hat Gedächtnis verändert: der Stand von k-1 gilt, das Verdrängte bleibt im Archiv."""

        class Messy(MockAgent):
            def run(self, ctx):
                if ctx.task.pr == 2 and self.calls.get(2, 0) == 0:
                    mem = ctx.home / ".claude" / "projects" / "-work" / "memory"
                    (mem / "MEMORY.md").write_text("halb geschrieben in PR 2\n")
                    (mem / "extra.md").write_text("neue Datei im Absturzlauf\n")
                    self.calls[2] = 1
                    raise RuntimeError("Absturz")
                return super().run(ctx)

        agent = Messy()
        with self.assertRaises(RuntimeError):
            self.runner("native", agent).run()
        resumed = MockAgent()
        self.runner("native", resumed).run(stop_at=2)
        self.assertEqual(resumed.sessions[0]["memory"]["home/memory"], "gelernt in PR 1\n")
        self.assertNotIn("extra.md", "".join(resumed.sessions[0]["home_files"]))
        arch = self.out / "runs" / "native-1-p001-a1" / "discarded" / "home" / ".claude" / "projects" / "-work" / "memory"
        self.assertEqual((arch / "MEMORY.md").read_text(), "halb geschrieben in PR 2\n")
        self.assertEqual((arch / "extra.md").read_text(), "neue Datei im Absturzlauf\n")

    def test_restore_in_the_repo_overlays_without_removing_unrelated_files(self):
        store = MemoryStore(get_arm("md").memory_paths)
        work, snap = self.out / "w", self.out / "snap"
        (work / "docs").mkdir(parents=True)
        (work / "CLAUDE.md").write_text("Stand des Repos\n")
        (work / "docs" / "agent-notes.md").write_text("Notiz\n")
        (work / "other.txt").write_text("bleibt\n")
        store.snapshot({"work": work}, snap)
        shutil.rmtree(work)
        (work / "docs").mkdir(parents=True)
        (work / "CLAUDE.md").write_text("neuerer Stand im Repo\n")
        (work / "other.txt").write_text("bleibt\n")
        info = store.restore({"work": work}, snap, self.out / "arch")
        self.assertEqual((work / "CLAUDE.md").read_text(), "Stand des Repos\n")
        self.assertEqual((self.out / "arch" / "work" / "CLAUDE.md").read_text(), "neuerer Stand im Repo\n")
        self.assertEqual((work / "docs" / "agent-notes.md").read_text(), "Notiz\n")
        self.assertEqual((work / "other.txt").read_text(), "bleibt\n")
        self.assertEqual(info["archived"], ["work/CLAUDE.md"])
        again = store.restore({"work": work}, snap, self.out / "arch2")  # schon passend: nichts bewegt sich
        self.assertEqual((again["archived"], again["written"]), ([], []))

    def test_a_snapshot_is_never_overwritten(self):
        store = MemoryStore(get_arm("native").memory_paths)
        home = self.out / "h"
        home.mkdir()
        store.snapshot({"home": home}, self.out / "s")
        with self.assertRaises(FileExistsError):
            store.snapshot({"home": home}, self.out / "s")


if __name__ == "__main__":
    unittest.main()
