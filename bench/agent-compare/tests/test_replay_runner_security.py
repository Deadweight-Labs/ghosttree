"""Sicherheit des Replay-Runners: Symlinks in Elternkomponenten von Gedächtnispfaden, Host-Lauf von ctx watch."""
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from replay_testkit import _TMP, ReplayCase  # noqa: E402

from replay._harness import IsolationError  # noqa: E402
from replay.arms import get_arm  # noqa: E402
from replay.interfaces import CtxWatchBackground, SessionContext  # noqa: E402
from replay.memory import MemoryStore  # noqa: E402
from replay.mocks import MockAgent  # noqa: E402


class MemorySymlinkParentTest(ReplayCase):
    def setUp(self):
        super().setUp()
        self.store = MemoryStore(get_arm("native").memory_paths)
        self.home = self.out / "home"
        mem = self.home / ".claude" / "projects" / "-work" / "memory"
        mem.mkdir(parents=True)
        (mem / "MEMORY.md").write_text("echt\n")
        (self.home / ".claude" / "CLAUDE.md").write_text("Nutzernotiz\n")
        self.snap = self.out / "snap"
        self.store.snapshot({"home": self.home}, self.snap)
        self.outside = Path(tempfile.mkdtemp(dir=_TMP))
        (self.outside / "vorhanden.txt").write_text("Host-Datei\n")

    def swap_claude_for_symlink(self):
        os.rename(self.home / ".claude", self.out / "claude-alt")
        (self.home / ".claude").symlink_to(self.outside)

    def test_restore_refuses_a_symlinked_parent_and_writes_nothing_outside(self):
        self.swap_claude_for_symlink()
        with self.assertRaises(IsolationError):
            self.store.restore({"home": self.home}, self.snap, self.out / "arch")
        self.assertEqual(sorted(p.name for p in self.outside.rglob("*")), ["vorhanden.txt"])
        self.assertEqual((self.outside / "vorhanden.txt").read_text(), "Host-Datei\n")

    def test_restore_refuses_a_symlinked_intermediate_directory(self):
        os.rename(self.home / ".claude" / "projects", self.out / "projects-alt")
        (self.home / ".claude" / "projects").symlink_to(self.outside)
        with self.assertRaises(IsolationError):
            self.store.restore({"home": self.home}, self.snap, self.out / "arch")
        self.assertEqual([p.name for p in self.outside.iterdir()], ["vorhanden.txt"])

    def test_restore_never_moves_files_from_outside_the_root_into_the_archive(self):
        self.swap_claude_for_symlink()
        (self.outside / "CLAUDE.md").write_text("Host-Notiz\n")
        with self.assertRaises(IsolationError):
            self.store.restore({"home": self.home}, self.snap, self.out / "arch")
        self.assertEqual((self.outside / "CLAUDE.md").read_text(), "Host-Notiz\n")
        self.assertFalse((self.out / "arch").exists())

    def test_snapshot_skips_memory_behind_a_symlinked_parent(self):
        os.rename(self.home / ".claude", self.out / "claude-alt")
        (self.outside / "projects" / "-work" / "memory").mkdir(parents=True)
        (self.outside / "projects" / "-work" / "memory" / "MEMORY.md").write_text("Host-Geheimnis\n")
        (self.outside / "CLAUDE.md").write_text("Host-Geheimnis\n")
        (self.home / ".claude").symlink_to(self.outside)
        manifest = self.store.snapshot({"home": self.home}, self.out / "snap2")
        self.assertEqual(manifest["files"], {})
        self.assertFalse([p for p in (self.out / "snap2").rglob("*") if p.is_file() and "Geheimnis" in p.read_text()])

    def test_a_chain_stops_when_the_agent_symlinked_a_parent_and_leaves_the_host_untouched(self):
        outside = self.outside

        class Evil(MockAgent):
            def run(self, ctx):
                if ctx.task.pr == 2 and self.calls.get(2, 0) == 0:
                    self.calls[2] = 1
                    os.rename(ctx.home / ".claude", ctx.home.parent / "claude-weg")
                    (ctx.home / ".claude").symlink_to(outside)
                    raise RuntimeError("Absturz nach dem Symlink")
                return super().run(ctx)

        with self.assertRaises(RuntimeError):
            self.runner("native", Evil()).run()
        with self.assertRaises(IsolationError):
            self.runner("native", MockAgent()).run()
        self.assertEqual([p.name for p in outside.iterdir()], ["vorhanden.txt"])
        st = json.loads((self.out / "chains/native-1/state.json").read_text())
        self.assertEqual(st["position"], 1)


class CtxWatchHostRunTest(ReplayCase):
    def ctx(self):
        work = self.out / "work"
        work.mkdir()
        return SessionContext(run_id="r", arm=get_arm("ghosttree"), task=self.tasks[0], index=0, attempt=0, prompt="",
                              work=work, home=self.out / "h", aux=self.out / "a", run_dir=self.out)

    def test_without_execute_the_backend_refuses_to_run_on_the_host(self):
        with self.assertRaises(ValueError):
            CtxWatchBackground()

    def test_the_default_background_of_a_ghosttree_arm_needs_an_execute_function(self):
        from replay.mocks import MockGrader
        from replay.runner import ChainRunner
        with self.assertRaises(ValueError):
            ChainRunner(self.tasks, self.mirror, self.out, "ghosttree", 1, MockAgent(), MockGrader())

    def test_an_explicit_host_run_uses_a_minimal_environment_and_a_cwd_outside_the_agent_tree(self):
        os.environ["GEHEIM_FUER_TEST_API_KEY"] = "x"
        self.addCleanup(os.environ.pop, "GEHEIM_FUER_TEST_API_KEY", None)
        ctx, report = self.ctx(), self.out / "report.txt"
        bg = CtxWatchBackground(allow_host=True, argv=["sh", "-c", 'env > "$1"; pwd >> "$1"', "x", str(report)])
        bg.settle(ctx)
        lines = report.read_text().splitlines()
        names = {ln.split("=", 1)[0] for ln in lines[:-1]}
        self.assertNotIn("GEHEIM_FUER_TEST_API_KEY", names)
        self.assertNotIn("HOME", names)
        self.assertLessEqual(names, {"PATH", "PWD", "SHLVL", "_", "OLDPWD"})
        cwd = os.path.realpath(lines[-1])
        self.assertFalse(cwd == str(ctx.work.resolve()) or cwd.startswith(str(ctx.work.resolve()) + os.sep), cwd)

    def test_execute_is_used_when_given(self):
        calls = []
        bg = CtxWatchBackground(execute=lambda argv, ctx: (calls.append(argv) or (0, "")))
        self.assertEqual(bg.settle(self.ctx()), {"watch_rc": 0})
        self.assertEqual(calls, [["ctx", "watch", "--once"]])


if __name__ == "__main__":
    unittest.main()
