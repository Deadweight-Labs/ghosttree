"""Läuft nur mit Docker und dem Image `replay-go:local` (replay/images/build.sh): ein echter Lauf ohne Netz am Mini-Repo."""
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

BASE = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(BASE))
sys.path.insert(0, str(Path(__file__).resolve().parent))
_PRIVATE = tempfile.mkdtemp(prefix="replay-live-")
os.environ["BENCH_PRIVATE"] = _PRIVATE
from replay import common as c  # noqa: E402
from replay import f2p, goscan  # noqa: E402
from test_replay import MOD, Repo  # noqa: E402


def have_image():
    if not shutil.which("docker"):
        return False
    r = subprocess.run(["docker", "image", "inspect", f2p.IMAGE], capture_output=True)
    return r.returncode == 0


@unittest.skipUnless(have_image(), "Docker oder Image replay-go:local fehlt")
class LiveRunTest(unittest.TestCase):
    def test_merge_besteht_base_scheitert_ohne_netz(self):
        with tempfile.TemporaryDirectory() as t:
            repo = Repo(Path(t) / "src")
            repo.write("t_test.go", "package fix\n\nimport (\n\t\"net\"\n\t\"testing\"\n)\n\n"
                                    "func TestNoNet(t *testing.T) {\n\tif _, err := net.Dial(\"tcp\", \"1.1.1.1:80\"); err == nil {\n"
                                    "\t\tt.Fatal(\"Netz erreichbar\")\n\t}\n\tif Old() != 2 {\n\t\tt.Fatal(\"alt\")\n\t}\n}\n")
            repo.commit("test")
            base = repo.git("rev-parse", "HEAD")
            merge = repo.pr("fix", {"fix.go": "package fix\n\nfunc Old() int { return 2 }\n"})
            mirror = repo.mirror(Path(t) / "m.git")
            work = c.private_root() / "work"
            work.mkdir(parents=True, exist_ok=True)
            runner = f2p.Runner("o/fix")
            goscan.export_tree(mirror, merge, work / "merge")
            ok = runner.phase(work / "merge", ["./..."], "live-merge", 0)
            self.assertEqual(ok["sandbox"]["network_mode"], "none")
            self.assertIn("m::TestNoNet".replace("m", "example.com/fix"), ok["passed"], ok["output_tail"])
            goscan.export_tree(mirror, base, work / "base")
            bad = runner.phase(work / "base", ["./..."], "live-base", 0)
            self.assertIn("example.com/fix::TestNoNet", bad["failed"])
            self.assertEqual(bad["build_failed"], [])


def tearDownModule():
    shutil.rmtree(_PRIVATE, ignore_errors=True)


if __name__ == "__main__":
    unittest.main()
