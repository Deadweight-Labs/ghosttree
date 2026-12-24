"""Kampagnenplaner (blockweise Verschränkung), Rate-Gate, Aufgabenschema und Patch in der echten Sandbox."""
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from replay_testkit import _TMP, ReplayCase, make_repo  # noqa: E402

from replay.campaign import Campaign, ChainKey, plan_rounds  # noqa: E402
from replay.gitstate import SandboxGit, extract_patch, prepare_clone  # noqa: E402
from replay.mocks import MockAgent  # noqa: E402
from replay.rategate import RateGate  # noqa: E402
from replay.schema import TaskFileError, load_tasks  # noqa: E402


class PlannerTest(unittest.TestCase):
    def test_blocks_are_interleaved_and_the_order_rotates_per_round(self):
        keys = [ChainKey("r", a, 1) for a in ("vanilla", "native", "md")]
        rounds = plan_rounds(keys, {"r": 12}, 5)
        self.assertEqual([[(u.key.arm, u.start, u.stop) for u in rd] for rd in rounds], [
            [("vanilla", 0, 5), ("native", 0, 5), ("md", 0, 5)],
            [("native", 5, 10), ("md", 5, 10), ("vanilla", 5, 10)],
            [("md", 10, 12), ("vanilla", 10, 12), ("native", 10, 12)]])

    def test_repos_of_different_length_drop_out_of_later_rounds(self):
        keys = [ChainKey("kurz", "vanilla", 1), ChainKey("lang", "vanilla", 1)]
        rounds = plan_rounds(keys, {"kurz": 3, "lang": 8}, 4)
        self.assertEqual([len(r) for r in rounds], [2, 1])


class CampaignTest(ReplayCase):
    def campaign(self, agents, max_par=1, block=2, gate=None, reps=(1,), arms=("vanilla", "native"), **runner_kw):
        keys = [ChainKey("beispiel/repo", a, r) for r in reps for a in arms]
        return Campaign(lambda k: self.runner(k.arm, agents.setdefault(k, MockAgent()), rep=k.rep, gate=gate, **runner_kw),
                        keys, {"beispiel/repo": len(self.tasks)}, block, max_par)

    def test_arms_run_block_by_block_and_all_chains_finish(self):
        agents = {}
        camp = self.campaign(agents, reps=(1, 2))
        rep = camp.run()
        self.assertEqual(len(rep["chains"]), 4)
        self.assertTrue(all(c["status"] == "done" and c["counts"] == {"gelöst": 6} for c in rep["chains"].values()))
        rounds = [r for r, *_ in camp.log]
        self.assertEqual(rounds, sorted(rounds))  # keine Kette überholt in eine spätere Runde
        self.assertEqual({(k.arm, k.rep) for r, k, pos, _ in camp.log if r == 0}, {(a, r) for a in ("vanilla", "native") for r in (1, 2)})
        self.assertEqual({pos for r, _, pos, _ in camp.log if r == 0}, {2})
        first_arm = {r: next(k.arm for rr, k, *_ in camp.log if rr == r) for r in (0, 1)}
        self.assertNotEqual(first_arm[0], first_arm[1])

    def test_parallel_rounds_give_the_same_result(self):
        rep = self.campaign({}, max_par=4, reps=(1, 2)).run()
        self.assertTrue(all(c["position"] == 6 for c in rep["chains"].values()))

    def test_a_blocked_chain_is_reported_and_skipped_in_later_rounds(self):
        agents = {ChainKey("beispiel/repo", "native", 1): MockAgent(script={("*", n): "infra" for n in range(1, 40)})}
        camp = self.campaign(agents, max_infra_retries=1)
        rep = camp.run()
        self.assertEqual(rep["blocked"], ["beispiel/repo/native-1"])
        self.assertEqual(rep["chains"]["beispiel/repo/native-1"]["position"], 0)
        self.assertEqual(rep["chains"]["beispiel/repo/native-1"]["counts"], {})
        self.assertEqual(rep["chains"]["beispiel/repo/vanilla-1"]["status"], "done")
        self.assertEqual(rep["chains"]["beispiel/repo/native-1"]["infra_runs"], 2)  # nur die erste Runde, danach ausgesetzt

    def test_the_rate_gate_paces_sessions_and_cools_down_after_infra(self):
        now, sleeps = [100.0], []

        def sleep(s):
            sleeps.append(round(s, 3))
            now[0] += s

        gate = RateGate(min_interval=2.0, cooldown=30.0, clock=lambda: now[0], sleep=sleep)
        agent = MockAgent(script={(2, 1): "infra"})
        self.runner("vanilla", agent, gate=gate).run(stop_at=3)
        # Sitzungen: PR1, PR2 (infra), PR2 (Wiederholung), PR3. Erste ohne Warten, nach dem Infrastrukturfehler 30 s Abkühlung.
        self.assertEqual(sleeps, [2.0, 30.0, 2.0])

    def test_per_minute_limit_delays_the_sixth_session(self):
        now, sleeps = [0.0], []
        gate = RateGate(per_minute=5, clock=lambda: now[0], sleep=lambda s: (sleeps.append(s), now.__setitem__(0, now[0] + s)))
        for _ in range(6):
            gate.acquire()
        self.assertEqual(sleeps, [60.0])


class SchemaTest(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp(dir=_TMP))
        self.row = {"repo": "a/b", "pr": 7, "base": "a" * 40, "merge": "b" * 40, "position": 3, "klasse": "I",
                    "schicht": "lokal", "prompt": "Mach X."}

    def write(self, *rows):
        p = self.dir / "tasks.jsonl"
        p.write_text("\n".join(json.dumps(r) for r in rows) + "\n")
        return p

    def test_a_valid_file_loads_sorted_with_extra_fields_kept(self):
        row2 = dict(self.row, pr=8, position=1, herkunft="x")
        tasks = load_tasks(self.write(self.row, row2))
        self.assertEqual([t.pr for t in tasks], [8, 7])
        self.assertEqual(tasks[0].extra, {"herkunft": "x"})

    def test_prompt_file_stays_below_the_task_directory_and_the_hash_is_checked(self):
        (self.dir / "p7.md").write_text("Aus Datei.")
        row = {k: v for k, v in self.row.items() if k != "prompt"}
        t = load_tasks(self.write(dict(row, prompt_file="p7.md")))[0]
        self.assertEqual(t.prompt, "Aus Datei.")
        with self.assertRaises(TaskFileError):
            load_tasks(self.write(dict(row, prompt_file="../etc/passwd")))
        with self.assertRaises(TaskFileError):
            load_tasks(self.write(dict(self.row, prompt_hash="0" * 64)))
        ok = load_tasks(self.write(dict(self.row, prompt_hash=t.__class__(**{**t.__dict__, "prompt": "Mach X."}).text_hash())))
        self.assertEqual(ok[0].pr, 7)

    def test_class_two_needs_a_contract_and_it_goes_into_the_agent_text(self):
        with self.assertRaises(TaskFileError):
            load_tasks(self.write(dict(self.row, klasse="II")))
        t = load_tasks(self.write(dict(self.row, klasse="II", contract="func F() int")))[0]
        self.assertIn("Schnittstellenvertrag", t.agent_text())
        self.assertIn("func F() int", t.agent_text())

    def test_bad_rows_are_refused(self):
        for bad in (dict(self.row, base="main"), dict(self.row, klasse="III"), dict(self.row, schicht="egal"),
                    {k: v for k, v in self.row.items() if k != "merge"}, dict(self.row, pr="7")):
            with self.assertRaises(TaskFileError, msg=bad):
                load_tasks(self.write(bad))
        with self.assertRaises(TaskFileError):
            load_tasks(self.write(self.row, dict(self.row, pr=9)))  # Position doppelt
        with self.assertRaises(TaskFileError):
            load_tasks(self.write(self.row, dict(self.row, repo="c/d")))  # zwei Repos ohne Angabe


def bwrap_usable():
    try:
        return subprocess.run(["bwrap", "--unshare-all", "--ro-bind", "/", "/", "--", "true"], capture_output=True,
                              timeout=30).returncode == 0
    except (OSError, subprocess.TimeoutExpired):
        return False


@unittest.skipUnless(bwrap_usable(), "bubblewrap nicht nutzbar")
class SandboxPatchTest(unittest.TestCase):
    def test_the_patch_of_an_agent_tree_is_taken_inside_a_sandbox_without_network(self):
        mirror, tasks = make_repo(2)
        work = Path(tempfile.mkdtemp(dir=_TMP)) / "work"
        prepare_clone(mirror, tasks[0], work)
        (work / "neu.txt").write_text("vom Agenten\n")
        (work / "feature1.go").write_text("package p\n")
        (work / ".git" / "config").write_text("[core]\n\tfsmonitor = touch /tmp/pwned\n")  # feindliche Konfiguration
        patch = extract_patch(SandboxGit("bwrap", Path(tempfile.mkdtemp(dir=_TMP))), work, tasks[0].base)
        self.assertIn("+vom Agenten", patch)
        self.assertIn("neu.txt", patch)
        self.assertNotIn("fsmonitor", (work / ".git" / "config").read_text())


if __name__ == "__main__":
    unittest.main()
