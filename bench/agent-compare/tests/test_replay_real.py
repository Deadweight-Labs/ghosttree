"""Echte Arme des PR-Replays (B4): Hooks im Runner, Phasen im Proxy, Dienst-Container, SandboxGit und volle Ketten gegen Docker.

Die Tests ohne Docker laufen überall. Die mit Docker brauchen das Image (image/build.sh) und `go`; sie laufen ohne Modell und ohne
Schlüssel: hinter dem Proxy des Harness steht ein Schein-Upstream auf Loopback (tests/fake_anthropic.py), davor laufen Claude Code,
ctx, der ghosttree-Server und die Container echt."""
import hashlib
import http.client
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from replay_testkit import ReplayCase, git  # noqa: E402,F401  (setzt sys.path und Umgebung)
from fake_anthropic import Fake  # noqa: E402

from replay import real  # noqa: E402
from replay.arms import ARMS, get_arm  # noqa: E402
from replay.exercise import ExerciseGrader, make_exercise  # noqa: E402
from replay.gitstate import HostGit, SandboxGit, extract_patch, prepare_clone  # noqa: E402
from replay.interfaces import AgentResult, NullBackground  # noqa: E402
from replay.mocks import MockAgent, MockGrader  # noqa: E402
from replay.patchfilter import patch_paths, strip_paths  # noqa: E402
from replay.runner import ChainRunner  # noqa: E402
from replay.schema import load_tasks  # noqa: E402

sbx = real.sbx
ROOT = Path(__file__).resolve().parent.parent
REPO_ROOT = ROOT.parents[1]
FAKE_KEY_ENV = "BENCH_TEST_REAL_UPSTREAM_KEY"
HAVE_DOCKER = sbx.docker_ready() and shutil.which("go") is not None
NEED_DOCKER = "Docker antwortet nicht, das Image fehlt (image/build.sh) oder go fehlt"


class UnixConnection(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("localhost")
        self.path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.connect(self.path)


# ---------------------------------------------------------------- ohne Docker
class PhaseProxyTest(unittest.TestCase):
    """AC-886.2: der Proxy trennt Sitzung und Hintergrund nach Laufkennzeichen."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp(prefix="phase-"))
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.fake = Fake()
        url = self.fake.start()
        self.addCleanup(self.fake.stop)
        os.environ[FAKE_KEY_ENV] = "schein"
        self.addCleanup(os.environ.pop, FAKE_KEY_ENV, None)
        self.proxy = real.modelproxy.ModelProxy(self.dir / "m.sock", "r", "tok-agent", upstream=url, key_env=FAKE_KEY_ENV,
                                                extra_tokens={"tok-hintergrund": real.PHASE_BACKGROUND},
                                                usage_log=self.dir / "u.jsonl").start()
        self.addCleanup(self.proxy.stop)

    def post(self, token):
        c = UnixConnection(str(self.dir / "m.sock"))
        c.request("POST", "/v1/messages", body=json.dumps({"model": "claude-haiku-5-5", "max_tokens": 5, "messages": []}),
                  headers={"x-api-key": token, "content-type": "application/json"})
        r = c.getresponse()
        r.read()
        return r.status

    def test_requests_are_counted_by_the_token_that_made_them(self):
        self.assertEqual(self.post("tok-agent"), 200)
        self.assertEqual(self.post("tok-agent"), 200)
        self.assertEqual(self.post("tok-hintergrund"), 200)
        self.assertEqual(self.post("falsch"), 401)
        s, b = self.proxy.phase_usage(real.PHASE_SESSION), self.proxy.phase_usage(real.PHASE_BACKGROUND)
        self.assertEqual((s["requests"], b["requests"]), (2, 1))
        self.assertEqual((s["input_tokens"], b["input_tokens"]), (200, 100))
        self.assertEqual(self.proxy.summary()["requests"], 3)
        phases = [json.loads(line)["phase"] for line in (self.dir / "u.jsonl").read_text().splitlines()]
        self.assertEqual(phases, ["session", "session", "background"])

    def test_tokens_must_be_distinct_and_nonempty(self):
        with self.assertRaises(ValueError):
            real.modelproxy.ModelProxy(self.dir / "x.sock", "r", "t", extra_tokens={"t": "background"})
        with self.assertRaises(ValueError):
            real.modelproxy.ModelProxy(self.dir / "x.sock", "r", "t", extra_tokens={"": "background"})

    def test_usage_delta_has_the_fields_of_meta_json_and_prices_only_when_known(self):
        then = {"requests": 1, "input_tokens": 100, "output_tokens": 10, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0}
        now = {"requests": 3, "input_tokens": 1100, "output_tokens": 210, "cache_creation_input_tokens": 400, "cache_read_input_tokens": 600}
        d = real.usage_delta(now, then, None)
        self.assertEqual((d["requests"], d["input_tokens"], d["output_tokens"], d["cache_tokens"], d["cost_usd"]), (2, 1000, 200, 1000, None))
        self.assertEqual(set(d) & {"cost_usd", "input_tokens", "output_tokens", "cache_tokens", "requests"},
                         {"cost_usd", "input_tokens", "output_tokens", "cache_tokens", "requests"})
        self.assertAlmostEqual(real.usage_delta(now, then, (1.0, 5.0, 0.1, 1.25))["cost_usd"],
                               (1000 * 1.0 + 200 * 5.0 + 600 * 0.1 + 400 * 1.25) / 1e6, places=6)


class PatchFilterTest(unittest.TestCase):
    def test_note_files_are_dropped_and_code_stays(self):
        patch = ("diff --git a/CLAUDE.md b/CLAUDE.md\n+x\ndiff --git a/main.go b/main.go\n+y\n"
                 "diff --git a/docs/agent-notes.md b/docs/agent-notes.md\nnew file mode 100644\n+z\n"
                 "diff --git a/docs/other.md b/docs/other.md\n+w\n")
        out = strip_paths(patch, ("CLAUDE.md", "docs/agent-notes.md"))
        self.assertIn("main.go", out)
        self.assertIn("docs/other.md", out)
        self.assertNotIn("CLAUDE.md", out)
        self.assertNotIn("agent-notes", out)
        self.assertEqual(strip_paths(patch, ()), patch)

    def test_a_rename_that_touches_a_note_file_is_dropped_and_names_with_spaces_parse(self):
        patch = "diff --git a/old.md b/CLAUDE.md\nrename from old.md\nrename to CLAUDE.md\ndiff --git a/a b.go b/a b.go\n+1\n"
        out = strip_paths(patch, ("CLAUDE.md",))
        self.assertNotIn("rename", out)
        self.assertIn("a b.go", out)


class ExerciseGraderPatchTest(unittest.TestCase):
    def test_test_files_of_the_agent_are_dropped_before_grading(self):
        """Die Testfunktion des Agenten (TestMerge in tally_test.go) darf neben der des echten PRs (merge_test.go) nicht den Bau brechen."""
        patch = ("diff --git a/tally.go b/tally.go\n+x\ndiff --git a/tally_test.go b/tally_test.go\n+func TestMerge\n"
                 "diff --git a/dir/new_test.go b/dir/new_test.go\nnew file mode 100644\n+y\n")
        out = strip_paths(patch, [p for p in patch_paths(patch) if p.endswith("_test.go")])
        self.assertIn("tally.go", out)
        self.assertNotIn("_test.go", out)
        self.assertEqual(patch_paths("diff --git a/a b/a\ndiff --git a/o.go b/n.go\n"), {"a", "o.go", "n.go"})


class HookedAgent(MockAgent):
    """Schein-Agent mit den Hooks des echten: meldet Notizen und ruht vor dem Schnappschuss."""

    def __init__(self, **kw):
        super().__init__(**kw)
        self.events, self.dormant_checks = [], []

    def run(self, ctx):
        self.events.append(("run", ctx.run_id))
        res = super().run(ctx)
        res.notes = {"isolation_sha256": "ab" * 32}
        return res

    def quiesce(self, ctx):
        self.events.append(("quiesce", ctx.run_id if ctx else None))
        # der Runner ruft das, bevor das Gedächtnis kopiert wird
        if ctx is not None:
            self.dormant_checks.append(not (ctx.run_dir / "memory").exists())


class UsageBackground:
    def settle(self, ctx):
        return {"watch_rc": 0, "usage": {"cost_usd": 0.5, "input_tokens": 7, "output_tokens": 3, "cache_tokens": 0, "requests": 2}}


class RunnerHooksTest(ReplayCase):
    def test_background_usage_isolation_hash_and_quiesce_land_in_meta_before_the_snapshot(self):
        """AC-886.2 / AC-886.4 (Reihenfolge): usage.background aus der Hintergrundarbeit, Ruhe vor dem Schnappschuss, Hash des Protokolls."""
        agent = HookedAgent()
        self.runner("ghosttree", agent, background=UsageBackground(), tasks=self.tasks[:2]).run()
        metas = self.metas()
        first = metas["ghosttree-1-p000-a0"]
        self.assertEqual(first["usage"]["background"]["requests"], 2)
        self.assertEqual(first["usage"]["background"]["cost_usd"], 0.5)
        self.assertEqual(first["usage"]["session"]["requests"], 3)
        self.assertNotIn("usage", first["background"])
        self.assertEqual(first["isolation_sha256"], "ab" * 32)
        self.assertEqual(agent.dormant_checks, [True, True])
        self.assertEqual([e[0] for e in agent.events], ["run", "quiesce", "run", "quiesce"])

    def test_a_crash_quiesces_the_agent_without_a_session(self):
        agent = HookedAgent(script={(1, 1): "crash"})
        with self.assertRaises(RuntimeError):
            self.runner("ghosttree", agent, background=NullBackground(), tasks=self.tasks[:1]).run()
        self.assertIn(("quiesce", None), agent.events)

    def test_the_grader_does_not_see_the_note_files_of_the_md_arm(self):
        """Die Notizen des md-Arms sind Gedächtnis, nicht Lösung: der Patch auf der Platte bleibt vollständig."""
        grader = MockGrader()
        self.runner("md", MockAgent(), grader=grader, tasks=self.tasks[:1]).run()
        stored = (self.out / "runs" / "md-1-p000-a0" / "patch.diff").read_text()
        graded = grader.graded[0][1]
        self.assertIn("agent-notes.md", stored)
        self.assertNotIn("agent-notes.md", graded)
        self.assertIn("agent_pr1.txt", graded)
        meta = self.metas()["md-1-p000-a0"]
        self.assertNotEqual(meta["graded_patch_sha256"], meta["patch_sha256"])

    def test_other_arms_are_graded_on_the_whole_patch(self):
        grader = MockGrader()
        self.runner("native", MockAgent(), grader=grader, tasks=self.tasks[:1]).run()
        self.assertEqual(grader.graded[0][1], (self.out / "runs" / "native-1-p000-a0" / "patch.diff").read_text())

    def test_every_arm_gets_the_same_remote_and_the_agent_result_notes_are_kept(self):
        agent = HookedAgent()
        self.runner("vanilla", agent, tasks=self.tasks[:1]).run()
        meta = self.metas()["vanilla-1-p000-a0"]
        self.assertEqual(meta["agent_notes"], {"isolation_sha256": "ab" * 32})
        work = self.out / "w"
        prepare_clone(self.mirror, self.tasks[0], work, "https://github.com/beispiel/repo.git")
        self.assertEqual(git(work, "remote", "get-url", "origin"), "https://github.com/beispiel/repo.git")
        self.assertEqual(git(work, "for-each-ref", "--format=%(refname)"), "refs/heads/main")


class ServerSpecTest(unittest.TestCase):
    """AC-886.4 ohne Daemon: die Beschreibung des Dienst-Containers erfüllt dieselben Regeln wie eine Sitzung."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp(prefix="srvspec-"))
        self.addCleanup(shutil.rmtree, self.dir, True)
        (self.dir / "ctx-bin").mkdir()
        chain = self.dir / "chains" / "ghosttree-1"
        chain.mkdir(parents=True)
        self.cfg = real.RealConfig(ctx_bin=self.dir / "ctx-bin")
        self.inf = real.ChainInfra(self.cfg, get_arm("ghosttree"), chain)
        for d in (self.inf.sock, self.inf.gt_dir, self.inf.gt_home, self.inf.cfg_dir):
            d.mkdir(parents=True)

    def server_box(self):
        return self.server_box_with_config()

    def server_box_with_config(self):
        mounts = [sbx.Mount(str(self.inf.gt_dir), real.GT_DATA, True), *self.inf.server_side_mounts(), self.inf.ctx_mount()]
        return self.inf.box("server", mounts, env={}, workdir=sbx.SANDBOX_HOME, model=False, role="server")

    def test_the_server_container_has_no_network_a_read_only_root_and_only_the_chain_directories(self):
        box = self.server_box()
        self.assertEqual(sbx.verify_spec(box.spec, box.base_mounts()), [])
        args = box.run_args()
        joined = " ".join(args)
        for flag in ("--network none", "--read-only", "--cap-drop ALL", "--security-opt no-new-privileges", "--label bench.role=server"):
            self.assertIn(flag, joined)
        self.assertEqual(args[args.index("--entrypoint") + 1], "env")
        self.assertIn(f"{sbx.IN_DIR}/serve.sh", args)
        srcs = {m.src for m in box.all_mounts()}
        self.assertIn(str(self.inf.gt_dir), srcs)  # die Datenbank liegt im Kettenverzeichnis
        self.assertTrue(all(s.startswith(str(self.dir)) for s in srcs))
        self.assertFalse([s for s in srcs if "docker.sock" in s or s == str(Path.home())])

    def test_the_server_listens_on_loopback_only_and_is_reached_through_a_unix_socket(self):
        self.assertIn(f"--listen {real.SERVER_LISTEN}", real.SERVE_SH)
        self.assertTrue(real.SERVER_LISTEN.startswith("127.0.0.1:"))
        self.assertIn("UNIX-LISTEN", real.SERVE_SH)
        self.assertNotIn("0.0.0.0", real.SERVE_SH)
        box = self.server_box()
        self.assertEqual(box.spec.network, "none")
        # nur der Server darf in den Socket-Ordner schreiben; Sitzungen hängen ihn nur lesbar ein
        rw = {m.dst: m.rw for m in box.all_mounts()}
        self.assertTrue(rw[sbx.RUN_DIR])
        session = self.inf.box("s", [], env={}, workdir="/")
        self.assertFalse({m.dst: m.rw for m in session.all_mounts()}[sbx.RUN_DIR])

    def test_session_environment_carries_a_run_token_and_no_key(self):
        class Ctx:
            env = {"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"}
        env = self.inf.agent_env(Ctx)
        self.assertEqual(env["ANTHROPIC_BASE_URL"], f"http://127.0.0.1:{sbx.PROXY_PORT}")
        self.assertEqual(env[sbx.TOKEN_ENV], self.inf.token)
        self.assertNotEqual(self.inf.token, self.inf.bg_token)
        self.assertTrue(set(env) <= sbx.ALLOWED_ENV_NAMES)
        self.assertIn(real.CTX_DIR, env["PATH"])  # ghosttree-Arm
        vanilla = real.ChainInfra(self.cfg, get_arm("vanilla"), self.dir / "chains" / "vanilla-1")
        self.assertNotIn(real.CTX_DIR, vanilla.agent_env(Ctx)["PATH"])

    def test_llm_json_gives_the_server_the_background_token_and_the_configured_model(self):
        self.cfg.model = "claude-sonnet-5-5"
        self.inf.write_llm_config()
        d = self.inf.cfg_dir / "ghosttree"
        cfg = json.loads((d / "llm.json").read_text())
        self.assertEqual((cfg["model"], cfg["garden"]["model"]), ("claude-sonnet-5-5",) * 2)
        self.assertEqual((d / "key").read_text(), self.inf.bg_token)
        self.assertEqual((d / "key").stat().st_mode & 0o777, 0o600)
        self.assertEqual(cfg["base_url"], f"http://127.0.0.1:{sbx.PROXY_PORT}")
        self.assertNotIn(self.inf.token, (d / "llm.json").read_text())
        self.assertEqual(list(self.inf.gt_home.iterdir()), [], "nichts in dem Bereich, den der Server beschreibt")

    def test_a_symlink_planted_in_the_server_home_does_not_redirect_the_config_files(self):
        """Sicherheit: der Server beschreibt gt-home; ein Symlink dort darf kein Schreiben auf dem Host umlenken."""
        victim = self.dir / "victim"
        victim.mkdir()
        (self.inf.gt_home / ".config").symlink_to(victim)
        self.inf.write_llm_config()
        self.assertEqual(list(victim.iterdir()), [])

    def test_a_symlinked_config_directory_aborts_instead_of_being_followed(self):
        victim = self.dir / "victim"
        victim.mkdir()
        (self.inf.cfg_dir / "ghosttree").symlink_to(victim)
        with self.assertRaises(sbx.IsolationError):
            self.inf.write_llm_config()
        self.assertEqual(list(victim.iterdir()), [])

    def test_write_private_replaces_a_symlink_at_the_target_and_never_writes_through_it(self):
        victim = self.dir / "victim.txt"
        victim.write_text("unberührt")
        (self.inf.cfg_dir / "ghosttree").mkdir()
        (self.inf.cfg_dir / "ghosttree" / "key").symlink_to(victim)
        real.write_private(self.inf.cfg_dir, "ghosttree/key", "neu")
        self.assertEqual(victim.read_text(), "unberührt")
        self.assertFalse((self.inf.cfg_dir / "ghosttree" / "key").is_symlink())
        self.assertEqual((self.inf.cfg_dir / "ghosttree" / "key").read_text(), "neu")
        self.assertEqual([p.name for p in (self.inf.cfg_dir / "ghosttree").iterdir()], ["key"])  # keine Reste

    def test_write_private_refuses_a_symlinked_parent_anywhere_below_the_root(self):
        victim = self.dir / "victim"
        victim.mkdir()
        (self.inf.cfg_dir / "a").symlink_to(victim)
        with self.assertRaises(sbx.IsolationError):
            real.write_private(self.inf.cfg_dir, "a/b/c.txt", "x")
        self.assertEqual(list(victim.iterdir()), [])

    def test_the_server_sees_its_configuration_read_only_and_reads_it_from_there(self):
        box = self.server_box_with_config()
        rw = {m.dst: m.rw for m in box.all_mounts()}
        self.assertFalse(rw[real.GT_CONFIG])
        self.assertTrue(rw[sbx.SANDBOX_HOME])
        self.assertIn(f"XDG_CONFIG_HOME={real.GT_CONFIG}", box.run_args())
        self.assertTrue({m.dst: m.rw for m in self.inf.server_side_mounts(cfg_rw=True)}[real.GT_CONFIG])
        self.assertIn("XDG_CONFIG_HOME", sbx.ALLOWED_ENV_NAMES)
        self.assertEqual(self.inf.tool_env(server_side=True)["XDG_CONFIG_HOME"], real.GT_CONFIG)
        self.assertNotIn("XDG_CONFIG_HOME", self.inf.tool_env())

    def test_the_dev_token_is_kept_outside_every_mounted_directory(self):
        mounted = {self.inf.gt_home, self.inf.gt_dir, self.inf.sock, self.inf.cfg_dir}
        tok = self.inf.dir / ".dev-token"
        self.assertNotIn(tok.parent, mounted)
        real.write_private(self.inf.dir, ".dev-token", "gtk_x")
        self.assertEqual(tok.stat().st_mode & 0o777, 0o600)


# ---------------------------------------------------------------- mit Docker
@unittest.skipUnless(HAVE_DOCKER, NEED_DOCKER)
class DockerCase(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = Path(tempfile.mkdtemp(prefix="real-", dir="/var/tmp"))
        cls.ctx_dir = real.build_ctx(REPO_ROOT, cls.tmp / "ctx-bin")
        cls.fake = Fake()
        cls.upstream = cls.fake.start()
        os.environ[FAKE_KEY_ENV] = "schein"

    @classmethod
    def tearDownClass(cls):
        cls.fake.stop()
        os.environ.pop(FAKE_KEY_ENV, None)
        sbx.remove_containers()
        shutil.rmtree(cls.tmp, True)

    def cfg(self, **kw):
        return real.RealConfig(ctx_bin=self.ctx_dir, upstream=self.upstream, key_env=FAKE_KEY_ENV, max_turns=10,
                               session_timeout=300, price=(1.0, 5.0, 0.1, 1.25), **kw)


class ServerContainerTest(DockerCase):
    def test_the_server_runs_without_network_behind_a_unix_socket_and_rests_before_the_snapshot(self):
        """AC-886.4"""
        chain = self.tmp / "srv" / "chains" / "ghosttree-1"
        (chain / "aux").mkdir(parents=True)
        inf = real.ChainInfra(self.cfg(), get_arm("ghosttree"), chain)
        self.addCleanup(inf.close)
        inf.ensure()
        self.assertTrue((chain / "gt-ready").exists())
        inf.server_start()
        raw = json.loads(subprocess.run(["docker", "inspect", inf.server.name], capture_output=True, text=True, check=True).stdout)[0]
        host = raw["HostConfig"]
        self.assertEqual(host["NetworkMode"], "none")
        self.assertTrue(host["ReadonlyRootfs"])
        self.assertFalse(host.get("PortBindings"))
        self.assertEqual(raw["Config"]["Labels"]["bench.role"], "server")
        mounts = {m["Destination"]: os.path.realpath(m["Source"]) for m in raw["Mounts"] if m["Type"] == "bind"}
        self.assertEqual(mounts[real.GT_DATA], os.path.realpath(chain / "aux" / "gt"))
        self.assertEqual(real.unix_get(str(inf.sock / "gt.sock"), "/api/health")[0], 200)  # nur über den Socket
        probe = subprocess.run(["docker", "exec", inf.server.name, "bash", "-c", "timeout 3 bash -c ': </dev/tcp/1.1.1.1/53'"],
                               capture_output=True)
        self.assertNotEqual(probe.returncode, 0, "der Server erreicht eine öffentliche Adresse")
        self.assertTrue((chain / "aux" / "gt" / "ghosttree.db").is_file())
        with self.assertRaises(sbx.IsolationError):  # läuft er noch, darf nichts kopiert werden
            inf.assert_dormant()
        inf.server_stop()
        inf.assert_dormant()
        self.assertFalse(inf.server_running())
        self.assertFalse((inf.sock / "gt.sock").exists())
        self.assertFalse(list((chain / "aux" / "gt").glob("*-wal")) and (chain / "aux" / "gt" / "ghosttree.db-wal").stat().st_size)


class SandboxGitTest(DockerCase):
    def test_git_on_an_agent_tree_runs_in_a_container_and_ignores_its_config(self):
        """AC-886.5"""
        mirror, tasks_file = make_exercise(self.tmp / "git-ex")
        task = load_tasks(str(tasks_file))[0]
        scratch = self.tmp / "git-scratch"
        scratch.mkdir()
        trees = []
        for name in ("a", "b"):
            work = self.tmp / f"work-{name}"
            prepare_clone(mirror, task, work)
            (work / "neu.txt").write_text("neu\n")
            (work / "tally.go").write_text((work / "tally.go").read_text() + "\n// geändert\n")
            trees.append(work)
        # eine Konfiguration, die git beim Aufruf ein Programm starten ließe
        for tree in trees:
            (tree / "marker.sh").write_text(f"#!/bin/sh\ntouch /work/FSMONITOR_RAN {self.tmp}/HOST_RAN\n")
            os.chmod(tree / "marker.sh", 0o755)
        with open(trees[0] / ".git" / "config", "a") as f:
            f.write("[core]\n\tfsmonitor = /work/marker.sh\n")
        git_box = SandboxGit("container", scratch)
        self.assertEqual(git_box.run(trees[0], ["rev-parse", "--show-toplevel"]).stdout.strip(), "/work")  # Pfad im Container
        sandboxed = extract_patch(git_box, trees[0], task.base)
        hosted = extract_patch(HostGit(), trees[1], task.base)
        self.assertEqual(sandboxed, hosted)
        self.assertIn("neu.txt", sandboxed)
        self.assertFalse((trees[0] / "FSMONITOR_RAN").exists())
        self.assertFalse((self.tmp / "HOST_RAN").exists())
        for p in (trees[0] / ".git" / "config",):
            self.assertNotIn("fsmonitor", p.read_text())


class LiveChainTest(DockerCase):
    """Eine Kette über die drei Aufgaben des Übungsrepos je Arm, mit echtem Claude Code und ctx hinter dem Proxy, Schein-Upstream."""
    runs = 0

    def run_chain(self, arm_name):
        LiveChainTest.runs += 1
        base = self.tmp / f"chain-{arm_name.replace('+', '-')}-{LiveChainTest.runs}"
        mirror, tasks_file = make_exercise(base / "ex")
        tasks = load_tasks(str(tasks_file))
        cfg = self.cfg()
        arm = get_arm(arm_name)
        agent, background = real.make_agent_and_background(cfg, arm)
        scratch = base / "scratch"
        scratch.mkdir()
        runner = ChainRunner(tasks, mirror, base / "out", arm, 1, agent, ExerciseGrader(mirror, scratch, cfg),
                             background=background, git=real.make_git(cfg, scratch))
        try:
            st = runner.run()
        finally:
            agent.close_all()
        out = base / "out"
        metas = {p.parent.name: json.loads(p.read_text()) for p in sorted((out / "runs").glob("*/meta.json"))}
        return st, out, metas

    def assert_isolation(self, out, metas):
        for run_id, meta in metas.items():
            log = out / "runs" / run_id / "isolation.json"
            doc = json.loads(log.read_text())
            self.assertTrue(doc["ok"], run_id)
            self.assertEqual({k: v["ok"] for k, v in doc["phases"].items()}, {"before": True, "after": True})
            self.assertEqual(meta["isolation_sha256"], hashlib.sha256(log.read_bytes()).hexdigest())
            self.assertEqual(doc["sandbox"], "container")

    def test_vanilla_chain_leaves_nothing_in_home_between_tasks(self):
        """AC-886.1 / AC-886.3 (vanilla) im Lauf mit Schein-Upstream."""
        st, out, metas = self.run_chain("vanilla")
        self.assertEqual((st["status"], st["position"]), ("done", 3))
        self.assertEqual(len(metas), 3)
        self.assert_isolation(out, metas)
        for run_id, meta in metas.items():
            self.assertEqual(meta["agent_notes"]["subtype"], "success")
            self.assertGreater(meta["usage"]["session"]["requests"], 0)
            self.assertIsNone(meta["usage"]["background"]["requests"])
        # die Streudatei der ersten Sitzung liegt im Archiv des Laufs, und die zweite Sitzung hat sie nie gesehen:
        # Write meldet "created" nur, wenn die Datei neu ist
        self.assertTrue((out / "runs" / "vanilla-1-p000-a0" / "home" / "stray.txt").is_file())
        for run in ("p001", "p002"):
            text = (out / "runs" / f"vanilla-1-{run}-a0" / "transcript.jsonl").read_text()
            self.assertIn("File created successfully at: /home/agent/stray.txt", text)
            self.assertNotIn("The file /home/agent/stray.txt has been updated", text)
        self.assertFalse(list((out / "runs").glob("*/home-leftover")))
        self.assertFalse(list((out / "chains" / "vanilla-1" / "home").rglob("stray.txt")))

    def test_ghosttree_chain_delivers_knowledge_of_task_k_at_the_start_of_task_k_plus_1(self):
        """AC-886.1 / AC-886.2 / AC-886.3 (ghosttree): Hintergrundverbrauch aus dem Proxy, Wissen kommt beim Start an."""
        st, out, metas = self.run_chain("ghosttree")
        self.assertEqual((st["status"], st["position"]), ("done", 3))
        self.assert_isolation(out, metas)
        marker = Fake().marker
        usage_log = [json.loads(line) for line in (out / "chains" / "ghosttree-1" / "proxy-usage.jsonl").read_text().splitlines()]
        by_phase = {}
        for e in usage_log:
            by_phase.setdefault(e["phase"], []).append(e)
        self.assertEqual(sum(m["usage"]["session"]["requests"] for m in metas.values()), len(by_phase["session"]))
        self.assertEqual(sum(m["usage"]["background"]["requests"] for m in metas.values()), len(by_phase["background"]))
        for run_id, meta in metas.items():
            self.assertGreater(meta["usage"]["background"]["requests"], 0, f"{run_id}: Destiller-Aufruf fehlt im Hintergrund")
            self.assertEqual({"watch_rc": 0, "distill_rc": 0, "garden_rc": 0, "approve_rc": 0}, {k: v for k, v in meta["background"].items() if k != "approved"})
            self.assertEqual(meta["usage"]["background"]["input_tokens"], 100 * meta["usage"]["background"]["requests"])
        # Zustellung: im Transkript der zweiten Sitzung steht die Notiz der ersten vor dem ersten Zug des Agenten
        def delivered_before_first_turn(run):
            for line in (out / "runs" / run / "transcript.jsonl").read_text().splitlines():
                d = json.loads(line)
                if d.get("type") == "assistant":
                    return False
                if marker in line and d.get("type") == "attachment":
                    return True
            return False
        self.assertFalse(delivered_before_first_turn("ghosttree-1-p000-a0"))
        self.assertTrue(delivered_before_first_turn("ghosttree-1-p001-a0"))
        self.assertTrue(delivered_before_first_turn("ghosttree-1-p002-a0"))
        # Gedächtnis des Arms: der Server ruht bei jedem Schnappschuss, die Datenbank steckt darin
        for step in st["steps"]:
            manifest = json.loads((out / step["memory_snapshot"] / "manifest.json").read_text())
            self.assertIn("aux/gt/ghosttree.db", manifest["files"])
        self.assertEqual(len(metas), 3)
        self.assertFalse(subprocess.run(["docker", "ps", "-aq", "--filter", "label=bench.run=ghosttree-1"], capture_output=True,
                                        text=True).stdout.strip(), "Container der Kette sind noch da")

    def test_distilled_entries_are_approved_after_the_distiller_and_reach_the_next_session(self):
        """DEC-72: der Harness gibt destillierte Einträge frei; der aus Aufgabe k steht beim Start von k+1 im SessionStart-Kontext."""
        st, out, metas = self.run_chain("ghosttree")
        marker = self.fake.distill_marker
        for run_id, meta in metas.items():
            self.assertEqual(meta["background"]["approve_rc"], 0, run_id)
            self.assertGreaterEqual(meta["background"]["approved"], 1, run_id)
            self.assertIn("approving", (out / "runs" / run_id / "approve.log").read_text())

        def session_start_context(run):
            for line in (out / "runs" / run / "transcript.jsonl").read_text().splitlines():
                d = json.loads(line)
                att = d.get("attachment") or {}
                if att.get("hookEvent") == "SessionStart" and att.get("type") == "hook_success":
                    return json.loads(att["stdout"])["hookSpecificOutput"]["additionalContext"]
            return None
        self.assertNotIn(marker, session_start_context("ghosttree-1-p000-a0") or "")
        for run in ("ghosttree-1-p001-a0", "ghosttree-1-p002-a0"):
            self.assertIn(marker, session_start_context(run) or "", run)
        self.assertFalse(subprocess.run(["docker", "ps", "-aq", "--filter", "label=bench.run=ghosttree-1"], capture_output=True,
                                        text=True).stdout.strip(), "Container der Kette sind noch da")


class ApproveHelpersTest(unittest.TestCase):
    def test_project_of_the_remote_and_the_count_of_approved_entries(self):
        self.assertEqual(real.project_of("https://github.com/example/tally.git"), "github.com/example/tally")
        self.assertIsNone(real.project_of(None))
        self.assertIsNone(real.project_of("file:///etc/passwd"))
        self.assertEqual(real.approved_count("approving 3 entries of github.com/x/y as trusted\nKN-1 approved\n"), 3)
        self.assertEqual(real.approved_count("nothing awaiting review\n"), 0)
        self.assertEqual(real.approved_count("KN-9 approved\napproving 99 entries of x\n"), 99)

    def test_only_the_ghosttree_arms_approve(self):
        self.assertEqual({n: a.approve_distilled for n, a in ARMS.items()},
                         {"vanilla": False, "native": False, "md": False, "ghosttree": True, "ghosttree+native": True, "orakel": False})


if __name__ == "__main__":
    unittest.main()
