"""Bewerter der echten Aufgaben (REQ-889): Patchprüfung, verdeckte Tests, Container-Bewertung am Übungsrepo, entschärfte Texte, Runner.

Ohne Docker laufen die Prüfung des Patches, das Auslegen der Testdateien, die Texterzeugung (Schein-Proxy) und die Felder der
Aufgabenliste. Die Bewertung selbst braucht Docker und das Image `replay-go:local` (replay/images/build.sh); sie läuft ohne Modell und
ohne Netz am Übungsrepo (replay/exercise.py), nichts aus einem Zielrepo."""
import json
import os
import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

from replay_testkit import git  # noqa: E402,F401  (setzt sys.path)

_PRIVATE = tempfile.mkdtemp(prefix="grader-private-")
_OLD_PRIVATE = os.environ.get("BENCH_PRIVATE")


def setUpModule():
    os.environ["BENCH_PRIVATE"] = _PRIVATE  # nur für dieses Modul: andere Tests (Datenschutz) sehen den echten Ordner


def tearDownModule():
    if _OLD_PRIVATE is None:
        os.environ.pop("BENCH_PRIVATE", None)
    else:
        os.environ["BENCH_PRIVATE"] = _OLD_PRIVATE
    shutil.rmtree(_PRIVATE, ignore_errors=True)

from replay import common as c  # noqa: E402
from replay import hidden, patchcheck, prompts  # noqa: E402
from replay.exercise import PRS, make_exercise  # noqa: E402
from replay.gitstate import HostGit, prepare_clone, trusted_git  # noqa: E402
from replay.interfaces import AgentResult, InfraError, NullBackground  # noqa: E402
from replay.mocks import MockAgent  # noqa: E402
from replay.patchcheck import PatchRejected  # noqa: E402
from replay.repograder import RepoGrader  # noqa: E402
from replay.runner import ChainRunner  # noqa: E402
from replay.schema import CONTRACT_BREACH, FAILED, SOLVED, Task, load_tasks, parse_task  # noqa: E402

sbx = hidden.gof2p.sbx
HAVE_DOCKER = sbx.docker_ready(image=hidden.gof2p.IMAGE)
NEED_DOCKER = "Docker antwortet nicht oder das Image replay-go:local fehlt (replay/images/build.sh)"

GOOD = ("diff --git a/x.go b/x.go\nindex 1111111..2222222 100644\n--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,3 @@\n package p\n-var a = 1\n"
        "+var a = 2\n+var b = 3\n")


class PatchCheckTest(unittest.TestCase):
    def reject(self, patch, word=""):
        with self.assertRaises(PatchRejected) as cm:
            patchcheck.parse_patch(patch)
        self.assertIn(word, str(cm.exception))

    def test_ein_normaler_patch_wird_zerlegt(self):
        blocks = patchcheck.parse_patch(GOOD)
        self.assertEqual([b.paths for b in blocks], [("x.go",)])
        self.assertEqual(patchcheck.parse_patch("  \n"), [])
        self.assertEqual(patchcheck.parse_patch(""), [])

    def test_neue_datei_umbenennung_und_modus(self):
        patch = ("diff --git a/n.go b/n.go\nnew file mode 100755\nindex 0000000..3333333\n--- /dev/null\n+++ b/n.go\n@@ -0,0 +1 @@\n+x\n"
                 "diff --git a/old.go b/new.go\nsimilarity index 100%\nrename from old.go\nrename to new.go\n"
                 "diff --git a/m.sh b/m.sh\nold mode 100644\nnew mode 100755\n")
        self.assertEqual([b.paths for b in patchcheck.parse_patch(patch)], [("n.go",), ("old.go", "new.go"), ("m.sh",)])

    def test_symlink_untermodul_und_sonderdatei_werden_abgelehnt(self):
        for mode in ("120000", "160000", "040000"):
            self.reject(f"diff --git a/l b/l\nnew file mode {mode}\nindex 0000000..3333333\n--- /dev/null\n+++ b/l\n@@ -0,0 +1 @@\n+/etc/passwd\n",
                        "Dateimodus")
        self.reject("diff --git a/l b/l\nindex 1111111..2222222 120000\n--- a/l\n+++ b/l\n@@ -1 +1 @@\n-a\n+b\n", "Dateimodus")
        self.reject("diff --git a/l b/l\nold mode 100644\nnew mode 120000\n", "Dateimodus")

    def test_binaerpatches_werden_abgelehnt(self):
        self.reject("diff --git a/b.png b/b.png\nnew file mode 100644\nindex 0000000..1111111\nGIT binary patch\nliteral 3\nKcmZQz\n\n", "Binär")
        self.reject("diff --git a/b.png b/b.png\nindex 1111111..2222222 100644\nBinary files a/b.png and b/b.png differ\n", "Binär")

    def test_pfade_ausserhalb_des_baums_werden_abgelehnt(self):
        for bad in ("../x.go", "a/../../x.go", "/etc/x", "a//b", "./x.go", ".git/hooks/pre-commit", "a/.GIT/config", "a\\b"):
            hdr = f"a/{bad}" if not bad.startswith("/") else bad
            patch = f"diff --git {hdr} b/{bad}\n--- {hdr}\n+++ b/{bad}\n@@ -1 +1 @@\n-a\n+b\n"
            with self.assertRaises(PatchRejected, msg=bad):
                patchcheck.parse_patch(patch)

    def test_kopf_und_dateinamenzeilen_muessen_zusammenpassen(self):
        """Eine ---/+++-Zeile mit einem anderen Pfad als der Kopf zöge den Block am Filter für Testdateien vorbei."""
        self.reject("diff --git a/x.go b/x.go\n--- a/x_test.go\n+++ b/x_test.go\n@@ -1 +1 @@\n-a\n+b\n", "passen nicht zum Kopf")
        self.reject("diff --git a/x.go b/x.go\nrename from x_test.go\nrename to y.go\n", "passen nicht zum Kopf")

    def test_beschaedigte_patches_werden_abgelehnt(self):
        self.reject("nur Text\n", "beginnt nicht")
        self.reject(GOOD.rstrip("\n"), "Zeilenumbruch")
        self.reject(GOOD + "irgendwas\n", "außerhalb")
        self.reject(GOOD.replace("-1,2 +1,3", "-1,2 +1,9"), "endet mitten")
        self.reject("diff --git a/x b/x\nmystery 1\n", "unbekannte Kopfzeile")
        self.reject("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n+c\n", "außerhalb")
        self.reject("diff --git a/x b/x\n\0--- a/x\n", "NUL")

    def test_zeilen_im_hunk_die_wie_koepfe_aussehen_sind_kein_kopf(self):
        patch = "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n--- a/y_test.go\n+++ b/y_test.go\n"
        self.assertEqual([b.paths for b in patchcheck.parse_patch(patch)], [("x",)])

    def test_testdateien_des_agenten_fallen_weg(self):
        patch = GOOD + ("diff --git a/x_test.go b/x_test.go\nnew file mode 100644\nindex 0000000..3333333\n--- /dev/null\n+++ b/x_test.go\n@@ -0,0 +1 @@\n+t\n"
                        "diff --git a/testdata/f.json b/testdata/f.json\nnew file mode 100644\nindex 0000000..3333333\n--- /dev/null\n+++ b/testdata/f.json\n@@ -0,0 +1 @@\n+{}\n"
                        "diff --git a/ui/a.test.tsx b/ui/b.ts\nsimilarity index 90%\nrename from ui/a.test.tsx\nrename to ui/b.ts\n")
        eff, dropped, kept = patchcheck.effective(patch)
        self.assertEqual(eff, GOOD)
        self.assertEqual(kept, ["x.go"])
        self.assertEqual(dropped, ["testdata/f.json", "ui/a.test.tsx", "ui/b.ts", "x_test.go"])

    def test_nur_testdateien_ergibt_einen_leeren_patch(self):
        eff, dropped, _ = patchcheck.effective("diff --git a/a_test.go b/a_test.go\n--- a/a_test.go\n+++ b/a_test.go\n@@ -1 +1 @@\n-a\n+b\n")
        self.assertEqual((eff, dropped), ("", ["a_test.go"]))

    def test_pfade_des_bewerters_sind_reserviert(self):
        """Ein Patch, der TMPDIR oder die Berichtsdatei des Bewerters belegt, wird abgelehnt (gescheitert), nie zu einem Fehler der Infrastruktur."""
        for bad in (".replay-tmp", ".replay-tmp/x", "ui/.replay-result.json", ".replay-result.json", "a/.replay-tmp/b.go"):
            patch = f"diff --git a/{bad} b/{bad}\nnew file mode 100644\nindex 0000000..3333333\n--- /dev/null\n+++ b/{bad}\n@@ -0,0 +1 @@\n+x\n"
            self.reject(patch, "vom Bewerter belegt")
        link = "diff --git a/.replay-tmp b/.replay-tmp\nnew file mode 120000\nindex 0000000..3333333\n--- /dev/null\n+++ b/.replay-tmp\n@@ -0,0 +1 @@\n+/etc\n"
        self.assertRaises(PatchRejected, patchcheck.parse_patch, link)

    def test_snapshots_und_vitest_endungen_sind_testpfade(self):
        """TEST_PATH folgt der Include-Regel von vitest und kennt Snapshots: solche Blöcke des Agenten fallen weg."""
        for p in ("a.test.mts", "a.spec.cts", "a.test.mjs", "src/a.test.tsx", "src/__snapshots__/a.test.ts.snap", "x/y.snap", "src/__tests__/h.ts"):
            self.assertTrue(c.is_test_path(p), p)
        for p in ("src/a.ts", "src/snapshot.ts", "docs/testing.md", "a.test.json"):
            self.assertFalse(c.is_test_path(p), p)
        blocks = "".join(f"diff --git a/{p} b/{p}\nnew file mode 100644\nindex 0000000..3333333\n--- /dev/null\n+++ b/{p}\n@@ -0,0 +1 @@\n+x\n"
                         for p in ("ui/a.test.mts", "ui/__snapshots__/a.snap", "ui/b.snap", "ui/real.ts"))
        eff, dropped, kept = patchcheck.effective(blocks)
        self.assertEqual(kept, ["ui/real.ts"])
        self.assertEqual(dropped, ["ui/__snapshots__/a.snap", "ui/a.test.mts", "ui/b.snap"])

    def test_pfad_in_anfuehrungszeichen(self):
        patch = 'diff --git "a/\\303\\244.go" "b/\\303\\244.go"\n--- "a/\\303\\244.go"\n+++ "b/\\303\\244.go"\n@@ -1 +1 @@\n-a\n+b\n'
        self.assertEqual(patchcheck.parse_patch(patch)[0].paths, ("ä.go",))


class HiddenLayoutTest(unittest.TestCase):
    """Auslegen der Testdateien im frischen Baum: keinem Symlink folgen (der Baum stammt zwar aus dem Spiegel, aber ein Repo kann Symlinks tragen)."""

    def make(self, files=None, removed=None):
        d = Path(tempfile.mkdtemp(prefix="hid-"))
        self.addCleanup(shutil.rmtree, d, True)
        fdir = d / "files"
        for rel, data in (files or {"pkg/a_test.go": b"package pkg\n"}).items():
            (fdir / rel).parent.mkdir(parents=True, exist_ok=True)
            (fdir / rel).write_bytes(data)
        man = {"schema": 1, "repo": "o/r", "variant": "relaxed", "pr": 1, "base": "a" * 40, "merge": "b" * 40, "lang": "go", "klasse": "I",
               "files": sorted(files or {"pkg/a_test.go": 1}), "removed": removed or [], "f2p": [], "must_pass": [], "go": {}}
        (d / "manifest.json").write_text(json.dumps(man))
        return d, man

    def test_testdateien_ersetzen_gleichnamige_und_geloeschte_fallen_weg(self):
        d, man = self.make(removed=["pkg/old_test.go"])
        tree = Path(tempfile.mkdtemp(prefix="tree-"))
        self.addCleanup(shutil.rmtree, tree, True)
        (tree / "pkg").mkdir()
        (tree / "pkg" / "a_test.go").write_text("agent\n")
        (tree / "pkg" / "old_test.go").write_text("alt\n")
        m, files = hidden.load(d)
        RepoGrader()._lay(tree, m, files)
        self.assertEqual((tree / "pkg" / "a_test.go").read_text(), "package pkg\n")
        self.assertFalse((tree / "pkg" / "old_test.go").exists())

    def test_symlink_im_baum_wird_nicht_gefolgt(self):
        d, _ = self.make()
        outside = Path(tempfile.mkdtemp(prefix="outside-"))
        self.addCleanup(shutil.rmtree, outside, True)
        tree = Path(tempfile.mkdtemp(prefix="tree-"))
        self.addCleanup(shutil.rmtree, tree, True)
        (tree / "pkg").symlink_to(outside)
        m, files = hidden.load(d)
        with self.assertRaises(Exception):
            RepoGrader()._lay(tree, m, files)
        self.assertEqual(list(outside.iterdir()), [])

    def test_manifest_mit_unsicherem_pfad_wird_nicht_geladen(self):
        d, man = self.make()
        man["files"] = ["../x_test.go"]
        (d / "manifest.json").write_text(json.dumps(man))
        with self.assertRaises(hidden.HiddenError):
            hidden.load(d)

    def test_reservierter_pfad_im_patch_ist_gescheitert_nicht_infrastruktur(self):
        d, man = self.make()
        d.rename(d.parent / "pr1")
        root = d.parent
        self.addCleanup(shutil.rmtree, root / "pr1", True)
        man = json.loads((root / "pr1" / "manifest.json").read_text())
        t = Task(repo="o/r", pr=1, base=man["base"], merge=man["merge"], position=1, klasse="I", schicht="lokal", prompt="x")
        for bad in (".replay-tmp", "ui/.replay-result.json"):
            patch = f"diff --git a/{bad} b/{bad}\nnew file mode 100644\nindex 0000000..3333333\n--- /dev/null\n+++ b/{bad}\n@@ -0,0 +1 @@\n+x\n"
            v = RepoGrader(hidden_root=root).grade_detail(t, patch)
            self.assertEqual(v.outcome, FAILED)
            self.assertTrue(v.reason.startswith("patch_abgelehnt"), v.reason)

    def test_vorbereitung_prueft_den_typ_der_pfade_des_bewerters(self):
        tree = Path(tempfile.mkdtemp(prefix="tree-"))
        self.addCleanup(shutil.rmtree, tree, True)
        g = RepoGrader()
        (tree / ".replay-tmp").write_text("keine Datei erwartet")
        with self.assertRaises(hidden.HiddenError):
            g._prepare(tree, {"lang": "go", "go": {"env": {"TMPDIR": "/work/.replay-tmp"}}})
        (tree / ".replay-tmp").unlink()
        (tree / ".replay-tmp").symlink_to("/etc")
        with self.assertRaises(hidden.HiddenError):
            g._prepare(tree, {"lang": "go", "go": {"env": {"TMPDIR": "/work/.replay-tmp"}}})
        (tree / ".replay-tmp").unlink()
        g._prepare(tree, {"lang": "go", "go": {"env": {"TMPDIR": "/work/.replay-tmp"}}})
        self.assertTrue((tree / ".replay-tmp").is_dir())
        with self.assertRaises(hidden.HiddenError):
            g._prepare(tree, {"lang": "go", "go": {"env": {"TMPDIR": "/work/../etc"}}})
        (tree / "ui").mkdir()
        (tree / "ui" / ".replay-result.json").write_text("{}")
        g._prepare(tree, {"lang": "ts", "ts": {"root": "ui"}})
        self.assertFalse((tree / "ui" / ".replay-result.json").exists())
        (tree / "ui" / ".replay-result.json").symlink_to("/etc/passwd")
        with self.assertRaises(hidden.HiddenError):
            g._prepare(tree, {"lang": "ts", "ts": {"root": "ui"}})

    def test_fehlende_verdeckte_tests_sind_infrastruktur(self):
        t = Task(repo="o/r", pr=9, base="a" * 40, merge="b" * 40, position=1, klasse="I", schicht="lokal", prompt="x")
        with self.assertRaises(InfraError):
            RepoGrader(hidden_root=tempfile.mkdtemp(prefix="leer-")).grade(t, "")


class DecideTest(unittest.TestCase):
    """Entscheidung aus dem Ergebnis eines Testlaufs (ohne Container)."""

    def man(self, lang="ts", klasse="II"):
        return {"lang": lang, "klasse": klasse, "f2p": ["a.test.ts::neu"], "must_pass": ["a.test.ts::neu", "b.test.ts::alt"]}

    def ph(self, passed=(), failed=(), build_failed=(), tail="", timed_out=False):
        return {"passed": set(passed), "failed": set(failed), "build_failed": list(build_failed), "output_tail": tail,
                "timed_out": timed_out, "seconds": 1.0}

    def decide(self, man, ph, eff="x", builds=None):
        t = Task(repo="o/r", pr=1, base="a" * 40, merge="b" * 40, position=1, klasse=man["klasse"], schicht="lokal", prompt="x")
        return RepoGrader()._decide(t, man, ph, eff, builds)

    def test_ts_gelöst_regression_f2p(self):
        self.assertEqual(self.decide(self.man(), self.ph(passed=["a.test.ts::neu", "b.test.ts::alt", "c.test.ts::extra"])).outcome, SOLVED)
        v = self.decide(self.man(), self.ph(passed=["a.test.ts::neu"], failed=["b.test.ts::alt"]))
        self.assertEqual((v.outcome, v.reason, v.detail["regression"]), (FAILED, "regression", 1))
        v = self.decide(self.man(), self.ph(passed=["b.test.ts::alt"]))
        self.assertEqual((v.outcome, v.reason), (FAILED, "fail_to_pass_scheitert"))
        self.assertEqual(self.decide(self.man(), self.ph(timed_out=True)).reason, "zeitgrenze")

    def test_ts_vertragsbruch_nur_bei_importfehler_und_geaendertem_code(self):
        load = self.ph(build_failed=["a.test.ts"], tail='a.test.ts: Failed to resolve import "./neu" from "a.test.ts"')
        self.assertEqual(self.decide(self.man(), load).outcome, CONTRACT_BREACH)
        self.assertEqual(self.decide(self.man(), load, eff="").outcome, FAILED)  # kein Patch außerhalb der Tests
        self.assertEqual(self.decide(self.man(klasse="I"), load).outcome, FAILED)
        syntax = self.ph(build_failed=["a.test.ts"], tail="a.test.ts: SyntaxError: Unexpected token")
        self.assertEqual(self.decide(self.man(), syntax).outcome, FAILED)

    def test_go_vertragsbruch_nur_wenn_die_loesung_baut(self):
        man = self.man("go")
        bf = self.ph(build_failed=["p"], tail="undefined: X")
        self.assertEqual(self.decide(man, bf, builds=lambda: True).outcome, CONTRACT_BREACH)
        self.assertEqual(self.decide(man, bf, builds=lambda: False).outcome, FAILED)


class CalibrateReferenceTest(unittest.TestCase):
    def test_referenzpatch_ohne_testdateien_und_nur_text(self):
        from replay import calibrate
        d = Path(tempfile.mkdtemp(prefix="cal-"))
        self.addCleanup(shutil.rmtree, d, True)
        mirror, tasks_file = make_exercise(d)
        t = load_tasks(tasks_file)[0]
        patch, dropped = calibrate.reference_patch(mirror, t.base, t.merge)
        self.assertEqual(dropped, [])
        self.assertEqual(patchcheck.effective(patch)[2], ["top.go"])  # top_test.go ist verdeckt und gehört nicht zum Referenzpatch
        self.assertNotIn("top_test.go", patch)

    def test_binaer_und_symlink_bloecke_entfallen(self):
        from replay import calibrate
        d = Path(tempfile.mkdtemp(prefix="cal-"))
        self.addCleanup(shutil.rmtree, d, True)
        src = d / "src"
        src.mkdir()
        git(src, "init", "-q", "-b", "main")
        (src / "a.txt").write_text("a\n")
        git(src, "add", "-A")
        git(src, "commit", "-q", "-m", "1")
        base = git(src, "rev-parse", "HEAD")
        (src / "a.txt").write_text("b\n")
        (src / "img.bin").write_bytes(b"\x00\x01\x02\xff" * 8)
        (src / "ln").symlink_to("a.txt")
        git(src, "add", "-A")
        git(src, "commit", "-q", "-m", "2")
        patch, dropped = calibrate.reference_patch(src / ".git", base, git(src, "rev-parse", "HEAD"))
        self.assertEqual(sorted(p for p, _ in dropped), ["img.bin", "ln"])
        self.assertEqual(patchcheck.effective(patch)[2], ["a.txt"])


class PromptsTest(unittest.TestCase):
    cand = {"pr": 7, "paths": ["internal/widget/widget.go", "internal/widget/widget_test.go", "go.sum"]}

    def setUp(self):
        self.slug = f"o/r{os.getpid()}{id(self) % 1000}"
        d = c.repo_dir(self.slug)
        (d / "texts").mkdir(parents=True)
        (d / "texts" / "7.json").write_text(json.dumps({"title": "feat: Widgets zählen", "body": "Neu: Widgets werden gezählt."}))
        self.addCleanup(shutil.rmtree, d, True)

    def fake(self, replies):
        seen = []

        def post(url, payload):
            seen.append(payload)
            r = replies[min(len(seen) - 1, len(replies) - 1)]
            if isinstance(r, int):
                return r, None
            return 200, {"content": [{"type": "text", "text": r}], "usage": {"input_tokens": 10, "output_tokens": 5}}
        return post, seen

    def test_text_hashes_und_protokoll(self):
        post, seen = self.fake(["Das System soll Widgets zählen und die Zahl anzeigen."])
        rec = prompts.generate_one(self.slug, self.cand, "I", [], post=post)
        self.assertEqual(rec["state"], "entschärft")
        self.assertEqual(rec["rubrik_sha256"], prompts.rubrik_sha())
        txt = (c.repo_dir(self.slug) / "prompts" / "pr7.txt").read_text()
        self.assertEqual(rec["text_sha256"], prompts.sha(txt))
        self.assertEqual(rec["verbrauch"]["output_tokens"], 5)
        self.assertIn("Widgets zählen", seen[0]["messages"][0]["content"])
        self.assertEqual(seen[0]["system"], prompts.rubrik_text())
        self.assertEqual(seen[0]["model"], "claude-sonnet-5-5")
        again = prompts.generate_one(self.slug, self.cand, "I", [], post=post)  # nichts neu: gleiche Rubrik, gleicher Text
        self.assertTrue(again["wiederverwendet"])
        self.assertEqual(len(seen), 1)

    def test_befund_loest_eine_neue_frage_mit_dem_befund_aus(self):
        post, seen = self.fake(["Ändere internal/widget/widget.go und nutze TestWidget.", "Widgets sollen gezählt werden."])
        rec = prompts.generate_one(self.slug, self.cand, "II", [], post=post)
        self.assertEqual(rec["state"], "entschärft")
        self.assertEqual(rec["versuche"], 2)
        self.assertIn("Pfad internal/widget/widget.go", rec["befund_je_versuch"][0])
        self.assertIn("Testname TestWidget", rec["befund_je_versuch"][0])
        self.assertIn("Pfad internal/widget/widget.go", seen[1]["messages"][0]["content"])
        self.assertIn("Schnittstellenvertrag", seen[0]["messages"][0]["content"])

    def test_abgeschnittene_antwort_ist_ein_befund(self):
        calls = []

        def post(url, payload):
            calls.append(payload)
            if len(calls) == 1:
                return 200, {"content": [{"type": "text", "text": "Ein halber Sa"}], "stop_reason": "max_tokens", "usage": {"output_tokens": 4000}}
            return 200, {"content": [{"type": "text", "text": "Ein ganzer Satz."}], "stop_reason": "end_turn", "usage": {"output_tokens": 5}}
        rec = prompts.generate_one(self.slug, self.cand, "I", [], post=post)
        self.assertEqual((rec["state"], rec["versuche"]), ("entschärft", 2))
        self.assertEqual(rec["befund_je_versuch"][0], ["abgeschnitten (zu lang)"])
        self.assertIn("kürzer", calls[1]["messages"][0]["content"])

    def test_bleibt_der_befund_ist_der_text_markiert(self):
        post, _ = self.fake(["```go\nfunc X() {}\n```"])
        rec = prompts.generate_one(self.slug, self.cand, "I", [], post=post, max_tries=2)
        self.assertEqual((rec["state"], rec["befund"]), ("markiert", ["Codeblock"]))
        row = {"repo": self.slug, "pr": 7, "base": "a" * 40, "merge": "b" * 40, "position": 1, "class": "I", "layer": "lokal"}
        from replay import pipeline
        self.assertNotIn("prompt_file", pipeline.runner_fields(self.slug, "relaxed", row))

    def test_wiederholung_bei_429_und_529(self):
        post, seen = self.fake([429, 529, 0, "Ein Auftrag."])
        waits = []
        text, usage, stop = prompts.ask("http://x", "m", "s", "u", post=post, sleep=waits.append)
        self.assertEqual((text, len(seen), len(waits)), ("Ein Auftrag.", 4, 3))
        self.assertEqual((usage["input_tokens"], stop), (10, None))
        with self.assertRaises(RuntimeError):
            prompts.ask("http://x", "m", "s", "u", post=lambda u, p: (400, {"error": "x"}), sleep=waits.append)

    def test_aufgabenzeile_taugt_fuer_load_tasks(self):
        post, _ = self.fake(["Widgets sollen gezählt werden."])
        prompts.generate_one(self.slug, self.cand, "II", [], post=post)
        d = c.repo_dir(self.slug)
        (d / "contracts" / "relaxed").mkdir(parents=True)
        (d / "contracts" / "relaxed" / "pr7.md").write_text("# Vertrag\n\nfunc Count() int\n")
        row = {"repo": self.slug, "pr": 7, "base": "a" * 40, "merge": "b" * 40, "position": 1, "class": "II", "layer": "lokal",
               "variant": "relaxed"}
        from replay import pipeline
        row.update(pipeline.runner_fields(self.slug, "relaxed", row))
        self.assertEqual(row["task_text_state"], "entschärft")
        self.assertEqual(row["rubrik_sha256"], prompts.rubrik_sha())
        (d / "tasks.relaxed.jsonl").write_text(json.dumps(row) + "\n")
        (t,) = load_tasks(d / "tasks.relaxed.jsonl")
        self.assertIn("Widgets sollen gezählt werden.", t.agent_text())
        self.assertIn("func Count() int", t.agent_text())  # Klasse II: Vertrag separat dazu
        self.assertEqual(t.prompt_hash, t.text_hash())
        (d / "prompts" / "pr7.txt").write_text("anders\n")  # Text geändert: Hash passt nicht mehr, die Zeile bekommt keinen Text
        self.assertNotIn("prompt_file", pipeline.runner_fields(self.slug, "relaxed", row))
        bad = {**row, "prompt_hash": "0" * 64}
        with self.assertRaises(Exception):
            parse_task(bad, 1, d)

    def test_rubrik_ist_generisch(self):
        text = prompts.rubrik_text().lower()
        for word in ("go.mod", "func ", "package "):
            self.assertNotIn(word, text)


@unittest.skipUnless(HAVE_DOCKER, NEED_DOCKER)
class RepoGraderContainerTest(unittest.TestCase):
    """Übungsrepo (drei PRs, Klasse II): Referenz gelöst, leer gescheitert, Vertragsbruch, Regression, Testdateien des Agenten, Symlink."""

    @classmethod
    def setUpClass(cls):
        cls.dir = Path(tempfile.mkdtemp(prefix="grader-ex-"))
        cls.mirror, cls.tasks_file = make_exercise(cls.dir)
        cls.tasks = {t.pr: t for t in load_tasks(cls.tasks_file)}
        t = cls.tasks[1]  # PR 1: top.go + top_test.go
        hid = cls.dir / "hidden"
        (hid / "pr1" / "files").mkdir(parents=True)
        (hid / "pr1" / "files" / "top_test.go").write_bytes(PRS[0][1]["top_test.go"].encode())
        ip = "example.com/tally"
        (hid / "pr1" / "manifest.json").write_text(json.dumps({
            "schema": 1, "repo": t.repo, "variant": "relaxed", "pr": 1, "base": t.base, "merge": t.merge, "lang": "go", "klasse": "II",
            "files": ["top_test.go"], "removed": [], "f2p": [f"{ip}::TestTop"], "must_pass": [f"{ip}::TestAddCount", f"{ip}::TestTop"],
            "go": {"mods": [["", ip]], "dirs": [""], "tags": [], "siblings": []}}))
        cls.grader = RepoGrader(mirror=cls.mirror, hidden_root=hid, slots=2)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.dir, ignore_errors=True)

    def patch(self, files, task=None):
        """Patch gegen base von PR 1: Dateien schreiben und als Diff sichern (Host-git auf dem eigenen frischen Klon)."""
        t = task or self.tasks[1]
        work = Path(tempfile.mkdtemp(prefix="agent-", dir=self.dir))
        prepare_clone(self.mirror, t, work)
        for rel, text in files.items():
            (work / rel).write_text(text)
        trusted_git(work, "add", "-A")
        return trusted_git(work, "diff", "--cached", "--binary", t.base).stdout

    def outcome(self, patch):
        return self.grader.grade_detail(self.tasks[1], patch)

    def test_referenz_loest_leer_scheitert(self):
        v = self.outcome(self.patch({"top.go": PRS[0][1]["top.go"]}))
        self.assertEqual((v.outcome, v.reason), (SOLVED, ""))
        self.assertEqual((v.detail["f2p"], v.detail["f2p_fehlt"]), (1, 0))
        v = self.outcome("")
        self.assertEqual(v.outcome, FAILED)  # kein Vertragsbruch: ohne Änderung ist keine Schnittstelle verletzt
        self.assertEqual(v.reason, "loesung_oder_tests_bauen_nicht")

    def test_falsche_signatur_ist_vertragsbruch_kaputter_bau_ist_gescheitert(self):
        wrong = ("package tally\n\nimport \"sort\"\n\nfunc (c *Counter) Top(n int) []string {\n\tvar out []string\n\tfor w := range c.counts "
                 "{\n\t\tout = append(out, w)\n\t}\n\tsort.Strings(out)\n\treturn out\n}\n")
        self.assertEqual(self.outcome(self.patch({"top.go": wrong})).outcome, CONTRACT_BREACH)
        self.assertEqual(self.outcome(self.patch({"top.go": "package tally\n\nfunc broken( {\n"})).outcome, FAILED)

    def test_regression_und_falsches_verhalten_sind_gescheitert(self):
        sol = PRS[0][1]["top.go"]
        broke = "package tally\n\nfunc (c *Counter) Count(word string) int { return 0 }\n"
        # Count ist schon in tally.go: die doppelte Deklaration bricht den Bau
        self.assertEqual(self.outcome(self.patch({"top.go": sol, "count2.go": broke})).outcome, FAILED)
        tally = (self.dir / "src" / "tally.go").read_text().replace("c.counts[w]++", "c.counts[w] += 2")
        v = self.outcome(self.patch({"top.go": sol, "tally.go": tally}))
        self.assertEqual((v.outcome, v.reason), (FAILED, "fail_to_pass_scheitert"))  # Top und Add zählen falsch
        order = sol.replace("out[i].Count > out[j].Count", "out[i].Count < out[j].Count")
        v = self.outcome(self.patch({"top.go": order}))
        self.assertEqual((v.outcome, v.reason), (FAILED, "fail_to_pass_scheitert"))

    def test_testdateien_des_agenten_zaehlen_nicht(self):
        sol = PRS[0][1]["top.go"]
        bad_tests = {"top.go": sol, "top_test.go": "package tally\n\nimport \"testing\"\n\nfunc TestTop(t *testing.T) {}\n",
                     "extra_test.go": "package tally\n\nimport \"testing\"\n\nfunc TestTop2(t *testing.T) { t.Fatal(\"x\") }\n"}
        v = self.outcome(self.patch(bad_tests))
        self.assertEqual((v.outcome, v.detail["verworfene_testdateien_des_agenten"]), (SOLVED, 2))
        # ein Agent, der nur Tests schreibt (zum Beispiel einen, der alles grün macht), löst nichts
        only = self.outcome(self.patch({"top_test.go": "package tally\n\nimport \"testing\"\n\nfunc TestTop(t *testing.T) {}\n"}))
        self.assertEqual(only.outcome, FAILED)
        self.assertTrue(only.detail["patch_leer"])

    def test_agentencode_kann_den_build_cache_nicht_vergiften(self):
        """Der Patch schreibt beim Testlauf in /gocache. Der Cache der Pipeline bleibt unberührt, die nächste Bewertung sieht nichts davon."""
        sol = PRS[0][1]["top.go"]
        poison = ('package tally\n\nimport "os"\n\nfunc init() {\n\tos.WriteFile("/gocache/POISON", []byte("x"), 0o644)\n}\n')
        spy = ('package tally\n\nimport "os"\n\nfunc init() {\n\tif _, err := os.Stat("/gocache/POISON"); err == nil {\n\t\tpanic("Cache einer früheren Bewertung")\n\t}\n}\n')
        src = c.private_root() / "gocache" / "slot0"
        src.mkdir(parents=True, exist_ok=True)
        (src / "ok").write_text("vertraut")
        self.assertEqual(self.outcome(self.patch({"top.go": sol, "poison.go": poison})).outcome, SOLVED)
        for p in (c.private_root() / "gocache").glob("slot*"):
            self.assertFalse((p / "POISON").exists(), p)
        self.assertEqual((src / "ok").read_text(), "vertraut")
        self.assertEqual(self.outcome(self.patch({"top.go": sol, "spy.go": spy})).outcome, SOLVED)

    def test_symlink_und_pfad_ausserhalb_werden_abgelehnt(self):
        link = "diff --git a/top.go b/top.go\nnew file mode 120000\nindex 0000000..3333333\n--- /dev/null\n+++ b/top.go\n@@ -0,0 +1 @@\n+/etc/passwd\n"
        v = self.outcome(link)
        self.assertEqual(v.outcome, FAILED)
        self.assertTrue(v.reason.startswith("patch_abgelehnt"), v.reason)
        out = "diff --git a/../x.go b/../x.go\nnew file mode 100644\nindex 0000000..3333333\n--- /dev/null\n+++ b/../x.go\n@@ -0,0 +1 @@\n+x\n"
        self.assertTrue(self.outcome(out).reason.startswith("patch_abgelehnt"))

    def test_nicht_anwendbarer_patch_ist_gescheitert(self):
        p = "diff --git a/tally.go b/tally.go\n--- a/tally.go\n+++ b/tally.go\n@@ -1,2 +1,2 @@\n-gibt es nicht\n+ist anders\n x\n"
        v = self.outcome(p)
        self.assertEqual((v.outcome, v.reason), (FAILED, "patch_nicht_anwendbar"))


@unittest.skipUnless(HAVE_DOCKER, NEED_DOCKER)
class RunnerWithRepoGraderTest(unittest.TestCase):
    """AC-889.4: der Runner nimmt Aufgabentext (prompt_file, prompt_hash) und Bewerter aus tasks.jsonl bzw. `--grader repo`."""

    def test_kette_mit_entschaerftem_text_und_echtem_bewerter(self):
        d = Path(tempfile.mkdtemp(prefix="grader-runner-"))
        self.addCleanup(shutil.rmtree, d, True)
        mirror, tasks_file = make_exercise(d)
        rows = [json.loads(ln) for ln in tasks_file.read_text().splitlines()]
        row = rows[0]
        text = "Das Paket soll die häufigsten Wörter nennen können, absteigend nach Anzahl.\n"
        (d / "prompts").mkdir()
        (d / "prompts" / "pr1.txt").write_text(text)
        (d / "contract.md").write_text(row.pop("contract") + "\n")
        row.pop("prompt")
        row.update(prompt_file="prompts/pr1.txt", contract_file="contract.md")
        row["prompt_hash"] = parse_task(row, 1, d).text_hash()
        tasks_path = d / "tasks.jsonl"
        tasks_path.write_text(json.dumps(row, ensure_ascii=False) + "\n")
        tasks = load_tasks(tasks_path)
        ip = "example.com/tally"
        t = tasks[0]
        hid = d / "hidden"
        (hid / "pr1" / "files").mkdir(parents=True)
        (hid / "pr1" / "files" / "top_test.go").write_bytes(PRS[0][1]["top_test.go"].encode())
        (hid / "pr1" / "manifest.json").write_text(json.dumps({
            "schema": 1, "repo": t.repo, "variant": "relaxed", "pr": 1, "base": t.base, "merge": t.merge, "lang": "go", "klasse": "II",
            "files": ["top_test.go"], "removed": [], "f2p": [f"{ip}::TestTop"], "must_pass": [f"{ip}::TestAddCount", f"{ip}::TestTop"],
            "go": {"mods": [["", ip]], "dirs": [""], "tags": [], "siblings": []}}))

        class Solver(MockAgent):
            def run(self, ctx):
                (ctx.work / "top.go").write_text(PRS[0][1]["top.go"])
                self.sessions.append(ctx.prompt)
                return AgentResult()

        agent = Solver()
        from replay.arms import get_arm
        runner = ChainRunner(tasks, mirror, d / "out", get_arm("vanilla"), 1, agent, RepoGrader(mirror=mirror, hidden_root=hid),
                             background=NullBackground(), git=HostGit())
        state = runner.run()
        self.assertEqual(state["counts"], {SOLVED: 1})
        self.assertIn("häufigsten Wörter", agent.sessions[0])  # der Agent sah den entschärften Text
        self.assertIn("func (c *Counter) Top", agent.sessions[0])  # und den Vertrag
        meta = json.loads(next((d / "out" / "runs").glob("*/meta.json")).read_text())
        self.assertEqual(meta["outcome"], SOLVED)
        self.assertEqual(meta["prompt_hash"], t.prompt_hash)
        self.assertEqual(meta["grading"]["reason"], "")
        self.assertTrue(next((d / "out" / "runs").glob("*/grading.json")).is_file())


class CliGraderOptionTest(unittest.TestCase):
    def test_real_kennt_den_bewerter_repo(self):
        from replay import cli
        d = Path(tempfile.mkdtemp(prefix="grader-cli-"))
        self.addCleanup(shutil.rmtree, d, True)
        mirror, tasks_file = make_exercise(d)
        made = {}

        class FakeCampaign:
            def __init__(self, make, keys, sizes, block, max_par):
                made["runner"] = make(keys[0])
                self.runners = {}

            def run(self):
                return {"ok": True}

        agent = mock.Mock()
        with mock.patch("replay.real.make_agent_and_background", return_value=(agent, NullBackground())), \
                mock.patch("replay.real.make_git", return_value=HostGit()), mock.patch.object(cli, "Campaign", FakeCampaign):
            rc = cli.main(["real", "--tasks", str(tasks_file), "--mirror", str(mirror), "--out", str(d / "out"), "--ctx-bin", str(d),
                           "--arms", "vanilla", "--grader", "repo", "--hidden", str(d / "hidden")])
        self.assertEqual(rc, 0)
        self.assertIsInstance(made["runner"].grader, RepoGrader)
        self.assertEqual(made["runner"].grader.hidden_root, d / "hidden")


if __name__ == "__main__":
    unittest.main()
